package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/jameynakama/whatnow/internal/store"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func randomKey(t *testing.T) [32]byte {
	t.Helper()
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		t.Fatal(err)
	}
	return k
}

func mustGet(t *testing.T, s Store, name string) string {
	t.Helper()
	got, err := s.Get(context.Background(), name)
	if err != nil {
		t.Fatalf("Get(%q): %v", name, err)
	}
	return got
}

func TestSealedRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := NewSealed(openDB(t), randomKey(t))

	if err := s.Set(ctx, "anthropic", "sk-1"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, s, "anthropic"); got != "sk-1" {
		t.Errorf("got %q, want sk-1", got)
	}
	if err := s.Set(ctx, "anthropic", "sk-2"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, s, "anthropic"); got != "sk-2" {
		t.Errorf("got %q, want sk-2", got)
	}
	if err := s.Delete(ctx, "anthropic"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, s, "anthropic"); got != "" {
		t.Errorf("got %q after delete, want empty", got)
	}
	if err := s.Delete(ctx, "anthropic"); err != nil {
		t.Errorf("deleting a missing name: %v", err)
	}
}

func TestSealedIsEncrypted(t *testing.T) {
	db := openDB(t)
	s := NewSealed(db, randomKey(t))
	if err := s.Set(context.Background(), "anthropic", "sk-1"); err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err := db.QueryRow(`SELECT sealed FROM secrets`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("sk-1")) {
		t.Error("stored row contains the plaintext")
	}
}

func TestSealedWrongKey(t *testing.T) {
	db := openDB(t)
	if err := NewSealed(db, randomKey(t)).Set(context.Background(), "anthropic", "sk-1"); err != nil {
		t.Fatal(err)
	}
	got, err := NewSealed(db, randomKey(t)).Get(context.Background(), "anthropic")
	if err == nil {
		t.Errorf("got %q with the wrong key, want an error", got)
	}
}

func TestSealedRowCannotMoveToAnotherName(t *testing.T) {
	db := openDB(t)
	s := NewSealed(db, randomKey(t))
	if err := s.Set(context.Background(), "anthropic", "sk-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE secrets SET name = 'openai'`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(context.Background(), "openai"); err == nil {
		t.Errorf("got %q for a swapped row, want an error", got)
	}
}

func TestKeychainMissing(t *testing.T) {
	keyring.MockInit()
	ctx := context.Background()
	var k Keychain
	if got := mustGet(t, k, "anthropic"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
	if err := k.Delete(ctx, "anthropic"); err != nil {
		t.Errorf("deleting a missing name: %v", err)
	}
}

func TestKeychainRoundTrip(t *testing.T) {
	keyring.MockInit()
	ctx := context.Background()
	var k Keychain
	if err := k.Set(ctx, "anthropic", "sk-1"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, k, "anthropic"); got != "sk-1" {
		t.Errorf("got %q, want sk-1", got)
	}
	if err := k.Delete(ctx, "anthropic"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, k, "anthropic"); got != "" {
		t.Errorf("got %q after delete, want empty", got)
	}
}

func TestParseKey(t *testing.T) {
	want := randomKey(t)
	got, err := ParseKey(base64.StdEncoding.EncodeToString(want[:]))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Error("parsed key differs")
	}
	for name, in := range map[string]string{
		"short":      base64.StdEncoding.EncodeToString(make([]byte, 31)),
		"not base64": "!!!not base64!!!",
	} {
		if _, err := ParseKey(in); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestFileRoundTripMissingAndDelete(t *testing.T) {
	ctx := context.Background()
	f := NewFile(filepath.Join(t.TempDir(), "whatnow"))
	if v, err := f.Get(ctx, "nope"); err != nil || v != "" {
		t.Fatalf("missing name = %q, %v; want empty", v, err)
	}
	if err := f.Delete(ctx, "nope"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if err := f.Set(ctx, "a", "one"); err != nil {
		t.Fatal(err)
	}
	if err := f.Set(ctx, "b", "two"); err != nil {
		t.Fatal(err)
	}
	if v, _ := NewFile(filepath.Dir(f.Path())).Get(ctx, "a"); v != "one" {
		t.Fatalf("a = %q after reopen, want one", v)
	}
	if err := f.Delete(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.Get(ctx, "a"); v != "" {
		t.Fatalf("a = %q after delete", v)
	}
	if v, _ := f.Get(ctx, "b"); v != "two" {
		t.Fatalf("b = %q, want two", v)
	}
}

func TestFileIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "whatnow")
	f := NewFile(dir)
	if err := f.Set(context.Background(), "a", "one"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, f.Path(): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", path, got, want)
		}
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 1 {
		t.Errorf("directory holds %v, want only the secrets file", left)
	}
}

func TestUnavailableKeychainSelectsFile(t *testing.T) {
	dir := t.TempDir()
	got := pickLocal(dir, func() error { return errors.New("no secret service") })
	f, ok := got.(*File)
	if !ok {
		t.Fatalf("store = %T, want *File", got)
	}
	if f.Path() != filepath.Join(dir, "secrets.json") {
		t.Errorf("path = %s", f.Path())
	}
}

func TestAnsweringKeychainIsKept(t *testing.T) {
	keyring.MockInit()
	if got := Local(t.TempDir()); got != (Keychain{}) {
		t.Errorf("working keychain: store = %T, want Keychain", got)
	}
	notFound := func() error { return keyring.ErrNotFound }
	if got := pickLocal(t.TempDir(), notFound); got != (Keychain{}) {
		t.Errorf("not-found probe: store = %T, want Keychain", got)
	}
}
