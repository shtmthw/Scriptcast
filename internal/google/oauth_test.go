package google

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/buildinfo"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Obviously fake OAuth client values; real ones never appear in tests.
const (
	testClientID     = "000000000000-fakeclient.apps.googleusercontent.com"
	testClientSecret = "fake-client-secret-for-tests"
)

func newFake(t *testing.T) (*googletest.Server, Endpoints) {
	t.Helper()
	srv := googletest.New(testClientID, testClientSecret)
	t.Cleanup(func() {
		srv.WaitBrowser()
		srv.Close()
		if v := srv.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	return srv, Endpoints{Auth: srv.AuthURL(), Token: srv.TokenURL(), Revoke: srv.RevokeURL(), Drive: srv.DriveURL(), Upload: srv.UploadURL()}
}

// sleeps records waits instead of sleeping.
type sleeps struct {
	mu sync.Mutex
	d  []time.Duration
}

func (s *sleeps) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.d = append(s.d, d)
	s.mu.Unlock()
	return ctx.Err()
}

func (s *sleeps) all() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.d...)
}

func newTestOAuth(e Endpoints) (*OAuth, *sleeps) {
	o := NewOAuth(Client{ID: testClientID, Secret: testClientSecret}, e)
	sl := &sleeps{}
	o.Sleep = sl.sleep
	return o, sl
}

type authRun struct {
	tok     *Token
	err     error
	authURL string
	took    time.Duration
}

func authorize(t *testing.T, ctx context.Context, o *OAuth, opt AuthOptions) authRun {
	t.Helper()
	var r authRun
	prev := opt.OnURL
	opt.OnURL = func(u string) {
		r.authURL = u
		if prev != nil {
			prev(u)
		}
	}
	start := time.Now()
	r.tok, r.err = o.Authorize(ctx, opt)
	r.took = time.Since(start)
	return r
}

func callbackURL(t *testing.T, authURL string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("redirect_uri")
}

// refused reports whether nothing accepts connections at the callback's address.
func refused(t *testing.T, callback string) bool {
	t.Helper()
	u, err := url.Parse(callback)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err == nil {
		c.Close()
		return false
	}
	return true
}

func TestEndpointsFromEnv(t *testing.T) {
	for _, env := range []string{AuthURLEnv, TokenURLEnv, RevokeURLEnv, DriveURLEnv, UploadURLEnv} {
		t.Setenv(env, "")
	}
	e, err := EndpointsFromEnv()
	if err != nil || e != DefaultEndpoints() {
		t.Fatalf("defaults = %+v, %v", e, err)
	}
	if e.Auth != "https://accounts.google.com/o/oauth2/v2/auth" || e.Token != "https://oauth2.googleapis.com/token" || e.Revoke != "https://oauth2.googleapis.com/revoke" ||
		e.Drive != "https://www.googleapis.com/drive/v3" || e.Upload != "https://www.googleapis.com/upload/drive/v3" {
		t.Errorf("defaults = %+v", e)
	}

	srv, _ := newFake(t)
	for k, v := range srv.Env() {
		t.Setenv(k, v+"/")
	}
	e, err = EndpointsFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if e.Token != srv.TokenURL() || e.Upload != srv.UploadURL() {
		t.Errorf("overrides = %+v", e)
	}
	// The fake's variable names are the real ones.
	for _, env := range []string{AuthURLEnv, TokenURLEnv, RevokeURLEnv, DriveURLEnv, UploadURLEnv} {
		if _, ok := srv.Env()[env]; !ok {
			t.Errorf("googletest.Env lacks %s", env)
		}
	}

	t.Setenv(TokenURLEnv, "http://example.com/token")
	if _, err := EndpointsFromEnv(); err == nil || !strings.Contains(err.Error(), TokenURLEnv) || !strings.Contains(err.Error(), "https") {
		t.Errorf("plain http to a remote host: %v", err)
	}
	t.Setenv(TokenURLEnv, "https://oauth2.googleapis.com/token?x=1")
	if _, err := EndpointsFromEnv(); err == nil {
		t.Error("a query string in an endpoint was accepted")
	}
}

