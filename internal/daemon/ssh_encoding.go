package daemon

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"

	"kero/internal/proto"
	"kero/internal/sshhistory"
	"kero/internal/sshprofile"
)

func lookupTextEncoding(name string) encoding.Encoding {
	switch sshprofile.NormalizeEncoding(name) {
	case "gb18030":
		return simplifiedchinese.GB18030
	case "big5":
		return traditionalchinese.Big5
	case "shift-jis":
		return japanese.ShiftJIS
	case "iso-8859-1":
		return charmap.ISO8859_1
	default:
		return nil // UTF-8 passthrough
	}
}

// sshOutputPipe sits between the remote SSH session's stdout/stderr and the
// pane's Ghostty terminal pipe. It handles live character-encoding decoding
// (with partial multibyte buffering across packets), tees decoded output into
// an optional sessionRecorder (REC), and tracks whether the latest prompt looks
// like a password prompt (so command history never captures typed passwords).
type sshOutputPipe struct {
	mu      sync.Mutex
	dst     io.Writer
	encName string
	dec     transform.Transformer
	tail    []byte
	rec     *sessionRecorder

	lastPromptSensitive bool
}

func newSSHOutputPipe(dst io.Writer, encName string) *sshOutputPipe {
	op := &sshOutputPipe{dst: dst}
	op.SetEncoding(encName)
	return op
}

func (o *sshOutputPipe) SetEncoding(name string) {
	norm := sshprofile.NormalizeEncoding(name)
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.encName == norm {
		return
	}
	o.encName = norm
	o.tail = nil
	if enc := lookupTextEncoding(norm); enc != nil {
		o.dec = enc.NewDecoder()
	} else {
		o.dec = nil
	}
}

func (o *sshOutputPipe) Encoding() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.encName
}

func (o *sshOutputPipe) SetRecorder(rec *sessionRecorder) *sessionRecorder {
	o.mu.Lock()
	prev := o.rec
	o.rec = rec
	o.mu.Unlock()
	if prev != nil && prev != rec {
		prev.Close()
	}
	return prev
}

func (o *sshOutputPipe) LastPromptSensitive() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lastPromptSensitive
}

func (o *sshOutputPipe) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	o.mu.Lock()
	dec := o.dec
	var out []byte
	if dec == nil {
		out = p
	} else {
		in := p
		if len(o.tail) > 0 {
			in = append(append([]byte(nil), o.tail...), p...)
			o.tail = nil
		}
		buf := make([]byte, len(in)*3+16)
		nDst, nSrc, err := dec.Transform(buf, in, false)
		out = buf[:nDst]
		if err == transform.ErrShortSrc && nSrc < len(in) {
			o.tail = append(o.tail[:0], in[nSrc:]...)
		} else if err != nil && nSrc < len(in) {
			// Best-effort fallback for invalid bytes in mixed streams.
			out = append(out, in[nSrc:]...)
			dec.Reset()
		}
	}
	rec := o.rec
	if len(out) > 0 {
		o.lastPromptSensitive = looksLikePasswordPrompt(out)
	}
	o.mu.Unlock()

	if len(out) == 0 {
		return len(p), nil
	}
	if rec != nil {
		rec.Write(out)
	}
	_, err := o.dst.Write(out)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

func encodeSSHInput(encName string, utf8In []byte) []byte {
	enc := lookupTextEncoding(encName)
	if enc == nil || len(utf8In) == 0 {
		return utf8In
	}
	out, _, err := transform.Bytes(enc.NewEncoder(), utf8In)
	if err != nil {
		return utf8In
	}
	return out
}

func looksLikePasswordPrompt(chunk []byte) bool {
	if len(chunk) > 256 {
		chunk = chunk[len(chunk)-256:]
	}
	s := strings.TrimSpace(string(chunk))
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	return strings.HasSuffix(low, "password:") ||
		strings.HasSuffix(low, "passphrase:") ||
		strings.Contains(low, "password for ") ||
		strings.HasSuffix(s, "密码:") ||
		strings.HasSuffix(s, "密码：") ||
		strings.HasSuffix(s, "口令:") ||
		strings.HasSuffix(s, "口令：")
}

// sshLineTracker captures completed command lines typed into an SSH pane so
// per-server command history learns what the user runs without recording
// password prompts or control sequences.
type sshLineTracker struct {
	mu    sync.Mutex
	buf   []byte
	inEsc bool
}

func (t *sshLineTracker) Feed(p []byte, sensitive bool) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sensitive {
		t.buf = t.buf[:0]
		return nil
	}
	var cmds []string
	for _, b := range p {
		if t.inEsc {
			if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '~' {
				t.inEsc = false
			}
			continue
		}
		switch b {
		case 0x1b: // ESC sequence (arrows, etc.)
			t.inEsc = true
		case '\r', '\n':
			if len(t.buf) > 0 {
				cmds = append(cmds, string(t.buf))
				t.buf = t.buf[:0]
			}
		case 0x7f, 0x08: // Backspace
			if len(t.buf) > 0 {
				// Trim trailing UTF-8 rune cleanly.
				i := len(t.buf) - 1
				for i > 0 && (t.buf[i]&0xc0) == 0x80 {
					i--
				}
				t.buf = t.buf[:i]
			}
		case 0x03, 0x15, 0x04: // Ctrl+C, Ctrl+U, Ctrl+D
			t.buf = t.buf[:0]
		default:
			if b >= 0x20 || b == '\t' {
				if len(t.buf) < 2048 {
					t.buf = append(t.buf, b)
				}
			}
		}
	}
	return cmds
}

// sshSetEncoding switches a connected SSH pane's character encoding live.
func (d *Daemon) sshSetEncoding(p proto.SSHEncodingParams) error {
	pn := d.findPane(p.Pane)
	if pn == nil {
		return fmt.Errorf("no pane %q", p.Pane)
	}
	enc := sshprofile.NormalizeEncoding(p.Encoding)
	pn.mu.Lock()
	if !pn.info.IsSSH() {
		pn.mu.Unlock()
		return fmt.Errorf("pane %q is not an SSH pane", p.Pane)
	}
	proc, _ := pn.proc.(*sshProc)
	pn.info.SSH.Encoding = enc
	pn.mu.Unlock()
	if proc != nil {
		proc.setEncoding(enc)
	}
	d.changed()
	return nil
}

// sshHistorySuggest returns ranked command suggestions for profileID.
func (d *Daemon) sshHistorySuggest(p proto.SSHHistoryParams) []proto.SSHHistoryEntry {
	return d.historyStore().Suggest(p.ProfileID, p.Query, p.Limit)
}

func (d *Daemon) historyStore() *sshhistory.Store {
	d.histMu.Lock()
	defer d.histMu.Unlock()
	if d.sshHistory == nil {
		p := ""
		if d.sshHistDir != "" {
			p = filepath.Join(d.sshHistDir, "ssh_history.json")
		}
		d.sshHistory = sshhistory.New(p)
	}
	return d.sshHistory
}
