package secrets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SecretTool stores secrets in the freedesktop Secret Service through
// libsecret's secret-tool, with attributes service=Service and
// account=<secret name>. `secret-tool store` reads the value from stdin.
// On Plasma 6 KWallet serves this API once "Use KWallet for the Secret
// Service interface" is on.
type SecretTool struct {
	Bin     string
	Service string
}

// probeAccount never holds an item, so probing cannot trigger an unlock prompt.
const probeAccount = "__scriptcast_probe__"

func (s *SecretTool) Name() string { return BackendSecretService }
func (s *SecretTool) Describe() string {
	return "the Secret Service (KWallet, GNOME Keyring or KeePassXC)"
}

func (s *SecretTool) attrs(name string) []string {
	return []string{"service", s.Service, "account", name}
}

// Probe checks that a Secret Service answers on the session bus.
// secret-tool exits 1 with no output when an item is missing, and prints an
// error when there is no bus or no Secret Service.
func (s *SecretTool) Probe(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r, err := runTool(ctx, s.Bin, append([]string{"lookup"}, s.attrs(probeAccount)...), nil)
	if err != nil {
		return err
	}
	if (r.code == 0 || r.code == 1) && len(strings.TrimSpace(string(r.stderr))) == 0 {
		return nil
	}
	return errors.New(scrub(r.stderr))
}

func (s *SecretTool) Get(ctx context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := runTool(ctx, s.Bin, append([]string{"lookup"}, s.attrs(name)...), nil)
	if err != nil {
		return "", fmt.Errorf("Secret Service: %w", err)
	}
	noStderr := len(strings.TrimSpace(string(r.stderr))) == 0
	switch {
	case r.code == 0 && len(r.stdout) > 0:
		// secret-tool adds a newline only when stdout is a terminal; strip one just in case.
		return strings.TrimSuffix(string(r.stdout), "\n"), nil
	case (r.code == 0 || r.code == 1) && noStderr:
		return "", ErrNotFound
	}
	return "", fmt.Errorf("Secret Service could not read %s: %s", name, scrub(r.stderr))
}

func (s *SecretTool) Set(ctx context.Context, name, value string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	args := append([]string{"store", "--label=Scriptcast " + name}, s.attrs(name)...)
	r, err := runTool(ctx, s.Bin, args, []byte(value))
	if err != nil {
		return fmt.Errorf("Secret Service: %w", err)
	}
	if r.code != 0 {
		return fmt.Errorf("Secret Service could not save %s: %s", name, scrub(r.stderr, value))
	}
	got, err := s.Get(ctx, name)
	if err != nil {
		return fmt.Errorf("Secret Service did not keep %s: %w", name, err)
	}
	if got != value {
		return fmt.Errorf("Secret Service did not keep %s: the value read back differs", name)
	}
	return nil
}

func (s *SecretTool) Delete(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := runTool(ctx, s.Bin, append([]string{"clear"}, s.attrs(name)...), nil)
	if err != nil {
		return fmt.Errorf("Secret Service: %w", err)
	}
	// Clearing a missing item is not an error; only a reported failure is.
	if r.code != 0 && len(strings.TrimSpace(string(r.stderr))) > 0 {
		return fmt.Errorf("Secret Service could not delete %s: %s", name, scrub(r.stderr))
	}
	return nil
}