func TestAuthorizeVerifiesPKCEAndReturnsTokens(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	var seen []string
	o.Secret = func(s string) { seen = append(seen, s) }
	r := authorize(t, context.Background(), o, AuthOptions{Open: srv.Browser(googletest.BrowserOptions{})})
	if r.err != nil {
		t.Fatal(r.err)
	}
	q := mustQuery(t, r.authURL)
	if !strings.HasPrefix(r.authURL, srv.AuthURL()+"?") {
		t.Errorf("auth URL %q does not start at the auth endpoint", r.authURL)
	}
	want := map[string]string{"client_id": testClientID, "response_type": "code", "code_challenge_method": "S256", "access_type": "offline", "prompt": "consent", "scope": ScopeDriveFile}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("auth URL %s = %q, want %q", k, q.Get(k), v)
		}
	}
	if len(q.Get("code_challenge")) != 43 || len(q.Get("state")) < 32 {
		t.Errorf("challenge %q, state %q", q.Get("code_challenge"), q.Get("state"))
	}
	if strings.Contains(r.authURL, testClientSecret) {
		t.Error("the auth URL carries the client secret")
	}
	ru, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || ru.Scheme != "http" || ru.Hostname() != "127.0.0.1" || ru.Port() == "" || ru.Path != "/" {
		t.Errorf("redirect_uri = %q", q.Get("redirect_uri"))
	}
	// The fake recorded no violation, so the token endpoint got a verifier
	// whose S256 hash matches the challenge.
	if srv.Count("token") != 1 {
		t.Errorf("token calls = %d, want 1", srv.Count("token"))
	}
	tok := r.tok
	if !strings.HasPrefix(tok.AccessToken, "ya29.") || !strings.HasPrefix(tok.RefreshToken, "1//") || tok.TokenType != "Bearer" || tok.ClientID != testClientID || !tok.HasScope(ScopeDriveFile) {
		t.Errorf("token = %+v", tok)
	}
	if d := time.Until(tok.Expiry); d < 59*time.Minute || d > 61*time.Minute {
		t.Errorf("expiry in %s, want about 1 hour", d)
	}
	if !contains(seen, tok.AccessToken) || !contains(seen, tok.RefreshToken) {
		t.Error("the tokens were not passed to the Secret hook")
	}
	visits := srv.Visits()
	if len(visits) != 1 || visits[0].Status != http.StatusOK || !strings.Contains(visits[0].Body, "close this tab") {
		t.Errorf("browser saw %+v", visits)
	}
	if !refused(t, q.Get("redirect_uri")) {
		t.Error("the listener is still open after Authorize returned")
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func TestFakeTokenEndpointChecksPKCEPair(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	// Walk the consent screen by hand to get a code for a known challenge.
	verifier := strings.Repeat("v", 50)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	redirect := "http://" + ln.Addr().String() + "/"
	q := url.Values{"client_id": {testClientID}, "redirect_uri": {redirect}, "response_type": {"code"}, "scope": {ScopeDriveFile},
		"code_challenge": {googletest.S256(verifier)}, "code_challenge_method": {"S256"}, "state": {strings.Repeat("s", 32)}, "access_type": {"offline"}, "prompt": {"consent"}}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	code := func() string {
		resp, err := hc.Get(srv.AuthURL() + "?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return mustQuery(t, resp.Header.Get("Location")).Get("code")
	}

	if _, err := o.exchange(context.Background(), code(), strings.Repeat("w", 50), redirect, ScopeDriveFile); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Errorf("wrong verifier: %v", err)
	}
	if v := srv.TakeViolations(); len(v) != 1 || !strings.Contains(v[0], "code_verifier does not match") {
		t.Errorf("violations = %q", v)
	}
	tok, err := o.exchange(context.Background(), code(), verifier, redirect, ScopeDriveFile)
	if err != nil || tok.AccessToken == "" {
		t.Errorf("right verifier: %v", err)
	}
	// A plain challenge is refused by the consent screen.
	q.Set("code_challenge_method", "plain")
	resp, err := hc.Get(srv.AuthURL() + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("plain PKCE: status %d", resp.StatusCode)
	}
	if v := srv.TakeViolations(); len(v) != 1 || !strings.Contains(v[0], "S256") {
		t.Errorf("violations = %q", v)
	}
}

func TestAuthorizeRejectsWrongState(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	r := authorize(t, context.Background(), o, AuthOptions{Open: srv.Browser(googletest.BrowserOptions{TamperState: true})})
	if !errors.Is(r.err, ErrStateMismatch) || !strings.Contains(r.err.Error(), "did not match") {
		t.Fatalf("err = %v, want a state mismatch", r.err)
	}
	if srv.Count("token") != 0 {
		t.Error("the code was exchanged despite the wrong state")
	}
	srv.WaitBrowser()
	if v := srv.Visits(); len(v) != 1 || v[0].Status != http.StatusBadRequest {
		t.Errorf("browser saw %+v", v)
	}
}

func TestAuthorizeListensOnLoopbackOnly(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	var other string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && ipn.IP.To4() != nil {
				other = ipn.IP.String()
				break
			}
		}
	}
	var checked bool
	r := authorize(t, context.Background(), o, AuthOptions{
		OnURL: func(u string) {
			cb, _ := url.Parse(mustQuery(t, u).Get("redirect_uri"))
			if c, err := net.DialTimeout("tcp", cb.Host, time.Second); err != nil {
				t.Errorf("127.0.0.1 listener not reachable: %v", err)
			} else {
				c.Close()
			}
			for _, host := range []string{other, "::1"} {
				if host == "" {
					continue
				}
				if c, err := net.DialTimeout("tcp", net.JoinHostPort(host, cb.Port()), time.Second); err == nil {
					c.Close()
					t.Errorf("the listener accepts connections on %s", host)
				}
			}
			checked = true
		},
		Open: srv.Browser(googletest.BrowserOptions{}),
	})
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !checked {
		t.Fatal("OnURL was not called")
	}
	if other == "" {
		t.Log("no non-loopback IPv4 address on this machine; checked ::1 only")
	}
}

