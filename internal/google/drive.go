package google

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/shtmthw/scriptcast/internal/buildinfo"
	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/events"
)

// Drive calls the Drive v3 API with tokens from Auth. Set the exported
// fields before use; a Drive is safe for sequential use.
type Drive struct {
	HTTP      *http.Client
	Endpoints Endpoints
	Auth      Auth
	// MaxRetries bounds retries of rate limits (always safe: Google did
	// nothing) and of 5xx and network failures on idempotent calls.
	MaxRetries int
	Sleep      func(ctx context.Context, d time.Duration) error
	Now        func() time.Time
	// ChunkSize is the resumable upload chunk, a multiple of 256 KiB.
	ChunkSize int64
	// Log, when set, receives a line for retries, resumes and choices made.
	Log func(string)

	red redactor
}

// DefaultChunkSize is the upload chunk: a 10-minute 128 kbps MP3 (9.6 MB)
// goes in two requests.
const DefaultChunkSize = 8 << 20

const (
	chunkGranularity = 256 << 10
	chunkTimeout     = 10 * time.Minute // one chunk on a slow uplink
)

// NewDrive returns a Drive at endpoints e.
func NewDrive(e Endpoints, auth Auth) *Drive {
	return &Drive{HTTP: NewHTTPClient(), Endpoints: e, Auth: auth, MaxRetries: MaxRetries, Sleep: sleep, Now: time.Now, ChunkSize: DefaultChunkSize}
}

func (d *Drive) now() time.Time {
	if d.Now == nil {
		return time.Now()
	}
	return d.Now()
}

func (d *Drive) logf(format string, args ...any) {
	if d.Log != nil {
		d.Log(d.red.redact(fmt.Sprintf(format, args...)))
	}
}

func (d *Drive) sleepCtx(ctx context.Context, dur time.Duration) error {
	if d.Sleep == nil {
		return sleep(ctx, dur)
	}
	return d.Sleep(ctx, dur)
}

func (d *Drive) chunkSize() int64 {
	c := d.ChunkSize
	if c <= 0 {
		c = DefaultChunkSize
	}
	return max(c/chunkGranularity, 1) * chunkGranularity
}

// APIError is a Drive answer other than 2xx.
type APIError struct {
	HTTPStatus int
	Reason     string // Drive's error reason, such as notFound or rateLimitExceeded
	Upstream   string // Drive's message, shortened, tokens removed
	Attempts   int
	op         string
}

