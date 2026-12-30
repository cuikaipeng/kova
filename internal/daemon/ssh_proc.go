package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/sshconn"
	"kero/internal/sshprofile"
)

// sshProc implements paneProc on top of a pure-Go sshconn.Conn so an SSH
// session lives inside kerod, survives closing the desktop window, and shares
// its multiplexed connection with SFTP.
type sshProc struct {
	pane *pane

	pr      *io.PipeReader
	pw      *io.PipeWriter
	outPipe *sshOutputPipe
	tracker sshLineTracker
	profID  string

	cancel context.CancelFunc
	exited chan struct{}

	mu         sync.Mutex
	conn       *sshconn.Conn
	sess       *ssh.Session
	stdin      io.WriteCloser
	cols, rows int
	code       int
	closed     bool
	// reportedExit is true when sshProc already printed a disconnect/error
	// notice directly into the terminal stream.
	reportedExit bool

	statsMu   sync.Mutex
	statsPrev *sshStatsPrev
}

func (d *Daemon) loadSSHProfiles() ([]sshprofile.Profile, error) {
	if d.sshProfiles != nil {
		return d.sshProfiles()
	}
	return sshprofile.Load()
}

func (d *Daemon) sshSecretStore() secret.Store {
	if d.sshSecrets != nil {
		return d.sshSecrets
	}
	return secret.Default()
}

func (d *Daemon) sshKnownHostsPath() string {
	if d.sshKnownHosts != "" {
		return d.sshKnownHosts
	}
	return sshconn.DefaultKnownHostsPath()
}

// startSSH attaches a new built-in SSH session to pane s using s.info.SSH.ProfileID.
func (s *pane) startSSH(trustKeys []string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("session %s is closed", s.info.ID)
	}
	if s.proc != nil {
		s.mu.Unlock()
		return fmt.Errorf("session %s is running", s.info.ID)
	}
	if s.info.SSH == nil || s.info.SSH.ProfileID == "" {
		s.mu.Unlock()
		return errors.New("pane has no SSH profile")
	}
	profileID := s.info.SSH.ProfileID
	cols, rows := s.info.Cols, s.info.Rows
	s.mu.Unlock()

	cfg, err := s.d.loadSSHConfig()
	if err != nil {
		return err
	}
	profiles := cfg.Profiles
	identities := cfg.Identities
	prof := sshprofile.Find(profiles, profileID)
	if prof == nil {
		return fmt.Errorf("SSH profile %q not found", profileID)
	}
	chain, err := sshprofile.ResolveJumpChain(profileID, profiles)
	if err != nil {
		return err
	}
	var jumpNames []string
	for _, h := range chain[:len(chain)-1] {
		jumpNames = append(jumpNames, h.EffectiveName())
	}

	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	proc := &sshProc{
		pane:    s,
		pr:      pr,
		pw:      pw,
		outPipe: newSSHOutputPipe(pw, prof.Encoding),
		profID:  prof.ID,
		cancel:  cancel,
		exited:  make(chan struct{}),
		cols:    max(cols, 1),
		rows:    max(rows, 1),
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		_ = pw.Close()
		_ = pr.Close()
		return fmt.Errorf("session %s is closed", s.info.ID)
	}
	if s.proc != nil {
		s.mu.Unlock()
		cancel()
		_ = pw.Close()
		_ = pr.Close()
		return fmt.Errorf("session %s is running", s.info.ID)
	}
	s.proc = proc
	s.idleHistorySet = false
	s.idleHistory = nil
	s.shellPID = 0
	s.info.PID = 0
	s.info.Shell = "ssh"
	s.info.Title = ""
	s.info.ExitCode = 0
	s.info.Status = proto.Working
	s.sshOSC7 = false
	s.sshTitleDir = false
	s.info.SSH = &proto.SSHPane{
		ProfileID: prof.ID,
		Name:      prof.EffectiveName(),
		Host:      prof.Host,
		Port:      prof.EffectivePort(),
		User:      prof.EffectiveUser(),
		Group:     prof.Group,
		Color:     prof.Color,
		JumpChain: jumpNames,
		State:     "connecting",
		Encoding:  prof.Encoding,
	}
	s.info.Dir = prof.RemoteDir
	s.mu.Unlock()
	s.d.changed()

	go s.pump(proc)
	go proc.run(ctx, *prof, profiles, identities, slices.Clone(trustKeys))
	return nil
}

