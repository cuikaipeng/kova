// Package sshactivity persists per-server MCP agent activity audit logs,
// manages MCP agent approval policies, and classifies shell command risk.
package sshactivity

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"kero/internal/proto"
	"kero/internal/settings"
)

const maxActivityEntries = 1000

// Store persists agent activity entries and MCP allowlist policy.
type Store struct {
	mu           sync.RWMutex
	activityPath string
	policyPath   string
	loaded       bool
	entries      []proto.MCPActivityEntry
	policy       policyFile
}

type policyFile struct {
	Enabled       *bool                   `json:"enabled,omitempty"`
	AllowedAgents []proto.MCPAllowedAgent `json:"allowedAgents,omitempty"`
}

// DefaultDir returns Kova's configuration directory.
func DefaultDir() string {
	return filepath.Dir(settings.ConfigPath())
}

// New creates a Store rooted in dir (defaults to DefaultDir()).
func New(dir string) *Store {
	if dir == "" {
		dir = DefaultDir()
	}
	return &Store{
		activityPath: filepath.Join(dir, "ssh_activity.json"),
		policyPath:   filepath.Join(dir, "mcp_policy.json"),
	}
}

func newEntryID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "act-" + hex.EncodeToString(b[:])
}

func (s *Store) ensureLoadedLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if raw, err := os.ReadFile(s.activityPath); err == nil {
		_ = json.Unmarshal(raw, &s.entries)
	}
	if raw, err := os.ReadFile(s.policyPath); err == nil {
		_ = json.Unmarshal(raw, &s.policy)
	}
}

// Record appends an activity entry and saves it to disk.
func (s *Store) Record(e proto.MCPActivityEntry) proto.MCPActivityEntry {
	if e.ID == "" {
		e.ID = newEntryID()
	}
	if e.Timestamp == 0 {
		e.Timestamp = time.Now().UnixMilli()
	}
	if len(e.Output) > 4096 {
		e.Output = e.Output[:4096] + "…"
	}
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.entries = append(s.entries, e)
	if len(s.entries) > maxActivityEntries {
		s.entries = slices.Clone(s.entries[len(s.entries)-maxActivityEntries:])
	}
	snap := slices.Clone(s.entries)
	path := s.activityPath
	s.mu.Unlock()

	writeJSONAtomic(path, snap)
	return e
}

// List returns up to limit activity entries (newest first), optionally filtered
// to a single profileID.
func (s *Store) List(profileID string, limit int) []proto.MCPActivityEntry {
	if limit <= 0 {
		limit = 100
	}
	s.mu.Lock()
	s.ensureLoadedLocked()
	var out []proto.MCPActivityEntry
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if profileID != "" && e.ProfileID != profileID {
			continue
		}
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	s.mu.Unlock()
	return out
}

// Policy returns the current MCP policy with expired temporary grants pruned.
func (s *Store) Policy() proto.MCPPolicy {
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.pruneExpiredLocked()
	enabled := true
	if s.policy.Enabled != nil {
		enabled = *s.policy.Enabled
	}
	allowed := slices.Clone(s.policy.AllowedAgents)
	s.mu.Unlock()
	return proto.MCPPolicy{Enabled: enabled, AllowedAgents: allowed}
}

// SetEnabled enables or disables the MCP server.
func (s *Store) SetEnabled(enabled bool) proto.MCPPolicy {
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.policy.Enabled = &enabled
	s.pruneExpiredLocked()
	snap := s.policy
	path := s.policyPath
	s.mu.Unlock()
	writeJSONAtomic(path, snap)
	return s.Policy()
}

// GrantAgent authorizes an agent either permanently (always=true) or until expiresAt.
func (s *Store) GrantAgent(agent string, always bool, duration time.Duration) proto.MCPPolicy {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return s.Policy()
	}
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.pruneExpiredLocked()
	var exp int64
	if !always {
		exp = time.Now().Add(duration).UnixMilli()
	}
	entry := proto.MCPAllowedAgent{Agent: agent, Always: always, ExpiresAt: exp}
	if idx := slices.IndexFunc(s.policy.AllowedAgents, func(a proto.MCPAllowedAgent) bool {
		return strings.EqualFold(a.Agent, agent)
	}); idx >= 0 {
		s.policy.AllowedAgents[idx] = entry
	} else {
		s.policy.AllowedAgents = append(s.policy.AllowedAgents, entry)
	}
	snap := s.policy
	path := s.policyPath
	s.mu.Unlock()
	writeJSONAtomic(path, snap)
	return s.Policy()
}

// RevokeAgent removes an agent from the MCP allowlist.
func (s *Store) RevokeAgent(agent string) proto.MCPPolicy {
	agent = strings.TrimSpace(agent)
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.policy.AllowedAgents = slices.DeleteFunc(s.policy.AllowedAgents, func(a proto.MCPAllowedAgent) bool {
		return strings.EqualFold(a.Agent, agent)
	})
	snap := s.policy
	path := s.policyPath
	s.mu.Unlock()
	writeJSONAtomic(path, snap)
	return s.Policy()
}

