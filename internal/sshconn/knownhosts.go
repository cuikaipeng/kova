// Package sshconn implements Kero's built-in pure-Go SSH client with
// multi-hop jump host chaining, known_hosts verification, keepalive,
// and multiplexed SFTP sessions.
package sshconn

import (
	"bufio"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

var knownHostsMu sync.Mutex

// sentinelPubKey is an all-zero Ed25519 public key used only to query
// knownhosts.New for the existing entries matching a host address.
var sentinelPubKey = func() ssh.PublicKey {
	pk, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		panic(err)
	}
	return pk
}()

type literalAddr string

func (a literalAddr) Network() string { return "tcp" }
func (a literalAddr) String() string  { return string(a) }

// defaultOpenSSHHostKeyAlgos prefers modern OpenSSH algorithms (ed25519 first)
// instead of Go's defaultHostKeyAlgos which prioritizes ecdsa-sha2-nistp256
// ahead of ssh-ed25519.
var defaultOpenSSHHostKeyAlgos = []string{
	ssh.CertAlgoED25519v01,
	ssh.CertAlgoECDSA256v01,
	ssh.CertAlgoECDSA384v01,
	ssh.CertAlgoECDSA521v01,
	ssh.CertAlgoRSASHA512v01,
	ssh.CertAlgoRSASHA256v01,
	ssh.KeyAlgoED25519,
	ssh.KeyAlgoECDSA256,
	ssh.KeyAlgoECDSA384,
	ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA512,
	ssh.KeyAlgoRSASHA256,
	ssh.KeyAlgoRSA,
}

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
	ProfileName         string
	Host                string
	Addr                string
	KeyType             string
	Fingerprint         string
	KeyLine             string
	PreviousKeyType     string
	PreviousFingerprint string
	KnownHostsPath      string
	Want                []knownhosts.KnownKey
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("REMOTE HOST IDENTIFICATION HAS CHANGED for %s (%s %s); check %s",
		e.Addr, e.KeyType, e.Fingerprint, e.KnownHostsPath)
}

