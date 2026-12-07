// Package secrets keeps API keys, tokens and passwords in the OS keychain:
// the macOS login Keychain via /usr/bin/security, the Secret Service
// (KWallet, GNOME Keyring, KeePassXC) via secret-tool on Linux, or a 0600
// file when no Secret Service exists. SCRIPTCAST_SECRET_<NAME> environment
// variables override stored values, read-only, for headless use.
//
// Secret values reach helper processes only on stdin. They are never put in
// argv (visible in ps), and helpers get an environment with every
// SCRIPTCAST_SECRET_* variable removed.
package secrets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Secret names.
const (
	ElevenLabsAPIKey   = "elevenlabs_api_key"
	GoogleClientSecret = "google_client_secret"
	GoogleToken        = "google_token"
	WhatsAppToken      = "whatsapp_token"
	SMTPPassword       = "smtp_password"
)

var names = []string{ElevenLabsAPIKey, GoogleClientSecret, GoogleToken, WhatsAppToken, SMTPPassword}

// Names returns every secret name in display order.
func Names() []string { return slices.Clone(names) }

// Valid reports whether name is a known secret.
func Valid(name string) bool { return slices.Contains(names, name) }

// EnvPrefix starts every environment override.
const EnvPrefix = "SCRIPTCAST_SECRET_"

// EnvVar returns the override variable for name, e.g. SCRIPTCAST_SECRET_ELEVENLABS_API_KEY.
func EnvVar(name string) string { return EnvPrefix + strings.ToUpper(name) }

// MaxValueLen bounds a secret value in bytes.
const MaxValueLen = 64 << 10

// DefaultService is the Keychain service and Secret Service "service" attribute.
const DefaultService = "Scriptcast"

// Backend names, also reported by `scriptcast status`.
const (
	BackendKeychain      = "keychain"
	BackendSecretService = "secret-service"
	BackendFile          = "file"
	BackendMemory        = "memory"
	// SourceEnv is the Source of a value that comes from an environment override.
	SourceEnv = "env"
)

// FallbackWarning is shown whenever secrets live in the plaintext file.
const FallbackWarning = "No Secret Service found; secrets are in a 0600 file"

// ErrNotFound means the secret is not stored.
var ErrNotFound = errors.New("secret not set")

// Backend is one place secrets are kept. Get returns ErrNotFound for a
// missing secret; Delete of a missing secret succeeds.
type Backend interface {
	Name() string
	Describe() string
	Get(ctx context.Context, name string) (string, error)
	Set(ctx context.Context, name, value string) error
	Delete(ctx context.Context, name string) error
}

// haser is implemented by backends that can check for a secret without
// decrypting it (so `status` never triggers a Keychain access prompt).
type haser interface {
	Has(ctx context.Context, name string) (bool, error)
}

// Store adds name checks and environment overrides to a Backend.
type Store struct {
	Backend Backend
	// Warning is FallbackWarning when the plaintext file is in use; Detail says why.
	Warning string
	Detail  string
	// LookupEnv defaults to os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

func errUnknownName() error {
	return fmt.Errorf("unknown secret name (known: %s)", strings.Join(names, ", "))
}

func (s *Store) env(name string) (string, bool) {
	look := s.LookupEnv
	if look == nil {
		look = os.LookupEnv
	}
	v, ok := look(EnvVar(name))
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

// EnvOverride reports whether an environment variable overrides name.
func (s *Store) EnvOverride(name string) bool {
	_, ok := s.env(name)
	return ok
}

// Get returns the environment override if set, else the stored value.
func (s *Store) Get(ctx context.Context, name string) (string, error) {
	if !Valid(name) {
		return "", errUnknownName()
	}
	if v, ok := s.env(name); ok {
		return v, nil
	}
	return s.Backend.Get(ctx, name)
}

// Source reports where name's value comes from: SourceEnv, the backend's
// Name, or "" when it is not set. It does not return the value.
func (s *Store) Source(ctx context.Context, name string) (string, error) {
	if !Valid(name) {
		return "", errUnknownName()
	}
	if s.EnvOverride(name) {
		return SourceEnv, nil
	}
	var found bool
	if h, ok := s.Backend.(haser); ok {
		var err error
		if found, err = h.Has(ctx, name); err != nil {
			return "", err
		}
	} else {
		_, err := s.Backend.Get(ctx, name)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return "", err
		}
		found = err == nil
	}
	if !found {
		return "", nil
	}
	return s.Backend.Name(), nil
}

// Set stores value in the backend. An environment override, if any, still wins on Get.
func (s *Store) Set(ctx context.Context, name, value string) error {
	switch {
	case !Valid(name):
		return errUnknownName()
	case value == "":
		return errors.New("the value is empty")
	case len(value) > MaxValueLen:
		return fmt.Errorf("the value is longer than %d bytes", MaxValueLen)
	case strings.ContainsRune(value, 0):
		return errors.New("the value contains a NUL byte")
	}
	return s.Backend.Set(ctx, name, value)
}

// Delete removes name from the backend. It does not touch environment overrides.
func (s *Store) Delete(ctx context.Context, name string) error {
	if !Valid(name) {
		return errUnknownName()
	}
	return s.Backend.Delete(ctx, name)
}

// Options controls Open. Zero values pick the real system.
type Options struct {
	GOOS          string // default runtime.GOOS
	Service       string // default DefaultService
	FallbackDir   string // required: where secrets.json goes without a Secret Service
	SecurityBin   string // default /usr/bin/security
	SecretToolBin string // default: secret-tool on PATH
	ProbeTimeout  time.Duration
	LookupEnv     func(string) (string, bool)
}

const kwalletHint = `On KDE Plasma, turn on "Use KWallet for the Secret Service interface" in System Settings; GNOME Keyring or KeePassXC also work.`

// Open picks the backend: the Keychain on macOS; elsewhere the Secret Service
// if secret-tool is installed and a Secret Service answers, else the 0600
// file in FallbackDir with Store.Warning set.
func Open(ctx context.Context, o Options) (*Store, error) {
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.Service == "" {
		o.Service = DefaultService
	}
	if o.SecurityBin == "" {
		o.SecurityBin = "/usr/bin/security"
	}
	if o.ProbeTimeout == 0 {
		o.ProbeTimeout = 10 * time.Second
	}
	if o.GOOS == "darwin" {
		return &Store{Backend: &Keychain{Bin: o.SecurityBin, Service: o.Service}, LookupEnv: o.LookupEnv}, nil
	}
	if o.FallbackDir == "" {
		return nil, errors.New("secrets: no fallback directory")
	}
	fallback := func(why string) (*Store, error) {
		return &Store{
			Backend:   &File{Path: filepath.Join(o.FallbackDir, "secrets.json")},
			Warning:   FallbackWarning,
			Detail:    why + ". " + kwalletHint,
			LookupEnv: o.LookupEnv,
		}, nil
	}
	bin := o.SecretToolBin
	if bin == "" {
		p, err := exec.LookPath("secret-tool")
		if err != nil {
			return fallback("secret-tool is not installed (it comes with libsecret)")
		}
		bin = p
	}
	st := &SecretTool{Bin: bin, Service: o.Service}
	if err := st.Probe(ctx, o.ProbeTimeout); err != nil {
		return fallback("the Secret Service is not available: " + err.Error())
	}
	return &Store{Backend: st, LookupEnv: o.LookupEnv}, nil
}
