package google

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Token is the google_token secret: the OAuth tokens as JSON.
type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Expiry       time.Time `json:"expiry"`
	Scope        string    `json:"scope,omitempty"` // space-separated, as granted
	// ClientID is the OAuth client the tokens belong to; a refresh token
	// works only with the client that obtained it.
	ClientID string `json:"client_id,omitempty"`
}

// ParseToken reads a stored google_token.
func ParseToken(s string) (*Token, error) {
	var t Token
	if err := json.Unmarshal([]byte(s), &t); err != nil {
		return nil, errors.New("the stored Google token is not valid JSON")
	}
	if t.AccessToken == "" && t.RefreshToken == "" {
		return nil, errors.New("the stored Google token holds no tokens")
	}
	return &t, nil
}

// JSON returns the token as stored in the keychain.
func (t *Token) JSON() string {
	b, _ := json.Marshal(t)
	return string(b)
}

// HasScope reports whether scope was granted. Full Drive access also
// covers drive.file.
func (t *Token) HasScope(scope string) bool {
	granted := strings.Fields(t.Scope)
	return slices.Contains(granted, scope) || (scope == ScopeDriveFile && slices.Contains(granted, ScopeDrive))
}

// RefreshLeeway is how long before expiry an access token is refreshed.
const RefreshLeeway = 2 * time.Minute

// fresh reports whether the access token is usable at now.
func (t *Token) fresh(now time.Time) bool {
	return t.AccessToken != "" && now.Add(RefreshLeeway).Before(t.Expiry)
}

// TokenStore is where the google_token secret lives (a *secrets.Store).
type TokenStore interface {
	Get(ctx context.Context, name string) (string, error)
	Set(ctx context.Context, name, value string) error
}

// Auth supplies access tokens to the Drive client.
type Auth interface {
	// AccessToken returns a token valid for at least RefreshLeeway.
	AccessToken(ctx context.Context) (string, error)
	// Refresh forces a new access token, after Drive answered 401.
	Refresh(ctx context.Context) (string, error)
}

// TokenSource loads the stored token, refreshes it before it expires and
// saves the refreshed token back. It is safe for concurrent use.
type TokenSource struct {
	OAuth *OAuth
	Store TokenStore
	// Log, when set, receives a line when a refreshed token cannot be saved.
	Log func(string)

	mu  sync.Mutex
	tok *Token
}

// NewTokenSource returns a TokenSource that refreshes through o and keeps
// the token in store.
func NewTokenSource(o *OAuth, store TokenStore) *TokenSource {
	return &TokenSource{OAuth: o, Store: store}
}

// Token returns the current token, refreshed if it is about to expire. No
// stored token gives ErrNotConnected; an unusable one gives google_reauth.
func (ts *TokenSource) Token(ctx context.Context) (*Token, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if err := ts.load(ctx); err != nil {
		return nil, err
	}
	if ts.tok.fresh(ts.OAuth.now()) {
		cp := *ts.tok
		return &cp, nil
	}
	return ts.refresh(ctx)
}

// AccessToken implements Auth.
func (ts *TokenSource) AccessToken(ctx context.Context) (string, error) {
	t, err := ts.Token(ctx)
	if err != nil {
		return "", err
	}
	return t.AccessToken, nil
}

// Refresh implements Auth: it refreshes whatever the expiry says.
func (ts *TokenSource) Refresh(ctx context.Context) (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if err := ts.load(ctx); err != nil {
		return "", err
	}
	t, err := ts.refresh(ctx)
	if err != nil {
		return "", err
	}
	return t.AccessToken, nil
}

func (ts *TokenSource) load(ctx context.Context) error {
	if ts.tok != nil {
		return nil
	}
	raw, err := ts.Store.Get(ctx, secrets.GoogleToken)
	if errors.Is(err, secrets.ErrNotFound) {
		return ErrNotConnected
	}
	if err != nil {
		return &Error{Message: "cannot read google_token from the keychain: " + err.Error(), Err: err}
	}
	tok, err := ParseToken(raw)
	if err != nil {
		return reauth(err)
	}
	ts.OAuth.secret(tok.AccessToken, tok.RefreshToken)
	if tok.ClientID != "" && ts.OAuth.Client.ID != "" && tok.ClientID != ts.OAuth.Client.ID {
		return reauth(errors.New("the stored token belongs to a different OAuth client"))
	}
	ts.tok = tok
	return nil
}

func (ts *TokenSource) refresh(ctx context.Context) (*Token, error) {
	nt, err := ts.OAuth.Refresh(ctx, ts.tok)
	if err != nil {
		// The stored token is kept: every later call gives the same
		// google_reauth until the user reconnects, which replaces it.
		return nil, err
	}
	ts.tok = nt
	if err := ts.Store.Set(ctx, secrets.GoogleToken, nt.JSON()); err != nil && ts.Log != nil {
		ts.Log("Could not save the refreshed Google token (" + err.Error() + "); this run goes on with it")
	}
	cp := *nt
	return &cp, nil
}

// StaticToken is an Auth with one access token and no refresh, for checking
// a token straight after sign-in.
type StaticToken string

func (s StaticToken) AccessToken(context.Context) (string, error) { return string(s), nil }

func (s StaticToken) Refresh(context.Context) (string, error) {
	return "", reauth(errors.New("Google rejected a brand-new access token"))
}
