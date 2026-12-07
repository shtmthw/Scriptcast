package secrets

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testService = "Scriptcast-test"

func TestNamesMatchPlan(t *testing.T) {
	want := []string{"elevenlabs_api_key", "google_client_secret", "google_token", "whatsapp_token", "smtp_password"}
	if got := Names(); !slices.Equal(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
	}
	if Valid("nope") || !Valid("google_token") {
		t.Error("Valid is wrong")
	}
	if got := EnvVar("elevenlabs_api_key"); got != "SCRIPTCAST_SECRET_ELEVENLABS_API_KEY" {
		t.Errorf("EnvVar = %s", got)
	}
}

func TestStoreEnvOverrideIsReadOnly(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory()
	env := map[string]string{"SCRIPTCAST_SECRET_ELEVENLABS_API_KEY": " from-env-123 \n"}
	s := &Store{Backend: mem, LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }}

	if v, err := s.Get(ctx, ElevenLabsAPIKey); err != nil || v != "from-env-123" {
		t.Fatalf("Get = %q, %v", v, err)
	}
	if src, _ := s.Source(ctx, ElevenLabsAPIKey); src != SourceEnv {
		t.Errorf("Source = %q, want env", src)
	}
	if !s.EnvOverride(ElevenLabsAPIKey) || s.EnvOverride(GoogleToken) {
		t.Error("EnvOverride is wrong")
	}
	if err := s.Set(ctx, ElevenLabsAPIKey, "stored-456"); err != nil {
		t.Fatal(err)
	}
	if v, _ := mem.Get(ctx, ElevenLabsAPIKey); v != "stored-456" {
		t.Errorf("backend = %q; Set must still write the backend", v)
	}
	if v, _ := s.Get(ctx, ElevenLabsAPIKey); v != "from-env-123" {
		t.Errorf("env no longer wins: %q", v)
	}
	if src, _ := s.Source(ctx, GoogleToken); src != "" {
		t.Errorf("unset secret has source %q", src)
	}
	if _, err := s.Get(ctx, GoogleToken); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get unset = %v, want ErrNotFound", err)
	}
}

func TestStoreValidatesInput(t *testing.T) {
	ctx := context.Background()
	s := &Store{Backend: NewMemory()}
	for name, err := range map[string]error{
		"unknown name": s.Set(ctx, "api_key", "value-1"),
		"empty value":  s.Set(ctx, SMTPPassword, ""),
		"NUL in value": s.Set(ctx, SMTPPassword, "a\x00b"),
		"too long":     s.Set(ctx, SMTPPassword, strings.Repeat("x", MaxValueLen+1)),
		"get unknown":  func() error { _, err := s.Get(ctx, "api_key"); return err }(),
		"del unknown":  s.Delete(ctx, "api_key"),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestFileBackend(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "scriptcast")
	f := &File{Path: filepath.Join(dir, "secrets.json")}

	if _, err := f.Get(ctx, SMTPPassword); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get before any write = %v", err)
	}
	if err := f.Delete(ctx, SMTPPassword); err != nil {
		t.Fatalf("Delete of a missing secret = %v", err)
	}
	roundTrip(t, f)
	if err := f.Set(ctx, GoogleToken, `{"refresh_token":"r"}`); err != nil {
		t.Fatal(err)
	}
	if err := f.Set(ctx, SMTPPassword, "pw-1234"); err != nil {
		t.Fatal(err)
	}
	if err := f.Delete(ctx, SMTPPassword); err != nil {
		t.Fatal(err)
	}
	if v, err := f.Get(ctx, GoogleToken); err != nil || v != `{"refresh_token":"r"}` {
		t.Errorf("other secret lost: %q %v", v, err)
	}
	assertMode(t, f.Path, 0o600)
	assertMode(t, dir, 0o700)
}

func TestKeychainRoundTrip(t *testing.T) {
	dir := fakeTools(t)
	k := &Keychain{Bin: filepath.Join(dir, "security"), Service: testService}
	roundTrip(t, k)

	// The value goes to `security -i` on stdin, base64-encoded, with -U so a
	// second write updates the item instead of failing.
	calls := readCalls(t, dir)
	var sawWrite bool
	for _, c := range calls {
		if c.Tool == "security" && slices.Equal(c.Args, []string{"-i"}) {
			sawWrite = true
			if !strings.HasPrefix(c.Stdin, "add-generic-password -U -s "+testService+" -a ") {
				t.Errorf("unexpected stdin command: %q", c.Stdin)
			}
		}
	}
	if !sawWrite {
		t.Error("no `security -i` call recorded")
	}
}

