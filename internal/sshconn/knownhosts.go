// Package sshconn implements Kero's built-in pure-Go SSH client with
// multi-hop jump host chaining, known_hosts verification, keepalive,
// and multiplexed SFTP sessions.
package sshconn

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

var knownHostsMu sync.Mutex

// DefaultKnownHostsPath returns ~/.ssh/known_hosts.
func DefaultKnownHostsPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "known_hosts")
}

// HostKeyUnknownError is returned when connecting to a host whose public key
// is not yet present in known_hosts (TOFU prompt candidate).
type HostKeyUnknownError struct {
	ProfileName string
	Host        string
	Addr        string
	KeyType     string
	Fingerprint string
	KeyLine     string
}

func (e *HostKeyUnknownError) Error() string {
	return fmt.Sprintf("unknown host key for %s (%s %s)", e.Addr, e.KeyType, e.Fingerprint)
}

// HostKeyChangedError is returned when a host presents a key that conflicts
// with an existing entry in known_hosts (possible MITM or reinstalled host).
type HostKeyChangedError struct {
	ProfileName    string
	Host           string
	Addr           string
	KeyType        string
	Fingerprint    string
	KnownHostsPath string
	Want           []knownhosts.KnownKey
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("REMOTE HOST IDENTIFICATION HAS CHANGED for %s (%s %s); check %s",
		e.Addr, e.KeyType, e.Fingerprint, e.KnownHostsPath)
}

// HostKeyCallback builds an ssh.HostKeyCallback verifying against khPath.
// extraTrust may contain previously approved known_hosts lines or SHA256
// fingerprints for the current connection attempt.
func HostKeyCallback(khPath, profileName string, insecure bool, extraTrust []string) ssh.HostKeyCallback {
	if insecure {
		return ssh.InsecureIgnoreHostKey()
	}
	if khPath == "" {
		khPath = DefaultKnownHostsPath()
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		norm := knownhosts.Normalize(hostname)
		line := knownhosts.Line([]string{norm}, key)

		// First check existing known_hosts so a key mismatch is NEVER bypassed
		// even if extraTrust is supplied.
		knownHostsMu.Lock()
		cb, openErr := knownhosts.New(khPath)
		knownHostsMu.Unlock()

		if openErr == nil {
			err := cb(hostname, remote, key)
			if err == nil {
				return nil
			}
			var keyErr *knownhosts.KeyError
			if errors.As(err, &keyErr) && len(keyErr.Want) > 0 {
				return &HostKeyChangedError{
					ProfileName:    profileName,
					Host:           stripPort(hostname),
					Addr:           hostname,
					KeyType:        key.Type(),
					Fingerprint:    fp,
					KnownHostsPath: khPath,
					Want:           keyErr.Want,
				}
			}
		} else if !errors.Is(openErr, os.ErrNotExist) {
			return fmt.Errorf("reading %s: %w", khPath, openErr)
		}

		// Unknown host: allow if explicitly approved in extraTrust.
		for _, t := range extraTrust {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}
			if t == fp || t == line {
				return nil
			}
			if matchesKnownHostLine(t, hostname, key) {
				return nil
			}
		}

		return &HostKeyUnknownError{
			ProfileName: profileName,
			Host:        stripPort(hostname),
			Addr:        hostname,
			KeyType:     key.Type(),
			Fingerprint: fp,
			KeyLine:     line,
		}
	}
}

func matchesKnownHostLine(line, hostname string, key ssh.PublicKey) bool {
	_, hosts, pubKey, _, _, err := ssh.ParseKnownHosts([]byte(line + "\n"))
	if err != nil || pubKey == nil {
		return false
	}
	if string(pubKey.Marshal()) != string(key.Marshal()) {
		return false
	}
	norm := knownhosts.Normalize(hostname)
	for _, h := range hosts {
		if h == norm || h == hostname {
			return true
		}
	}
	return false
}

// TrustHostKey validates keyLine and appends it to khPath (creating ~/.ssh
// and known_hosts if needed) without creating duplicate entries.
func TrustHostKey(khPath, keyLine string) error {
	if khPath == "" {
		khPath = DefaultKnownHostsPath()
	}
	keyLine = strings.TrimSpace(keyLine)
	if keyLine == "" || strings.ContainsAny(keyLine, "\r\n") {
		return errors.New("invalid known_hosts entry")
	}
	_, hosts, pubKey, _, _, err := ssh.ParseKnownHosts([]byte(keyLine + "\n"))
	if err != nil || len(hosts) == 0 || pubKey == nil {
		return fmt.Errorf("invalid known_hosts entry: %w", err)
	}
	canonical := knownhosts.Line(hosts, pubKey)

	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(khPath), 0o700); err != nil {
		return err
	}
	var existing string
	if raw, err := os.ReadFile(khPath); err == nil {
		existing = string(raw)
		sc := bufio.NewScanner(strings.NewReader(existing))
		for sc.Scan() {
			if strings.TrimSpace(sc.Text()) == canonical {
				return nil
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	f, err := os.OpenFile(khPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	prefix := ""
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n") {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + canonical + "\n")
	return err
}

func stripPort(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}
