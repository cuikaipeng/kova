package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"kero/internal/proto"
	"kero/internal/sshconn"
	"kero/internal/sshprofile"
)

type activeForward struct {
	rule      sshprofile.PortForward
	handle    *sshconn.ForwardHandle
	ownedConn *sshconn.Conn // non-nil when dialed specifically for this tunnel
	lastErr   string
}

func (d *Daemon) loadSSHConfig() (sshprofile.Config, error) {
	if d.sshConfig != nil {
		return d.sshConfig()
	}
	if d.sshProfiles != nil {
		ps, err := d.sshProfiles()
		return sshprofile.Config{Profiles: ps}, err
	}
	return sshprofile.LoadConfig()
}

// findConnectedSSHClient looks for an existing live SSH pane connected to
// profileID so port forwards, batch exec, and MCP can reuse its multiplexed
// SSH connection without re-dialing.
func (d *Daemon) findConnectedSSHClient(profileID string) *ssh.Client {
	d.mu.Lock()
	var candidates []*pane
	for _, p := range d.panes {
		candidates = append(candidates, p)
	}
	d.mu.Unlock()
	for _, p := range candidates {
		p.mu.Lock()
		match := p.info.IsSSH() && p.info.SSH.ProfileID == profileID && p.info.SSH.State == "connected"
		proc, _ := p.proc.(*sshProc)
		p.mu.Unlock()
		if match && proc != nil {
			if cl, err := proc.sshClient(); err == nil && cl != nil {
				return cl
			}
		}
	}
	return nil
}

// sshForwardsList returns all configured port forwards enriched with live runtime state.
func (d *Daemon) sshForwardsList() ([]proto.SSHForwardStatus, error) {
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return nil, err
	}
	profNames := make(map[string]string, len(cfg.Profiles))
	for _, p := range cfg.Profiles {
		profNames[p.ID] = p.EffectiveName()
	}

	d.fwdMu.Lock()
	defer d.fwdMu.Unlock()

	out := make([]proto.SSHForwardStatus, 0, len(cfg.PortForwards))
	seen := map[string]bool{}
	for _, r := range cfg.PortForwards {
		r.Normalize()
		seen[r.ID] = true
		st := proto.SSHForwardStatus{
			ID:          r.ID,
			Name:        r.Name,
			ProfileID:   r.ProfileID,
			ProfileName: profNames[r.ProfileID],
			Kind:        string(r.Kind),
			BindAddr:    r.BindAddr,
			LocalPort:   r.LocalPort,
			RemoteHost:  r.RemoteHost,
			RemotePort:  r.RemotePort,
			AutoStart:   r.AutoStart,
		}
		if af := d.forwards[r.ID]; af != nil {
			st.Error = af.lastErr
			if af.handle != nil {
				select {
				case <-af.handle.Done():
				default:
					st.Running = true
					st.ListenAddr = af.handle.Addr()
					st.ActiveConns = af.handle.ActiveConns()
					st.BytesIn = af.handle.BytesIn()
					st.BytesOut = af.handle.BytesOut()
				}
			}
		}
		out = append(out, st)
	}
	// Clean up any stopped/removed forwards.
	for id, af := range d.forwards {
		if !seen[id] {
			if af.handle != nil {
				_ = af.handle.Close()
			}
			if af.ownedConn != nil {
				_ = af.ownedConn.Close()
			}
			delete(d.forwards, id)
		}
	}
	return out, nil
}