func (e *APIError) rateLimited() bool {
	return e.HTTPStatus == http.StatusTooManyRequests ||
		(e.HTTPStatus == http.StatusForbidden && (e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded"))
}

func (e *APIError) insufficientScope() bool {
	if e.HTTPStatus != http.StatusForbidden {
		return false
	}
	up := strings.ToLower(e.Upstream)
	return e.Reason == "insufficientPermissions" || e.Reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" ||
		strings.Contains(up, "insufficient authentication scopes") || strings.Contains(up, "insufficient permission")
}

// Code returns google_reauth when reconnecting fixes the problem, else drive_error.
func (e *APIError) Code() string {
	if e.HTTPStatus == http.StatusUnauthorized || e.insufficientScope() {
		return events.CodeGoogleReauth
	}
	return events.CodeDriveError
}

func (e *APIError) Error() string {
	var msg string
	switch {
	case e.HTTPStatus == http.StatusUnauthorized:
		msg = ReauthMessage
	case e.insufficientScope():
		msg = "The Google connection does not allow this Drive action; reconnect in Settings and allow Drive access"
	case e.rateLimited():
		msg = fmt.Sprintf("Google Drive is busy (rate limit) while %s; try again in a few minutes", e.op)
	case e.HTTPStatus == http.StatusNotFound:
		msg = fmt.Sprintf("Google Drive could not find the item while %s", e.op)
	case e.HTTPStatus >= 500:
		msg = fmt.Sprintf("Google Drive had a server problem (HTTP %d) while %s; try again later", e.HTTPStatus, e.op)
	case e.HTTPStatus >= 300 && e.HTTPStatus < 400:
		msg = fmt.Sprintf("Google Drive answered with a redirect (HTTP %d) while %s, which Scriptcast does not follow; check %s and %s", e.HTTPStatus, e.op, DriveURLEnv, UploadURLEnv)
	default:
		msg = fmt.Sprintf("Google Drive refused the request (HTTP %d) while %s", e.HTTPStatus, e.op)
	}
	if e.Attempts > 1 {
		msg += fmt.Sprintf(", after %d attempts", e.Attempts)
	}
	if e.Upstream != "" && e.HTTPStatus != http.StatusUnauthorized {
		msg += ". Google said: " + e.Upstream
	}
	return msg
}

// transientError marks a failure whose outcome is unknown (network error).
type transientError struct{ error }

func (t transientError) Unwrap() error { return t.error }

// isTransient reports whether err may have left the request done or undone.
func isTransient(err error) bool {
	var t transientError
	var a *APIError
	return errors.As(err, &t) || (errors.As(err, &a) && a.HTTPStatus >= 500)
}

type call struct {
	method      string
	url         string // full URL with query
	body        []byte // nil sends none
	contentType string
	header      http.Header
	op          string // for messages, e.g. "creating the folder"
	idempotent  bool   // 5xx and network failures may be retried
	timeout     time.Duration
	pass        []int // non-2xx statuses handed back instead of failing
}

type reply struct {
	status int
	header http.Header
	body   []byte
}

// do sends c with a fresh access token, refreshes once after a 401, and
// retries rate limits always and 5xx or network failures when c is
// idempotent.
func (d *Drive) do(ctx context.Context, c call) (*reply, error) {
	retries := max(d.MaxRetries, 0)
	refreshed := false
	for attempt := 1; ; attempt++ {
		tok, err := d.Auth.AccessToken(ctx)
		if err != nil {
			return nil, err
		}
		d.red.add(tok)
		rep, err := d.once(ctx, c, tok)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			if c.idempotent && attempt <= retries {
				wait := backoff("", attempt, d.now())
				d.logf("No answer from Google Drive while %s (%s); trying again in %s (attempt %d of %d)", c.op, err.Error(), wait, attempt+1, retries+1)
				if err := d.sleepCtx(ctx, wait); err != nil {
					return nil, err
				}
				continue
			}
			return nil, &Error{Code: events.CodeDriveError, Message: fmt.Sprintf("Cannot reach Google Drive while %s (%s); check the internet connection", c.op, err.Error()), Err: transientError{err}}
		}
		if (rep.status >= 200 && rep.status < 300) || slices.Contains(c.pass, rep.status) {
			return rep, nil
		}
		if rep.status == http.StatusUnauthorized && !refreshed {
			refreshed = true
			if _, err := d.Auth.Refresh(ctx); err != nil {
				return nil, err
			}
			attempt--
			continue
		}
		apiErr := d.apiError(rep, c.op, attempt)
		if (apiErr.rateLimited() || (c.idempotent && rep.status >= 500)) && attempt <= retries {
			wait := backoff(rep.header.Get("Retry-After"), attempt, d.now())
			d.logf("Google Drive answered HTTP %d while %s; trying again in %s (attempt %d of %d)", rep.status, c.op, wait, attempt+1, retries+1)
			if err := d.sleepCtx(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		return nil, apiErr
	}
}

// once makes one request. A network failure returns an error with the
// reason only (the URL may carry an upload session ID).
func (d *Drive) once(ctx context.Context, c call, token string) (*reply, error) {
	timeout := c.timeout
	if timeout <= 0 {
		timeout = apiTimeout
	}
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if c.body != nil {
		body = bytes.NewReader(c.body)
	}
	req, err := http.NewRequestWithContext(actx, c.method, c.url, body)
	if err != nil {
		return nil, err
	}
	for k, vs := range c.header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "scriptcast/"+buildinfo.Version)
	if c.contentType != "" {
		req.Header.Set("Content-Type", c.contentType)
	}
	hc := d.HTTP
	if hc == nil {
		hc = NewHTTPClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, errors.New(d.red.redact(netReason(err)))
	}
	defer resp.Body.Close()
	limit := int64(maxErrorBytes)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		limit = maxJSONBytes
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, errors.New(d.red.redact(netReason(err)))
	}
	return &reply{status: resp.StatusCode, header: resp.Header, body: b}, nil
}

func (d *Drive) apiError(rep *reply, op string, attempts int) *APIError {
	e := &APIError{HTTPStatus: rep.status, Attempts: attempts, op: op}
	var eb struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(rep.body, &eb) == nil && (eb.Error.Message != "" || len(eb.Error.Errors) > 0) {
		e.Upstream = shorten(d.red.redact(eb.Error.Message))
		switch {
		case len(eb.Error.Errors) > 0 && eb.Error.Errors[0].Reason != "":
			e.Reason = eb.Error.Errors[0].Reason
		case len(eb.Error.Details) > 0 && eb.Error.Details[0].Reason != "":
			e.Reason = eb.Error.Details[0].Reason
		default:
			e.Reason = eb.Error.Status
		}
		for _, det := range eb.Error.Details {
			if det.Reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" {
				e.Reason = det.Reason
			}
		}
	} else if rep.status < 500 {
		e.Upstream = shorten(d.red.redact(string(rep.body)))
	}
	return e
}

