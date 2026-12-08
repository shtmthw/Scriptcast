package google

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shtmthw/scriptcast/internal/buildinfo"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Client is a Google Cloud OAuth client of type "Desktop app". Google
// treats a desktop client's secret as non-confidential, but Scriptcast
// still keeps it out of argv, events, logs and the config file.
type Client struct {
	ID     string
	Secret string
}

// Where the OAuth client came from, as `status` and `auth google` report it.
const (
	ClientImported = "imported" // client_secret.json imported in Settings
	ClientBuiltIn  = "built_in" // baked into the release build with -ldflags
)

const clientIDSuffix = ".apps.googleusercontent.com"

// ParseClientJSON reads a client_secret.json downloaded from Google Cloud.
// Only "Desktop app" clients (the "installed" key) support the loopback flow.
func ParseClientJSON(data []byte) (Client, error) {
	var f struct {
		Installed *struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
		} `json:"installed"`
		Web json.RawMessage `json:"web"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return Client{}, errors.New("this is not a client_secret.json file from Google Cloud (it is not valid JSON)")
	}
	if f.Installed == nil {
		if f.Web != nil {
			return Client{}, errors.New(`this OAuth client is a "Web application"; in Google Cloud, create an OAuth client of type "Desktop app" and download its JSON`)
		}
		return Client{}, errors.New(`this is not a "Desktop app" client_secret.json (it has no "installed" section)`)
	}
	c := Client{ID: strings.TrimSpace(f.Installed.ClientID), Secret: strings.TrimSpace(f.Installed.ClientSecret)}
	switch {
	case c.ID == "" || strings.ContainsFunc(c.ID, isSpaceOrControl) || !strings.HasSuffix(c.ID, clientIDSuffix):
		return Client{}, errors.New("client_secret.json has no valid client_id (it should end in " + clientIDSuffix + ")")
	case c.Secret == "" || strings.ContainsFunc(c.Secret, isSpaceOrControl):
		return Client{}, errors.New("client_secret.json has no valid client_secret")
	}
	return c, nil
}

func isSpaceOrControl(r rune) bool { return r <= ' ' || r == 0x7f }

// ErrNoClient means no OAuth client is imported or built in.
var ErrNoClient = &Error{Message: "No Google OAuth client is set up: import client_secret.json in Settings, Accounts (scriptcast auth google --client-json PATH)"}

// ResolveClient picks the OAuth client: the imported one when configID (the
// google_client_id setting) is set, with its secret from the keychain;
// otherwise the one built into this binary. It returns ClientImported or
// ClientBuiltIn as the source.
func ResolveClient(ctx context.Context, configID string, getSecret func(ctx context.Context, name string) (string, error)) (Client, string, error) {
	if configID != "" {
		secret, err := getSecret(ctx, secrets.GoogleClientSecret)
		switch {
		case errors.Is(err, secrets.ErrNotFound):
			return Client{}, "", &Error{Message: "The imported Google OAuth client has no secret in the keychain; import client_secret.json again in Settings, Accounts", Err: err}
		case err != nil:
			return Client{}, "", fmt.Errorf("cannot read %s: %w", secrets.GoogleClientSecret, err)
		}
		return Client{ID: configID, Secret: secret}, ClientImported, nil
	}
	if buildinfo.GoogleClientID != "" {
		return Client{ID: buildinfo.GoogleClientID, Secret: buildinfo.GoogleClientSecret}, ClientBuiltIn, nil
	}
	return Client{}, "", ErrNoClient
}

// OAuth runs the sign-in flow and talks to Google's token and revoke
// endpoints. Set the exported fields before use.
type OAuth struct {
	Client    Client
	Endpoints Endpoints
	HTTP      *http.Client
	// MaxRetries bounds retries of 429, 5xx and network failures on the
	// calls where a retry is safe (refresh and revoke, not code exchange).
	MaxRetries int
	Sleep      func(ctx context.Context, d time.Duration) error
	Now        func() time.Time
	// Secret, when set, receives every token, code and verifier the flow
	// handles, so the caller can keep them out of its own output.
	Secret func(string)

	red redactor
}

// NewOAuth returns an OAuth for client c at endpoints e.
func NewOAuth(c Client, e Endpoints) *OAuth {
	o := &OAuth{Client: c, Endpoints: e, HTTP: NewHTTPClient(), MaxRetries: MaxRetries, Sleep: sleep, Now: time.Now}
	o.red.add(c.Secret)
	return o
}

func (o *OAuth) now() time.Time {
	if o.Now == nil {
		return time.Now()
	}
	return o.Now()
}

// secret registers values that must not appear in output.
func (o *OAuth) secret(vals ...string) {
	o.red.add(vals...)
	if o.Secret == nil {
		return
	}
	for _, v := range vals {
		if v != "" {
			o.Secret(v)
		}
	}
}

// AuthTimeout is how long the loopback listener waits for the browser.
const AuthTimeout = 5 * time.Minute

// Sentinel causes of sign-in failures, for errors.Is.
var (
	ErrAuthTimeout   = errors.New("google sign-in timed out")
	ErrStateMismatch = errors.New("google sign-in state mismatch")
	ErrAccessDenied  = errors.New("google sign-in denied")
)

// AuthOptions controls Authorize.
type AuthOptions struct {
	// Scope defaults to ScopeDriveFile.
	Scope string
	// Timeout defaults to AuthTimeout.
	Timeout time.Duration
	// OnURL receives the sign-in link before the browser opens (the
	// auth_url event).
	OnURL func(authURL string)
	// Open opens the link in a browser. When nil, the user opens it.
	Open func(authURL string) error
	// OnOpenError receives Open's error; the flow keeps waiting.
	OnOpenError func(error)
}

type callback struct {
	code string
	err  error
}

// Authorize runs the installed-app flow: it listens on 127.0.0.1 on a random
// port, sends the user to Google with PKCE (S256), a random state,
// access_type=offline and prompt=consent, takes exactly one callback,
// checks its state in constant time and exchanges the code. It gives up
// after the timeout or when ctx is cancelled; the listener is closed
// before Authorize returns.
func (o *OAuth) Authorize(ctx context.Context, opt AuthOptions) (*Token, error) {
	if o.Client.ID == "" {
		return nil, ErrNoClient
	}
	scope := opt.Scope
	if scope == "" {
		scope = ScopeDriveFile
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = AuthTimeout
	}
	verifier, err := randomString(64) // 86 characters; PKCE allows 43 to 128
	if err != nil {
		return nil, err
	}
	state, err := randomString(32)
	if err != nil {
		return nil, err
	}
	o.secret(verifier)

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("cannot listen on 127.0.0.1 for the Google sign-in: %w", err)
	}
	hostPort := ln.Addr().String()
	redirect := "http://" + hostPort + "/"
	authURL := o.Endpoints.Auth + "?" + url.Values{
		"client_id":             {o.Client.ID},
		"redirect_uri":          {redirect},
		"response_type":         {"code"},
		"scope":                 {scope},
		"code_challenge":        {s256(verifier)},
		"code_challenge_method": {"S256"},
		"state":                 {state},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
	}.Encode()

	results := make(chan callback, 1)
	var used atomic.Bool
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			o.serveCallback(w, r, hostPort, state, &used, results)
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	go func() { _ = srv.Serve(ln) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			// Shutdown closes the listener at once (later callbacks are
			// refused) and lets the answer page finish sending.
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if srv.Shutdown(sctx) != nil {
				srv.Close()
			}
		})
	}
	defer stop()

	if opt.OnURL != nil {
		opt.OnURL(authURL)
	}
	if opt.Open != nil {
		if err := opt.Open(authURL); err != nil && opt.OnOpenError != nil {
			opt.OnOpenError(err)
		}
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var cb callback
	select {
	case cb = <-results:
	case <-timer.C:
		return nil, &Error{Message: fmt.Sprintf("No answer from the Google sign-in page within %s; press Connect again", humanDuration(timeout)), Err: ErrAuthTimeout}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	stop()
	if cb.err != nil {
		return nil, cb.err
	}
	o.secret(cb.code)
	return o.exchange(ctx, cb.code, verifier, redirect, scope)
}

// serveCallback handles one request to the loopback listener. Only the
// first request that carries a sign-in answer counts; later ones are told
// the link was used.
func (o *OAuth) serveCallback(w http.ResponseWriter, r *http.Request, hostPort, state string, used *atomic.Bool, results chan<- callback) {
	if r.URL.Path != "/" || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	if r.Host != hostPort {
		// A page that rebinds a DNS name to 127.0.0.1 cannot reach us.
		http.Error(w, "wrong host", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	if !q.Has("state") && !q.Has("code") && !q.Has("error") {
		http.NotFound(w, r)
		return
	}
	if !used.CompareAndSwap(false, true) {
		page(w, http.StatusConflict, "This sign-in link was already used. Return to Scriptcast.")
		return
	}
	var cb callback
	switch {
	case subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1:
		cb.err = &Error{Message: "The Google sign-in answer did not match the request Scriptcast made; press Connect again", Err: ErrStateMismatch}
		page(w, http.StatusBadRequest, "This sign-in answer does not match the request Scriptcast made. Close this tab and press Connect again in Scriptcast.")
	case q.Get("error") != "":
		reason := shorten(o.red.redact(q.Get("error")))
		if reason == "access_denied" {
			cb.err = &Error{Message: "Google sign-in was cancelled in the browser; press Connect again to retry", Err: ErrAccessDenied}
		} else {
			cb.err = &Error{Message: fmt.Sprintf("Google sign-in failed (%s); press Connect again", reason), Err: ErrAccessDenied}
		}
		page(w, http.StatusOK, "Google sign-in did not finish. Close this tab and return to Scriptcast.")
	case q.Get("code") == "":
		cb.err = &Error{Message: "Google sign-in answered without a code; press Connect again"}
		page(w, http.StatusBadRequest, "Google sign-in answered without a code. Close this tab and press Connect again in Scriptcast.")
	default:
		cb.code = q.Get("code")
		page(w, http.StatusOK, "Scriptcast received your Google sign-in. You can close this tab and return to Scriptcast.")
	}
	results <- cb
}

func page(w http.ResponseWriter, status int, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>Scriptcast</title></head>"+
		"<body style=\"font-family:system-ui,sans-serif;margin:4em auto;max-width:32em\"><h1>Scriptcast</h1><p>%s</p></body></html>", html.EscapeString(msg))
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func humanDuration(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		if d == time.Minute {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}

// OAuthError is an error answer from the token or revoke endpoint.
type OAuthError struct {
	HTTPStatus  int
	ErrorCode   string // such as invalid_grant
	Description string // shortened, tokens removed
	op          string
}

// Code returns "": callers wrap the errors that have a GUI action.
func (e *OAuthError) Code() string { return "" }

func (e *OAuthError) Error() string {
	var msg string
	switch {
	case e.HTTPStatus == http.StatusTooManyRequests:
		msg = fmt.Sprintf("Google sign-in is busy (HTTP 429) during %s; try again in a few minutes", e.op)
	case e.HTTPStatus >= 500:
		msg = fmt.Sprintf("Google sign-in had a server problem (HTTP %d) during %s; try again later", e.HTTPStatus, e.op)
	case e.HTTPStatus >= 300 && e.HTTPStatus < 400:
		msg = fmt.Sprintf("Google answered %s with a redirect (HTTP %d), which Scriptcast does not follow", e.op, e.HTTPStatus)
	default:
		msg = fmt.Sprintf("Google refused %s (HTTP %d", e.op, e.HTTPStatus)
		if e.ErrorCode != "" {
			msg += ", " + e.ErrorCode
		}
		msg += ")"
	}
	if e.Description != "" {
		msg += ". Google said: " + e.Description
	}
	return msg
}

func (e *OAuthError) retryable() bool {
	return e.HTTPStatus == http.StatusTooManyRequests || e.HTTPStatus >= 500
}

type tokenResponse struct {
	AccessToken  string          `json:"access_token"`
	ExpiresIn    json.RawMessage `json:"expires_in"`
	RefreshToken string          `json:"refresh_token"`
	Scope        string          `json:"scope"`
	TokenType    string          `json:"token_type"`
}

// postForm posts form to endpoint. A 2xx body is returned; any other answer
// becomes an *OAuthError. retry allows retrying 5xx and network failures
// (429 is always retried: Google did not act on the request).
func (o *OAuth) postForm(ctx context.Context, endpoint, op string, form url.Values, retry bool) ([]byte, error) {
	payload := form.Encode()
	retries := max(o.MaxRetries, 0)
	for attempt := 1; ; attempt++ {
		body, oerr, retryAfter, err := o.postOnce(ctx, endpoint, op, payload)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && oerr == nil {
			return body, nil
		}
		canRetry := (oerr != nil && (oerr.HTTPStatus == http.StatusTooManyRequests || (retry && oerr.retryable()))) || (err != nil && retry)
		if !canRetry || attempt > retries {
			if oerr != nil {
				return nil, oerr
			}
			return nil, err
		}
		if err := o.sleepCtx(ctx, backoff(retryAfter, attempt, o.now())); err != nil {
			return nil, err
		}
	}
}

func (o *OAuth) sleepCtx(ctx context.Context, d time.Duration) error {
	if o.Sleep == nil {
		return sleep(ctx, d)
	}
	return o.Sleep(ctx, d)
}

func (o *OAuth) postOnce(ctx context.Context, endpoint, op, payload string) ([]byte, *OAuthError, string, error) {
	actx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(actx, http.MethodPost, endpoint, strings.NewReader(payload))
	if err != nil {
		return nil, nil, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "scriptcast/"+buildinfo.Version)
	hc := o.HTTP
	if hc == nil {
		hc = NewHTTPClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, "", fmt.Errorf("cannot reach Google (%s) during %s; check the internet connection", o.red.redact(netReason(err)), op)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes))
		if err != nil {
			return nil, nil, "", fmt.Errorf("cannot read Google's answer to %s: %s", op, o.red.redact(netReason(err)))
		}
		return b, nil, "", nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	var eb struct {
		Error       any    `json:"error"`
		Description string `json:"error_description"`
	}
	oe := &OAuthError{HTTPStatus: resp.StatusCode, op: op}
	if json.Unmarshal(raw, &eb) == nil {
		if s, ok := eb.Error.(string); ok {
			oe.ErrorCode = s
		}
		oe.Description = shorten(o.red.redact(eb.Description))
	} else if resp.StatusCode < 500 {
		oe.Description = shorten(o.red.redact(string(raw)))
	}
	return nil, oe, resp.Header.Get("Retry-After"), nil
}

// exchange trades the authorization code for tokens.
func (o *OAuth) exchange(ctx context.Context, code, verifier, redirect, scope string) (*Token, error) {
	form := url.Values{
		"code":          {code},
		"client_id":     {o.Client.ID},
		"redirect_uri":  {redirect},
		"grant_type":    {"authorization_code"},
		"code_verifier": {verifier},
	}
	if o.Client.Secret != "" {
		form.Set("client_secret", o.Client.Secret)
	}
	// A code works once, so a failed exchange is not retried (except 429).
	body, err := o.postForm(ctx, o.Endpoints.Token, "the sign-in code exchange", form, false)
	if err != nil {
		var oe *OAuthError
		if errors.As(err, &oe) {
			switch oe.ErrorCode {
			case "invalid_client", "unauthorized_client":
				return nil, &Error{Message: "Google refused Scriptcast's OAuth client (" + oe.ErrorCode + "); import client_secret.json again in Settings", Err: err}
			case "invalid_grant":
				return nil, &Error{Message: "Google refused the sign-in code (invalid_grant); press Connect again", Err: err}
			}
		}
		return nil, err
	}
	tok, err := o.parseToken(body, nil)
	if err != nil {
		return nil, err
	}
	if tok.RefreshToken == "" {
		return nil, &Error{Message: "Google did not grant offline access (no refresh token); press Connect again"}
	}
	if tok.Scope != "" && !tok.HasScope(scope) {
		what := "see and change the Drive files Scriptcast creates"
		if scope == ScopeDrive {
			what = "use your whole Google Drive"
		}
		return nil, &Error{Message: "You did not allow Scriptcast to " + what + "; press Connect again and tick the Google Drive box"}
	}
	if tok.Scope == "" {
		tok.Scope = scope
	}
	return tok, nil
}

// parseToken reads a token answer. prev, when set, supplies the refresh
// token and scope that a refresh answer may leave out.
func (o *OAuth) parseToken(body []byte, prev *Token) (*Token, error) {
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, errors.New("cannot read Google's token answer (not JSON)")
	}
	o.secret(tr.AccessToken, tr.RefreshToken)
	if tr.AccessToken == "" {
		return nil, errors.New("Google's token answer has no access token")
	}
	if tr.TokenType != "" && !strings.EqualFold(tr.TokenType, "Bearer") {
		return nil, fmt.Errorf("Google's token answer has token type %q, not Bearer", shorten(tr.TokenType))
	}
	secs := int64(3600)
	if len(tr.ExpiresIn) > 0 {
		s := strings.Trim(string(tr.ExpiresIn), `"`)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			secs = n
		}
	}
	tok := &Token{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		TokenType:    "Bearer",
		Expiry:       o.now().Add(time.Duration(secs) * time.Second).UTC().Round(time.Second),
		Scope:        tr.Scope,
		ClientID:     o.Client.ID,
	}
	if prev != nil {
		if tok.RefreshToken == "" {
			tok.RefreshToken = prev.RefreshToken
		}
		if tok.Scope == "" {
			tok.Scope = prev.Scope
		}
	}
	return tok, nil
}

