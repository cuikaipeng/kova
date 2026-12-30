// Package sshhistory persists per-server SSH command history and ranks
// real-time command suggestions by prefix/fuzzy match, frequency, and recency.
package sshhistory

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kero/internal/proto"
	"kero/internal/settings"
)

const maxEntriesPerProfile = 500

// Store manages per-profile SSH command history on disk.
type Store struct {
	mu      sync.RWMutex
	path    string
	byProf  map[string]map[string]proto.SSHHistoryEntry
	loaded  bool
	dirty   bool
	saveCh  chan struct{}
}

// DefaultPath returns <configDir>/ssh_history.json.
func DefaultPath() string {
	return filepath.Join(filepath.Dir(settings.ConfigPath()), "ssh_history.json")
}

// New returns a Store backed by path (or DefaultPath if empty).
func New(path string) *Store {
	if path == "" {
		path = DefaultPath()
	}
	return &Store{
		path:   path,
		byProf: map[string]map[string]proto.SSHHistoryEntry{},
	}
}

func (s *Store) ensureLoadedLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var disk map[string][]proto.SSHHistoryEntry
	if json.Unmarshal(raw, &disk) != nil {
		return
	}
	for pid, list := range disk {
		m := make(map[string]proto.SSHHistoryEntry, len(list))
		for _, e := range list {
			if e.Command != "" {
				m[e.Command] = e
			}
		}
		if len(m) > 0 {
			s.byProf[pid] = m
		}
	}
}

// Record stores one executed command for profileID unless it looks sensitive
// or trivial (leading space, 1-char, or secret patterns).
func (s *Store) Record(profileID, rawCmd string) {
	if profileID == "" {
		return
	}
	if strings.HasPrefix(rawCmd, " ") || strings.HasPrefix(rawCmd, "\t") {
		return // respect ignorespace convention
	}
	cmd := strings.TrimSpace(rawCmd)
	if len(cmd) < 2 || len(cmd) > 2048 || looksSensitive(cmd) {
		return
	}

	s.mu.Lock()
	s.ensureLoadedLocked()
	m := s.byProf[profileID]
	if m == nil {
		m = map[string]proto.SSHHistoryEntry{}
		s.byProf[profileID] = m
	}
	e := m[cmd]
	e.Command = cmd
	e.Count++
	e.LastUsed = time.Now().UnixMilli()
	m[cmd] = e
	if len(m) > maxEntriesPerProfile {
		pruneOldest(m, maxEntriesPerProfile)
	}
	s.dirty = true
	s.mu.Unlock()
	_ = s.Save()
}

// Suggest returns up to limit commands for profileID ranked by match quality,
// frequency, and recency.
func (s *Store) Suggest(profileID, query string, limit int) []proto.SSHHistoryEntry {
	if limit <= 0 {
		limit = 15
	}
	s.mu.Lock()
	s.ensureLoadedLocked()
	m := s.byProf[profileID]
	if len(m) == 0 {
		s.mu.Unlock()
		return nil
	}
	now := time.Now().UnixMilli()
	q := strings.ToLower(strings.TrimSpace(query))

	type scored struct {
		e     proto.SSHHistoryEntry
		score float64
	}
	var list []scored
	for _, e := range m {
		matchScore := 1.0
		if q != "" {
			low := strings.ToLower(e.Command)
			switch {
			case low == q:
				matchScore = 100
			case strings.HasPrefix(low, q):
				matchScore = 50
			case strings.Contains(low, q):
				matchScore = 20
			case fuzzySubseq(q, low):
				matchScore = 8
			default:
				continue
			}
		}
		ageDays := math.Max(0, float64(now-e.LastUsed)/(1000*86400))
		recency := 1.0 / (1.0 + ageDays/7.0)
		freq := 1.0 + math.Log1p(float64(max(e.Count, 1)))
		list = append(list, scored{e: e, score: matchScore * freq * recency})
	}
	s.mu.Unlock()

	slices.SortFunc(list, func(a, b scored) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if a.e.LastUsed != b.e.LastUsed {
			if a.e.LastUsed > b.e.LastUsed {
				return -1
			}
			return 1
		}
		return strings.Compare(a.e.Command, b.e.Command)
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]proto.SSHHistoryEntry, len(list))
	for i, it := range list {
		out[i] = it.e
	}
	return out
}

// Save writes the history store atomically to disk.
func (s *Store) Save() error {
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	disk := make(map[string][]proto.SSHHistoryEntry, len(s.byProf))
	for pid, m := range s.byProf {
		list := make([]proto.SSHHistoryEntry, 0, len(m))
		for _, e := range m {
			list = append(list, e)
		}
		slices.SortFunc(list, func(a, b proto.SSHHistoryEntry) int {
			if a.LastUsed != b.LastUsed {
				if a.LastUsed > b.LastUsed {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Command, b.Command)
		})
		disk[pid] = list
	}
	s.dirty = false
	path := s.path
	s.mu.Unlock()

	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func pruneOldest(m map[string]proto.SSHHistoryEntry, limit int) {
	all := make([]proto.SSHHistoryEntry, 0, len(m))
	for _, e := range m {
		all = append(all, e)
	}
	slices.SortFunc(all, func(a, b proto.SSHHistoryEntry) int {
		if a.LastUsed != b.LastUsed {
			if a.LastUsed < b.LastUsed {
				return -1
			}
			return 1
		}
		return a.Count - b.Count
	})
	for i := 0; i < len(all)-limit; i++ {
		delete(m, all[i].Command)
	}
}

func fuzzySubseq(needle, hay string) bool {
	ni := 0
	for i := 0; i < len(hay) && ni < len(needle); i++ {
		if hay[i] == needle[ni] {
			ni++
		}
	}
	return ni == len(needle)
}

func looksSensitive(cmd string) bool {
	up := strings.ToUpper(cmd)
	for _, marker := range []string{
		"PASSWORD=", "PASSWD=", "SECRET=", "API_KEY=", "TOKEN=",
		"PRIVATE_KEY", "SSHPASS", "MYSQL -P", "PGPASSWORD=",
		"AWS_SECRET", "BEARER ",
	} {
		if strings.Contains(up, marker) {
			return true
		}
	}
	return false
}