func (d *Drive) apiURL(path string, q url.Values) string {
	u := d.Endpoints.Drive + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

func decode(rep *reply, op string, v any) error {
	if err := json.Unmarshal(rep.body, v); err != nil {
		return &Error{Code: events.CodeDriveError, Message: fmt.Sprintf("Cannot read Google Drive's answer while %s: %v", op, err)}
	}
	return nil
}

// User is the signed-in Google account.
type User struct {
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
}

// About returns the account the token belongs to ("Connected as ...").
func (d *Drive) About(ctx context.Context) (User, error) {
	const op = "reading the Google account"
	rep, err := d.do(ctx, call{method: http.MethodGet, url: d.apiURL("/about", url.Values{"fields": {"user(displayName,emailAddress)"}}), op: op, idempotent: true})
	if err != nil {
		return User{}, err
	}
	var a struct {
		User User `json:"user"`
	}
	if err := decode(rep, op, &a); err != nil {
		return User{}, err
	}
	return a.User, nil
}

// File is a Drive file or folder.
type File struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	MimeType       string   `json:"mimeType"`
	Parents        []string `json:"parents"`
	CreatedTime    string   `json:"createdTime"`
	Size           string   `json:"size"`
	MD5            string   `json:"md5Checksum"`
	HeadRevisionID string   `json:"headRevisionId"`
}

const fileFields = "id,name,mimeType,parents,createdTime,size,md5Checksum,headRevisionId"

// QueryString quotes s for the Drive q language: backslashes and single
// quotes are escaped with a backslash.
func QueryString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// rootParent is Drive's alias for the My Drive root folder.
const rootParent = "root"

func (d *Drive) search(ctx context.Context, q, op string) ([]File, error) {
	v := url.Values{
		"q":                         {q},
		"fields":                    {"files(" + fileFields + ")"},
		"orderBy":                   {"createdTime"},
		"pageSize":                  {"10"},
		"supportsAllDrives":         {"true"},
		"includeItemsFromAllDrives": {"true"},
	}
	rep, err := d.do(ctx, call{method: http.MethodGet, url: d.apiURL("/files", v), op: op, idempotent: true})
	if err != nil {
		return nil, err
	}
	var l struct {
		Files []File `json:"files"`
	}
	if err := decode(rep, op, &l); err != nil {
		return nil, err
	}
	return l.Files, nil
}

// FindFolder returns the oldest folder named exactly name directly in
// parent ("" is the My Drive root), not in the trash, or nil.
func (d *Drive) FindFolder(ctx context.Context, name, parent string) (*File, error) {
	if parent == "" {
		parent = rootParent
	}
	q := "name = " + QueryString(name) + " and mimeType = " + QueryString(FolderMimeType) +
		" and " + QueryString(parent) + " in parents and trashed = false"
	fs, err := d.search(ctx, q, "finding the folder")
	if err != nil || len(fs) == 0 {
		return nil, err
	}
	if len(fs) > 1 {
		d.logf("Drive has %d folders named %q; using the oldest", len(fs), name)
	}
	return &fs[0], nil
}

// FindFile returns the oldest file (not folder) named exactly name in
// folderID, not in the trash, or nil.
func (d *Drive) FindFile(ctx context.Context, folderID, name string) (*File, error) {
	q := "name = " + QueryString(name) + " and " + QueryString(folderID) + " in parents" +
		" and mimeType != " + QueryString(FolderMimeType) + " and trashed = false"
	fs, err := d.search(ctx, q, "looking for "+name)
	if err != nil || len(fs) == 0 {
		return nil, err
	}
	if len(fs) > 1 {
		d.logf("The folder has %d files named %q; updating the oldest", len(fs), name)
	}
	return &fs[0], nil
}

