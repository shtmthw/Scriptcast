package secrets

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// Keychain stores secrets as generic passwords in the macOS login Keychain
// (service = Service, account = secret name) through /usr/bin/security.
//
// Writes pipe "add-generic-password -U ... -w <base64 value>" into
// `security -i` on stdin, so the value never appears in argv. Base64 keeps
// the line free of quotes and spaces, and makes `find-generic-password -w`
// print it as plain text. Every write is read back to confirm it stuck.
type Keychain struct {
	Bin     string
	Service string
}

// errSecItemNotFound is security's exit status for a missing item.
const errSecItemNotFound = 44

// maxInteractiveLine keeps the `security -i` command line well under 4 KiB.
// The read-back after each write catches any truncation regardless.
const maxInteractiveLine = 4000

func (k *Keychain) Name() string     { return BackendKeychain }
func (k *Keychain) Describe() string { return "the macOS Keychain" }

func (k *Keychain) checkNames(name string) error {
	if strings.ContainsAny(k.Service+name, " \t\r\n\"'\\") || k.Service == "" || name == "" {
		return errors.New("macOS Keychain: bad service or account name")
	}
	return nil
}

func (k *Keychain) Get(ctx context.Context, name string) (string, error) {
	if err := k.checkNames(name); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := runTool(ctx, k.Bin, []string{"find-generic-password", "-s", k.Service, "-a", name, "-w"}, nil)
	if err != nil {
		return "", fmt.Errorf("macOS Keychain: %w", err)
	}
	if r.code == errSecItemNotFound {
		return "", ErrNotFound
	}
	if r.code != 0 {
		// stdout may hold the value; only stderr is reported.
		return "", fmt.Errorf("macOS Keychain could not read %s: %s", name, scrub(r.stderr))
	}
	v, err := base64.StdEncoding.DecodeString(strings.TrimRight(string(r.stdout), "\r\n"))
	if err != nil {
		return "", fmt.Errorf("the macOS Keychain item %s was not written by Scriptcast; set it again", name)
	}
	return string(v), nil
}

// Has checks for the item without -w, so the password is not decrypted.
func (k *Keychain) Has(ctx context.Context, name string) (bool, error) {
	if err := k.checkNames(name); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := runTool(ctx, k.Bin, []string{"find-generic-password", "-s", k.Service, "-a", name}, nil)
	if err != nil {
		return false, fmt.Errorf("macOS Keychain: %w", err)
	}
	switch r.code {
	case 0:
		return true, nil
	case errSecItemNotFound:
		return false, nil
	}
	return false, fmt.Errorf("macOS Keychain could not look up %s: %s", name, scrub(r.stderr))
}

func (k *Keychain) Set(ctx context.Context, name, value string) error {
	if err := k.checkNames(name); err != nil {
		return err
	}
	enc := base64.StdEncoding.EncodeToString([]byte(value))
	line := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", k.Service, name, enc)
	if len(line) > maxInteractiveLine {
		return fmt.Errorf("macOS Keychain: the value for %s is too long", name)
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	// `security -i` exits 0 even when a command fails, so success is judged
	// by reading the value back.
	r, err := runTool(ctx, k.Bin, []string{"-i"}, []byte(line))
	if err != nil {
		return fmt.Errorf("macOS Keychain: %w", err)
	}
	got, err := k.Get(ctx, name)
	if err == nil && got == value {
		return nil
	}
	why := "the value read back differs"
	if err != nil {
		why = err.Error()
	}
	return fmt.Errorf("macOS Keychain did not keep %s (%s; security said: %s)", name, why, scrub(r.stderr, value, enc))
}

func (k *Keychain) Delete(ctx context.Context, name string) error {
	if err := k.checkNames(name); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := runTool(ctx, k.Bin, []string{"delete-generic-password", "-s", k.Service, "-a", name}, nil)
	if err != nil {
		return fmt.Errorf("macOS Keychain: %w", err)
	}
	if r.code != 0 && r.code != errSecItemNotFound {
		return fmt.Errorf("macOS Keychain could not delete %s: %s", name, scrub(r.stderr))
	}
	return nil
}
