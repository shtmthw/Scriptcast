package secrets

import (
	"context"
	"maps"
	"sync"
)

// Memory is an in-process backend for tests. SetErr, when non-nil, makes
// every Set fail with it.
type Memory struct {
	mu     sync.Mutex
	m      map[string]string
	SetErr error
}

// NewMemory returns an empty Memory backend.
func NewMemory() *Memory { return &Memory{m: map[string]string{}} }

func (m *Memory) Name() string     { return BackendMemory }
func (m *Memory) Describe() string { return "memory (tests only)" }

func (m *Memory) Get(_ context.Context, name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *Memory) Set(_ context.Context, name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.SetErr != nil {
		return m.SetErr
	}
	m.m[name] = value
	return nil
}

func (m *Memory) Delete(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.m, name)
	return nil
}

// Snapshot returns a copy of the stored secrets.
func (m *Memory) Snapshot() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.m)
}
