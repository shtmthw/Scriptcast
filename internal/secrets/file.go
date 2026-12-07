package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"

	"github.com/shtmthw/scriptcast/internal/config"
)

// File is the fallback when no Secret Service exists: a JSON object of
// name → value in a 0600 file inside the 0700 config directory. It is
// plaintext, so Open sets Store.Warning whenever it is chosen.
type File struct {
	Path string
	mu   sync.Mutex
}

func (f *File) Name() string     { return BackendFile }
func (f *File) Describe() string { return "the plaintext file " + f.Path }

func (f *File) load() (map[string]string, error) {
	m := map[string]string{}
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", f.Path, err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		// The JSON error could quote part of a value; do not pass it on.
		return nil, fmt.Errorf("%s is damaged; delete it and set the secrets again", f.Path)
	}
	return m, nil
}

func (f *File) save(m map[string]string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return config.WritePrivate(f.Path, append(data, '\n'))
}

func (f *File) Get(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return "", err
	}
	v, ok := m[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (f *File) Set(_ context.Context, name, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return err
	}
	m[name] = value
	return f.save(m)
}

func (f *File) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return err
	}
	if _, ok := m[name]; !ok {
		return nil
	}
	delete(m, name)
	return f.save(m)
}
