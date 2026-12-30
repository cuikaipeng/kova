package sshprofile

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// IdentityKind classifies a reusable SSH credential identity.
type IdentityKind string

const (
	IdentityPassword IdentityKind = "password"
	IdentityKey      IdentityKind = "key"
)

// IdentityKinds lists supported identity types in UI order.
var IdentityKinds = []IdentityKind{IdentityKey, IdentityPassword}

// Identity is a reusable SSH credential shared across one or more profiles.
// Actual secrets (passwords, private key PEMs, key passphrases) live exclusively
// in package secret and are never written into ssh.toml.
type Identity struct {
	ID            string       `toml:"id" json:"id"`
	Name          string       `toml:"name" json:"name"`
	Kind          IdentityKind `toml:"kind" json:"kind"`
	User          string       `toml:"user,omitempty" json:"user,omitempty"`
	KeyPath       string       `toml:"key_path,omitempty" json:"keyPath,omitempty"`
	PublicKey     string       `toml:"public_key,omitempty" json:"publicKey,omitempty"`
	HasPassword   bool         `toml:"has_password,omitempty" json:"hasPassword,omitempty"`
	HasPassphrase bool         `toml:"has_passphrase,omitempty" json:"hasPassphrase,omitempty"`
	HasInlineKey  bool         `toml:"has_inline_key,omitempty" json:"hasInlineKey,omitempty"`
}

// Snippet is a reusable shell command or script that can be sent to an active
// SSH terminal or executed concurrently across multiple SSH profiles.
type Snippet struct {
	ID          string `toml:"id" json:"id"`
	Name        string `toml:"name" json:"name"`
	Group       string `toml:"group,omitempty" json:"group,omitempty"`
	Command     string `toml:"command" json:"command"`
	Description string `toml:"description,omitempty" json:"description,omitempty"`
}

// ForwardKind classifies an SSH port-forwarding tunnel.
type ForwardKind string

const (
	ForwardLocal   ForwardKind = "local"   // -L bind:localPort -> remoteHost:remotePort
	ForwardRemote  ForwardKind = "remote"  // -R remoteBind:remotePort -> localHost:localPort
	ForwardDynamic ForwardKind = "dynamic" // -D bind:localPort (SOCKS5 proxy)
)

// ForwardKinds lists supported forward kinds in UI order.
var ForwardKinds = []ForwardKind{ForwardLocal, ForwardRemote, ForwardDynamic}

// PortForward defines a saved SSH tunnel attached to a ProfileID.
type PortForward struct {
	ID         string      `toml:"id" json:"id"`
	Name       string      `toml:"name" json:"name"`
	ProfileID  string      `toml:"profile_id" json:"profileId"`
	Kind       ForwardKind `toml:"kind" json:"kind"`
	BindAddr   string      `toml:"bind_addr,omitempty" json:"bindAddr,omitempty"`
	LocalPort  int         `toml:"local_port,omitempty" json:"localPort,omitempty"`
	RemoteHost string      `toml:"remote_host,omitempty" json:"remoteHost,omitempty"`
	RemotePort int         `toml:"remote_port,omitempty" json:"remotePort,omitempty"`
	AutoStart  bool        `toml:"auto_start,omitempty" json:"autoStart,omitempty"`
}

// SupportedEncodings lists character encodings supported for SSH terminal I/O.
var SupportedEncodings = []string{"utf-8", "gb18030", "big5", "shift-jis", "iso-8859-1"}

// NormalizeEncoding canonicalizes an SSH terminal encoding name, returning ""
// for UTF-8 (default) or unsupported values.
func NormalizeEncoding(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "utf-8", "utf8":
		return ""
	case "gb18030", "gbk", "gb2312":
		return "gb18030"
	case "big5", "big-5":
		return "big5"
	case "shift-jis", "shift_jis", "sjis", "cp932":
		return "shift-jis"
	case "iso-8859-1", "latin1", "latin-1":
		return "iso-8859-1"
	default:
		return ""
	}
}

func newPrefixedID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func NewIdentityID() string { return newPrefixedID("id") }
func NewSnippetID() string  { return newPrefixedID("snip") }
func NewForwardID() string  { return newPrefixedID("fwd") }

func (id *Identity) Normalize() {
	id.ID = strings.TrimSpace(id.ID)
	id.Name = strings.TrimSpace(id.Name)
	id.User = strings.TrimSpace(id.User)
	id.KeyPath = strings.TrimSpace(id.KeyPath)
	id.PublicKey = strings.TrimSpace(id.PublicKey)
	if id.Kind == "" {
		if id.HasInlineKey || id.KeyPath != "" || id.PublicKey != "" {
			id.Kind = IdentityKey
		} else {
			id.Kind = IdentityPassword
		}
	}
}

func ValidateIdentity(id Identity) error {
	id.Normalize()
	if id.Name == "" {
		return errors.New("identity name is required")
	}
	if !slices.Contains(IdentityKinds, id.Kind) {
		return fmt.Errorf("unknown identity kind %q", id.Kind)
	}
	return nil
}

func FindIdentity(all []Identity, id string) *Identity {
	for i := range all {
		if all[i].ID == id {
			return &all[i]
		}
	}
	return nil
}

func (s *Snippet) Normalize() {
	s.ID = strings.TrimSpace(s.ID)
	s.Name = strings.TrimSpace(s.Name)
	s.Group = strings.TrimSpace(s.Group)
	s.Description = strings.TrimSpace(s.Description)
	s.Command = strings.TrimSpace(s.Command)
}

