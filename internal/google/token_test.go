package google

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

func memStore() (*secrets.Store, *secrets.Memory) {
	mem := secrets.NewMemory()
	return &secrets.Store{Backend: mem, LookupEnv: func(string) (string, bool) { return "", false }}, mem
}

// connected stores a token the fake issued, expiring at expiry.
func connected(t *testing.T, srv *googletest.Server, store *secrets.Store, scope string, expiry time.Time) *Token {
	t.Helper()
	access, refresh := srv.IssueToken(scope)
	tok := &Token{AccessToken: access, RefreshToken: refresh, TokenType: "Bearer", Expiry: expiry, Scope: scope, ClientID: testClientID}
	if err := store.Set(context.Background(), secrets.GoogleToken, tok.JSON()); err != nil {
		t.Fatal(err)
	}
	return tok
}

func storedToken(t *testing.T, mem *secrets.Memory) *Token {
	t.Helper()
	raw, err := mem.Get(context.Background(), secrets.GoogleToken)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ParseToken(raw)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestTokenSourceNotConnected(t *testing.T) {
	_, e := newFake(t)
	o, _ := newTestOAuth(e)
	store, _ := memStore()
	_, err := NewTokenSource(o, store).AccessToken(context.Background())
	if ErrorCode(err) != events.CodeGoogleNotConnected || !errors.Is(err, ErrNotConnected) {
		t.Errorf("err = %v (code %q)", err, ErrorCode(err))
	}
}

func TestTokenSourceRefreshesBeforeExpiry(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	store, mem := memStore()
	old := connected(t, srv, store, ScopeDriveFile, time.Now().Add(time.Minute)) // inside the 2-minute leeway
	ts := NewTokenSource(o, store)
	got, err := ts.AccessToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got == old.AccessToken || srv.Count("token") != 1 {
		t.Fatalf("no refresh: token %q, %d token calls", got, srv.Count("token"))
	}
	saved := storedToken(t, mem)
	if saved.AccessToken != got || saved.RefreshToken != old.RefreshToken || saved.Scope != ScopeDriveFile || saved.ClientID != testClientID {
		t.Errorf("saved = %+v", saved)
	}
	if d := time.Until(saved.Expiry); d < 59*time.Minute {
		t.Errorf("new expiry in %s", d)
	}
	// Fresh now: no second refresh.
	if again, _ := ts.AccessToken(context.Background()); again != got || srv.Count("token") != 1 {
		t.Errorf("refreshed again: %d token calls", srv.Count("token"))
	}
	// A fresh token is used as is.
	ts2 := NewTokenSource(o, store)
	if tok, _ := ts2.AccessToken(context.Background()); tok != got || srv.Count("token") != 1 {
		t.Error("a fresh stored token was refreshed")
	}
}

func TestTokenSourceInvalidGrantGivesReauthAndKeepsToken(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	store, mem := memStore()
	connected(t, srv, store, ScopeDriveFile, time.Now().Add(-time.Hour))
	before, _ := mem.Get(context.Background(), secrets.GoogleToken)
	srv.RevokeAll()
	_, err := NewTokenSource(o, store).AccessToken(context.Background())
	if ErrorCode(err) != events.CodeGoogleReauth || err.Error() != ReauthMessage {
		t.Fatalf("err = %v (code %q)", err, ErrorCode(err))
	}
	var oe *OAuthError
	if !errors.As(err, &oe) || oe.ErrorCode != "invalid_grant" {
		t.Errorf("cause = %v", errors.Unwrap(err))
	}
	if after, _ := mem.Get(context.Background(), secrets.GoogleToken); after != before {
		t.Error("the stored token changed after invalid_grant")
	}
	if srv.Count("token") != 1 {
		t.Errorf("invalid_grant was retried: %d token calls", srv.Count("token"))
	}
}

func TestTokenSourceUnusableStoredToken(t *testing.T) {
	_, e := newFake(t)
	o, _ := newTestOAuth(e)
	for name, raw := range map[string]string{
		"not json":     "{",
		"empty":        "{}",
		"other client": (&Token{AccessToken: "a", RefreshToken: "r", ClientID: "other.apps.googleusercontent.com", Expiry: time.Now().Add(time.Hour)}).JSON(),
	} {
		store, _ := memStore()
		_ = store.Set(context.Background(), secrets.GoogleToken, raw)
		_, err := NewTokenSource(o, store).AccessToken(context.Background())
		if ErrorCode(err) != events.CodeGoogleReauth {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestRefreshRetriesServerErrorsOnly(t *testing.T) {
	srv, e := newFake(t)
	o, sl := newTestOAuth(e)
	store, _ := memStore()
	connected(t, srv, store, ScopeDriveFile, time.Now().Add(-time.Minute))
	srv.Fail("token", googletest.Failure{Status: 503}, googletest.Failure{Status: 500})
	if _, err := NewTokenSource(o, store).AccessToken(context.Background()); err != nil {
		t.Fatal(err)
	}
	if srv.Count("token") != 3 || len(sl.all()) != 2 || sl.all()[0] != time.Second || sl.all()[1] != 2*time.Second {
		t.Errorf("token calls %d, sleeps %v", srv.Count("token"), sl.all())
	}
}

func TestDrive401RefreshesOnce(t *testing.T) {
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	store, mem := memStore()
	old := connected(t, srv, store, ScopeDriveFile, time.Now().Add(time.Hour))
	srv.ExpireAccessTokens() // Drive rejects a token the expiry says is fine
	d := NewDrive(e, NewTokenSource(o, store))
	u, err := d.About(context.Background())
	if err != nil || u.EmailAddress != srv.UserEmail {
		t.Fatalf("about = %+v, %v", u, err)
	}
	if srv.Count("token") != 1 || storedToken(t, mem).AccessToken == old.AccessToken {
		t.Error("401 did not refresh and save the token")
	}

	// Revoked: the refresh after the 401 gives google_reauth.
	srv.RevokeAll()
	d = NewDrive(e, NewTokenSource(o, store))
	_, err = d.About(context.Background())
	if ErrorCode(err) != events.CodeGoogleReauth || err.Error() != ReauthMessage {
		t.Errorf("revoked: %v", err)
	}
}

func TestTokenJSONRoundTrip(t *testing.T) {
	in := &Token{AccessToken: "ya29.a", RefreshToken: "1//r", TokenType: "Bearer", Expiry: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC), Scope: ScopeDriveFile, ClientID: testClientID}
	js := in.JSON()
	for _, k := range []string{`"access_token"`, `"refresh_token"`, `"expiry":"2026-12-08T10:00:00Z"`, `"scope"`, `"client_id"`} {
		if !strings.Contains(js, k) {
			t.Errorf("JSON %s lacks %s", js, k)
		}
	}
	out, err := ParseToken(js)
	if err != nil || *out != *in {
		t.Errorf("round trip = %+v, %v", out, err)
	}
	if len(js) > 2000 {
		t.Errorf("token JSON is %d bytes; the Keychain line holds 4000", len(js))
	}
}
