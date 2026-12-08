// Package googletest is a fake Google OAuth server and Drive v3 API for
// tests, reusable by the Phase 6 end-to-end test. One httptest server serves:
//
//	GET  /o/oauth2/v2/auth                  consent screen (redirects to the loopback listener)
//	POST /token                             code exchange (checks the PKCE S256 pair) and refresh
//	POST /revoke                            token revocation
//	GET  /drive/v3/about                    about.get
//	GET  /drive/v3/files                    files.list (parses the q language, pages with pageToken)
//	POST /drive/v3/files                    files.create (folders, with properties)
//	POST /upload/drive/v3/files             resumable upload, new file
//	PATCH /upload/drive/v3/files/{id}       resumable upload, new revision
//	PUT  /upload/drive/v3/files[/{id}]      upload data and status queries
//	POST /drive/v3/files/{id}/permissions   permissions.create
//	GET  /drive/v3/files/{id}/revisions     revisions.list
//
// The fake checks requests the way the real services would and records each
// broken rule as a violation (and usually answers 400). Browser returns a
// fake web browser that walks the consent screen and calls the app's
// loopback listener, so tests never open a real browser.
package googletest

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scopes the fake accepts.
const (
	ScopeDriveFile = "https://www.googleapis.com/auth/drive.file"
	ScopeDrive     = "https://www.googleapis.com/auth/drive"
)

// FolderMimeType is Drive's folder type.
const FolderMimeType = "application/vnd.google-apps.folder"

// RootID is the parent of items created without parents; the query
// "'root' in parents" matches it, as on the real Drive.
const RootID = "root"

// ChunkGranularity is the size every upload chunk but the last must be a
// multiple of (256 KiB).
const ChunkGranularity = 256 << 10

// Item is a file or folder in the fake Drive.
type Item struct {
	ID          string
	Name        string
	MimeType    string
	Parents     []string
	Trashed     bool
	AppCreated  bool // made through the API; drive.file tokens see only these
	Created     time.Time
	Revisions   []Revision
	Permissions []Permission
	// Properties are the public custom properties (files.create "properties").
	Properties map[string]string
}

// IsFolder reports whether the item is a folder.
func (it Item) IsFolder() bool { return it.MimeType == FolderMimeType }

// The property that marks a client folder. The fake treats such a folder as
// private: sharing it is a violation.
const (
	ClientPropertyKey   = "scriptcast_kind"
	ClientPropertyValue = "client"
)

// IsClientFolder reports whether the item is a folder tagged as a client folder.
func (it Item) IsClientFolder() bool {
	return it.IsFolder() && it.Properties[ClientPropertyKey] == ClientPropertyValue
}

// Revision is one version of a file's content.
type Revision struct {
	ID       string
	Data     []byte
	MD5      string
	Modified time.Time
}

// Permission is one sharing rule on an item.
type Permission struct {
	ID                 string
	Type               string // user or anyone
	Role               string
	EmailAddress       string
	AllowFileDiscovery *bool
	// SendNotificationEmail is the query parameter as sent: "" when absent.
	SendNotificationEmail string
	// EmailMessage is the emailMessage parameter of the latest call.
	EmailMessage string
}

// Invite is a notification email the fake "sent" (sendNotificationEmail=true).
type Invite struct {
	FileID  string
	To      string
	Message string
}

// Request is one call the fake received.
type Request struct {
	Op       string // e.g. files.list, upload.put, token
	Method   string
	Path     string
	Query    url.Values
	Status   int
	HasToken bool // an Authorization: Bearer header was present
}

// Failure is an error answer the fake gives instead of serving a request.
type Failure struct {
	Status     int
	Reason     string // Drive error reason; default chosen from Status
	RetryAfter string
	// After makes the fake carry out the request first and then answer with
	// the failure, as when the answer is lost on the way back.
	After bool
}

// Interrupt breaks one upload data request (numbered from 1 across all
// sessions). The fake keeps the first Keep bytes of the chunk, then either
// drops the connection without an answer (Drop), answers Status (for
// example 503), or, with Expire, ends the session and answers 404.
type Interrupt struct {
	Keep   int64
	Drop   bool
	Status int
	Expire bool
}

// RevokeCall is one call to the revoke endpoint.
type RevokeCall struct {
	Token   string
	InQuery bool // the token came in the URL rather than the form body
	Status  int
}

// BrowserOptions controls the fake browser.
type BrowserOptions struct {
	Deny        bool // the user presses Cancel on the consent screen
	TamperState bool // the callback carries a different state
	Callbacks   int  // how often the callback URL is loaded; default 1
	SkipConsent bool // do nothing at all (the user never signs in)
}

// Visit is one load of the app's callback URL by the fake browser.
type Visit struct {
	URL    string
	Status int
	Body   string
	Err    error
}

type authCode struct {
	clientID, redirect, challenge, method, scope string
	used                                         bool
}

type tokenInfo struct {
	scope, clientID, refresh string
	expires                  time.Time
	revoked                  bool
}

type session struct {
	id       string
	fileID   string // set for an update (new revision)
	name     string
	mimeType string
	parents  []string
	total    int64 // -1 when unknown
	data     []byte
	expired  bool
	done     bool
	result   map[string]any
}