func (p *sshProc) writeBanner(s string) {
	_, _ = io.WriteString(p.pw, s)
}

func (p *sshProc) run(ctx context.Context, prof sshprofile.Profile, profiles []sshprofile.Profile, identities []sshprofile.Identity, trustKeys []string) {
	finish := func(code int, errMsg string, prompt *proto.SSHHostKeyPrompt, reported bool) {
		p.mu.Lock()
		p.code = code
		p.reportedExit = reported
		conn := p.conn
		sess := p.sess
		p.conn, p.sess, p.stdin = nil, nil, nil
		p.mu.Unlock()

		if sess != nil {
			_ = sess.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		if p.outPipe != nil {
			p.outPipe.SetRecorder(nil)
		}

		p.pane.mu.Lock()
		if p.pane.info.SSH != nil {
			p.pane.info.SSH.State = "disconnected"
			p.pane.info.SSH.Error = errMsg
			p.pane.info.SSH.HostKeyPrompt = prompt
			p.pane.info.SSH.Recording = false
		}
		p.pane.mu.Unlock()

		_ = p.pw.Close()
		close(p.exited)
	}

	conn, err := sshconn.Dial(ctx, sshconn.DialOptions{
		ProfileID:      prof.ID,
		Profiles:       profiles,
		Identities:     identities,
		Secrets:        p.pane.d.sshSecretStore(),
		KnownHostsPath: p.pane.d.sshKnownHostsPath(),
		TrustHostKeys:  trustKeys,
		OnStatus: func(msg string) {
			p.writeBanner("\x1b[2m" + msg + "\x1b[0m\r\n")
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			finish(1, "canceled", nil, true)
			return
		}
		var unk *sshconn.HostKeyUnknownError
		if errors.As(err, &unk) {
			prompt := &proto.SSHHostKeyPrompt{
				ProfileName: unk.ProfileName,
				Host:        unk.Host,
				Addr:        unk.Addr,
				KeyType:     unk.KeyType,
				Fingerprint: unk.Fingerprint,
				KeyLine:     unk.KeyLine,
			}
			p.writeBanner(fmt.Sprintf("\r\n\x1b[33mHost key verification required for %s (%s)\x1b[0m\r\n\x1b[2mFingerprint: %s\x1b[0m\r\n",
				unk.Addr, unk.KeyType, unk.Fingerprint))
			finish(1, unk.Error(), prompt, true)
			return
		}
		var chg *sshconn.HostKeyChangedError
		if errors.As(err, &chg) {
			prompt := &proto.SSHHostKeyPrompt{
				ProfileName:         chg.ProfileName,
				Host:                chg.Host,
				Addr:                chg.Addr,
				KeyType:             chg.KeyType,
				Fingerprint:         chg.Fingerprint,
				KeyLine:             chg.KeyLine,
				Changed:             true,
				PreviousKeyType:     chg.PreviousKeyType,
				PreviousFingerprint: chg.PreviousFingerprint,
				KnownHostsPath:      chg.KnownHostsPath,
			}
			p.writeBanner(fmt.Sprintf("\r\n\x1b[31mREMOTE HOST IDENTIFICATION HAS CHANGED for %s\x1b[0m\r\n\x1b[2mNew key: %s %s\r\nKnown hosts: %s\x1b[0m\r\n",
				chg.Addr, chg.KeyType, chg.Fingerprint, chg.KnownHostsPath))
			finish(1, chg.Error(), prompt, true)
			return
		}
		p.writeBanner("\r\n\x1b[31mSSH connection failed: " + err.Error() + "\x1b[0m\r\n")
		finish(1, err.Error(), nil, true)
		return
	}

	sess, err := conn.Client().NewSession()
	if err != nil {
		_ = conn.Close()
		p.writeBanner("\r\n\x1b[31mFailed to open SSH session: " + err.Error() + "\x1b[0m\r\n")
		finish(1, err.Error(), nil, true)
		return
	}

	if prof.ForwardAgent {
		if ferr := conn.ForwardAgent(sess); ferr != nil {
			p.writeBanner("\x1b[33mWarning: agent forwarding unavailable: " + ferr.Error() + "\x1b[0m\r\n")
		}
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		_ = conn.Close()
		p.writeBanner("\r\n\x1b[31mFailed to open stdin pipe: " + err.Error() + "\x1b[0m\r\n")
		finish(1, err.Error(), nil, true)
		return
	}
	sess.Stdout = p.outPipe
	sess.Stderr = p.outPipe

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = sess.Close()
		_ = conn.Close()
		finish(1, "closed", nil, true)
		return
	}
	cols, rows := p.cols, p.rows
	p.mu.Unlock()

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		_ = sess.Close()
		_ = conn.Close()
		p.writeBanner("\r\n\x1b[31mFailed to request remote PTY: " + err.Error() + "\x1b[0m\r\n")
		finish(1, err.Error(), nil, true)
		return
	}

	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		_ = conn.Close()
		p.writeBanner("\r\n\x1b[31mFailed to start remote shell: " + err.Error() + "\x1b[0m\r\n")
		finish(1, err.Error(), nil, true)
		return
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = sess.Close()
		_ = conn.Close()
		finish(1, "closed", nil, true)
		return
	}
	p.conn = conn
	p.sess = sess
	p.stdin = stdin
	// Sync size if a resize arrived while RequestPty was in flight.
	curCols, curRows := p.cols, p.rows
	p.mu.Unlock()

	if curCols != cols || curRows != rows {
		_ = sess.WindowChange(curRows, curCols)
	}

	p.pane.mu.Lock()
	if p.pane.info.SSH != nil {
		p.pane.info.SSH.State = "connected"
		p.pane.info.SSH.Error = ""
		p.pane.info.SSH.HostKeyPrompt = nil
	}
	p.pane.setStatus(proto.Idle)
	p.pane.mu.Unlock()
	p.pane.d.changed()

	// Discover remote home / working directory over SFTP asynchronously so
	// the Files panel opens immediately at the remote home or configured dir.
	go p.discoverRemoteHome(conn, prof.RemoteDir)
	// Start any AutoStart port forwards attached to this profile.
	go p.pane.d.startAutoForwards(prof.ID)

	// Send optional initial cd / startup command.
	if prof.RemoteDir != "" {
		_, _ = io.WriteString(stdin, "cd "+posixShellQuote(prof.RemoteDir)+"\n")
	}
	if prof.StartupCmd != "" {
		_, _ = io.WriteString(stdin, prof.StartupCmd+"\n")
	}

	waitErr := sess.Wait()
	code := 0
	errMsg := ""
	reported := false
	if waitErr != nil {
		var exitErr *ssh.ExitError
		var missingErr *ssh.ExitMissingError
		switch {
		case errors.As(waitErr, &exitErr):
			code = exitErr.ExitStatus()
		case errors.As(waitErr, &missingErr):
			code = 1
			errMsg = "connection closed"
			p.writeBanner("\r\n\x1b[2m[SSH connection closed]\x1b[0m\r\n")
			reported = true
		default:
			code = 1
			errMsg = waitErr.Error()
			p.writeBanner("\r\n\x1b[2m[SSH disconnected: " + errMsg + "]\x1b[0m\r\n")
			reported = true
		}
	}
	finish(code, errMsg, nil, reported)
}