// sshForwardStart starts a saved port-forward rule by ID.
func (d *Daemon) sshForwardStart(id string) (proto.SSHForwardStatus, error) {
	if id == "" {
		return proto.SSHForwardStatus{}, errors.New("forward ID is required")
	}
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return proto.SSHForwardStatus{}, err
	}
	rule := sshprofile.FindForward(cfg.PortForwards, id)
	if rule == nil {
		return proto.SSHForwardStatus{}, fmt.Errorf("port forward %q not found", id)
	}
	r := *rule
	r.Normalize()
	if err := sshprofile.ValidateForward(r); err != nil {
		return proto.SSHForwardStatus{}, err
	}

	d.fwdMu.Lock()
	if af := d.forwards[r.ID]; af != nil && af.handle != nil {
		select {
		case <-af.handle.Done():
			if af.ownedConn != nil {
				_ = af.ownedConn.Close()
			}
			delete(d.forwards, r.ID)
		default:
			st := forwardStatusOf(r, cfg.Profiles, af)
			d.fwdMu.Unlock()
			return st, nil
		}
	}
	d.fwdMu.Unlock()

	var ownedConn *sshconn.Conn
	client := d.findConnectedSSHClient(r.ProfileID)
	if client == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		c, err := sshconn.Dial(ctx, sshconn.DialOptions{
			ProfileID:      r.ProfileID,
			Profiles:       cfg.Profiles,
			Identities:     cfg.Identities,
			Secrets:        d.sshSecretStore(),
			KnownHostsPath: d.sshKnownHostsPath(),
		})
		if err != nil {
			d.recordForwardErr(r, err.Error())
			return proto.SSHForwardStatus{}, err
		}
		ownedConn = c
		client = c.Client()
	}

	handle, err := sshconn.StartForward(client, r)
	if err != nil {
		if ownedConn != nil {
			_ = ownedConn.Close()
		}
		d.recordForwardErr(r, err.Error())
		return proto.SSHForwardStatus{}, err
	}

	af := &activeForward{
		rule:      r,
		handle:    handle,
		ownedConn: ownedConn,
	}
	d.fwdMu.Lock()
	if d.forwards == nil {
		d.forwards = map[string]*activeForward{}
	}
	d.forwards[r.ID] = af
	st := forwardStatusOf(r, cfg.Profiles, af)
	d.fwdMu.Unlock()

	// Tear down owned connection if tunnel stops, or stop tunnel if owned connection drops.
	go func() {
		if ownedConn != nil {
			select {
			case <-handle.Done():
				_ = ownedConn.Close()
			case <-ownedConn.Closed():
				_ = handle.Close()
			}
		} else {
			<-handle.Done()
		}
		d.fwdMu.Lock()
		if d.forwards[r.ID] == af {
			delete(d.forwards, r.ID)
		}
		d.fwdMu.Unlock()
	}()

	return st, nil
}

// sshForwardStop stops a running port forward by ID.
func (d *Daemon) sshForwardStop(id string) error {
	d.fwdMu.Lock()
	af := d.forwards[id]
	delete(d.forwards, id)
	d.fwdMu.Unlock()
	if af == nil {
		return nil
	}
	if af.handle != nil {
		_ = af.handle.Close()
	}
	if af.ownedConn != nil {
		_ = af.ownedConn.Close()
	}
	return nil
}

// stopAllForwards closes all active tunnels during daemon shutdown.
func (d *Daemon) stopAllForwards() {
	d.fwdMu.Lock()
	all := d.forwards
	d.forwards = nil
	d.fwdMu.Unlock()
	for _, af := range all {
		if af.handle != nil {
			_ = af.handle.Close()
		}
		if af.ownedConn != nil {
			_ = af.ownedConn.Close()
		}
	}
}

// startAutoForwards launches any AutoStart forwards configured for profileID
// right after an SSH session connects.
func (d *Daemon) startAutoForwards(profileID string) {
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return
	}
	for _, r := range cfg.PortForwards {
		if r.ProfileID == profileID && r.AutoStart {
			_, _ = d.sshForwardStart(r.ID)
		}
	}
}

func (d *Daemon) recordForwardErr(r sshprofile.PortForward, msg string) {
	d.fwdMu.Lock()
	if d.forwards == nil {
		d.forwards = map[string]*activeForward{}
	}
	d.forwards[r.ID] = &activeForward{rule: r, lastErr: msg}
	d.fwdMu.Unlock()
}