// Server is the fake. Set exported fields before the first request.
type Server struct {
	*httptest.Server

	ClientID     string
	ClientSecret string
	UserEmail    string
	UserName     string
	// AccessTTL is the lifetime of issued access tokens (default 1 hour).
	AccessTTL time.Duration
	// GrantScope, when set, is granted instead of the requested scope (the
	// user unticked the Drive box on the consent screen).
	GrantScope string
	// OmitRefreshToken leaves refresh_token out of code exchanges.
	OmitRefreshToken bool
	// Location308, when set, is sent as a Location header on 308 answers.
	// The real Drive sends none; a client that follows it is broken.
	Location308 string
	// NonGoogleEmails have no Google account: sharing with them fails unless
	// a notification email is sent.
	NonGoogleEmails []string
	// MaxPageSize, when set, caps how many items files.list returns per page
	// whatever pageSize asks for (the real Drive may return fewer items than
	// pageSize, so clients must follow nextPageToken).
	MaxPageSize int
	// RepeatPageToken makes files.list hand back the token it was given, as
	// a broken server would.
	RepeatPageToken bool

	mu         sync.Mutex
	invites    []Invite
	seq        int
	codes      map[string]*authCode
	access     map[string]*tokenInfo
	refresh    map[string]*tokenInfo
	items      map[string]*Item
	sessions   map[string]*session
	fail       map[string][]Failure
	interrupts map[int]Interrupt
	puts       int
	requests   []Request
	violations []string
	revokes    []RevokeCall
	visits     []Visit
	browsers   sync.WaitGroup
}

// New starts a fake that accepts the given OAuth client. Close it when done.
func New(clientID, clientSecret string) *Server {
	s := &Server{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		UserEmail:    "editor.test@example.com",
		UserName:     "Test Editor",
		AccessTTL:    time.Hour,
		codes:        map[string]*authCode{},
		access:       map[string]*tokenInfo{},
		refresh:      map[string]*tokenInfo{},
		items:        map[string]*Item{},
		sessions:     map[string]*session{},
		fail:         map[string][]Failure{},
		interrupts:   map[int]Interrupt{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /o/oauth2/v2/auth", s.authorize)
	mux.HandleFunc("POST /token", s.token)
	mux.HandleFunc("POST /revoke", s.revoke)
	mux.HandleFunc("GET /drive/v3/about", s.about)
	mux.HandleFunc("GET /drive/v3/files", s.list)
	mux.HandleFunc("POST /drive/v3/files", s.createFolder)
	mux.HandleFunc("POST /upload/drive/v3/files", s.uploadInit)
	mux.HandleFunc("PATCH /upload/drive/v3/files/{id}", s.uploadInit)
	mux.HandleFunc("PUT /upload/drive/v3/files", s.uploadPut)
	mux.HandleFunc("PUT /upload/drive/v3/files/{id}", s.uploadPut)
	mux.HandleFunc("POST /drive/v3/files/{id}/permissions", s.permissionCreate)
	mux.HandleFunc("GET /drive/v3/files/{id}/revisions", s.revisionsList)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.record(r, "unknown", http.StatusNotFound)
		s.violate("unexpected request %s %s", r.Method, r.URL.Path)
		driveError(w, http.StatusNotFound, "notFound", "unknown endpoint", "")
	})
	s.Server = httptest.NewServer(mux)
	return s
}

// Endpoint URLs, for google.Endpoints.
func (s *Server) AuthURL() string   { return s.URL + "/o/oauth2/v2/auth" }
func (s *Server) TokenURL() string  { return s.URL + "/token" }
func (s *Server) RevokeURL() string { return s.URL + "/revoke" }
func (s *Server) DriveURL() string  { return s.URL + "/drive/v3" }
func (s *Server) UploadURL() string { return s.URL + "/upload/drive/v3" }

// Env returns the environment overrides that point the core at the fake.
func (s *Server) Env() map[string]string {
	return map[string]string{
		"SCRIPTCAST_GOOGLE_AUTH_URL":   s.AuthURL(),
		"SCRIPTCAST_GOOGLE_TOKEN_URL":  s.TokenURL(),
		"SCRIPTCAST_GOOGLE_REVOKE_URL": s.RevokeURL(),
		"SCRIPTCAST_GOOGLE_DRIVE_URL":  s.DriveURL(),
		"SCRIPTCAST_GOOGLE_UPLOAD_URL": s.UploadURL(),
	}
}

// Test controls.

// Fail queues failures for an operation: "token", "revoke", "about.get",
// "files.list", "files.create", "upload.init", "upload.put",
// "permissions.create" or "revisions.list". Each matching request takes the
// next one.
func (s *Server) Fail(op string, fs ...Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail[op] = append(s.fail[op], fs...)
}

// InterruptPut breaks upload data request n (1-based, across sessions).
func (s *Server) InterruptPut(n int, in Interrupt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.interrupts[n] = in
}

// IssueToken mints a token pair directly, as if the user had signed in.
func (s *Server) IssueToken(scope string) (access, refresh string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issue(scope, s.ClientID, "")
}

// ExpireAccessTokens makes every access token issued so far expired.
func (s *Server) ExpireAccessTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.access {
		t.expires = time.Now().Add(-time.Minute)
	}
}

// RevokeAll revokes every token, as when the user removes the app's access
// in their Google account.
func (s *Server) RevokeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.access {
		t.revoked = true
	}
	for _, t := range s.refresh {
		t.revoked = true
	}
}

// Revoked reports whether a token was revoked (unknown tokens count as revoked).
func (s *Server) Revoked(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.refresh[token]; ok {
		return t.revoked
	}
	if t, ok := s.access[token]; ok {
		return t.revoked
	}
	return true
}

// AddItem seeds the fake Drive and returns the item's ID. Items added this
// way count as made by the user by hand unless AppCreated is set.
func (s *Server) AddItem(it Item) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if it.ID == "" {
		it.ID = s.newID("item")
	}
	if len(it.Parents) == 0 {
		it.Parents = []string{RootID}
	}
	if it.Created.IsZero() {
		it.Created = time.Now()
	}
	cp := copyItem(&it)
	s.items[it.ID] = &cp
	return it.ID
}