func (p *sshProc) discoverRemoteHome(conn *sshconn.Conn, remoteDir string) {
	sc, err := conn.SFTP()
	if err != nil {
		return
	}
	wd, err := sc.Getwd()
	if err != nil || wd == "" {
		return
	}
	wd = path.Clean(wd)
	dir := wd
	if remoteDir != "" {
		if strings.HasPrefix(remoteDir, "~/") {
			dir = path.Clean(path.Join(wd, remoteDir[2:]))
		} else if remoteDir == "~" {
			dir = wd
		} else if strings.HasPrefix(remoteDir, "/") {
			dir = path.Clean(remoteDir)
		} else {
			dir = path.Clean(path.Join(wd, remoteDir))
		}
	}
	p.pane.mu.Lock()
	changed := false
	if p.pane.info.SSH != nil && p.pane.info.SSH.Home != wd {
		p.pane.info.SSH.Home = wd
		changed = true
	}
	if !p.pane.sshOSC7 {
		if raw, ok := extractSSHTitlePath(p.pane.info.Title); ok {
			p.pane.sshTitleDir = true
			if d := resolveRemotePath(raw, wd); d != "" {
				dir = d
			}
		} else if !p.pane.sshTitleDir && p.pane.term != nil {
			if raw, ok := extractSSHPromptPath(p.pane.screen()); ok {
				if d := resolveRemotePath(raw, wd); d != "" {
					dir = d
				}
			}
		}
	}
	if p.pane.info.Dir == "" || p.pane.info.Dir == remoteDir {
		if p.pane.info.Dir != dir {
			p.pane.info.Dir = dir
			changed = true
		}
	}
	p.pane.mu.Unlock()
	if changed {
		p.pane.d.changed()
	}
}

