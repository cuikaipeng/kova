package secret

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	cases := []string{
		"",
		"simple-pass",
		"p@ss w0rd \"quoted\" 'single' \nmultiline\t中文🔐",
		"b64:already-looks-like-prefix",
	}
	for _, tc := range cases {
		enc := encodeValue(tc)
		got := decodeValue(enc)
		if got != tc {
			t.Fatalf("roundtrip %q: encoded=%q got=%q", tc, enc, got)
		}
	}
}

func TestMemoryStoreAndDeleteProfile(t *testing.T) {
	s := NewMemoryStore()
	if _, err := s.Get(PasswordKey("p1")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := s.Set(PasswordKey("p1"), "hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(PassphraseKey("p1"), "key-secret"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(PasswordKey("p1"))
	if err != nil || got != "hunter2" {
		t.Fatalf("got %q, err %v", got, err)
	}
	if err := DeleteProfile(s, "p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(PasswordKey("p1")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected deleted password, got %v", err)
	}
	if _, err := s.Get(PassphraseKey("p1")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected deleted passphrase, got %v", err)
	}
}

func TestFileStoreRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "secrets.enc")
	s := newFileStore(p)
	if _, err := s.Get("k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	want := "s3cr3t! \"中文\"\nline2"
	if err := s.Set("k1", want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("k1")
	if err != nil || got != want {
		t.Fatalf("got %q, err %v", got, err)
	}
	if err := s.Delete("k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