func TestKeychainDetectsLostWrite(t *testing.T) {
	dir := fakeTools(t)
	setMarker(t, dir, "drop-writes")
	k := &Keychain{Bin: filepath.Join(dir, "security"), Service: testService}
	err := k.Set(context.Background(), ElevenLabsAPIKey, "sk-lost-write-123")
	if err == nil {
		t.Fatal("Set succeeded although the keychain kept nothing")
	}
	if strings.Contains(err.Error(), "sk-lost-write-123") {
		t.Errorf("error leaks the value: %v", err)
	}
}

func TestKeychainSourceDoesNotReadThePassword(t *testing.T) {
	ctx := context.Background()
	dir := fakeTools(t)
	k := &Keychain{Bin: filepath.Join(dir, "security"), Service: testService}
	if err := k.Set(ctx, WhatsAppToken, "wa-token-123"); err != nil {
		t.Fatal(err)
	}
	s := &Store{Backend: k, LookupEnv: noEnv}
	before := len(readCalls(t, dir))
	if src, err := s.Source(ctx, WhatsAppToken); err != nil || src != BackendKeychain {
		t.Fatalf("Source = %q, %v", src, err)
	}
	if src, err := s.Source(ctx, SMTPPassword); err != nil || src != "" {
		t.Fatalf("Source of unset = %q, %v", src, err)
	}
	for _, c := range readCalls(t, dir)[before:] {
		if slices.Contains(c.Args, "-w") || slices.Contains(c.Args, "-g") {
			t.Errorf("status check decrypted the item: %v", c.Args)
		}
	}
}

func TestSecretToolRoundTrip(t *testing.T) {
	dir := fakeTools(t)
	roundTrip(t, &SecretTool{Bin: filepath.Join(dir, "secret-tool"), Service: testService})

	for _, c := range readCalls(t, dir) {
		if len(c.Args) > 0 && c.Args[0] == "store" {
			want := []string{"store", "--label=Scriptcast " + ElevenLabsAPIKey, "service", testService, "account", ElevenLabsAPIKey}
			if !slices.Equal(c.Args, want) {
				t.Errorf("store args = %q, want %q", c.Args, want)
			}
			return
		}
	}
	t.Error("no store call recorded")
}

// The Phase 1 "ps never shows a secret" check: every child process the
// backends start is recorded, and neither its argv (what ps prints) nor its
// environment may contain the secret, its base64 form or any
// SCRIPTCAST_SECRET_* override.
func TestNoSecretInChildArgvOrEnv(t *testing.T) {
	const envSecret = "env-override-secret-999"
	t.Setenv("SCRIPTCAST_SECRET_WHATSAPP_TOKEN", envSecret)
	t.Setenv("scriptcast_secret_smtp_password", envSecret) // lower case must not slip through either
	const value = "sk_ps_check_7f3a9c1e"
	b64 := base64.StdEncoding.EncodeToString([]byte(value))

	for _, tool := range []string{"security", "secret-tool"} {
		t.Run(tool, func(t *testing.T) {
			ctx := context.Background()
			dir := fakeTools(t)
			var b Backend = &Keychain{Bin: filepath.Join(dir, tool), Service: testService}
			if tool == "secret-tool" {
				b = &SecretTool{Bin: filepath.Join(dir, tool), Service: testService}
			}
			s := &Store{Backend: b}
			if err := s.Set(ctx, ElevenLabsAPIKey, value); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Get(ctx, ElevenLabsAPIKey); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Source(ctx, ElevenLabsAPIKey); err != nil {
				t.Fatal(err)
			}
			if err := s.Delete(ctx, ElevenLabsAPIKey); err != nil {
				t.Fatal(err)
			}

			calls := readCalls(t, dir)
			if len(calls) < 4 {
				t.Fatalf("only %d child processes recorded", len(calls))
			}
			var onStdin bool
			for _, c := range calls {
				for _, a := range c.Args {
					for _, leak := range []string{value, b64, envSecret} {
						if strings.Contains(a, leak) {
							t.Errorf("argv of %s %v contains a secret", c.Tool, c.Args)
						}
					}
				}
				for _, kv := range c.Env {
					if strings.HasPrefix(strings.ToUpper(kv), EnvPrefix) || strings.Contains(kv, value) || strings.Contains(kv, envSecret) {
						t.Errorf("child env of %s %v contains %q", c.Tool, c.Args, kv)
					}
				}
				if strings.Contains(c.Stdin, value) || strings.Contains(c.Stdin, b64) {
					onStdin = true
				}
			}
			if !onStdin {
				t.Error("the value never reached a child's stdin")
			}
		})
	}
}

func TestToolErrorsAreRedacted(t *testing.T) {
	const value = "sk_redact_me_4242"
	b64 := base64.StdEncoding.EncodeToString([]byte(value))
	for _, tool := range []string{"security", "secret-tool"} {
		t.Run(tool, func(t *testing.T) {
			dir := fakeTools(t)
			setMarker(t, dir, "fail-echo")
			var b Backend = &Keychain{Bin: filepath.Join(dir, tool), Service: testService}
			if tool == "secret-tool" {
				b = &SecretTool{Bin: filepath.Join(dir, tool), Service: testService}
			}
			err := b.Set(context.Background(), SMTPPassword, value)
			if err == nil {
				t.Fatal("Set succeeded")
			}
			if strings.Contains(err.Error(), value) || strings.Contains(err.Error(), b64) {
				t.Errorf("error leaks the secret: %v", err)
			}
		})
	}
}