// Items returns a copy of every item, oldest first.
func (s *Server) Items() []Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Item
	for _, it := range s.items {
		out = append(out, copyItem(it))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Item returns a copy of one item.
func (s *Server) Item(id string) (Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[id]
	if !ok {
		return Item{}, false
	}
	return copyItem(it), true
}

// Children returns the items directly in parent (not trashed), oldest first.
func (s *Server) Children(parent string) []Item {
	var out []Item
	for _, it := range s.Items() {
		if !it.Trashed && slices.Contains(it.Parents, parent) {
			out = append(out, it)
		}
	}
	return out
}

// Requests returns every request so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Ops returns the operation name of every request so far.
func (s *Server) Ops() []string {
	var out []string
	for _, r := range s.Requests() {
		out = append(out, r.Op)
	}
	return out
}

// Count returns how many requests had the given operation.
func (s *Server) Count(op string) int {
	n := 0
	for _, r := range s.Requests() {
		if r.Op == op {
			n++
		}
	}
	return n
}

// Invites returns the Drive share invites (notification emails) so far.
func (s *Server) Invites() []Invite {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.invites)
}

// Violations returns every broken rule seen so far.
func (s *Server) Violations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.violations)
}

// TakeViolations returns the broken rules seen so far and forgets them,
// for tests that break a rule on purpose.
func (s *Server) TakeViolations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.violations
	s.violations = nil
	return v
}

// RevokeCalls returns every revoke request so far.
func (s *Server) RevokeCalls() []RevokeCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.revokes)
}

// Internals. Callers hold s.mu unless noted.

func (s *Server) newID(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s%04d", prefix, s.seq)
}

func copyItem(it *Item) Item {
	c := *it
	c.Parents = slices.Clone(it.Parents)
	c.Revisions = slices.Clone(it.Revisions)
	c.Permissions = slices.Clone(it.Permissions)
	if it.Properties != nil {
		c.Properties = make(map[string]string, len(it.Properties))
		for k, v := range it.Properties {
			c.Properties[k] = v
		}
	}
	return c
}

func (s *Server) violate(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.violations = append(s.violations, fmt.Sprintf(format, args...))
}

func (s *Server) record(r *http.Request, op string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{
		Op: op, Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Status: status,
		HasToken: strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "),
	})
}

// takeFailure pops the next queued failure for op.
func (s *Server) takeFailure(op string) (Failure, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.fail[op]
	if len(q) == 0 {
		return Failure{}, false
	}
	s.fail[op] = q[1:]
	return q[0], true
}

func (s *Server) issue(scope, clientID, refresh string) (string, string) {
	if refresh == "" {
		refresh = "1//fake-refresh-" + s.newID("")
		s.refresh[refresh] = &tokenInfo{scope: scope, clientID: clientID}
	}
	access := "ya29.fake-access-" + s.newID("")
	s.access[access] = &tokenInfo{scope: scope, clientID: clientID, refresh: refresh, expires: time.Now().Add(s.AccessTTL)}
	return access, refresh
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// driveError writes Drive's error body.
func driveError(w http.ResponseWriter, status int, reason, msg, retryAfter string) {
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"code": status, "message": msg,
		"errors": []map[string]any{{"domain": "global", "reason": reason, "message": msg}},
	}})
}

func defaultReason(status int) string {
	switch status {
	case http.StatusTooManyRequests:
		return "rateLimitExceeded"
	case http.StatusForbidden:
		return "userRateLimitExceeded"
	case http.StatusNotFound:
		return "notFound"
	case http.StatusUnauthorized:
		return "authError"
	case http.StatusBadRequest:
		return "badRequest"
	}
	if status >= 500 {
		return "backendError"
	}
	return "failure"
}

func writeFailure(w http.ResponseWriter, f Failure) {
	reason := f.Reason
	if reason == "" {
		reason = defaultReason(f.Status)
	}
	driveError(w, f.Status, reason, fmt.Sprintf("injected failure (%s)", reason), f.RetryAfter)
}

// failFirst answers a queued failure that applies before the request runs.
// It returns the failure to send afterwards, if any.
func (s *Server) failFirst(w http.ResponseWriter, r *http.Request, op string) (after *Failure, answered bool) {
	f, ok := s.takeFailure(op)
	if !ok {
		return nil, false
	}
	if f.After {
		return &f, false
	}
	s.record(r, op, f.Status)
	writeFailure(w, f)
	return nil, true
}

// bearer checks the access token and returns its scope.
func (s *Server) bearer(w http.ResponseWriter, r *http.Request, op string) (string, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	t, known := s.access[tok]
	valid := ok && known && !t.revoked && time.Now().Before(t.expires)
	var scope string
	if valid {
		scope = t.scope
	}
	s.mu.Unlock()
	if !valid {
		s.record(r, op, http.StatusUnauthorized)
		w.Header().Set("WWW-Authenticate", `Bearer realm="https://accounts.google.com/", error="invalid_token"`)
		driveError(w, http.StatusUnauthorized, "authError", "Request had invalid authentication credentials. Expected OAuth 2 access token.", "")
		return "", false
	}
	return scope, true
}

func (s *Server) requireAllDrives(r *http.Request, op string) {
	if r.URL.Query().Get("supportsAllDrives") != "true" {
		s.violate("%s without supportsAllDrives=true", op)
	}
}

// visible reports whether a token with scope may see the item.
func visible(it *Item, scope string) bool {
	return it != nil && (scope == ScopeDrive || it.AppCreated)
}

// parentOK reports whether id is the root or a visible folder.
func (s *Server) parentOK(id, scope string) bool {
	if id == RootID {
		return true
	}
	it := s.items[id]
	return visible(it, scope) && it.IsFolder() && !it.Trashed
}

func fileJSON(it *Item) map[string]any {
	m := map[string]any{
		"kind": "drive#file", "id": it.ID, "name": it.Name, "mimeType": it.MimeType,
		"parents": it.Parents, "createdTime": it.Created.UTC().Format(time.RFC3339Nano),
	}
	if len(it.Properties) > 0 {
		m["properties"] = it.Properties
	}
	if n := len(it.Revisions); n > 0 {
		head := it.Revisions[n-1]
		m["headRevisionId"] = head.ID
		m["md5Checksum"] = head.MD5
		m["size"] = strconv.Itoa(len(head.Data))
	}
	return m
}