// CreateFolder makes a folder in parent ("" is the My Drive root). It is
// not retried on 5xx or network failures: EnsureFolder looks again first.
func (d *Drive) CreateFolder(ctx context.Context, name, parent string) (*File, error) {
	const op = "creating the folder"
	meta := map[string]any{"name": name, "mimeType": FolderMimeType}
	if parent != "" {
		meta["parents"] = []string{parent}
	}
	body, _ := json.Marshal(meta)
	v := url.Values{"fields": {fileFields}, "supportsAllDrives": {"true"}}
	rep, err := d.do(ctx, call{method: http.MethodPost, url: d.apiURL("/files", v), body: body, contentType: "application/json; charset=UTF-8", op: op})
	if err != nil {
		var a *APIError
		if parent != "" && errors.As(err, &a) && a.HTTPStatus == http.StatusNotFound {
			return nil, &Error{Code: events.CodeDriveError, Err: err, Message: "The Drive parent folder (setting drive_parent_folder) was not found, or Scriptcast cannot see it: " +
				"with drive.file access Scriptcast sees only folders it created. Clear drive_parent_folder or turn on full Drive access"}
		}
		return nil, err
	}
	var f File
	if err := decode(rep, op, &f); err != nil {
		return nil, err
	}
	if f.ID == "" {
		return nil, &Error{Code: events.CodeDriveError, Message: "Google Drive created the folder but sent no ID"}
	}
	return &f, nil
}

// EnsureFolder finds the folder named name in parent or creates it. created
// reports which. When a create fails with an unknown outcome (5xx or no
// answer), it looks again before trying once more, so no duplicate is made.
func (d *Drive) EnsureFolder(ctx context.Context, name, parent string) (f *File, created bool, err error) {
	if f, err := d.FindFolder(ctx, name, parent); err != nil || f != nil {
		return f, false, err
	}
	retries := max(d.MaxRetries, 0)
	for attempt := 1; ; attempt++ {
		f, err := d.CreateFolder(ctx, name, parent)
		if err == nil {
			return f, true, nil
		}
		if !isTransient(err) || attempt > retries || ctx.Err() != nil {
			return nil, false, err
		}
		wait := backoff("", attempt, d.now())
		d.logf("Creating the Drive folder failed (%s); checking whether it exists, then trying again in %s", err.Error(), wait)
		if err := d.sleepCtx(ctx, wait); err != nil {
			return nil, false, err
		}
		if f, ferr := d.FindFolder(ctx, name, parent); ferr == nil && f != nil {
			return f, true, nil
		}
	}
}

// Revision is one version of a Drive file.
type Revision struct {
	ID           string `json:"id"`
	ModifiedTime string `json:"modifiedTime"`
	Size         string `json:"size"`
	MD5          string `json:"md5Checksum"`
}

// Revisions lists a file's revisions, oldest first.
func (d *Drive) Revisions(ctx context.Context, fileID string) ([]Revision, error) {
	const op = "listing revisions"
	var out []Revision
	token := ""
	for range 50 {
		v := url.Values{"fields": {"nextPageToken,revisions(id,modifiedTime,size,md5Checksum)"}, "pageSize": {"200"}}
		if token != "" {
			v.Set("pageToken", token)
		}
		rep, err := d.do(ctx, call{method: http.MethodGet, url: d.apiURL("/files/"+url.PathEscape(fileID)+"/revisions", v), op: op, idempotent: true})
		if err != nil {
			return nil, err
		}
		var l struct {
			Revisions     []Revision `json:"revisions"`
			NextPageToken string     `json:"nextPageToken"`
		}
		if err := decode(rep, op, &l); err != nil {
			return nil, err
		}
		out = append(out, l.Revisions...)
		if l.NextPageToken == "" || l.NextPageToken == token {
			return out, nil
		}
		token = l.NextPageToken
	}
	return out, nil
}

// Permission is one sharing rule to apply.
type Permission struct {
	Type         string `json:"type"` // user or anyone
	Role         string `json:"role"` // reader (viewer)
	EmailAddress string `json:"email_address,omitempty"`
}

// Grant is the outcome of one Permission.
type Grant struct {
	Permission
	ID    string `json:"id,omitempty"`
	Error string `json:"error,omitempty"` // empty when applied
}

