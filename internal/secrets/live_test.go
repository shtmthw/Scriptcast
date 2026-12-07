package secrets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveBackend round-trips secrets through the real macOS Keychain or
// Secret Service (KWallet, GNOME Keyring). It is skipped unless
// SCRIPTCAST_LIVE_SECRETS=1, and it uses the service name "Scriptcast-test"
// so it never touches the app's real items.
//
//	SCRIPTCAST_LIVE_SECRETS=1 go test ./internal/secrets -run TestLiveBackend -v
func TestLiveBackend(t *testing.T) {
	if os.Getenv("SCRIPTCAST_LIVE_SECRETS") != "1" {
		t.Skip("set SCRIPTCAST_LIVE_SECRETS=1 to use the real Keychain or Secret Service")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	s, err := Open(ctx, Options{Service: testService, FallbackDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if s.Backend.Name() == BackendFile {
		t.Fatalf("no Secret Service: %s", s.Detail)
	}
	t.Logf("backend: %s", s.Backend.Describe())

	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	nonce := hex.EncodeToString(raw)
	values := []string{
		"live-" + nonce,
		`live "quoted" 'single' ünïcødé ✓ ` + nonce,
		// About the size of a Google token JSON.
		`{"access_token":"ya29.` + strings.Repeat("a", 220) + `","refresh_token":"1//` + strings.Repeat("r", 100) + `","expiry":"` + nonce + `"}`,
	}
	t.Cleanup(func() { _ = s.Backend.Delete(context.Background(), ElevenLabsAPIKey) })
	for _, v := range values {
		if err := s.Backend.Set(ctx, ElevenLabsAPIKey, v); err != nil {
			t.Fatalf("Set: %v", err)
		}
		got, err := s.Backend.Get(ctx, ElevenLabsAPIKey)
		if err != nil || got != v {
			t.Fatalf("Get = %q, %v; want %q", got, err, v)
		}
	}
	if err := s.Backend.Delete(ctx, ElevenLabsAPIKey); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Backend.Get(ctx, ElevenLabsAPIKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
}