func ValidateSnippet(s Snippet) error {
	s.Normalize()
	if s.Name == "" {
		return errors.New("snippet name is required")
	}
	if s.Command == "" {
		return errors.New("snippet command is required")
	}
	return nil
}

func FindSnippet(all []Snippet, id string) *Snippet {
	for i := range all {
		if all[i].ID == id {
			return &all[i]
		}
	}
	return nil
}

func (f *PortForward) Normalize() {
	f.ID = strings.TrimSpace(f.ID)
	f.Name = strings.TrimSpace(f.Name)
	f.ProfileID = strings.TrimSpace(f.ProfileID)
	f.BindAddr = strings.TrimSpace(f.BindAddr)
	f.RemoteHost = strings.TrimSpace(f.RemoteHost)
	if f.Kind == "" {
		f.Kind = ForwardLocal
	}
	if f.BindAddr == "" {
		f.BindAddr = "127.0.0.1"
	}
	if f.Kind != ForwardDynamic && f.RemoteHost == "" {
		f.RemoteHost = "127.0.0.1"
	}
	if f.Name == "" {
		f.Name = f.Summary()
	}
}

// Summary formats the forward rule compactly, e.g. "L :5432 → 127.0.0.1:5432".
func (f PortForward) Summary() string {
	bind := f.BindAddr
	if bind == "" {
		bind = "127.0.0.1"
	}
	remote := f.RemoteHost
	if remote == "" {
		remote = "127.0.0.1"
	}
	switch f.Kind {
	case ForwardRemote:
		return fmt.Sprintf("R %s:%d → %s:%d", bind, f.RemotePort, remote, f.LocalPort)
	case ForwardDynamic:
		return fmt.Sprintf("SOCKS5 %s:%d", bind, f.LocalPort)
	default:
		return fmt.Sprintf("L %s:%d → %s:%d", bind, f.LocalPort, remote, f.RemotePort)
	}
}

func ValidateForward(f PortForward) error {
	f.Normalize()
	if f.ProfileID == "" {
		return errors.New("SSH server profile is required")
	}
	if !slices.Contains(ForwardKinds, f.Kind) {
		return fmt.Errorf("unknown forward kind %q", f.Kind)
	}
	if f.LocalPort < 1 || f.LocalPort > 65535 {
		return fmt.Errorf("local port %d out of range (1-65535)", f.LocalPort)
	}
	if f.Kind != ForwardDynamic {
		if f.RemotePort < 1 || f.RemotePort > 65535 {
			return fmt.Errorf("remote port %d out of range (1-65535)", f.RemotePort)
		}
		if f.RemoteHost == "" || strings.ContainsAny(f.RemoteHost, " \t\r\n") {
			return fmt.Errorf("invalid target host %q", f.RemoteHost)
		}
	}
	return nil
}

func FindForward(all []PortForward, id string) *PortForward {
	for i := range all {
		if all[i].ID == id {
			return &all[i]
		}
	}
	return nil
}

// LoadConfig reads the complete ssh.toml document from the default path.
func LoadConfig() (Config, error) {
	return LoadConfigFrom(Path())
}

// LoadConfigFrom reads the complete ssh.toml document from path.
func LoadConfigFrom(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, err
	}
	var doc Config
	if _, err := toml.Decode(string(raw), &doc); err != nil {
		return Config{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	normalizeConfig(&doc)
	return doc, nil
}

// SaveConfig writes the complete ssh.toml document to the default path.
func SaveConfig(cfg Config) error {
	return SaveConfigTo(Path(), cfg)
}

// SaveConfigTo writes the complete ssh.toml document atomically with 0600 permissions.
func SaveConfigTo(path string, cfg Config) error {
	normalizeConfig(&cfg)
	var buf bytes.Buffer
	buf.WriteString("# Kova SSH servers, identities, snippets, and port forwards (secrets live in your OS keychain).\n\n")
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func normalizeConfig(cfg *Config) {
	seenProf := map[string]bool{}
	profs := make([]Profile, 0, len(cfg.Profiles))
	for _, p := range cfg.Profiles {
		p.Normalize()
		if p.Host == "" {
			continue
		}
		if p.ID == "" || seenProf[p.ID] {
			p.ID = NewID()
		}
		seenProf[p.ID] = true
		profs = append(profs, p)
	}
	cfg.Profiles = profs

	seenID := map[string]bool{}
	ids := make([]Identity, 0, len(cfg.Identities))
	for _, id := range cfg.Identities {
		id.Normalize()
		if id.Name == "" {
			continue
		}
		if id.ID == "" || seenID[id.ID] {
			id.ID = NewIdentityID()
		}
		seenID[id.ID] = true
		ids = append(ids, id)
	}
	cfg.Identities = ids

	seenSnip := map[string]bool{}
	snips := make([]Snippet, 0, len(cfg.Snippets))
	for _, s := range cfg.Snippets {
		s.Normalize()
		if s.Name == "" || s.Command == "" {
			continue
		}
		if s.ID == "" || seenSnip[s.ID] {
			s.ID = NewSnippetID()
		}
		seenSnip[s.ID] = true
		snips = append(snips, s)
	}
	cfg.Snippets = snips

	seenFwd := map[string]bool{}
	fwds := make([]PortForward, 0, len(cfg.PortForwards))
	for _, f := range cfg.PortForwards {
		f.Normalize()
		if f.ProfileID == "" || f.LocalPort <= 0 {
			continue
		}
		if f.ID == "" || seenFwd[f.ID] {
			f.ID = NewForwardID()
		}
		seenFwd[f.ID] = true
		fwds = append(fwds, f)
	}
	cfg.PortForwards = fwds
}