func (p *sshProc) Read(b []byte) (int, error) {
	return p.pr.Read(b)
}

func (p *sshProc) setRecorder(rec *sessionRecorder) *sessionRecorder {
	if p.outPipe == nil {
		return nil
	}
	return p.outPipe.SetRecorder(rec)
}

func (p *sshProc) setEncoding(enc string) {
	if p.outPipe != nil {
		p.outPipe.SetEncoding(enc)
	}
}

func (p *sshProc) Write(b []byte) (int, error) {
	p.mu.Lock()
	stdin := p.stdin
	p.mu.Unlock()
	if stdin == nil {
		return len(b), nil
	}
	sensitive := p.outPipe != nil && p.outPipe.LastPromptSensitive()
	if cmds := p.tracker.Feed(b, sensitive); len(cmds) > 0 && p.profID != "" {
		hs := p.pane.d.historyStore()
		for _, cmd := range cmds {
			hs.Record(p.profID, cmd)
		}
	}
	out := b
	if p.outPipe != nil {
		if enc := p.outPipe.Encoding(); enc != "" {
			out = encodeSSHInput(enc, b)
		}
	}
	if _, err := stdin.Write(out); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (p *sshProc) Resize(cols, rows, cellW, cellH int) error {
	cols, rows = max(cols, 1), max(rows, 1)
	p.mu.Lock()
	p.cols, p.rows = cols, rows
	sess := p.sess
	p.mu.Unlock()
	if sess == nil {
		return nil
	}
	// ssh.Session.WindowChange takes (height=rows, width=cols).
	return sess.WindowChange(rows, cols)
}

func (p *sshProc) PID() int              { return 0 }
func (p *sshProc) Foreground() int       { return 0 }
func (p *sshProc) ClearScreen()          {}
func (p *sshProc) Exited() <-chan struct{} { return p.exited }

func (p *sshProc) ExitCode() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.code
}

func (p *sshProc) SFTP() (*sftp.Client, error) {
	p.mu.Lock()
	conn := p.conn
	p.mu.Unlock()
	if conn == nil {
		return nil, errors.New("SSH session is not connected")
	}
	return conn.SFTP()
}

func (p *sshProc) sshClient() (*ssh.Client, error) {
	p.mu.Lock()
	conn := p.conn
	p.mu.Unlock()
	if conn == nil {
		return nil, errors.New("SSH session is not connected")
	}
	cl := conn.Client()
	if cl == nil {
		return nil, errors.New("SSH session is not connected")
	}
	return cl, nil
}

