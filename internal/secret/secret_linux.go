//go:build !darwin && !windows

package secret

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"kero/internal/proto"
)

type linuxStore struct {
	service  string
	fallback *fileStore
}

func platformStore() Store {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	path := filepath.Join(base, proto.Name(), "ssh-secrets.enc")
	return &linuxStore{
		service:  Service,
		fallback: newFileStore(path),
	}
}

func (s *linuxStore) hasSecretTool() bool {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return false
	}
	_, err := exec.LookPath("secret-tool")
	return err == nil
}

func (s *linuxStore) Get(key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("keyring: empty key")
	}
	if s.hasSecretTool() {
		cmd := exec.Command("secret-tool", "lookup", "service", s.service, "account", key)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err == nil {
			if raw := out.String(); raw != "" {
				return decodeValue(raw), nil
			}
			return "", ErrNotFound
		}
	}
	return s.fallback.Get(key)
}

func (s *linuxStore) Set(key, value string) error {
	if key == "" {
		return fmt.Errorf("keyring: empty key")
	}
	if s.hasSecretTool() {
		cmd := exec.Command("secret-tool", "store", "--label", "Kova SSH ("+key+")", "service", s.service, "account", key)
		cmd.Stdin = strings.NewReader(encodeValue(value))
		if err := cmd.Run(); err == nil {
			_ = s.fallback.Delete(key)
			return nil
		}
	}
	return s.fallback.Set(key, value)
}

func (s *linuxStore) Delete(key string) error {
	if key == "" {
		return fmt.Errorf("keyring: empty key")
	}
	var toolErr error
	if s.hasSecretTool() {
		cmd := exec.Command("secret-tool", "clear", "service", s.service, "account", key)
		toolErr = cmd.Run()
	}
	fbErr := s.fallback.Delete(key)
	if toolErr == nil || fbErr == nil {
		return nil
	}
	if errors.Is(fbErr, ErrNotFound) {
		return ErrNotFound
	}
	return fbErr
}
