// Package sshprofile stores user-configured SSH server profiles in
// ssh.toml alongside Kero's configuration file, and imports entries from
// OpenSSH's ~/.ssh/config.
package sshprofile

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"kero/internal/settings"
)

// AuthMethod controls how an SSH profile authenticates.
type AuthMethod string

const (
	// AuthAuto tries saved password, configured/default keys, and SSH agent.
	AuthAuto AuthMethod = "auto"
	// AuthPassword authenticates with a password stored in the OS keychain.
	AuthPassword AuthMethod = "password"
	// AuthKey authenticates with a private key file (plus optional keychain passphrase).
	AuthKey AuthMethod = "key"
	// AuthAgent authenticates via the local SSH agent.
	AuthAgent AuthMethod = "agent"
)

// AuthMethods lists all supported auth methods in UI order.
var AuthMethods = []AuthMethod{AuthAuto, AuthPassword, AuthKey, AuthAgent}

// MaxJumpHops caps chained jump hosts to prevent runaway recursion.
const MaxJumpHops = 8

// DefaultKeepAlive is the default SSH keepalive interval in seconds.
const DefaultKeepAlive = 15

// Profile describes one saved SSH server connection. Passwords and private
// key passphrases are never written here; they live in package secret.
type Profile struct {
	ID            string     `toml:"id" json:"id"`
	Name          string     `toml:"name" json:"name"`
	Group         string     `toml:"group,omitempty" json:"group,omitempty"`
	Color         string     `toml:"color,omitempty" json:"color,omitempty"`
	Host          string     `toml:"host" json:"host"`
	Port          int        `toml:"port,omitempty" json:"port,omitempty"`
	User          string     `toml:"user,omitempty" json:"user,omitempty"`
	Auth          AuthMethod `toml:"auth,omitempty" json:"auth,omitempty"`
	KeyPath       string     `toml:"key_path,omitempty" json:"keyPath,omitempty"`
	JumpHost      string     `toml:"jump_host,omitempty" json:"jumpHost,omitempty"`
	RemoteDir     string     `toml:"remote_dir,omitempty" json:"remoteDir,omitempty"`
	StartupCmd    string     `toml:"startup_cmd,omitempty" json:"startupCmd,omitempty"`
	KeepAlive     int        `toml:"keep_alive,omitempty" json:"keepAlive,omitempty"`
	ForwardAgent  bool       `toml:"forward_agent,omitempty" json:"forwardAgent,omitempty"`
	InsecureHost  bool       `toml:"insecure_host,omitempty" json:"insecureHost,omitempty"`
	HasPassword   bool       `toml:"has_password,omitempty" json:"hasPassword,omitempty"`
	HasPassphrase bool       `toml:"has_passphrase,omitempty" json:"hasPassphrase,omitempty"`
}

type fileDoc struct {
	Profiles []Profile `toml:"profile"`
}

// Path returns the path to ssh.toml alongside Kero's config file.
func Path() string {
	return filepath.Join(filepath.Dir(settings.ConfigPath()), "ssh.toml")
}

// NewID generates a random stable profile ID.
func NewID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "ssh-" + hex.EncodeToString(b[:])
}

// Normalize trims whitespace and fills safe zero defaults.
func (p *Profile) Normalize() {
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.Group = strings.TrimSpace(p.Group)
	p.Color = strings.TrimSpace(p.Color)
	p.Host = strings.TrimSpace(p.Host)
	p.User = strings.TrimSpace(p.User)
	p.KeyPath = strings.TrimSpace(p.KeyPath)
	p.JumpHost = strings.TrimSpace(p.JumpHost)
	p.RemoteDir = strings.TrimSpace(p.RemoteDir)
	p.StartupCmd = strings.TrimSpace(p.StartupCmd)
	if p.Port <= 0 {
		p.Port = 22
	}
	if p.Auth == "" {
		p.Auth = AuthAuto
	}
	if p.Name == "" {
		p.Name = p.Host
	}
}

// EffectivePort returns the TCP port (default 22).
func (p Profile) EffectivePort() int {
	if p.Port <= 0 {
		return 22
	}
	return p.Port
}

// EffectiveUser returns the SSH username, falling back to the local OS user.
func (p Profile) EffectiveUser() string {
	if u := strings.TrimSpace(p.User); u != "" {
		return u
	}
	if cu, err := user.Current(); err == nil && cu.Username != "" {
		// On Windows, Username can be "DOMAIN\user".
		if i := strings.LastIndexAny(cu.Username, `\/`); i >= 0 {
			return cu.Username[i+1:]
		}
		return cu.Username
	}
	return "root"
}

// EffectiveName returns the display name of the profile.
func (p Profile) EffectiveName() string {
	if n := strings.TrimSpace(p.Name); n != "" {
		return n
	}
	return strings.TrimSpace(p.Host)
}