func forwardStatusOf(r sshprofile.PortForward, profiles []sshprofile.Profile, af *activeForward) proto.SSHForwardStatus {
	var pname string
	if p := sshprofile.Find(profiles, r.ProfileID); p != nil {
		pname = p.EffectiveName()
	}
	st := proto.SSHForwardStatus{
		ID:          r.ID,
		Name:        r.Name,
		ProfileID:   r.ProfileID,
		ProfileName: pname,
		Kind:        string(r.Kind),
		BindAddr:    r.BindAddr,
		LocalPort:   r.LocalPort,
		RemoteHost:  r.RemoteHost,
		RemotePort:  r.RemotePort,
		AutoStart:   r.AutoStart,
	}
	if af != nil {
		st.Error = af.lastErr
		if af.handle != nil {
			st.Running = true
			st.ListenAddr = af.handle.Addr()
			st.ActiveConns = af.handle.ActiveConns()
			st.BytesIn = af.handle.BytesIn()
			st.BytesOut = af.handle.BytesOut()
		}
	}
	return st
}

// sshExec runs a shell command or saved snippet concurrently across 1..N SSH profiles.
func (d *Daemon) sshExec(p proto.SSHExecParams) (proto.SSHExecResult, error) {
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return proto.SSHExecResult{}, err
	}
	cmd := p.Command
	if p.SnippetID != "" {
		sn := sshprofile.FindSnippet(cfg.Snippets, p.SnippetID)
		if sn == nil {
			return proto.SSHExecResult{}, fmt.Errorf("snippet %q not found", p.SnippetID)
		}
		cmd = sn.Command
	}
	if cmd == "" {
		return proto.SSHExecResult{}, errors.New("command is required")
	}
	if len(p.ProfileIDs) == 0 {
		return proto.SSHExecResult{}, errors.New("at least one target SSH profile is required")
	}

	timeout := time.Duration(p.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	conc := p.Concurrency
	if conc <= 0 {
		conc = 6
	}
	if conc > 16 {
		conc = 16
	}
	maxOut := p.MaxOutputBytes
	if maxOut <= 0 || maxOut > 512<<10 {
		maxOut = 128 << 10
	}

	results := make([]proto.SSHExecHostResult, len(p.ProfileIDs))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup

	for i, pid := range p.ProfileIDs {
		wg.Add(1)
		go func(idx int, profileID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			prof := sshprofile.Find(cfg.Profiles, profileID)
			if prof == nil {
				results[idx] = proto.SSHExecHostResult{
					ProfileID: profileID,
					ExitCode:  -1,
					Error:     fmt.Sprintf("SSH profile %q not found", profileID),
				}
				return
			}
			results[idx] = d.execOnProfile(cfg, *prof, cmd, timeout, maxOut)
		}(i, pid)
	}
	wg.Wait()
	return proto.SSHExecResult{Results: results}, nil
}

func (d *Daemon) execOnProfile(cfg sshprofile.Config, prof sshprofile.Profile, cmd string, timeout time.Duration, maxOut int) proto.SSHExecHostResult {
	start := time.Now()
	res := proto.SSHExecHostResult{
		ProfileID: prof.ID,
		Name:      prof.EffectiveName(),
		Host:      prof.Host,
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	client := d.findConnectedSSHClient(prof.ID)
	var owned *sshconn.Conn
	if client == nil {
		c, err := sshconn.Dial(ctx, sshconn.DialOptions{
			ProfileID:      prof.ID,
			Profiles:       cfg.Profiles,
			Identities:     cfg.Identities,
			Secrets:        d.sshSecretStore(),
			KnownHostsPath: d.sshKnownHostsPath(),
		})
		if err != nil {
			res.ExitCode = -1
			res.Error = err.Error()
			res.DurationMs = time.Since(start).Milliseconds()
			return res
		}
		owned = c
		defer owned.Close()
		client = c.Client()
	}

	sess, err := client.NewSession()
	if err != nil {
		res.ExitCode = -1
		res.Error = err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}
	defer sess.Close()

	stdout := &limitedBuf{max: maxOut}
	stderr := &limitedBuf{max: maxOut / 2}
	sess.Stdout = stdout
	sess.Stderr = stderr

	if err := sess.Start(cmd); err != nil {
		res.ExitCode = -1
		res.Error = err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		_ = sess.Close()
		waitErr = ctx.Err()
	}

	res.Stdout = stdout.buf.String()
	res.Stderr = stderr.buf.String()
	res.DurationMs = time.Since(start).Milliseconds()
	if waitErr != nil {
		var exitErr *ssh.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitStatus()
		} else {
			res.ExitCode = -1
			res.Error = waitErr.Error()
		}
	}
	return res
}