// OAuth endpoints.

var (
	challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	verifierRE  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var bad []string
	if q.Get("client_id") != s.ClientID {
		bad = append(bad, "unknown client_id")
	}
	if q.Get("response_type") != "code" {
		bad = append(bad, "response_type is not code")
	}
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" || redirect.Port() == "" {
		bad = append(bad, fmt.Sprintf("redirect_uri %q is not a loopback IP address", q.Get("redirect_uri")))
	}
	if m := q.Get("code_challenge_method"); m != "S256" {
		bad = append(bad, fmt.Sprintf("code_challenge_method %q, want S256", m))
	}
	if !challengeRE.MatchString(q.Get("code_challenge")) {
		bad = append(bad, "code_challenge is not a base64url SHA-256")
	}
	if len(q.Get("state")) < 16 {
		bad = append(bad, "state is missing or short")
	}
	if q.Get("access_type") != "offline" {
		bad = append(bad, "access_type is not offline")
	}
	if q.Get("prompt") != "consent" {
		bad = append(bad, "prompt is not consent")
	}
	scope := q.Get("scope")
	if scope != ScopeDriveFile && scope != ScopeDrive {
		bad = append(bad, fmt.Sprintf("scope %q is not a Drive scope", scope))
	}
	if len(bad) > 0 {
		s.record(r, "auth", http.StatusBadRequest)
		s.violate("authorization request: %s", strings.Join(bad, "; "))
		http.Error(w, "Error 400: invalid_request: "+strings.Join(bad, "; "), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	granted := scope
	if s.GrantScope != "" {
		granted = s.GrantScope
	}
	code := "4/fake-code-" + s.newID("")
	s.codes[code] = &authCode{clientID: s.ClientID, redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), method: "S256", scope: granted}
	s.mu.Unlock()
	back := url.Values{"code": {code}, "state": {q.Get("state")}, "scope": {granted}}
	s.record(r, "auth", http.StatusFound)
	http.Redirect(w, r, q.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.takeFailure("token"); ok {
		s.record(r, "token", f.Status)
		oauthError(w, f.Status, "internal_failure", "injected failure")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		s.violate("token request Content-Type %q", r.Header.Get("Content-Type"))
	}
	if err := r.ParseForm(); err != nil {
		s.record(r, "token", http.StatusBadRequest)
		oauthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(r.URL.Query()) > 0 {
		s.violate("token request has a query string (secrets belong in the body)")
	}
	f := r.PostForm
	if f.Get("client_id") != s.ClientID || f.Get("client_secret") != s.ClientSecret {
		s.record(r, "token", http.StatusUnauthorized)
		oauthError(w, http.StatusUnauthorized, "invalid_client", "The OAuth client was not found.")
		return
	}
	switch f.Get("grant_type") {
	case "authorization_code":
		s.exchange(w, r, f)
	case "refresh_token":
		s.refreshGrant(w, r, f)
	default:
		s.record(r, "token", http.StatusBadRequest)
		s.violate("token request grant_type %q", f.Get("grant_type"))
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "Invalid grant_type: "+f.Get("grant_type"))
	}
}

// S256 returns the PKCE S256 challenge for verifier.
func S256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Server) exchange(w http.ResponseWriter, r *http.Request, f url.Values) {
	s.mu.Lock()
	c, ok := s.codes[f.Get("code")]
	switch {
	case !ok || c.used:
		s.mu.Unlock()
		s.record(r, "token", http.StatusBadRequest)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "Malformed auth code.")
		return
	case f.Get("redirect_uri") != c.redirect:
		s.mu.Unlock()
		s.record(r, "token", http.StatusBadRequest)
		s.violate("code exchange redirect_uri %q differs from the authorization request's %q", f.Get("redirect_uri"), c.redirect)
		oauthError(w, http.StatusBadRequest, "redirect_uri_mismatch", "Bad Request")
		return
	}
	verifier := f.Get("code_verifier")
	if !verifierRE.MatchString(verifier) || S256(verifier) != c.challenge {
		c.used = true // a failed exchange burns the code, as on Google
		s.mu.Unlock()
		s.record(r, "token", http.StatusBadRequest)
		s.violate("code exchange: code_verifier does not match the S256 code_challenge")
		oauthError(w, http.StatusBadRequest, "invalid_grant", "Invalid code verifier.")
		return
	}
	c.used = true
	access, refresh := s.issue(c.scope, c.clientID, "")
	ttl := int(s.AccessTTL / time.Second)
	resp := map[string]any{"access_token": access, "expires_in": ttl, "scope": c.scope, "token_type": "Bearer", "refresh_token_expires_in": 604799}
	if s.OmitRefreshToken {
		delete(s.refresh, refresh)
		s.access[access].refresh = ""
	} else {
		resp["refresh_token"] = refresh
	}
	s.mu.Unlock()
	s.record(r, "token", http.StatusOK)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) refreshGrant(w http.ResponseWriter, r *http.Request, f url.Values) {
	s.mu.Lock()
	rt := f.Get("refresh_token")
	t, ok := s.refresh[rt]
	if !ok || t.revoked {
		s.mu.Unlock()
		s.record(r, "token", http.StatusBadRequest)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "Token has been expired or revoked.")
		return
	}
	if t.clientID != f.Get("client_id") {
		s.mu.Unlock()
		s.record(r, "token", http.StatusUnauthorized)
		oauthError(w, http.StatusUnauthorized, "unauthorized_client", "Unauthorized")
		return
	}
	access, _ := s.issue(t.scope, t.clientID, rt)
	ttl := int(s.AccessTTL / time.Second)
	s.mu.Unlock()
	s.record(r, "token", http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "expires_in": ttl, "scope": t.scope, "token_type": "Bearer"})
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.takeFailure("revoke"); ok {
		s.record(r, "revoke", f.Status)
		s.mu.Lock()
		s.revokes = append(s.revokes, RevokeCall{Status: f.Status})
		s.mu.Unlock()
		oauthError(w, f.Status, "internal_failure", "injected failure")
		return
	}
	inQuery := r.URL.Query().Has("token")
	_ = r.ParseForm()
	tok := r.PostForm.Get("token")
	if inQuery {
		tok = r.URL.Query().Get("token")
	}
	s.mu.Lock()
	status := http.StatusOK
	if t, ok := s.refresh[tok]; ok && !t.revoked {
		s.revokeGrant(tok)
	} else if t, ok := s.access[tok]; ok && !t.revoked {
		if t.refresh != "" {
			s.revokeGrant(t.refresh)
		}
		t.revoked = true
	} else {
		status = http.StatusBadRequest
	}
	s.revokes = append(s.revokes, RevokeCall{Token: tok, InQuery: inQuery, Status: status})
	s.mu.Unlock()
	s.record(r, "revoke", status)
	if status != http.StatusOK {
		oauthError(w, status, "invalid_token", "Token expired or revoked")
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "{}")
}