func TestAuthorizeTakesOneCallback(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	r := authorize(t, context.Background(), o, AuthOptions{Open: srv.Browser(googletest.BrowserOptions{Callbacks: 2})})
	if r.err != nil {
		t.Fatal(r.err)
	}
	srv.WaitBrowser()
	v := srv.Visits()
	if len(v) != 2 || v[0].Status != http.StatusOK {
		t.Fatalf("visits = %+v", v)
	}
	if v[1].Err == nil && v[1].Status == http.StatusOK {
		t.Errorf("the second callback was accepted: %+v", v[1])
	}
	if srv.Count("token") != 1 {
		t.Errorf("token calls = %d, want 1", srv.Count("token"))
	}
	// And afterwards nothing listens.
	resp, err := http.Get(v[0].URL)
	if err == nil {
		resp.Body.Close()
		t.Errorf("a callback after Authorize returned got HTTP %d", resp.StatusCode)
	}
}

func TestAuthorizeTimesOut(t *testing.T) {
	if AuthTimeout != 5*time.Minute {
		t.Errorf("AuthTimeout = %s, want 5m", AuthTimeout)
	}
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	r := authorize(t, context.Background(), o, AuthOptions{Timeout: 150 * time.Millisecond, Open: srv.Browser(googletest.BrowserOptions{SkipConsent: true})})
	if !errors.Is(r.err, ErrAuthTimeout) || !strings.Contains(r.err.Error(), "press Connect again") {
		t.Fatalf("err = %v", r.err)
	}
	if r.took < 150*time.Millisecond || r.took > 3*time.Second {
		t.Errorf("took %s", r.took)
	}
	if !refused(t, callbackURL(t, r.authURL)) {
		t.Error("the listener is still open after the timeout")
	}
	if ErrorCode(r.err) != "" {
		t.Errorf("code = %q, want none", ErrorCode(r.err))
	}
}

func TestAuthorizeStopsOnCancel(t *testing.T) {
	_, e := newFake(t)
	o, _ := newTestOAuth(e)
	ctx, cancel := context.WithCancel(context.Background())
	r := authorize(t, ctx, o, AuthOptions{OnURL: func(string) { time.AfterFunc(50*time.Millisecond, cancel) }})
	if !errors.Is(r.err, context.Canceled) {
		t.Fatalf("err = %v", r.err)
	}
	if r.took > 2*time.Second {
		t.Errorf("took %s after cancel", r.took)
	}
	if !refused(t, callbackURL(t, r.authURL)) {
		t.Error("the listener is still open after cancel")
	}
}

func TestAuthorizeDeniedConsent(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	r := authorize(t, context.Background(), o, AuthOptions{Open: srv.Browser(googletest.BrowserOptions{Deny: true})})
	if !errors.Is(r.err, ErrAccessDenied) || !strings.Contains(r.err.Error(), "cancelled") {
		t.Fatalf("err = %v", r.err)
	}
	if srv.Count("token") != 0 {
		t.Error("token endpoint called after a denial")
	}
}

