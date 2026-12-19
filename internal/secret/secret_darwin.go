//go:build darwin

package secret

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

const securityBin = "/usr/bin/security"

type darwinStore struct{ service string }

func platformStore() Store { return &darwinStore{service: Service} }

func (s *darwinStore) Get(key string) (string, error) {
	if err := validateAccount(key); err != nil {
		return "", err
	}
	cmd := exec.Command(securityBin, "find-generic-password", "-s", s.service, "-a", key, "-w")
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := errBuf.String()
		if strings.Contains(msg, "could not be found") || strings.Contains(msg, "SecKeychainSearchCopyNext") {
			return "", ErrNotFound
		}
		if m := strings.TrimSpace(msg); m != "" {
			return "", fmt.Errorf("keychain get: %s", m)
		}
		return "", fmt.Errorf("keychain get: %w", err)
	}
	return decodeValue(out.String()), nil
}

func (s *darwinStore) Set(key, value string) error {
	if err := validateAccount(key); err != nil {
		return err
	}
	// Pass the secret through stdin to `security -i` so it never appears in
	// argv / `ps`. Base64 encoding guarantees pure ASCII with no whitespace
	// or quoting issues inside security's interactive command parser.
	enc := encodeValue(value)
	script := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", s.service, key, enc)
	cmd := exec.Command(securityBin, "-i")
	cmd.Stdin = strings.NewReader(script)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		if m := strings.TrimSpace(errBuf.String()); m != "" {
			return fmt.Errorf("keychain set: %s", m)
		}
		return fmt.Errorf("keychain set: %w", err)
	}
	return nil
}

func (s *darwinStore) Delete(key string) error {
	if err := validateAccount(key); err != nil {
		return err
	}
	cmd := exec.Command(securityBin, "delete-generic-password", "-s", s.service, "-a", key)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := errBuf.String()
		if strings.Contains(msg, "could not be found") || strings.Contains(msg, "SecKeychainSearchCopyNext") {
			return ErrNotFound
		}
		if m := strings.TrimSpace(msg); m != "" {
			return fmt.Errorf("keychain delete: %s", m)
		}
		return fmt.Errorf("keychain delete: %w", err)
	}
	return nil
}

func validateAccount(key string) error {
	if key == "" {
		return fmt.Errorf("keychain: empty key")
	}
	for _, r := range key {
		if r <= 0x20 || r == '"' || r == '\'' || r == '\\' || r == 0x7f {
			return fmt.Errorf("keychain: invalid character in key %q", key)
		}
	}
	return nil
}