// revokeGrant revokes a refresh token and every access token minted from it.
func (s *Server) revokeGrant(refresh string) {
	if t, ok := s.refresh[refresh]; ok {
		t.revoked = true
	}
	for _, a := range s.access {
		if a.refresh == refresh {
			a.revoked = true
		}
	}
}

// Drive endpoints.

func (s *Server) about(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.bearer(w, r, "about.get"); !ok {
		return
	}
	if _, answered := s.failFirst(w, r, "about.get"); answered {
		return
	}
	if r.URL.Query().Get("fields") == "" {
		s.record(r, "about.get", http.StatusBadRequest)
		s.violate("about.get without fields (the API requires it)")
		driveError(w, http.StatusBadRequest, "required", "The 'fields' parameter is required for this method.", "")
		return
	}
	s.record(r, "about.get", http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"user": map[string]any{
		"kind": "drive#user", "displayName": s.UserName, "emailAddress": s.UserEmail, "me": true, "permissionId": "0123456789",
	}})
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.bearer(w, r, "files.list")
	if !ok {
		return
	}
	if _, answered := s.failFirst(w, r, "files.list"); answered {
		return
	}
	q := r.URL.Query()
	s.requireAllDrives(r, "files.list")
	if q.Get("includeItemsFromAllDrives") != "true" {
		s.violate("files.list without includeItemsFromAllDrives=true")
	}
	clauses, err := ParseQuery(q.Get("q"))
	if err != nil {
		s.record(r, "files.list", http.StatusBadRequest)
		s.violate("files.list: bad q %q: %v", q.Get("q"), err)
		driveError(w, http.StatusBadRequest, "invalid", "Invalid Value", "")
		return
	}
	s.mu.Lock()
	var matched []*Item
	for _, it := range s.items {
		if visible(it, scope) && matchAll(it, clauses) {
			matched = append(matched, it)
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].Created.Equal(matched[j].Created) {
			return matched[i].Created.Before(matched[j].Created)
		}
		return matched[i].ID < matched[j].ID
	})
	// Paging: the token is the offset of the next item. Drive's default
	// pageSize is 100 and its maximum 1000.
	size := 100
	if v := q.Get("pageSize"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			s.violations = append(s.violations, fmt.Sprintf("files.list: pageSize %q is not 1 to 1000", v)) // s.mu is held
		} else {
			size = n
		}
	}
	if s.MaxPageSize > 0 {
		size = min(size, s.MaxPageSize)
	}
	start := 0
	if tok := q.Get("pageToken"); tok != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(tok, "page-"))
		if err != nil || !strings.HasPrefix(tok, "page-") || n < 0 || n > len(matched) {
			s.mu.Unlock()
			s.record(r, "files.list", http.StatusBadRequest)
			s.violate("files.list: unknown pageToken %q", tok)
			driveError(w, http.StatusBadRequest, "invalid", "Invalid Value", "")
			return
		}
		start = n
	}
	end := min(start+size, len(matched))
	files := []map[string]any{}
	for _, it := range matched[start:end] {
		files = append(files, fileJSON(it))
	}
	s.mu.Unlock()
	resp := map[string]any{"kind": "drive#fileList", "incompleteSearch": false, "files": files}
	// Like Drive, nextPageToken comes back only when fields asks for it (or
	// fields is not set): a client that asks only for files(...) never pages.
	if fields := q.Get("fields"); end < len(matched) && (fields == "" || strings.Contains(fields, "nextPageToken")) {
		resp["nextPageToken"] = fmt.Sprintf("page-%d", end)
		if s.RepeatPageToken && q.Get("pageToken") != "" {
			resp["nextPageToken"] = q.Get("pageToken")
		}
	}
	s.record(r, "files.list", http.StatusOK)
	writeJSON(w, http.StatusOK, resp)
}

type fileMeta struct {
	Name       string            `json:"name"`
	MimeType   string            `json:"mimeType"`
	Parents    []string          `json:"parents"`
	Properties map[string]string `json:"properties"`
}

