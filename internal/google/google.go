// Package google connects Scriptcast to Google Drive: installed-app OAuth
// (a loopback listener on 127.0.0.1 with PKCE S256), token refresh and
// revocation, and the Drive v3 calls the pipeline needs (folder find or
// create, resumable upload with new revisions, sharing).
//
// Tokens travel only in the Authorization header or a form body. No request
// follows a redirect, every endpoint must be https (plain http only to a
// loopback address, for tests), and tokens are removed from any error text.
package google

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/events"
)

// Endpoint environment overrides, for tests.
const (
	AuthURLEnv   = "SCRIPTCAST_GOOGLE_AUTH_URL"
	TokenURLEnv  = "SCRIPTCAST_GOOGLE_TOKEN_URL"
	RevokeURLEnv = "SCRIPTCAST_GOOGLE_REVOKE_URL"
	DriveURLEnv  = "SCRIPTCAST_GOOGLE_DRIVE_URL"
	UploadURLEnv = "SCRIPTCAST_GOOGLE_UPLOAD_URL"
)

// Endpoints are the Google addresses the core calls. Auth, Token and Revoke
// are full URLs; Drive and Upload are base URLs that paths are added to.
type Endpoints struct {
	Auth   string
	Token  string
	Revoke string
	Drive  string
	Upload string
}

// DefaultEndpoints returns Google's production addresses.
func DefaultEndpoints() Endpoints {
	return Endpoints{
		Auth:   "https://accounts.google.com/o/oauth2/v2/auth",
		Token:  "https://oauth2.googleapis.com/token",
		Revoke: "https://oauth2.googleapis.com/revoke",
		Drive:  "https://www.googleapis.com/drive/v3",
		Upload: "https://www.googleapis.com/upload/drive/v3",
	}
}

// EndpointsFromEnv returns DefaultEndpoints with each SCRIPTCAST_GOOGLE_*_URL
// override applied, checked.
func EndpointsFromEnv() (Endpoints, error) {
	e := DefaultEndpoints()
	for _, f := range []struct {
		env string
		p   *string
	}{{AuthURLEnv, &e.Auth}, {TokenURLEnv, &e.Token}, {RevokeURLEnv, &e.Revoke}, {DriveURLEnv, &e.Drive}, {UploadURLEnv, &e.Upload}} {
		if v := strings.TrimSpace(os.Getenv(f.env)); v != "" {
			*f.p = v
		}
	}
	return e.Check()
}

// Check validates every address and trims trailing slashes.
func (e Endpoints) Check() (Endpoints, error) {
	for _, f := range []struct {
		env string
		p   *string
	}{{AuthURLEnv, &e.Auth}, {TokenURLEnv, &e.Token}, {RevokeURLEnv, &e.Revoke}, {DriveURLEnv, &e.Drive}, {UploadURLEnv, &e.Upload}} {
		v, err := checkURL(*f.p)
		if err != nil {
			return Endpoints{}, fmt.Errorf("%s: %w", f.env, err)
		}
		*f.p = v
	}
	return e, nil
}

func checkURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("%q is not a Google API address", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", fmt.Errorf("the Google API address %q must use https", raw)
		}
	default:
		return "", fmt.Errorf("the Google API address %q must use https", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// sameOrigin reports whether a and b share scheme and host.
func sameOrigin(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && ua.Scheme == ub.Scheme && strings.EqualFold(ua.Host, ub.Host)
}

// OAuth scopes.
const (
	// ScopeDriveFile covers only files and folders Scriptcast creates. It is
	// non-sensitive, so the consent screen needs no Google verification.
	ScopeDriveFile = "https://www.googleapis.com/auth/drive.file"
	// ScopeDrive is full Drive access (drive_full_access=true). It is a
	// restricted scope.
	ScopeDrive = "https://www.googleapis.com/auth/drive"
)

// Scope returns the scope to request.
func Scope(fullAccess bool) string {
	if fullAccess {
		return ScopeDrive
	}
	return ScopeDriveFile
}

// ShortScope returns "drive.file" or "drive" for display.
func ShortScope(scope string) string {
	return strings.TrimPrefix(scope, "https://www.googleapis.com/auth/")
}

// FolderMimeType is Drive's folder type.
const FolderMimeType = "application/vnd.google-apps.folder"

// FolderURL returns the browser link to a Drive folder.
func FolderURL(id string) string {
	return "https://drive.google.com/drive/folders/" + url.PathEscape(id)
}

// Errors.

// ReauthMessage is the plain-language text of every google_reauth error.
const ReauthMessage = "Google connection expired, reconnect in Settings"

// Error is a failure with the GUI error code that fixes it (events.Code*),
// or no code when no button helps.
type Error struct {
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Err }

// ErrNotConnected means no Google token is stored.
var ErrNotConnected = &Error{Code: events.CodeGoogleNotConnected, Message: "Google Drive is not connected; connect it in Settings"}

func reauth(err error) *Error {
	return &Error{Code: events.CodeGoogleReauth, Message: ReauthMessage, Err: err}
}

// ErrorCode returns the GUI code for err ("" when none applies).
func ErrorCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	var a *APIError
	if errors.As(err, &a) {
		return a.Code()
	}
	var o *OAuthError
	if errors.As(err, &o) {
		return o.Code()
	}
	return ""
}

// HTTP plumbing shared by the OAuth and Drive clients.

const (
	maxJSONBytes  = 16 << 20
	maxErrorBytes = 64 << 10
	maxUpstream   = 300 // runes of Google's own error text kept in messages

	// MaxRetries is how often a retryable answer is retried.
	MaxRetries = 4
	// MaxRetryWait caps one wait between attempts, whatever Retry-After asks.
	MaxRetryWait = time.Minute

	apiTimeout = time.Minute // per attempt, for JSON calls
)

// NewHTTPClient returns the client every Google call uses: TLS 1.2 or
// newer, timeouts on every phase, and no redirects followed. Resumable
// uploads answer 308 without a Location header, which must reach the
// caller rather than be treated as a redirect.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 2 * time.Minute,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: time.Second,
			MaxIdleConns:          4,
			ForceAttemptHTTP2:     true,
		},
		// The overall limit is per request context (apiTimeout, chunkTimeout).
		Timeout:       15 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// backoff returns the wait before attempt+1: Retry-After when it asks for
// a positive wait, else 1 s, 2 s, 4 s, 8 s; never above MaxRetryWait.
func backoff(retryAfter string, attempt int, now time.Time) time.Duration {
	wait := time.Second << min(attempt-1, 10)
	ra := strings.TrimSpace(retryAfter)
	if secs, err := strconv.Atoi(ra); err == nil {
		if secs > 0 {
			wait = time.Duration(min(secs, int(MaxRetryWait/time.Second))) * time.Second
		}
	} else if t, err := http.ParseTime(ra); err == nil {
		if d := t.Sub(now); d > 0 {
			wait = d
		}
	}
	return min(wait, MaxRetryWait)
}

// netReason is a network error without the "Get <url>:" prefix, which
// could carry a token in a query string.
func netReason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "no answer in time"
	}
	return err.Error()
}

// redactor removes tokens from text that came from outside.
type redactor struct {
	mu   sync.Mutex
	vals []string
}

// Google token shapes, removed even when not registered.
var tokenRE = regexp.MustCompile(`ya29\.[A-Za-z0-9._~+/=-]+|1//[A-Za-z0-9._~+/=-]+|4/[A-Za-z0-9._~+/=-]{10,}|GOCSPX-[A-Za-z0-9._~+/=-]+`)

func (r *redactor) add(vals ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range vals {
		if len(v) >= 4 {
			r.vals = append(r.vals, v)
		}
	}
}

func (r *redactor) redact(s string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range r.vals {
		s = strings.ReplaceAll(s, v, "[redacted]")
	}
	return tokenRE.ReplaceAllString(s, "[redacted]")
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxUpstream {
		r := []rune(s)
		s = string(r[:maxUpstream]) + "…"
	}
	return s
}
