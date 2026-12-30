package daemon

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kero/internal/proto"
)

// sessionRecorder writes ANSI-stripped terminal output for an SSH pane on a
// dedicated background goroutine so disk I/O never stalls terminal streaming.
type sessionRecorder struct {
	path   string
	ch     chan []byte
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	closed bool
}

func defaultSSHLogPath(name, host string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = proto.Home()
	}
	dir := filepath.Join(home, "Documents", "Kova Logs")
	clean := func(s string) string {
		s = strings.TrimSpace(s)
		var b strings.Builder
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
				b.WriteRune(r)
			} else if r == ' ' || r == '@' || r == ':' || r == '/' {
				b.WriteByte('-')
			}
		}
		out := strings.Trim(b.String(), "-.")
		if out == "" {
			return "ssh"
		}
		return out
	}
	base := fmt.Sprintf("%s-%s-%s.log", clean(name), clean(host), time.Now().Format("20060102-150405"))
	return filepath.Join(dir, base)
}

func newSessionRecorder(logPath, header string) (*sessionRecorder, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	if header != "" {
		_, _ = f.WriteString(header)
	}
	r := &sessionRecorder{
		path: logPath,
		ch:   make(chan []byte, 256),
		done: make(chan struct{}),
	}
	go r.loop(f)
	return r, nil
}

func (r *sessionRecorder) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	cp := append([]byte(nil), p...)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	select {
	case r.ch <- cp:
	default:
		// Drop under extreme backpressure rather than stalling the PTY.
	}
	r.mu.Unlock()
}

func (r *sessionRecorder) Close() {
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		close(r.ch)
		r.mu.Unlock()
		<-r.done
	})
}

func (r *sessionRecorder) loop(f *os.File) {
	defer close(r.done)
	defer f.Close()
	bw := bufio.NewWriterSize(f, 16<<10)
	var strip ansiStripper
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case chunk, ok := <-r.ch:
			if !ok {
				_ = bw.Flush()
				return
			}
			cleaned := strip.Feed(chunk)
			if len(cleaned) > 0 {
				_, _ = bw.Write(cleaned)
			}
		case <-ticker.C:
			_ = bw.Flush()
		}
	}
}

// ansiStripper is a streaming state machine that strips ANSI CSI, OSC, DCS,
// and single-character ESC sequences across arbitrary chunk boundaries while
// preserving UTF-8 text and newlines cleanly.
type ansiStripper struct {
	state int
	buf   bytes.Buffer
}

const (
	stripNormal = iota
	stripESC
	stripCSI
	stripOSC
	stripOSCESC
	stripDCS
	stripDCSESC
)

func (a *ansiStripper) Feed(p []byte) []byte {
	a.buf.Reset()
	for _, b := range p {
		switch a.state {
		case stripNormal:
			switch b {
			case 0x1b: // ESC
				a.state = stripESC
			case '\r':
				// Skip CR before LF; terminal output uses CRLF.
			case 0x07, 0x00:
				// Skip BEL / NUL.
			default:
				a.buf.WriteByte(b)
			}
		case stripESC:
			switch b {
			case '[':
				a.state = stripCSI
			case ']':
				a.state = stripOSC
			case 'P', 'X', '^', '_':
				a.state = stripDCS
			case '(', ')', '*', '+', '#', '%':
				// Consume 1 more designator byte via CSI-like exit? Use normal after skipping next.
				a.state = stripCSI
			default:
				a.state = stripNormal
			}
		case stripCSI:
			if b >= 0x40 && b <= 0x7e {
				a.state = stripNormal
			}
		case stripOSC:
			if b == 0x07 {
				a.state = stripNormal
			} else if b == 0x1b {
				a.state = stripOSCESC
			}
		case stripOSCESC:
			if b == '\\' {
				a.state = stripNormal
			} else {
				a.state = stripOSC
			}
		case stripDCS:
			if b == 0x1b {
				a.state = stripDCSESC
			}
		case stripDCSESC:
			if b == '\\' {
				a.state = stripNormal
			} else {
				a.state = stripDCS
			}
		}
	}
	return a.buf.Bytes()
}

// sshLogStart begins recording an SSH pane's stripped terminal output to disk.
func (d *Daemon) sshLogStart(p proto.SSHLogParams) (proto.SSHLogResult, error) {
	pn := d.findPane(p.Pane)
	if pn == nil {
		return proto.SSHLogResult{}, fmt.Errorf("no pane %q", p.Pane)
	}
	pn.mu.Lock()
	if !pn.info.IsSSH() {
		pn.mu.Unlock()
		return proto.SSHLogResult{}, fmt.Errorf("pane %q is not an SSH pane", p.Pane)
	}
	proc, _ := pn.proc.(*sshProc)
	name, host, user := pn.info.SSH.Name, pn.info.SSH.Host, pn.info.SSH.User
	pn.mu.Unlock()
	if proc == nil {
		return proto.SSHLogResult{}, fmt.Errorf("SSH session is disconnected")
	}

	logPath := strings.TrimSpace(p.Path)
	if logPath == "" {
		logPath = defaultSSHLogPath(name, host)
	}
	header := fmt.Sprintf("# Kova SSH Session Log — %s (%s@%s) — %s\n", name, user, host, time.Now().Format(time.RFC3339))
	rec, err := newSessionRecorder(logPath, header)
	if err != nil {
		return proto.SSHLogResult{}, err
	}

	proc.setRecorder(rec)
	pn.mu.Lock()
	if pn.info.SSH != nil {
		pn.info.SSH.Recording = true
		pn.info.SSH.LogPath = logPath
	}
	pn.mu.Unlock()
	d.changed()
	return proto.SSHLogResult{Recording: true, Path: logPath}, nil
}

// sshLogStop stops recording an SSH pane's terminal output and flushes the file.
func (d *Daemon) sshLogStop(p proto.SSHLogParams) (proto.SSHLogResult, error) {
	pn := d.findPane(p.Pane)
	if pn == nil {
		return proto.SSHLogResult{}, fmt.Errorf("no pane %q", p.Pane)
	}
	pn.mu.Lock()
	if !pn.info.IsSSH() {
		pn.mu.Unlock()
		return proto.SSHLogResult{}, fmt.Errorf("pane %q is not an SSH pane", p.Pane)
	}
	proc, _ := pn.proc.(*sshProc)
	lastPath := pn.info.SSH.LogPath
	pn.mu.Unlock()

	if proc != nil {
		if prev := proc.setRecorder(nil); prev != nil {
			lastPath = prev.path
		}
	}
	pn.mu.Lock()
	if pn.info.SSH != nil {
		pn.info.SSH.Recording = false
		if lastPath != "" {
			pn.info.SSH.LogPath = lastPath
		}
	}
	pn.mu.Unlock()
	d.changed()
	return proto.SSHLogResult{Recording: false, Path: lastPath}, nil
}