func (s *Server) createFolder(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.bearer(w, r, "files.create")
	if !ok {
		return
	}
	after, answered := s.failFirst(w, r, "files.create")
	if answered {
		return
	}
	s.requireAllDrives(r, "files.create")
	var m fileMeta
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&m); err != nil || m.Name == "" {
		s.record(r, "files.create", http.StatusBadRequest)
		s.violate("files.create: bad metadata (%v)", err)
		driveError(w, http.StatusBadRequest, "badRequest", "Bad metadata", "")
		return
	}
	if m.MimeType != FolderMimeType {
		s.record(r, "files.create", http.StatusBadRequest)
		s.violate("files.create used for a %q file; content goes through resumable upload", m.MimeType)
		driveError(w, http.StatusBadRequest, "badRequest", "use the upload endpoint", "")
		return
	}
	if len(m.Parents) > 1 {
		s.violate("files.create with %d parents", len(m.Parents))
	}
	s.mu.Lock()
	parent := RootID
	if len(m.Parents) == 1 {
		parent = m.Parents[0]
	}
	if !s.parentOK(parent, scope) {
		s.mu.Unlock()
		s.record(r, "files.create", http.StatusNotFound)
		driveError(w, http.StatusNotFound, "notFound", "File not found: "+parent+".", "")
		return
	}
	for k, v := range m.Properties {
		// Drive limits each property to 124 bytes of key plus value.
		if k == "" || len(k)+len(v) > 124 {
			s.violations = append(s.violations, fmt.Sprintf("files.create: property %q=%q breaks Drive's limits", k, v)) // s.mu is held
		}
	}
	it := &Item{ID: s.newID("folder"), Name: m.Name, MimeType: FolderMimeType, Parents: []string{parent}, AppCreated: true, Created: time.Now(), Properties: m.Properties}
	s.items[it.ID] = it
	resp := fileJSON(it)
	s.mu.Unlock()
	if after != nil {
		s.record(r, "files.create", after.Status)
		writeFailure(w, *after)
		return
	}
	s.record(r, "files.create", http.StatusOK)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) uploadInit(w http.ResponseWriter, r *http.Request) {
	op := "upload.init"
	scope, ok := s.bearer(w, r, op)
	if !ok {
		return
	}
	after, answered := s.failFirst(w, r, op)
	if answered {
		return
	}
	q := r.URL.Query()
	if q.Get("uploadType") != "resumable" {
		s.record(r, op, http.StatusBadRequest)
		s.violate("upload with uploadType=%q, want resumable", q.Get("uploadType"))
		driveError(w, http.StatusBadRequest, "badRequest", "only resumable uploads are served", "")
		return
	}
	s.requireAllDrives(r, op)
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var m fileMeta
	if len(bytes.TrimSpace(body)) > 0 {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			s.violate("%s: metadata with Content-Type %q", op, r.Header.Get("Content-Type"))
		}
		if err := json.Unmarshal(body, &m); err != nil {
			s.record(r, op, http.StatusBadRequest)
			s.violate("%s: bad metadata: %v", op, err)
			driveError(w, http.StatusBadRequest, "parseError", "Parse Error", "")
			return
		}
	}
	total := int64(-1)
	if v := r.Header.Get("X-Upload-Content-Length"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			s.violate("%s: bad X-Upload-Content-Length %q", op, v)
		} else {
			total = n
		}
	}
	s.mu.Lock()
	sess := &session{id: s.newID("upload"), total: total, mimeType: r.Header.Get("X-Upload-Content-Type")}
	if id := r.PathValue("id"); id != "" {
		it := s.items[id]
		if !visible(it, scope) || it.IsFolder() || it.Trashed {
			s.mu.Unlock()
			s.record(r, op, http.StatusNotFound)
			driveError(w, http.StatusNotFound, "notFound", "File not found: "+id+".", "")
			return
		}
		if len(m.Parents) > 0 {
			s.violate("%s: parents in an update body (use addParents)", op)
		}
		sess.fileID = id
	} else {
		if m.Name == "" || len(m.Parents) != 1 {
			s.mu.Unlock()
			s.record(r, op, http.StatusBadRequest)
			s.violate("%s: new file needs a name and one parent, got %+v", op, m)
			driveError(w, http.StatusBadRequest, "badRequest", "name and parents required", "")
			return
		}
		if !s.parentOK(m.Parents[0], scope) {
			s.mu.Unlock()
			s.record(r, op, http.StatusNotFound)
			driveError(w, http.StatusNotFound, "notFound", "File not found: "+m.Parents[0]+".", "")
			return
		}
		sess.name, sess.parents = m.Name, m.Parents
		if m.MimeType != "" {
			sess.mimeType = m.MimeType
		}
	}
	s.sessions[sess.id] = sess
	s.mu.Unlock()
	if after != nil {
		s.record(r, op, after.Status)
		writeFailure(w, *after)
		return
	}
	loc := s.URL + "/upload/drive/v3/files"
	if sess.fileID != "" {
		loc += "/" + sess.fileID
	}
	loc += "?uploadType=resumable&upload_id=" + sess.id
	w.Header().Set("Location", loc)
	w.Header().Set("X-GUploader-UploadID", sess.id)
	s.record(r, op, http.StatusOK)
	w.WriteHeader(http.StatusOK)
}

var contentRangeRE = regexp.MustCompile(`^bytes (?:(\d+)-(\d+)|\*)/(\d+|\*)$`)

func rangeHeader(w http.ResponseWriter, n int) {
	if n > 0 {
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", n-1))
	}
}