// Refresh gets a new access token with t's refresh token. invalid_grant
// (revoked, or expired after 7 days while the Google Cloud app is in
// Testing) gives a google_reauth error.
func (o *OAuth) Refresh(ctx context.Context, t *Token) (*Token, error) {
	if t == nil || t.RefreshToken == "" {
		return nil, reauth(errors.New("no refresh token"))
	}
	o.secret(t.AccessToken, t.RefreshToken)
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {t.RefreshToken},
		"client_id":     {o.Client.ID},
	}
	if o.Client.Secret != "" {
		form.Set("client_secret", o.Client.Secret)
	}
	body, err := o.postForm(ctx, o.Endpoints.Token, "the token refresh", form, true)
	if err != nil {
		var oe *OAuthError
		if errors.As(err, &oe) {
			switch oe.ErrorCode {
			case "invalid_grant":
				return nil, reauth(err)
			case "invalid_client", "unauthorized_client":
				return nil, &Error{Code: events.CodeGoogleReauth, Message: "Google refused Scriptcast's OAuth client (" + oe.ErrorCode + "); import client_secret.json again if it changed, then reconnect in Settings", Err: err}
			}
		}
		return nil, err
	}
	return o.parseToken(body, t)
}

// Revoke revokes token (a refresh token revokes its whole grant) at
// Google. The token goes in the form body, never the URL.
func (o *OAuth) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return errors.New("no token to revoke")
	}
	o.secret(token)
	_, err := o.postForm(ctx, o.Endpoints.Revoke, "the token revocation", url.Values{"token": {token}}, true)
	return err
}
