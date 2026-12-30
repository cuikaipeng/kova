// Package secret stores sensitive credentials (SSH passwords and private-key
// passphrases) outside plain-text configuration files, using the operating
// system's native keychain or credential manager.
package secret

import (
	"encoding/base64"
	"errors"
	"strings"
	"sync"
)

// Service is the keychain service / namespace for Kova SSH credentials.
const Service = "app.kova.ssh"

// ErrNotFound is returned when no secret is stored for a key.
var ErrNotFound = errors.New("secret not found")

// Store persists small UTF-8 secrets by account key.
type Store interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

// Default returns the platform's default secret store (macOS Keychain,
// Windows Credential Manager, or Linux Secret Service with encrypted file
// fallback).
func Default() Store { return platformStore() }

// PasswordKey returns the secret key for a profile's login password.
func PasswordKey(profileID string) string { return profileID + ":password" }

// PassphraseKey returns the secret key for a profile's private-key passphrase.
func PassphraseKey(profileID string) string { return profileID + ":passphrase" }

// IdentityPasswordKey returns the secret key for a reusable identity's password.
func IdentityPasswordKey(identityID string) string { return "id:" + identityID + ":password" }

// IdentityPassphraseKey returns the secret key for a reusable identity's key passphrase.
func IdentityPassphraseKey(identityID string) string { return "id:" + identityID + ":passphrase" }

// IdentityPrivateKeyKey returns the secret key for a reusable identity's inline private key PEM.
func IdentityPrivateKeyKey(identityID string) string { return "id:" + identityID + ":private_key" }

// DeleteProfile removes all stored secrets for profileID, ignoring missing
// entries.
func DeleteProfile(s Store, profileID string) error {
	if s == nil || profileID == "" {
		return nil
	}
	var firstErr error
	for _, k := range []string{PasswordKey(profileID), PassphraseKey(profileID)} {
		if err := s.Delete(k); err != nil && !errors.Is(err, ErrNotFound) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DeleteIdentity removes all stored secrets for identityID, ignoring missing
// entries.
func DeleteIdentity(s Store, identityID string) error {
	if s == nil || identityID == "" {
		return nil
	}
	var firstErr error
	for _, k := range []string{
		IdentityPasswordKey(identityID),
		IdentityPassphraseKey(identityID),
		IdentityPrivateKeyKey(identityID),
	} {
		if err := s.Delete(k); err != nil && !errors.Is(err, ErrNotFound) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

const b64Prefix = "b64:"

func encodeValue(v string) string {
	return b64Prefix + base64.StdEncoding.EncodeToString([]byte(v))
}

func decodeValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, b64Prefix) {
		if b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, b64Prefix)); err == nil {
			return string(b)
		}
	}
	return raw
}

// MemoryStore is an in-memory Store for tests.
type MemoryStore struct {
	mu   sync.RWMutex
	data map[string]string
}

// NewMemoryStore returns an empty in-memory Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{data: map[string]string{}}
}

func (m *MemoryStore) Get(key string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *MemoryStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string]string{}
	}
	m.data[key] = value
	return nil
}

func (m *MemoryStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data[key]; !ok {
		return ErrNotFound
	}
	delete(m.data, key)
	return nil
}