// IsAgentAllowed reports whether agent currently has an active always/timed grant.
func (s *Store) IsAgentAllowed(agent string) bool {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return false
	}
	s.mu.Lock()
	s.ensureLoadedLocked()
	s.pruneExpiredLocked()
	ok := slices.ContainsFunc(s.policy.AllowedAgents, func(a proto.MCPAllowedAgent) bool {
		return strings.EqualFold(a.Agent, agent)
	})
	s.mu.Unlock()
	return ok
}

func (s *Store) pruneExpiredLocked() {
	now := time.Now().UnixMilli()
	s.policy.AllowedAgents = slices.DeleteFunc(s.policy.AllowedAgents, func(a proto.MCPAllowedAgent) bool {
		return !a.Always && a.ExpiresAt > 0 && a.ExpiresAt <= now
	})
}

func writeJSONAtomic(path string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

var (
	highRiskPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\brm\s+-[a-z]*[rf][a-z]*\b`),
		regexp.MustCompile(`(?i)\b(mkfs|fdisk|parted|wipefs|shred)\b`),
		regexp.MustCompile(`(?i)\bdd\s+if=`),
		regexp.MustCompile(`(?i)\b(shutdown|reboot|poweroff|halt|init\s+[06])\b`),
		regexp.MustCompile(`(?i)\bchmod\s+-R\s+777\b`),
		regexp.MustCompile(`(?i)\biptables\s+(-F|--flush)\b`),
		regexp.MustCompile(`(?i)(curl|wget)[^\n]*\|\s*(sudo\s+)?(ba)?sh\b`),
		regexp.MustCompile(`(?i)\bdrop\s+(table|database|schema)\b`),
		regexp.MustCompile(`(?i)\btruncate\s+table\b`),
		regexp.MustCompile(`(?i)>\s*/dev/(sd|nvme|vd|hd|disk)`),
		regexp.MustCompile(`(?i)\bkill\s+-9\s+1(\s|$)`),
	}
	devNullRedir = regexp.MustCompile(`[0-9&]*>>?\s*/dev/null`)
	writeRedir   = regexp.MustCompile(`>>?`)
	readOnlyCmds = map[string]bool{
		"ls": true, "ll": true, "cat": true, "head": true, "tail": true,
		"grep": true, "egrep": true, "fgrep": true, "rg": true, "awk": true,
		"wc": true, "sort": true, "uniq": true, "cut": true, "tr": true,
		"ps": true, "top": true, "df": true, "du": true, "free": true,
		"uname": true, "uptime": true, "whoami": true, "id": true,
		"hostname": true, "pwd": true, "date": true, "stat": true,
		"which": true, "whereis": true, "env": true, "printenv": true,
		"ss": true, "netstat": true, "lsof": true, "journalctl": true,
		"dmesg": true, "lsblk": true, "lscpu": true, "nproc": true,
		"nvidia-smi": true, "echo": true, "printf": true, "true": true,
	}
)

// ClassifyCommandRisk grades a shell command as "read", "modify", or "high".
// Benign /dev/null sinks (e.g. 2>/dev/null) are ignored when checking for
// file-writing redirections.
func ClassifyCommandRisk(cmd string) string {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return "read"
	}
	for _, re := range highRiskPatterns {
		if re.MatchString(s) {
			return "high"
		}
	}
	stripped := devNullRedir.ReplaceAllString(s, "")
	if writeRedir.MatchString(stripped) || strings.Contains(stripped, "sudo ") {
		return "modify"
	}
	// Check every pipeline / chained segment.
	segments := splitShellSegments(stripped)
	for _, seg := range segments {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		head := filepath.Base(fields[0])
		if readOnlyCmds[head] {
			continue
		}
		if head == "docker" && len(fields) >= 2 {
			sub := fields[1]
			if sub == "ps" || sub == "logs" || sub == "inspect" || sub == "stats" || sub == "images" || sub == "info" || sub == "version" {
				continue
			}
		}
		if head == "systemctl" && len(fields) >= 2 {
			sub := fields[1]
			if sub == "status" || sub == "is-active" || sub == "list-units" || sub == "list-unit-files" {
				continue
			}
		}
		if head == "git" && len(fields) >= 2 {
			sub := fields[1]
			if sub == "status" || sub == "log" || sub == "diff" || sub == "branch" || sub == "show" || sub == "rev-parse" {
				continue
			}
		}
		if head == "ip" && len(fields) >= 2 {
			sub := fields[1]
			if sub == "addr" || sub == "a" || sub == "route" || sub == "r" || sub == "link" {
				continue
			}
		}
		if head == "find" && !strings.Contains(seg, "-delete") && !strings.Contains(seg, "-exec") {
			continue
		}
		return "modify"
	}
	return "read"
}

func splitShellSegments(s string) []string {
	replacer := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n")
	raw := replacer.Replace(s)
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}