// HostKeyAlgorithms returns the preferred SSH host-key algorithms for addr.
// Any key types already recorded for addr in khPath are placed first so
// negotiation matches OpenSSH/known_hosts entries (e.g. ssh-ed25519 or
// ssh-rsa) instead of falsely triggering a key mismatch against another key
// type offered by the same server.
func HostKeyAlgorithms(khPath, addr string) []string {
	if khPath == "" {
		khPath = DefaultKnownHostsPath()
	}
	knownHostsMu.Lock()
	known := probeKnownKeysLocked(khPath, addr)
	knownHostsMu.Unlock()

	out := make([]string, 0, len(defaultOpenSSHHostKeyAlgos)+len(known)*3)
	add := func(algos ...string) {
		for _, a := range algos {
			if a != "" && !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	for _, k := range known {
		if k.Key != nil {
			add(hostKeyAlgosForType(k.Key.Type())...)
		}
	}
	add(defaultOpenSSHHostKeyAlgos...)
	return out
}

func hostKeyAlgosForType(keyType string) []string {
	switch keyType {
	case ssh.KeyAlgoRSA:
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	case ssh.CertAlgoRSAv01:
		return []string{ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01, ssh.CertAlgoRSAv01}
	default:
		return []string{keyType}
	}
}

// probeKnownKeysLocked returns every non-revoked KnownKey in khPath matching
// addr (including plain, bracketed [host]:port, comma-separated, wildcard, and
// OpenSSH hashed |1|... entries). Caller must hold knownHostsMu.
func probeKnownKeysLocked(khPath, addr string) []knownhosts.KnownKey {
	if addr == "" {
		return nil
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "22")
	}
	cb, err := knownhosts.New(khPath)
	if err != nil {
		return nil
	}
	err = cb(addr, literalAddr(addr), sentinelPubKey)
	var keyErr *knownhosts.KeyError
	if errors.As(err, &keyErr) {
		return keyErr.Want
	}
	return nil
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
				var prevType, prevFP string
				if k := keyErr.Want[0].Key; k != nil {
					prevType = k.Type()
					prevFP = ssh.FingerprintSHA256(k)
				}
				return &HostKeyChangedError{
					ProfileName:         profileName,
					Host:                stripPort(hostname),
					Addr:                hostname,
					KeyType:             key.Type(),
					Fingerprint:         fp,
					KeyLine:             line,
					PreviousKeyType:     prevType,
					PreviousFingerprint: prevFP,
					KnownHostsPath:      khPath,
					Want:                keyErr.Want,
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

// ReplaceHostKey removes any existing regular known_hosts entries matching
// addr (plain, [host]:port, comma-separated, or hashed |1|...) and writes
// keyLine in their place. Special @revoked and @cert-authority lines are
// always preserved.
func ReplaceHostKey(khPath, addr, keyLine string) error {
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

	targetAddr := strings.TrimSpace(addr)
	if targetAddr == "" {
		targetAddr = hostPatternToAddr(hosts[0])
	} else if _, _, err := net.SplitHostPort(targetAddr); err != nil {
		targetAddr = net.JoinHostPort(targetAddr, "22")
	}
	targetNorm := knownhosts.Normalize(targetAddr)

	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(khPath), 0o700); err != nil {
		return err
	}

	matchLines := map[int]bool{}
	for _, k := range probeKnownKeysLocked(khPath, targetAddr) {
		if k.Line > 0 {
			matchLines[k.Line] = true
		}
	}

	raw, readErr := os.ReadFile(khPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}

	eol := "\n"
	if strings.Contains(string(raw), "\r\n") {
		eol = "\r\n"
	}

	var kept []string
	hasCanonical := false
	if len(raw) > 0 {
		sc := bufio.NewScanner(strings.NewReader(string(raw)))
		// Allow long known_hosts lines (e.g. large RSA / cert entries).
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		lineNum := 0
		for sc.Scan() {
			lineNum++
			line := sc.Text()
			trimmed := strings.TrimSpace(line)
			if matchLines[lineNum] && !strings.HasPrefix(trimmed, "@") {
				// If the line lists multiple comma-separated hosts, drop only
				// the matching host token so other hosts on the same line stay.
				if updated, keep := stripHostFromKnownHostsLine(line, targetNorm); keep {
					kept = append(kept, updated)
				}
				continue
			}
			if trimmed == canonical {
				hasCanonical = true
			}
			kept = append(kept, line)
		}
		if err := sc.Err(); err != nil {
			return err
		}
	}
	if !hasCanonical {
		kept = append(kept, canonical)
	}

	out := strings.Join(kept, eol) + eol
	tmp := khPath + ".kova.tmp"
	if err := os.WriteFile(tmp, []byte(out), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, khPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func hostPatternToAddr(pat string) string {
	if strings.HasPrefix(pat, "[") {
		if h, p, err := net.SplitHostPort(pat); err == nil {
			return net.JoinHostPort(h, p)
		}
	}
	return net.JoinHostPort(pat, "22")
}

// stripHostFromKnownHostsLine removes targetNorm from a comma-separated host
// list on a regular known_hosts line. Returns ("", false) when the entire line
// should be removed (e.g. single host or hashed |1|... entry).
func stripHostFromKnownHostsLine(line, targetNorm string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	sep := strings.IndexAny(trimmed, " \t")
	if sep <= 0 {
		return "", false
	}
	hostField := trimmed[:sep]
	rest := trimmed[sep:]
	if !strings.Contains(hostField, ",") {
		return "", false
	}
	parts := strings.Split(hostField, ",")
	remaining := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == targetNorm {
			continue
		}
		remaining = append(remaining, p)
	}
	if len(remaining) == 0 {
		return "", false
	}
	return strings.Join(remaining, ",") + rest, true
}

func stripPort(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}