func TestAuthorizeChecksGrantedScopeAndRefreshToken(t *testing.T) {
	t.Run("drive box unticked", func(t *testing.T) {
		srv, e := newFake(t)
		srv.GrantScope = "openid"
		o, _ := newTestOAuth(e)
		r := authorize(t, context.Background(), o, AuthOptions{Open: srv.Browser(googletest.BrowserOptions{})})
		if r.err == nil || !strings.Contains(r.err.Error(), "tick the Google Drive box") {
			t.Errorf("err = %v", r.err)
		}
	})
	t.Run("no refresh token", func(t *testing.T) {
		srv, e := newFake(t)
		srv.OmitRefreshToken = true
		o, _ := newTestOAuth(e)
		r := authorize(t, context.Background(), o, AuthOptions{Open: srv.Browser(googletest.BrowserOptions{})})
		if r.err == nil || !strings.Contains(r.err.Error(), "refresh token") {
			t.Errorf("err = %v", r.err)
		}
	})
	t.Run("full access", func(t *testing.T) {
		srv, e := newFake(t)
		o, _ := newTestOAuth(e)
		r := authorize(t, context.Background(), o, AuthOptions{Scope: Scope(true), Open: srv.Browser(googletest.BrowserOptions{})})
		if r.err != nil || mustQuery(t, r.authURL).Get("scope") != ScopeDrive || !r.tok.HasScope(ScopeDrive) || !r.tok.HasScope(ScopeDriveFile) {
			t.Errorf("err = %v, url %q", r.err, r.authURL)
		}
	})
	t.Run("open error is reported, flow goes on", func(t *testing.T) {
		srv, e := newFake(t)
		o, _ := newTestOAuth(e)
		var openErr error
		browser := srv.Browser(googletest.BrowserOptions{})
		r := authorize(t, context.Background(), o, AuthOptions{
			Open:        func(u string) error { _ = browser(u); return errors.New("no browser") },
			OnOpenError: func(err error) { openErr = err },
		})
		if r.err != nil || openErr == nil {
			t.Errorf("err = %v, openErr = %v", r.err, openErr)
		}
	})
}

func TestParseClientJSON(t *testing.T) {
	good := `{"installed":{"client_id":"` + testClientID + `","project_id":"p","auth_uri":"https://accounts.google.com/o/oauth2/auth","token_uri":"https://oauth2.googleapis.com/token","client_secret":"` + testClientSecret + `","redirect_uris":["http://localhost"]}}`
	c, err := ParseClientJSON([]byte(good))
	if err != nil || c.ID != testClientID || c.Secret != testClientSecret {
		t.Fatalf("good = %+v, %v", c, err)
	}
	for name, in := range map[string]string{
		"not json":      `{"installed":`,
		"web client":    `{"web":{"client_id":"` + testClientID + `","client_secret":"x"}}`,
		"no section":    `{"client_id":"x"}`,
		"no secret":     `{"installed":{"client_id":"` + testClientID + `"}}`,
		"bad client id": `{"installed":{"client_id":"not-a-client","client_secret":"x"}}`,
	} {
		_, err := ParseClientJSON([]byte(in))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), testClientSecret) {
			t.Errorf("%s: error repeats the secret", name)
		}
	}
	if _, err := ParseClientJSON([]byte(`{"web":{}}`)); err == nil || !strings.Contains(err.Error(), "Desktop app") {
		t.Errorf("web client error = %v", err)
	}
}

func TestResolveClient(t *testing.T) {
	ctx := context.Background()
	mem := secrets.NewMemory()
	get := mem.Get
	saveID, saveSecret := buildinfo.GoogleClientID, buildinfo.GoogleClientSecret
	t.Cleanup(func() { buildinfo.GoogleClientID, buildinfo.GoogleClientSecret = saveID, saveSecret })
	buildinfo.GoogleClientID, buildinfo.GoogleClientSecret = "", ""

	if _, _, err := ResolveClient(ctx, "", get); !errors.Is(err, ErrNoClient) {
		t.Errorf("no client: %v", err)
	}
	buildinfo.GoogleClientID, buildinfo.GoogleClientSecret = "built.apps.googleusercontent.com", "built-secret"
	c, src, err := ResolveClient(ctx, "", get)
	if err != nil || src != ClientBuiltIn || c.ID != "built.apps.googleusercontent.com" || c.Secret != "built-secret" {
		t.Errorf("built in = %+v %q %v", c, src, err)
	}
	if _, _, err := ResolveClient(ctx, testClientID, get); err == nil || !strings.Contains(err.Error(), "import client_secret.json again") {
		t.Errorf("imported without secret: %v", err)
	}
	_ = mem.Set(ctx, secrets.GoogleClientSecret, testClientSecret)
	c, src, err = ResolveClient(ctx, testClientID, get)
	if err != nil || src != ClientImported || c.ID != testClientID || c.Secret != testClientSecret {
		t.Errorf("imported = %+v %q %v", c, src, err)
	}
}