func TestOpenDarwinUsesKeychain(t *testing.T) {
	s, err := Open(context.Background(), Options{GOOS: "darwin", FallbackDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	k, ok := s.Backend.(*Keychain)
	if !ok || k.Bin != "/usr/bin/security" || k.Service != "Scriptcast" || s.Warning != "" {
		t.Errorf("got %#v warning=%q", s.Backend, s.Warning)
	}
}

func TestOpenLinuxUsesSecretService(t *testing.T) {
	dir := fakeTools(t)
	s, err := Open(context.Background(), Options{GOOS: "linux", FallbackDir: t.TempDir(), SecretToolBin: filepath.Join(dir, "secret-tool")})
	if err != nil {
		t.Fatal(err)
	}
	if s.Backend.Name() != BackendSecretService || s.Warning != "" {
		t.Errorf("backend = %s, warning = %q", s.Backend.Name(), s.Warning)
	}
	// The probe looks up an item that never exists, so it cannot trigger an unlock prompt.
	calls := readCalls(t, dir)
	if len(calls) != 1 || calls[0].Args[0] != "lookup" {
		t.Errorf("probe calls = %+v", calls)
	}
}

func TestOpenFallsBackToFileWithWarning(t *testing.T) {
	noService := fakeTools(t)
	setMarker(t, noService, "no-service")
	for name, bin := range map[string]string{
		"no Secret Service":  filepath.Join(noService, "secret-tool"),
		"secret-tool absent": filepath.Join(t.TempDir(), "secret-tool"),
	} {
		t.Run(name, func(t *testing.T) {
			fallback := t.TempDir()
			s, err := Open(context.Background(), Options{GOOS: "linux", FallbackDir: fallback, SecretToolBin: bin})
			if err != nil {
				t.Fatal(err)
			}
			f, ok := s.Backend.(*File)
			if !ok {
				t.Fatalf("backend = %T, want *File", s.Backend)
			}
			if f.Path != filepath.Join(fallback, "secrets.json") {
				t.Errorf("path = %s", f.Path)
			}
			if s.Warning != "No Secret Service found; secrets are in a 0600 file" {
				t.Errorf("warning = %q", s.Warning)
			}
			if !strings.Contains(s.Detail, "KWallet") {
				t.Errorf("detail lacks the KWallet hint: %q", s.Detail)
			}
		})
	}
}

func TestOpenNeedsFallbackDir(t *testing.T) {
	if _, err := Open(context.Background(), Options{GOOS: "linux"}); err == nil {
		t.Error("Open without FallbackDir succeeded")
	}
}

func TestChildEnvDropsOverrides(t *testing.T) {
	got := childEnv([]string{"PATH=/bin", "SCRIPTCAST_SECRET_X=1", "Scriptcast_Secret_y=2", "SCRIPTCAST_REPO=a/b"})
	if !slices.Equal(got, []string{"PATH=/bin", "SCRIPTCAST_REPO=a/b"}) {
		t.Errorf("childEnv = %v", got)
	}
}

// roundTrip writes, reads, overwrites and deletes awkward values through b.
func roundTrip(t *testing.T, b Backend) {
	t.Helper()
	ctx := context.Background()
	values := []string{
		"sk_0123456789abcdef0123456789abcdef",
		`with spaces "double" 'single' $(echo nope) ; | & \ backslash`,
		"ünïcødé ✓ বাংলা हिन्दी",
		"-w looks like a flag",
		`{"access_token":"ya29.a0","refresh_token":"1//0g","expiry":"2026-12-08T10:00:00Z"}`,
		"multi\nline\tvalue",
		strings.Repeat("long", 600),
	}
	for _, v := range values {
		if err := b.Set(ctx, ElevenLabsAPIKey, v); err != nil {
			t.Fatalf("Set(%.20q): %v", v, err)
		}
		got, err := b.Get(ctx, ElevenLabsAPIKey)
		if err != nil {
			t.Fatalf("Get after Set(%.20q): %v", v, err)
		}
		if got != v {
			t.Fatalf("round trip changed the value:\n got %q\nwant %q", got, v)
		}
	}
	if err := b.Delete(ctx, ElevenLabsAPIKey); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Get(ctx, ElevenLabsAPIKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := b.Delete(ctx, ElevenLabsAPIKey); err != nil {
		t.Fatalf("second Delete = %v, want nil", err)
	}
}

func noEnv(string) (string, bool) { return "", false }

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}