func (s *Server) uploadPut(w http.ResponseWriter, r *http.Request) {
	const op = "upload.put"
	if _, ok := s.bearer(w, r, op); !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	if err != nil {
		return // the client went away
	}
	if f, ok := s.takeFailure(op); ok && !f.After {
		s.record(r, op, f.Status)
		writeFailure(w, f)
		return
	}
	s.mu.Lock()
	sess, ok := s.sessions[r.URL.Query().Get("upload_id")]
	if !ok || sess.expired || sess.fileID != r.PathValue("id") {
		s.mu.Unlock()
		s.record(r, op, http.StatusNotFound)
		driveError(w, http.StatusNotFound, "notFound", "No such upload session (it expired).", "")
		return
	}
	m := contentRangeRE.FindStringSubmatch(r.Header.Get("Content-Range"))
	if m == nil {
		s.mu.Unlock()
		s.record(r, op, http.StatusBadRequest)
		s.violate("upload PUT with Content-Range %q", r.Header.Get("Content-Range"))
		driveError(w, http.StatusBadRequest, "badContentRange", "Bad Content-Range", "")
		return
	}
	total := int64(-1)
	if m[3] != "*" {
		total, _ = strconv.ParseInt(m[3], 10, 64)
		if sess.total >= 0 && total != sess.total {
			s.violate("upload total %d differs from X-Upload-Content-Length %d", total, sess.total)
		}
		sess.total = total
	}
	if m[1] == "" { // status query: bytes */TOTAL
		if len(body) > 0 {
			s.violate("status query with a body")
		}
		if !sess.done && total == 0 {
			s.finish(sess) // an empty file is finished by its only PUT
		}
		if sess.done {
			res := sess.result
			s.mu.Unlock()
			s.record(r, "upload.status", http.StatusOK)
			writeJSON(w, http.StatusOK, res)
			return
		}
		n := len(sess.data)
		s.mu.Unlock()
		rangeHeader(w, n)
		if s.Location308 != "" {
			w.Header().Set("Location", s.Location308)
		}
		s.record(r, "upload.status", http.StatusPermanentRedirect)
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}

	s.puts++
	in, broken := s.interrupts[s.puts]
	start, _ := strconv.ParseInt(m[1], 10, 64)
	end, _ := strconv.ParseInt(m[2], 10, 64)
	var bad string
	switch {
	case sess.done:
		bad = "data sent to a finished session"
	case start != int64(len(sess.data)):
		bad = fmt.Sprintf("chunk starts at %d but %d bytes were received", start, len(sess.data))
	case end < start || int64(len(body)) != end-start+1:
		bad = fmt.Sprintf("Content-Range %d-%d does not match a %d-byte body", start, end, len(body))
	case total >= 0 && end >= total:
		bad = fmt.Sprintf("chunk ends at %d beyond the total %d", end, total)
	case (total < 0 || end+1 < total) && len(body)%ChunkGranularity != 0:
		bad = fmt.Sprintf("non-final chunk of %d bytes is not a multiple of 256 KiB", len(body))
	}
	if bad != "" {
		s.mu.Unlock()
		s.record(r, op, http.StatusBadRequest)
		s.violate("upload: %s", bad)
		driveError(w, http.StatusBadRequest, "badRequest", bad, "")
		return
	}
	if broken {
		keep := min(max(in.Keep, 0), int64(len(body)))
		sess.data = append(sess.data, body[:keep]...)
		if in.Expire {
			sess.expired = true
		}
		s.mu.Unlock()
		switch {
		case in.Drop:
			s.record(r, op, 0)
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
			panic(http.ErrAbortHandler)
		case in.Expire:
			s.record(r, op, http.StatusNotFound)
			driveError(w, http.StatusNotFound, "notFound", "No such upload session (it expired).", "")
		default:
			s.record(r, op, in.Status)
			writeFailure(w, Failure{Status: in.Status})
		}
		return
	}
	sess.data = append(sess.data, body...)
	if total < 0 || int64(len(sess.data)) < total {
		n := len(sess.data)
		s.mu.Unlock()
		rangeHeader(w, n)
		if s.Location308 != "" {
			w.Header().Set("Location", s.Location308)
		}
		s.record(r, op, http.StatusPermanentRedirect)
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	status := s.finish(sess)
	res := sess.result
	s.mu.Unlock()
	s.record(r, op, status)
	writeJSON(w, status, res)
}

// finish stores a completed upload as a new file or a new revision.
func (s *Server) finish(sess *session) int {
	sum := md5.Sum(sess.data)
	rev := Revision{ID: s.newID("rev"), Data: slices.Clone(sess.data), MD5: hex.EncodeToString(sum[:]), Modified: time.Now()}
	sess.done = true
	if sess.fileID != "" {
		it := s.items[sess.fileID]
		it.Revisions = append(it.Revisions, rev)
		sess.result = fileJSON(it)
		return http.StatusOK
	}
	mime := sess.mimeType
	if mime == "" {
		mime = "application/octet-stream"
	}
	it := &Item{ID: s.newID("file"), Name: sess.name, MimeType: strings.TrimSpace(strings.Split(mime, ";")[0]), Parents: sess.parents, AppCreated: true, Created: time.Now(), Revisions: []Revision{rev}}
	s.items[it.ID] = it
	sess.result = fileJSON(it)
	return http.StatusCreated
}

func (s *Server) permissionCreate(w http.ResponseWriter, r *http.Request) {
	const op = "permissions.create"
	scope, ok := s.bearer(w, r, op)
	if !ok {
		return
	}
	after, answered := s.failFirst(w, r, op)
	if answered {
		return
	}
	s.requireAllDrives(r, op)
	var p struct {
		Type               string `json:"type"`
		Role               string `json:"role"`
		EmailAddress       string `json:"emailAddress"`
		AllowFileDiscovery *bool  `json:"allowFileDiscovery"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&p); err != nil {
		s.record(r, op, http.StatusBadRequest)
		s.violate("%s: bad body: %v", op, err)
		driveError(w, http.StatusBadRequest, "parseError", "Parse Error", "")
		return
	}
	q := r.URL.Query()
	notify, hasNotify := q.Get("sendNotificationEmail"), q.Has("sendNotificationEmail")
	var bad string
	switch {
	case p.Type == "user" && p.EmailAddress == "":
		bad = "a user permission needs emailAddress"
	case p.Type == "anyone" && p.EmailAddress != "":
		bad = "an anyone permission has an emailAddress"
	case p.Type != "user" && p.Type != "anyone":
		bad = fmt.Sprintf("unexpected permission type %q", p.Type)
	case p.Role != "reader":
		bad = fmt.Sprintf("role %q, want reader (viewer)", p.Role)
	case p.Type == "anyone" && hasNotify:
		bad = "sendNotificationEmail is only allowed for user and group permissions"
	case p.Type == "user" && p.AllowFileDiscovery != nil:
		bad = "allowFileDiscovery is only for domain and anyone permissions"
	case q.Has("emailMessage") && notify != "true":
		bad = "emailMessage needs sendNotificationEmail=true"
	}
	if bad != "" {
		s.record(r, op, http.StatusBadRequest)
		s.violate("%s: %s", op, bad)
		driveError(w, http.StatusBadRequest, "invalidSharingRequest", bad, "")
		return
	}
	if p.Type == "user" && hasNotify && notify == "false" && slices.Contains(s.NonGoogleEmails, strings.ToLower(p.EmailAddress)) {
		s.record(r, op, http.StatusBadRequest)
		driveError(w, http.StatusBadRequest, "invalidSharingRequest",
			fmt.Sprintf("Bad Request. User message: \"You are trying to invite %s. Since there is no Google account associated with this email address, you must check the \"Notify people\" box to invite this recipient.\"", p.EmailAddress), "")
		return
	}
	s.mu.Lock()
	it := s.items[r.PathValue("id")]
	if !visible(it, scope) || it.Trashed {
		s.mu.Unlock()
		s.record(r, op, http.StatusNotFound)
		driveError(w, http.StatusNotFound, "notFound", "File not found: "+r.PathValue("id")+".", "")
		return
	}
	if it.IsClientFolder() {
		// Only title folders are shared; a client folder holds every
		// title of that client.
		s.violations = append(s.violations, fmt.Sprintf("%s on the client folder %q (%s): only title folders may be shared", op, it.Name, it.ID))
	}
	perm := Permission{Type: p.Type, Role: p.Role, EmailAddress: p.EmailAddress, AllowFileDiscovery: p.AllowFileDiscovery, SendNotificationEmail: notify, EmailMessage: q.Get("emailMessage")}
	if p.Type == "user" && notify == "true" {
		s.invites = append(s.invites, Invite{FileID: it.ID, To: p.EmailAddress, Message: q.Get("emailMessage")})
	}
	idx := slices.IndexFunc(it.Permissions, func(e Permission) bool {
		return e.Type == p.Type && strings.EqualFold(e.EmailAddress, p.EmailAddress)
	})
	if idx >= 0 {
		perm.ID = it.Permissions[idx].ID
		it.Permissions[idx] = perm
	} else {
		perm.ID = "anyoneWithLink"
		if p.Type == "user" {
			perm.ID = s.newID("perm")
		}
		it.Permissions = append(it.Permissions, perm)
	}
	s.mu.Unlock()
	if after != nil {
		s.record(r, op, after.Status)
		writeFailure(w, *after)
		return
	}
	resp := map[string]any{"kind": "drive#permission", "id": perm.ID, "type": perm.Type, "role": perm.Role}
	if perm.EmailAddress != "" {
		resp["emailAddress"] = perm.EmailAddress
	}
	if perm.AllowFileDiscovery != nil {
		resp["allowFileDiscovery"] = *perm.AllowFileDiscovery
	}
	s.record(r, op, http.StatusOK)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) revisionsList(w http.ResponseWriter, r *http.Request) {
	const op = "revisions.list"
	scope, ok := s.bearer(w, r, op)
	if !ok {
		return
	}
	if _, answered := s.failFirst(w, r, op); answered {
		return
	}
	s.mu.Lock()
	it := s.items[r.PathValue("id")]
	if !visible(it, scope) || it.IsFolder() {
		s.mu.Unlock()
		s.record(r, op, http.StatusNotFound)
		driveError(w, http.StatusNotFound, "notFound", "File not found: "+r.PathValue("id")+".", "")
		return
	}
	revs := []map[string]any{}
	for _, rev := range it.Revisions {
		revs = append(revs, map[string]any{
			"kind": "drive#revision", "id": rev.ID, "mimeType": it.MimeType, "keepForever": false,
			"modifiedTime": rev.Modified.UTC().Format(time.RFC3339Nano), "size": strconv.Itoa(len(rev.Data)), "md5Checksum": rev.MD5,
		})
	}
	s.mu.Unlock()
	s.record(r, op, http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"kind": "drive#revisionList", "revisions": revs})
}

// The fake browser.

// Browser returns an opener that acts like a web browser: it loads the
// sign-in link, passes the consent screen and loads the app's callback URL
// (opt.Callbacks times). It returns at once and works in the background;
// WaitBrowser waits for it, and Visits reports what the callback answered.
func (s *Server) Browser(opt BrowserOptions) func(authURL string) error {
	return func(authURL string) error {
		if opt.SkipConsent {
			return nil
		}
		s.browsers.Add(1)
		go func() {
			defer s.browsers.Done()
			s.browse(authURL, opt)
		}()
		return nil
	}
}

// WaitBrowser waits until every fake browser has finished.
func (s *Server) WaitBrowser() { s.browsers.Wait() }

// Visits returns the callback loads so far.
func (s *Server) Visits() []Visit {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.visits)
}

func (s *Server) addVisit(v Visit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.visits = append(s.visits, v)
}

func (s *Server) browse(authURL string, opt BrowserOptions) {
	hc := &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := hc.Get(authURL)
	if err != nil {
		s.addVisit(Visit{URL: authURL, Err: err})
		return
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusFound || loc == "" {
		s.addVisit(Visit{URL: authURL, Status: resp.StatusCode, Err: fmt.Errorf("consent screen answered %d", resp.StatusCode)})
		return
	}
	cb, err := url.Parse(loc)
	if err != nil {
		s.addVisit(Visit{URL: loc, Err: err})
		return
	}
	q := cb.Query()
	if opt.Deny {
		q = url.Values{"error": {"access_denied"}, "state": {q.Get("state")}}
	}
	if opt.TamperState {
		q.Set("state", "forged-"+q.Get("state"))
	}
	cb.RawQuery = q.Encode()
	n := max(opt.Callbacks, 1)
	for range n {
		v := Visit{URL: cb.String()}
		resp, err := hc.Get(cb.String())
		if err != nil {
			v.Err = err
		} else {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			resp.Body.Close()
			v.Status, v.Body = resp.StatusCode, string(b)
		}
		s.addVisit(v)
	}
}