// SharePlan turns a share_mode into permissions:
//
//	auto              viewer for each email; anyone with the link can view
//	                  if there is a WhatsApp recipient (a phone number has
//	                  no Google identity)
//	anyone_with_link  viewer for each email, and anyone with the link
//	private           nothing: the folder stays visible to its owner only
func SharePlan(mode string, emails []string, hasWhatsApp bool) ([]Permission, error) {
	var users []Permission
	seen := map[string]bool{}
	for _, e := range emails {
		e = strings.TrimSpace(e)
		if e == "" || seen[strings.ToLower(e)] {
			continue
		}
		seen[strings.ToLower(e)] = true
		users = append(users, Permission{Type: "user", Role: "reader", EmailAddress: e})
	}
	anyone := Permission{Type: "anyone", Role: "reader"}
	switch mode {
	case config.ShareAuto, "":
		if hasWhatsApp {
			return append(users, anyone), nil
		}
		return users, nil
	case config.ShareAnyoneWithLink:
		return append(users, anyone), nil
	case config.SharePrivate:
		return nil, nil
	}
	return nil, fmt.Errorf("unknown share_mode %q", mode)
}

// Share applies perms to fileID. Each permission is tried; the error lists
// the ones that failed. Users are added without a notification email
// (invites belong to the delivery step).
func (d *Drive) Share(ctx context.Context, fileID string, perms []Permission) ([]Grant, error) {
	var grants []Grant
	var failed []string
	var first error
	for _, p := range perms {
		g := Grant{Permission: p}
		id, err := d.createPermission(ctx, fileID, p)
		if ctx.Err() != nil {
			return grants, ctx.Err()
		}
		if err != nil {
			g.Error = err.Error()
			who := p.EmailAddress
			if p.Type == "anyone" {
				who = "anyone with the link"
			}
			failed = append(failed, who)
			if first == nil {
				first = err
			}
		} else {
			g.ID = id
		}
		grants = append(grants, g)
	}
	if first != nil {
		code := ErrorCode(first)
		if code == "" {
			code = events.CodeDriveError
		}
		return grants, &Error{Code: code, Err: first, Message: fmt.Sprintf("Could not share the Drive folder with %s: %s", strings.Join(failed, ", "), first.Error())}
	}
	return grants, nil
}

func (d *Drive) createPermission(ctx context.Context, fileID string, p Permission) (string, error) {
	op := "sharing the folder"
	v := url.Values{"supportsAllDrives": {"true"}, "fields": {"id"}}
	body := map[string]any{"type": p.Type, "role": p.Role}
	switch p.Type {
	case "user":
		op = "sharing the folder with " + p.EmailAddress
		body["emailAddress"] = p.EmailAddress
		v.Set("sendNotificationEmail", "false")
	case "anyone":
		op = "turning on link sharing"
		body["allowFileDiscovery"] = false
	}
	b, _ := json.Marshal(body)
	// Adding the same permission twice changes nothing, so retrying is
	// safe while no notification email is sent.
	rep, err := d.do(ctx, call{method: http.MethodPost, url: d.apiURL("/files/"+url.PathEscape(fileID)+"/permissions", v), body: b, contentType: "application/json; charset=UTF-8", op: op, idempotent: true})
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if err := decode(rep, op, &r); err != nil {
		return "", err
	}
	return r.ID, nil
}

// Invite gives email viewer access to fileID and has Google send them a
// Drive share invite with message and the link: the default email
// delivery, which needs no mail setup. It works for addresses without a
// Google account too. Only rate limits are retried: after a server error
// or a dropped connection the invite may already have gone out, and a
// retry would email the person twice.
func (d *Drive) Invite(ctx context.Context, fileID, email, message string) (string, error) {
	op := "sending a Drive invite to " + email
	v := url.Values{
		"supportsAllDrives":     {"true"},
		"fields":                {"id"},
		"sendNotificationEmail": {"true"},
	}
	if message = strings.TrimSpace(message); message != "" {
		v.Set("emailMessage", message)
	}
	b, _ := json.Marshal(map[string]any{"type": "user", "role": "reader", "emailAddress": email})
	rep, err := d.do(ctx, call{method: http.MethodPost, url: d.apiURL("/files/"+url.PathEscape(fileID)+"/permissions", v), body: b, contentType: "application/json; charset=UTF-8", op: op})
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if err := decode(rep, op, &r); err != nil {
		return "", err
	}
	return r.ID, nil
}
