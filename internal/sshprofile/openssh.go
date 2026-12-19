package sshprofile

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultOpenSSHConfigPath returns ~/.ssh/config.
func DefaultOpenSSHConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "config")
}

type rawSSHBlock struct {
	aliases      []string
	hostName     string
	user         string
	port         int
	identityFile string
	proxyJump    string
	forwardAgent bool
	keepAlive    int
}

// ImportOpenSSHConfig parses an OpenSSH config file (including Include
// directives) and returns profiles not already present in existing.
func ImportOpenSSHConfig(configPath string, existing []Profile) ([]Profile, error) {
	if configPath == "" {
		configPath = DefaultOpenSSHConfigPath()
	}
	blocks, err := parseOpenSSHFile(configPath, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return buildImportedProfiles(blocks, existing), nil
}

// ParseOpenSSHConfig parses OpenSSH config text from r into profiles.
func ParseOpenSSHConfig(r io.Reader) ([]Profile, error) {
	blocks, err := parseOpenSSHReader(r, "", map[string]bool{})
	if err != nil {
		return nil, err
	}
	return buildImportedProfiles(blocks, nil), nil
}

func parseOpenSSHFile(path string, visited map[string]bool) ([]rawSSHBlock, error) {
	abs, err := filepath.Abs(expandHome(path))
	if err == nil {
		path = abs
	}
	if visited[path] {
		return nil, nil
	}
	visited[path] = true
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseOpenSSHReader(f, filepath.Dir(path), visited)
}

func parseOpenSSHReader(r io.Reader, baseDir string, visited map[string]bool) ([]rawSSHBlock, error) {
	var blocks []rawSSHBlock
	var cur *rawSSHBlock
	inMatch := false

	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val := splitSSHDirective(line)
		if key == "" {
			continue
		}
		switch strings.ToLower(key) {
		case "include":
			if baseDir == "" {
				continue
			}
			for _, pat := range splitFieldsRespectingQuotes(val) {
				pat = expandHome(pat)
				if !filepath.IsAbs(pat) {
					pat = filepath.Join(baseDir, pat)
				}
				matches, _ := filepath.Glob(pat)
				for _, m := range matches {
					sub, err := parseOpenSSHFile(m, visited)
					if err == nil {
						blocks = append(blocks, sub...)
					}
				}
			}
		case "match":
			cur = nil
			inMatch = true
		case "host":
			inMatch = false
			var aliases []string
			for _, tok := range splitFieldsRespectingQuotes(val) {
				if tok == "" || strings.HasPrefix(tok, "!") || strings.ContainsAny(tok, "*?") {
					continue
				}
				aliases = append(aliases, tok)
			}
			if len(aliases) == 0 {
				cur = nil
				continue
			}
			blocks = append(blocks, rawSSHBlock{aliases: aliases})
			cur = &blocks[len(blocks)-1]
		default:
			if cur == nil || inMatch {
				continue
			}
			val = unquoteSSH(val)
			switch strings.ToLower(key) {
			case "hostname":
				if cur.hostName == "" {
					cur.hostName = val
				}
			case "user":
				if cur.user == "" {
					cur.user = val
				}
			case "port":
				if cur.port == 0 {
					if n, err := strconv.Atoi(val); err == nil && n > 0 && n <= 65535 {
						cur.port = n
					}
				}
			case "identityfile":
				if cur.identityFile == "" {
					cur.identityFile = val
				}
			case "proxyjump":
				if cur.proxyJump == "" && !strings.EqualFold(val, "none") {
					cur.proxyJump = val
				}
			case "forwardagent":
				cur.forwardAgent = strings.EqualFold(val, "yes")
			case "serveraliveinterval":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					cur.keepAlive = n
				}
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return blocks, nil
}

func buildImportedProfiles(blocks []rawSSHBlock, existing []Profile) []Profile {
	// Index existing profiles for deduplication and jump resolution.
	byName := map[string]string{}   // lowercase name -> profile ID
	byTarget := map[string]string{} // user@host:port -> profile ID
	for _, p := range existing {
		p.Normalize()
		byName[strings.ToLower(p.Name)] = p.ID
		byTarget[targetKey(p)] = p.ID
	}

	type pending struct {
		profile   Profile
		proxyJump string
	}
	var items []pending
	importedNames := map[string]bool{}
	for _, b := range blocks {
		for _, alias := range b.aliases {
			low := strings.ToLower(alias)
			if importedNames[low] {
				continue
			}
			host := b.hostName
			if host == "" {
				host = alias
			}
			p := Profile{
				ID:           NewID(),
				Name:         alias,
				Host:         host,
				Port:         b.port,
				User:         b.user,
				Auth:         AuthAuto,
				KeyPath:      b.identityFile,
				ForwardAgent: b.forwardAgent,
				KeepAlive:    b.keepAlive,
			}
			if p.KeyPath != "" {
				p.Auth = AuthKey
			}
			p.Normalize()
			if _, exists := byName[low]; exists {
				continue
			}
			if _, exists := byTarget[targetKey(p)]; exists {
				continue
			}
			importedNames[low] = true
			byName[low] = p.ID
			byTarget[targetKey(p)] = p.ID
			items = append(items, pending{profile: p, proxyJump: b.proxyJump})
		}
	}

	// Resolve ProxyJump chains (single alias or comma-separated hop1,hop2).
	var extra []Profile
	resolveHop := func(spec string) string {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			return ""
		}
		if id, ok := byName[strings.ToLower(spec)]; ok {
			return id
		}
		// Inline jump spec like user@host:2222 or host:2222.
		p := parseInlineJumpSpec(spec)
		if p.Host == "" {
			return ""
		}
		if id, ok := byTarget[targetKey(p)]; ok {
			return id
		}
		byName[strings.ToLower(p.Name)] = p.ID
		byTarget[targetKey(p)] = p.ID
		extra = append(extra, p)
		return p.ID
	}

	// Build profiles slice, linking chained ProxyJump entries.
	out := make([]Profile, 0, len(items))
	for i := range items {
		if items[i].proxyJump != "" {
			hops := strings.Split(items[i].proxyJump, ",")
			prevID := ""
			for _, rawHop := range hops {
				hopID := resolveHop(rawHop)
				if hopID == "" || hopID == items[i].profile.ID {
					continue
				}
				if prevID != "" && prevID != hopID {
					// Chain hop -> prevHop on synthetic/newly added hop if unset.
					for j := range extra {
						if extra[j].ID == hopID && extra[j].JumpHost == "" {
							extra[j].JumpHost = prevID
						}
					}
				}
				prevID = hopID
			}
			items[i].profile.JumpHost = prevID
		}
		out = append(out, items[i].profile)
	}
	return append(extra, out...)
}

func parseInlineJumpSpec(spec string) Profile {
	var user, host string
	port := 22
	rest := strings.TrimSpace(spec)
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		user = rest[:at]
		rest = rest[at+1:]
	}
	if h, p, err := net.SplitHostPort(rest); err == nil {
		host = h
		if n, err := strconv.Atoi(p); err == nil && n > 0 && n <= 65535 {
			port = n
		}
	} else {
		host = strings.Trim(rest, "[]")
	}
	p := Profile{
		ID:   NewID(),
		Name: spec,
		Host: host,
		Port: port,
		User: user,
		Auth: AuthAuto,
	}
	p.Normalize()
	return p
}

func targetKey(p Profile) string {
	return strings.ToLower(strings.TrimSpace(p.User)) + "@" + strings.ToLower(strings.TrimSpace(p.Host)) + ":" + strconv.Itoa(p.EffectivePort())
}

func splitSSHDirective(line string) (key, val string) {
	// Strip inline comments outside quotes.
	line = stripSSHComment(line)
	line = strings.TrimSpace(line)
	if line == "" {
		return "", ""
	}
	// OpenSSH allows `Key Value` or `Key=Value`.
	idx := strings.IndexAny(line, " \t=")
	if idx < 0 {
		return line, ""
	}
	key = strings.TrimSpace(line[:idx])
	rest := strings.TrimSpace(line[idx:])
	rest = strings.TrimPrefix(rest, "=")
	return key, strings.TrimSpace(rest)
}

func stripSSHComment(s string) string {
	inQuote := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuote = !inQuote
		case '#':
			if !inQuote {
				return s[:i]
			}
		}
	}
	return s
}

func splitFieldsRespectingQuotes(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			inQuote = !inQuote
		case !inQuote && (c == ' ' || c == '\t'):
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func unquoteSSH(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

func expandHome(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
	}
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}