func (p *sshProc) Close() error {
	p.mu.Lock()
	p.closed = true
	conn := p.conn
	sess := p.sess
	stdin := p.stdin
	p.mu.Unlock()
	p.cancel()
	if stdin != nil {
		_ = stdin.Close()
	}
	if sess != nil {
		_ = sess.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if p.outPipe != nil {
		p.outPipe.SetRecorder(nil)
	}
	_ = p.pw.Close()
	return nil
}

func (p *sshProc) Kill() {
	_ = p.Close()
}

// sshTest implements the `ssh.test` control RPC.
func (d *Daemon) sshTest(p proto.SSHTestParams) (proto.SSHTestResult, error) {
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return proto.SSHTestResult{}, err
	}
	profiles := cfg.Profiles
	chain, err := sshprofile.ResolveJumpChain(p.ProfileID, profiles)
	if err != nil {
		return proto.SSHTestResult{OK: false, Error: err.Error()}, nil
	}
	var jumps []string
	for _, h := range chain[:len(chain)-1] {
		jumps = append(jumps, h.EffectiveName())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dur, err := sshconn.Test(ctx, sshconn.DialOptions{
		ProfileID:      p.ProfileID,
		Profiles:       profiles,
		Identities:     cfg.Identities,
		Secrets:        d.sshSecretStore(),
		KnownHostsPath: d.sshKnownHostsPath(),
		TrustHostKeys:  p.TrustHostKeys,
	})
	if err != nil {
		var unk *sshconn.HostKeyUnknownError
		if errors.As(err, &unk) {
			return proto.SSHTestResult{
				OK:        false,
				JumpChain: jumps,
				Error:     unk.Error(),
				HostKeyPrompt: &proto.SSHHostKeyPrompt{
					ProfileName: unk.ProfileName,
					Host:        unk.Host,
					Addr:        unk.Addr,
					KeyType:     unk.KeyType,
					Fingerprint: unk.Fingerprint,
					KeyLine:     unk.KeyLine,
				},
			}, nil
		}
		var chg *sshconn.HostKeyChangedError
		if errors.As(err, &chg) {
			return proto.SSHTestResult{
				OK:        false,
				JumpChain: jumps,
				Error:     chg.Error(),
				HostKeyPrompt: &proto.SSHHostKeyPrompt{
					ProfileName:         chg.ProfileName,
					Host:                chg.Host,
					Addr:                chg.Addr,
					KeyType:             chg.KeyType,
					Fingerprint:         chg.Fingerprint,
					KeyLine:             chg.KeyLine,
					Changed:             true,
					PreviousKeyType:     chg.PreviousKeyType,
					PreviousFingerprint: chg.PreviousFingerprint,
					KnownHostsPath:      chg.KnownHostsPath,
				},
			}, nil
		}
		return proto.SSHTestResult{OK: false, JumpChain: jumps, Error: err.Error()}, nil
	}
	return proto.SSHTestResult{OK: true, DurationMs: dur.Milliseconds(), JumpChain: jumps}, nil
}

// sshTrust persists an approved host key line to known_hosts (or replaces
// conflicting entries for Addr when Replace is set).
func (d *Daemon) sshTrust(p proto.SSHTrustParams) error {
	if p.Replace {
		return sshconn.ReplaceHostKey(d.sshKnownHostsPath(), p.Addr, p.KeyLine)
	}
	return sshconn.TrustHostKey(d.sshKnownHostsPath(), p.KeyLine)
}

// sshReconnect reconnects an existing SSH pane, optionally trusting or
// replacing a host key line first.
func (d *Daemon) sshReconnect(p proto.SSHReconnectParams) error {
	pn := d.findPane(p.ID)
	if pn == nil {
		return fmt.Errorf("no session or pane %q", p.ID)
	}
	for _, line := range p.TrustHostKeys {
		if strings.TrimSpace(line) != "" {
			var err error
			if p.ReplaceHostKeys {
				err = sshconn.ReplaceHostKey(d.sshKnownHostsPath(), p.ReplaceAddr, line)
			} else {
				err = sshconn.TrustHostKey(d.sshKnownHostsPath(), line)
			}
			if err != nil {
				return err
			}
		}
	}
	pn.restartMu.Lock()
	defer pn.restartMu.Unlock()

	pn.mu.Lock()
	if pn.closed || pn.removing {
		pn.mu.Unlock()
		return fmt.Errorf("session %s is closed", pn.info.ID)
	}
	if !pn.info.IsSSH() {
		pn.mu.Unlock()
		return fmt.Errorf("pane %s is not an SSH session", pn.info.ID)
	}
	oldProc := pn.proc
	pn.proc = nil
	pn.info.SSH.HostKeyPrompt = nil
	pn.info.SSH.Error = ""
	pn.info.Unread, pn.info.Message, pn.info.ExitCode = false, "", 0
	if pn.term != nil {
		pn.term.Feed([]byte("\r\n\x1b[0;2m[Reconnecting...]\x1b[0m\r\n"))
		pn.frame()
	}
	pn.mu.Unlock()

	if oldProc != nil {
		_ = oldProc.Close()
	}
	return pn.startSSH(p.TrustHostKeys)
}

func posixShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
