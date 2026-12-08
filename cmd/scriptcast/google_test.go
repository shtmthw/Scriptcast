package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/google"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Obviously fake OAuth client values.
const (
	cliGoogleClientID     = "000000000000-cliclient.apps.googleusercontent.com"
	cliGoogleClientSecret = "fake-cli-client-secret-0001"
)

// googleHarness points the core at a fake Google.
func googleHarness(t *testing.T) (*harness, *googletest.Server) {
	h := newHarness(t)
	srv := googletest.New(cliGoogleClientID, cliGoogleClientSecret)
	t.Cleanup(func() {
		srv.WaitBrowser()
		srv.Close()
		if v := srv.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	for k, v := range srv.Env() {
		t.Setenv(k, v)
	}
	return h, srv
}

func writeClientJSON(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "client_secret.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func desktopClientJSON() string {
	return `{"installed":{"client_id":"` + cliGoogleClientID + `","project_id":"scriptcast-test","auth_uri":"https://accounts.google.com/o/oauth2/auth","token_uri":"https://oauth2.googleapis.com/token","client_secret":"` + cliGoogleClientSecret + `","redirect_uris":["http://localhost"]}}`
}

// importedClient sets up the client as if client_secret.json had been imported.
func (h *harness) importedClient(fullAccess bool) {
	h.t.Helper()
	cfg := config.Defaults()
	cfg.GoogleClientID = cliGoogleClientID
	cfg.DriveFullAccess = fullAccess
	if err := config.Save(h.configPath(), cfg); err != nil {
		h.t.Fatal(err)
	}
	if err := h.mem.Set(context.Background(), secrets.GoogleClientSecret, cliGoogleClientSecret); err != nil {
		h.t.Fatal(err)
	}
}

// storeToken stores a token pair the fake issued.
func (h *harness) storeToken(srv *googletest.Server) *google.Token {
	h.t.Helper()
	access, refresh := srv.IssueToken(googletest.ScopeDriveFile)
	tok := &google.Token{AccessToken: access, RefreshToken: refresh, TokenType: "Bearer", Expiry: time.Now().Add(time.Hour), Scope: googletest.ScopeDriveFile, ClientID: cliGoogleClientID}
	if err := h.mem.Set(context.Background(), secrets.GoogleToken, tok.JSON()); err != nil {
		h.t.Fatal(err)
	}
	return tok
}

type rawEvent struct {
	Type    string          `json:"type"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
	URL     string          `json:"url"`
	Data    json.RawMessage `json:"data"`
}

func rawEvents(t *testing.T, out string) []rawEvent {
	t.Helper()
	decodeEvents(t, out) // every line is an event
	var evs []rawEvent
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var e rawEvent
		_ = json.Unmarshal([]byte(line), &e)
		evs = append(evs, e)
	}
	return evs
}

func indexOf(evs []rawEvent, typ string) int {
	for i, e := range evs {
		if e.Type == typ {
			return i
		}
	}
	return -1
}

func noSecrets(t *testing.T, text string, vals ...string) {
	t.Helper()
	for _, v := range vals {
		if v != "" && strings.Contains(text, v) {
			t.Errorf("output contains a secret (%.8s…)", v)
		}
	}
}

func TestAuthGoogleImportsClientJSONAndConnects(t *testing.T) {
	h, srv := googleHarness(t)
	h.open = srv.Browser(googletest.BrowserOptions{})
	path := writeClientJSON(t, desktopClientJSON())
	code, out, errOut := h.run("", "auth", "google", "--client-json", path, "--json")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	evs := rawEvents(t, out)
	lastDone(t, decodeEvents(t, out), true)
	ai, ri := indexOf(evs, "auth_url"), indexOf(evs, "result")
	if ai < 0 || ri < ai {
		t.Fatalf("want auth_url before result: %s", out)
	}
	if !strings.HasPrefix(evs[ai].URL, srv.AuthURL()+"?") {
		t.Errorf("auth_url = %q", evs[ai].URL)
	}
	u, _ := url.Parse(evs[ai].URL)
	if u.Query().Get("scope") != googletest.ScopeDriveFile || u.Query().Get("code_challenge_method") != "S256" {
		t.Errorf("auth_url query = %v", u.Query())
	}
	var data map[string]any
	if err := json.Unmarshal(evs[ri].Data, &data); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"connected": true, "email": srv.UserEmail, "name": srv.UserName, "scope": "drive.file", "client": "imported"}
	for k, v := range want {
		if data[k] != v {
			t.Errorf("data[%s] = %v, want %v", k, data[k], v)
		}
	}
	if len(data) != len(want) {
		t.Errorf("data = %v", data)
	}

	// Client ID in the config, secret in the keychain, token stored.
	cfg, _, err := config.Load(h.configPath())
	if err != nil || cfg.GoogleClientID != cliGoogleClientID {
		t.Errorf("config client = %q, %v", cfg.GoogleClientID, err)
	}
	raw, _ := os.ReadFile(h.configPath())
	if strings.Contains(string(raw), cliGoogleClientSecret) {
		t.Error("the client secret is in the config file")
	}
	snap := h.mem.Snapshot()
	if snap[secrets.GoogleClientSecret] != cliGoogleClientSecret {
		t.Error("client secret not stored")
	}
	tok, err := google.ParseToken(snap[secrets.GoogleToken])
	if err != nil || tok.RefreshToken == "" || tok.ClientID != cliGoogleClientID || !tok.HasScope(googletest.ScopeDriveFile) || srv.Revoked(tok.RefreshToken) {
		t.Fatalf("stored token = %+v, %v", tok, err)
	}
	noSecrets(t, out+errOut, cliGoogleClientSecret, tok.AccessToken, tok.RefreshToken)
}

func TestAuthGoogleUsesStoredClientAndFullAccess(t *testing.T) {
	h, srv := googleHarness(t)
	h.importedClient(true)
	h.open = srv.Browser(googletest.BrowserOptions{})
	code, out, errOut := h.run("", "auth", "google", "--json")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	evs := rawEvents(t, out)
	u, _ := url.Parse(evs[indexOf(evs, "auth_url")].URL)
	if u.Query().Get("scope") != googletest.ScopeDrive {
		t.Errorf("scope = %q, want full Drive", u.Query().Get("scope"))
	}
	var data authGoogleData
	resultData(t, out, &data)
	if data.Scope != "drive" || data.Client != "imported" {
		t.Errorf("data = %+v", data)
	}
}

func TestAuthGoogleHumanOutput(t *testing.T) {
	h, srv := googleHarness(t)
	h.importedClient(false)
	h.open = srv.Browser(googletest.BrowserOptions{})
	code, out, errOut := h.run("", "auth", "google")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Connected as "+srv.UserEmail) || !strings.Contains(out, "drive.file") {
		t.Errorf("stdout = %q", out)
	}
	if !strings.Contains(errOut, "Open this link in your browser to continue: "+srv.AuthURL()) {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestAuthGoogleNeedsAClient(t *testing.T) {
	h, _ := googleHarness(t)
	code, out, _ := h.run("", "auth", "google", "--json")
	evs := decodeEvents(t, out)
	if code != 2 || evs[0].Type != "error" || !strings.Contains(evs[0].Message, "--client-json") {
		t.Errorf("exit %d, events %+v", code, evs)
	}
	lastDone(t, evs, false)

	// An imported client whose secret is missing.
	cfg := config.Defaults()
	cfg.GoogleClientID = cliGoogleClientID
	_ = config.Save(h.configPath(), cfg)
	code, out, _ = h.run("", "auth", "google", "--json")
	if evs := decodeEvents(t, out); code != 2 || !strings.Contains(evs[0].Message, "import client_secret.json again") {
		t.Errorf("exit %d, events %+v", code, evs)
	}
}

func TestAuthGoogleRejectsBadClientJSON(t *testing.T) {
	h, _ := googleHarness(t)
	for name, body := range map[string]string{
		"web client": `{"web":{"client_id":"` + cliGoogleClientID + `","client_secret":"` + cliGoogleClientSecret + `"}}`,
		"not json":   `client_secret=` + cliGoogleClientSecret,
	} {
		code, out, errOut := h.run("", "auth", "google", "--client-json", writeClientJSON(t, body), "--json")
		if code != 2 {
			t.Errorf("%s: exit %d", name, code)
		}
		noSecrets(t, out+errOut, cliGoogleClientSecret)
	}
	if code, _, _ := h.run("", "auth", "google", "--client-json", filepath.Join(t.TempDir(), "missing.json")); code != 2 {
		t.Errorf("missing file: exit %d", code)
	}
	if _, err := os.Stat(h.configPath()); err == nil {
		t.Error("a config file was written")
	}
	if len(h.mem.Snapshot()) != 0 {
		t.Errorf("secrets were stored: %v", len(h.mem.Snapshot()))
	}
}

func TestAuthGoogleDeniedKeepsOldToken(t *testing.T) {
	h, srv := googleHarness(t)
	h.importedClient(false)
	old := h.storeToken(srv)
	h.open = srv.Browser(googletest.BrowserOptions{Deny: true})
	code, out, _ := h.run("", "auth", "google", "--json")
	evs := rawEvents(t, out)
	ei := indexOf(evs, "error")
	if code != 1 || ei < 0 || evs[ei].Code != "" || !strings.Contains(evs[ei].Message, "cancelled") {
		t.Errorf("exit %d, events %s", code, out)
	}
	if h.mem.Snapshot()[secrets.GoogleToken] != old.JSON() {
		t.Error("the stored token changed after a failed sign-in")
	}
}

func TestAuthGoogleDoesNotSaveATokenDriveRejects(t *testing.T) {
	h, srv := googleHarness(t)
	h.importedClient(false)
	h.open = srv.Browser(googletest.BrowserOptions{})
	srv.Fail("about.get", googletest.Failure{Status: 400})
	code, out, _ := h.run("", "auth", "google", "--json")
	evs := rawEvents(t, out)
	if ei := indexOf(evs, "error"); code != 1 || ei < 0 || evs[ei].Code != "drive_error" {
		t.Errorf("exit %d, events %s", code, out)
	}
	if _, ok := h.mem.Snapshot()[secrets.GoogleToken]; ok {
		t.Error("a token Drive rejected was saved")
	}
}

func TestAuthGoogleWarnsWhenBrowserWillNotOpen(t *testing.T) {
	h, srv := googleHarness(t)
	h.importedClient(false)
	browser := srv.Browser(googletest.BrowserOptions{})
	h.open = func(u string) error { _ = browser(u); return errors.New("no display") }
	code, out, _ := h.run("", "auth", "google", "--json")
	evs := rawEvents(t, out)
	wi := indexOf(evs, "warning")
	if code != 0 || wi < 0 || !strings.Contains(evs[wi].Message, "open the sign-in link yourself") {
		t.Errorf("exit %d, events %s", code, out)
	}
}

func TestAuthGoogleCancel(t *testing.T) {
	h, _ := googleHarness(t)
	h.importedClient(false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.open = func(string) error { time.AfterFunc(50*time.Millisecond, cancel); return nil }
	start := time.Now()
	code, out, _ := h.runCtx(ctx, "", "auth", "google", "--json")
	evs := decodeEvents(t, out)
	if code != 1 || evs[len(evs)-2].Message != "Cancelled" {
		t.Errorf("exit %d, events %s", code, out)
	}
	lastDone(t, evs, false)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("cancel took %s", took)
	}
}

func TestAuthGoogleLogout(t *testing.T) {
	h, srv := googleHarness(t)
	tok := h.storeToken(srv)
	code, out, errOut := h.run("", "auth", "google", "--logout", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	var data logoutData
	resultData(t, out, &data)
	if data != (logoutData{WasConnected: true, Revoked: true}) {
		t.Errorf("data = %+v", data)
	}
	if !srv.Revoked(tok.RefreshToken) || !srv.Revoked(tok.AccessToken) {
		t.Error("the token was not revoked at Google")
	}
	if calls := srv.RevokeCalls(); len(calls) != 1 || calls[0].InQuery || calls[0].Token != tok.RefreshToken {
		t.Errorf("revoke calls = %+v", calls)
	}
	if _, ok := h.mem.Snapshot()[secrets.GoogleToken]; ok {
		t.Error("google_token still stored")
	}
	noSecrets(t, out+errOut, tok.AccessToken, tok.RefreshToken)

	// Human mode, nothing left to disconnect.
	code, out, _ = h.run("", "auth", "google", "--logout")
	if code != 0 || !strings.Contains(out, "was not connected") {
		t.Errorf("exit %d, %q", code, out)
	}
	code, out, _ = h.run("", "auth", "google", "--logout", "--json")
	resultData(t, out, &data)
	if code != 0 || data != (logoutData{}) {
		t.Errorf("not connected: exit %d, %+v", code, data)
	}
}

func TestAuthGoogleLogoutDeletesEvenIfRevokeFails(t *testing.T) {
	h, _ := googleHarness(t)
	tok := &google.Token{AccessToken: "ya29.unknown-access", RefreshToken: "1//unknown-refresh-token", Expiry: time.Now()}
	_ = h.mem.Set(context.Background(), secrets.GoogleToken, tok.JSON())
	code, out, errOut := h.run("", "auth", "google", "--logout", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	evs := rawEvents(t, out)
	wi := indexOf(evs, "warning")
	if wi < 0 || !strings.Contains(evs[wi].Message, "deleted from this computer anyway") || !strings.Contains(evs[wi].Message, "Could not revoke") {
		t.Errorf("events = %s", out)
	}
	var data logoutData
	resultData(t, out, &data)
	if !data.WasConnected || data.Revoked || data.RevokeError == "" {
		t.Errorf("data = %+v", data)
	}
	if _, ok := h.mem.Snapshot()[secrets.GoogleToken]; ok {
		t.Error("google_token still stored after a failed revoke")
	}
	noSecrets(t, out+errOut, tok.RefreshToken, tok.AccessToken)

	// An unreadable token is deleted too.
	_ = h.mem.Set(context.Background(), secrets.GoogleToken, "not json")
	code, out, _ = h.run("", "auth", "google", "--logout", "--json")
	resultData(t, out, &data)
	if code != 0 || data.Revoked || !strings.Contains(data.RevokeError, "unreadable") {
		t.Errorf("exit %d, %+v", code, data)
	}
	if _, ok := h.mem.Snapshot()[secrets.GoogleToken]; ok {
		t.Error("unreadable google_token still stored")
	}
}

func TestAuthGoogleUsage(t *testing.T) {
	h, _ := googleHarness(t)
	for _, args := range [][]string{
		{"auth"},
		{"auth", "dropbox"},
		{"auth", "google", "extra"},
		{"auth", "google", "--logout", "--client-json", "x.json"},
		{"auth", "google", "--bogus"},
	} {
		code, out, _ := h.run("", append(args, "--json")...)
		if code != 2 {
			t.Errorf("%v: exit %d", args, code)
			continue
		}
		lastDone(t, decodeEvents(t, out), false)
	}
	if code, out, _ := h.run("", "auth", "google", "-h"); code != 0 || !strings.Contains(out, "--logout") {
		t.Errorf("help: %d %q", code, out)
	}
	if _, out, _ := h.run("", "help"); !strings.Contains(out, "scriptcast auth google") || strings.Contains(out, "Not built yet: run, parse, auth") {
		t.Errorf("help lacks auth: %q", out)
	}
}

func TestOpenBrowserPassesOnlyTheURLAndNoSecrets(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("uses /usr/bin/open on macOS")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + dir + "/argv'\nenv > '" + dir + "/env'\n"
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SCRIPTCAST_SECRET_GOOGLE_TOKEN", "env-secret-value-123")
	t.Setenv("scriptcast_secret_elevenlabs_api_key", "lower-case-secret-456")
	const link = "https://accounts.google.com/o/oauth2/v2/auth?client_id=x&state=y"
	if err := openBrowser(context.Background(), link); err != nil {
		t.Fatal(err)
	}
	argv, err := os.ReadFile(filepath.Join(dir, "argv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(argv) != link+"\n" {
		t.Errorf("argv = %q", argv)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	if strings.Contains(string(env), "env-secret-value-123") || strings.Contains(string(env), "lower-case-secret-456") || strings.Contains(strings.ToUpper(string(env)), "SCRIPTCAST_SECRET_") {
		t.Error("the opener's environment carries a secret override")
	}
	for _, bad := range []string{"file:///etc/passwd", "--help", "javascript:alert(1)"} {
		if err := openBrowser(context.Background(), bad); err == nil {
			t.Errorf("opened %q", bad)
		}
	}
}
