package daemon

import (
	"path"
	"strings"
)

// extractSSHTitlePath extracts a POSIX directory path from a remote shell's
// OSC 0 / OSC 2 window title (e.g. CentOS/RHEL/Alibaba Cloud Linux
// "root@host:/etc/nginx", Ubuntu/Debian "ubuntu@host: ~/app", "(venv) user@host: /opt",
// or zsh/fish standalone "~", "~/dir", "/etc/nginx").
func extractSSHTitlePath(title string) (string, bool) {
	t := strings.TrimSpace(title)
	if t == "" || strings.ContainsAny(t, "\r\n\x00") {
		return "", false
	}

	// Pattern A: optional (env)/[tag] prefixes followed by user@host:<path>
	rest := stripLeadingTags(t)
	if colon := strings.IndexByte(rest, ':'); colon > 0 {
		prefix := rest[:colon]
		if user, host, ok := strings.Cut(prefix, "@"); ok && isSSHIdent(user) && isSSHIdent(host) {
			p := strings.TrimSpace(rest[colon+1:])
			if isRemoteDirPath(p) {
				return p, true
			}
			return "", false
		}
	}

	// Pattern B: standalone POSIX path title ("~", "/", "~/sub", "/etc/nginx")
	// without whitespace so command lines like "/usr/bin/python3 app.py" are ignored.
	if !strings.ContainsAny(t, " \t") && isRemoteDirPath(t) {
		return t, true
	}
	return "", false
}

// extractSSHPromptPath extracts an explicit POSIX path ("/", "~", "/...", "~/...")
// from the last non-empty line of a terminal screen when a remote shell does not
// emit OSC 7 or OSC 0/2 directory titles. Relative basenames like "[root@host nginx]#"
// are ignored so we never guess an ambiguous path.
func extractSSHPromptPath(screen string) (string, bool) {
	line := lastNonEmptyLine(screen)
	if line == "" {
		return "", false
	}
	rest := stripLeadingTags(line)

	// Format 1: CentOS / RHEL / Fedora / Arch bracket prompt: [user@host /path]# ...
	if strings.HasPrefix(rest, "[") {
		if closeIdx := strings.IndexByte(rest, ']'); closeIdx > 1 && closeIdx+1 < len(rest) {
			sigil := rest[closeIdx+1]
			if (sigil == '#' || sigil == '$' || sigil == '%') && (closeIdx+2 == len(rest) || rest[closeIdx+2] == ' ' || rest[closeIdx+2] == '\t') {
				inside := strings.TrimSpace(rest[1:closeIdx])
				if sp := strings.IndexAny(inside, " \t"); sp > 0 {
					userHost := inside[:sp]
					dir := strings.TrimSpace(inside[sp+1:])
					if user, host, ok := strings.Cut(userHost, "@"); ok && isSSHIdent(user) && isSSHIdent(host) && isRemoteDirPath(dir) {
						return dir, true
					}
				}
			}
		}
	}

	// Format 2: Debian / Ubuntu / Alpine / BusyBox prompt: user@host:/path# ...
	if colon := strings.IndexByte(rest, ':'); colon > 0 {
		prefix := rest[:colon]
		if user, host, ok := strings.Cut(prefix, "@"); ok && isSSHIdent(user) && isSSHIdent(host) {
			after := rest[colon+1:]
			// Find the prompt sigil (#, $, %) followed by EOL or whitespace.
			for i := 0; i < len(after); i++ {
				ch := after[i]
				if (ch == '#' || ch == '$' || ch == '%') && (i+1 == len(after) || after[i+1] == ' ' || after[i+1] == '\t') {
					dir := strings.TrimSpace(after[:i])
					if isRemoteDirPath(dir) {
						return dir, true
					}
					break
				}
			}
		}
	}

	return "", false
}

// resolveRemotePath expands "~" and "~/..." against POSIX home and cleans the
// resulting absolute POSIX path. Returns "" if raw is not a valid path or if
// home is needed to expand "~" and is not known yet.
func resolveRemotePath(raw, home string) string {
	raw = strings.TrimSpace(raw)
	if !isRemoteDirPath(raw) {
		return ""
	}
	if raw == "~" {
		if home == "" {
			return ""
		}
		return path.Clean(home)
	}
	if strings.HasPrefix(raw, "~/") {
		if home == "" {
			return ""
		}
		return path.Clean(path.Join(home, raw[2:]))
	}
	return path.Clean(raw)
}

func isRemoteDirPath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\r\n\t\x00") {
		return false
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		return true
	}
	if strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
		return true
	}
	return false
}

func isSSHIdent(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// stripLeadingTags strips leading "(venv) " or "(debian_chroot)" prefixes that
// shells prepend before "user@host".
func stripLeadingTags(s string) string {
	for {
		s = strings.TrimLeft(s, " \t")
		if len(s) < 2 || s[0] != '(' {
			return s
		}
		end := strings.IndexByte(s, ')')
		if end <= 1 || strings.ContainsAny(s[1:end], "/:\r\n") {
			return s
		}
		s = s[end+1:]
	}
}

func lastNonEmptyLine(screen string) string {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line
		}
	}
	return ""
}