// EffectiveKeepAlive returns the keepalive interval in seconds; <= 0 disables it.
func (p Profile) EffectiveKeepAlive() int {
	if p.KeepAlive == 0 {
		return DefaultKeepAlive
	}
	if p.KeepAlive < 0 {
		return 0
	}
	return p.KeepAlive
}

// Addr returns host:port formatted for net.Dial.
func (p Profile) Addr() string {
	return net.JoinHostPort(strings.TrimSpace(p.Host), strconv.Itoa(p.EffectivePort()))
}

// DisplayTarget returns user@host (or user@host:port when non-default).
func (p Profile) DisplayTarget() string {
	u := p.EffectiveUser()
	h := strings.TrimSpace(p.Host)
	if p.EffectivePort() != 22 {
		return fmt.Sprintf("%s@%s:%d", u, h, p.EffectivePort())
	}
	return fmt.Sprintf("%s@%s", u, h)
}

// Find returns a pointer to the profile with id, or nil.
func Find(profiles []Profile, id string) *Profile {
	for i := range profiles {
		if profiles[i].ID == id {
			return &profiles[i]
		}
	}
	return nil
}

// Validate checks a profile's fields and verifies its jump-host chain against all.
func Validate(p Profile, all []Profile) error {
	p.Normalize()
	if p.Host == "" {
		return errors.New("host is required")
	}
	if strings.ContainsAny(p.Host, " \t\r\n/") {
		return fmt.Errorf("invalid host %q", p.Host)
	}
	if p.Port < 1 || p.Port > 65535 {
		return fmt.Errorf("port %d out of range (1-65535)", p.Port)
	}
	if !slices.Contains(AuthMethods, p.Auth) {
		return fmt.Errorf("unknown auth method %q", p.Auth)
	}
	if p.Color != "" && !slices.Contains(settings.HostColors, p.Color) {
		return fmt.Errorf("unknown color %q", p.Color)
	}
	if p.JumpHost != "" {
		if p.ID != "" && p.JumpHost == p.ID {
			return errors.New("jump host cannot reference itself")
		}
		// Build a candidate list containing p in place of any existing entry with p.ID.
		cand := make([]Profile, 0, len(all)+1)
		replaced := false
		for _, o := range all {
			if p.ID != "" && o.ID == p.ID {
				cand = append(cand, p)
				replaced = true
			} else {
				cand = append(cand, o)
			}
		}
		if !replaced {
			if p.ID == "" {
				p.ID = "__validate__"
			}
			cand = append(cand, p)
		}
		if _, err := ResolveJumpChain(p.ID, cand); err != nil {
			return err
		}
	}
	return nil
}

// ResolveJumpChain returns the sequence of profiles to dial in order,
// starting with the outermost jump host and ending with the target profile.
func ResolveJumpChain(targetID string, all []Profile) ([]Profile, error) {
	byID := make(map[string]Profile, len(all))
	for _, p := range all {
		p.Normalize()
		byID[p.ID] = p
	}
	var rev []Profile
	visited := map[string]bool{}
	curID := targetID
	for curID != "" {
		if visited[curID] {
			return nil, fmt.Errorf("jump host cycle detected at %q", curID)
		}
		p, ok := byID[curID]
		if !ok {
			if len(rev) == 0 {
				return nil, fmt.Errorf("SSH profile %q not found", curID)
			}
			return nil, fmt.Errorf("jump host %q not found", curID)
		}
		visited[curID] = true
		rev = append(rev, p)
		if len(rev) > MaxJumpHops+1 {
			return nil, fmt.Errorf("jump host chain exceeds %d hops", MaxJumpHops)
		}
		curID = p.JumpHost
	}
	slices.Reverse(rev)
	return rev, nil
}

// Load reads SSH profiles from the default ssh.toml path. Missing file returns
// an empty slice and nil error.
func Load() ([]Profile, error) {
	return LoadFrom(Path())
}

// LoadFrom reads SSH profiles from path.
func LoadFrom(path string) ([]Profile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var doc fileDoc
	if _, err := toml.Decode(string(raw), &doc); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	seen := map[string]bool{}
	out := make([]Profile, 0, len(doc.Profiles))
	for _, p := range doc.Profiles {
		p.Normalize()
		if p.Host == "" {
			continue
		}
		if p.ID == "" || seen[p.ID] {
			p.ID = NewID()
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	return out, nil
}

// Save writes profiles to the default ssh.toml path atomically.
func Save(profiles []Profile) error {
	return SaveTo(Path(), profiles)
}

// SaveTo writes profiles to path atomically with 0600 permissions.
func SaveTo(path string, profiles []Profile) error {
	clean := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		p.Normalize()
		if p.ID == "" {
			p.ID = NewID()
		}
		clean = append(clean, p)
	}
	var buf bytes.Buffer
	buf.WriteString("# Kova SSH server profiles (passwords are stored in your OS keychain).\n\n")
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(fileDoc{Profiles: clean}); err != nil {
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