func TestRevokeSendsTokenInBody(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	access, refresh := srv.IssueToken(ScopeDriveFile)
	if err := o.Revoke(context.Background(), refresh); err != nil {
		t.Fatal(err)
	}
	calls := srv.RevokeCalls()
	if len(calls) != 1 || calls[0].InQuery || calls[0].Token != refresh {
		t.Errorf("revoke calls = %+v", calls)
	}
	if !srv.Revoked(refresh) || !srv.Revoked(access) {
		t.Error("revoking the refresh token did not revoke the grant")
	}
	// Revoking again: Google says invalid_token.
	err := o.Revoke(context.Background(), refresh)
	var oe *OAuthError
	if !errors.As(err, &oe) || oe.HTTPStatus != http.StatusBadRequest || strings.Contains(err.Error(), refresh) {
		t.Errorf("second revoke = %v", err)
	}
}

func TestOAuthErrorTextHasNoTokens(t *testing.T) {
	const leaked = "ya29.leaked-access-token-123"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":"invalid_request","error_description":"bad token `+leaked+` and `+r.PostForm.Get("refresh_token")+` and `+testClientSecret+`"}`)
	}))
	defer ts.Close()
	o, _ := newTestOAuth(Endpoints{Token: ts.URL, Revoke: ts.URL})
	_, err := o.Refresh(context.Background(), &Token{RefreshToken: "1//my-refresh-token-xyz", AccessToken: "old"})
	if err == nil {
		t.Fatal("no error")
	}
	for _, s := range []string{leaked, "1//my-refresh-token-xyz", testClientSecret} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("error text %q contains %q", err, s)
		}
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("error text %q", err)
	}
	if ErrorCode(err) != "" {
		t.Errorf("code = %q", ErrorCode(err))
	}
}

func TestCallbackHandlerIsSingleUse(t *testing.T) {
	o, _ := newTestOAuth(Endpoints{})
	results := make(chan callback, 2)
	var used atomic.Bool
	const host = "127.0.0.1:4567"
	call := func(target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Host = host
		w := httptest.NewRecorder()
		o.serveCallback(w, r, host, "the-state", &used, results)
		return w
	}
	// Requests that are not a sign-in answer do not use up the listener.
	if w := call("/favicon.ico"); w.Code != http.StatusNotFound {
		t.Errorf("favicon: %d", w.Code)
	}
	if w := call("/"); w.Code != http.StatusNotFound {
		t.Errorf("bare /: %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/?state=the-state&code=abc", nil)
	r.Host = "evil.example:4567"
	w := httptest.NewRecorder()
	o.serveCallback(w, r, host, "the-state", &used, results)
	if w.Code != http.StatusBadRequest || used.Load() {
		t.Errorf("wrong Host: %d, used=%v", w.Code, used.Load())
	}

	if w := call("/?state=the-state&code=first"); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("first: %d %v", w.Code, w.Header())
	}
	if w := call("/?state=the-state&code=second"); w.Code != http.StatusConflict {
		t.Errorf("second: %d", w.Code)
	}
	if len(results) != 1 {
		t.Fatalf("%d callbacks delivered, want 1", len(results))
	}
	if cb := <-results; cb.code != "first" || cb.err != nil {
		t.Errorf("delivered %+v", cb)
	}
}

func TestListenerClosedBeforeCodeExchange(t *testing.T) {
	srv, e := newFake(t)
	var stillOpen atomic.Bool
	var checked atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		if cb := form.Get("redirect_uri"); cb != "" {
			checked.Store(true)
			if !refused(t, cb) {
				stillOpen.Store(true)
			}
		}
		req, _ := http.NewRequest(r.Method, srv.TokenURL(), strings.NewReader(string(body)))
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	defer proxy.Close()
	e.Token = proxy.URL
	o, _ := newTestOAuth(e)
	r := authorize(t, context.Background(), o, AuthOptions{Open: srv.Browser(googletest.BrowserOptions{})})
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !checked.Load() || stillOpen.Load() {
		t.Errorf("checked=%v; the listener was open during the code exchange=%v", checked.Load(), stillOpen.Load())
	}
}
