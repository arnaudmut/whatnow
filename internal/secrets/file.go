package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/zalando/go-keyring"
)

// fileName is the secrets file's name inside its directory.
const fileName = "secrets.json"

// File is a Store over one JSON object of name to value, for a machine with no keychain. The file
// is readable by its owner alone.
type File struct {
	path string
	mu   sync.Mutex
}

// NewFile returns a File that keeps its secrets in dir, which is created if it's missing.
func NewFile(dir string) *File {
	return &File{path: filepath.Join(dir, fileName)}
}

// Path is where the secrets live.
func (f *File) Path() string { return f.path }

func (f *File) read() (map[string]string, error) {
	raw, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("read %s: %w", f.path, err)
	}
	return m, nil
}

// write replaces the file through a temp file in the same directory, so a crash leaves the old
// contents whole.
func (f *File) write(m map[string]string) error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, fileName+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	// CreateTemp already makes the file 0600; say so anyway, so it never depends on that.
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.path)
}

func (f *File) Get(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.read()
	return m[name], err
}

func (f *File) Set(_ context.Context, name, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.read()
	if err != nil {
		return err
	}
	m[name] = value
	return f.write(m)
}

func (f *File) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.read()
	if err != nil {
		return err
	}
	if _, ok := m[name]; !ok {
		return nil
	}
	delete(m, name)
	return f.write(m)
}

// Local picks the store for a local run: the OS keychain when it answers, else a file in dir.
func Local(dir string) Store {
	return pickLocal(dir, func() error {
		_, err := keyring.Get(keychainService, "probe")
		return err
	})
}

// pickLocal keeps the keychain when probe finds it working: a value, or a clean "not found".
func pickLocal(dir string, probe func() error) Store {
	err := probe()
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return Keychain{}
	}
	f := NewFile(dir)
	log.Printf("no keychain (%v); keeping secrets in %s", err, f.Path())
	return f
}
