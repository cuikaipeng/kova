package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"kero/internal/proto"
	"kero/internal/sshactivity"
	"kero/internal/sshconn"
	"kero/internal/sshprofile"
)

const (
	mcpApprovalTimeout = 3 * time.Minute
	mcpMaxFileBytes    = 1 << 20 // 1 MiB cap for MCP read_file / write_file
)

func (d *Daemon) activityStore() *sshactivity.Store {
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	if d.mcpStore == nil {
		d.mcpStore = sshactivity.New(d.mcpDir)
	}
	return d.mcpStore
}

func (d *Daemon) mcpPolicyGet() proto.MCPPolicy {
	return d.activityStore().Policy()
}

func (d *Daemon) mcpPolicyUpdate(p proto.MCPPolicyUpdateParams) proto.MCPPolicy {
	st := d.activityStore()
	if p.Enabled != nil {
		st.SetEnabled(*p.Enabled)
	}
	if p.RevokeAgent != "" {
		st.RevokeAgent(p.RevokeAgent)
	}
	return st.Policy()
}

func (d *Daemon) mcpActivityList(p proto.MCPActivityListParams) []proto.MCPActivityEntry {
	return d.activityStore().List(p.ProfileID, p.Limit)
}

func (d *Daemon) mcpActivityLog(e proto.MCPActivityEntry) proto.MCPActivityEntry {
	if e.Outcome == "" {
		e.Outcome = "logged"
	}
	return d.activityStore().Record(e)
}

// mcpApprovalRequest enforces MCP policy and, when interactive approval is
// required, broadcasts the request to the desktop app and waits for a decision.
func (d *Daemon) mcpApprovalRequest(c *controlConn, req proto.MCPApprovalRequest) (proto.MCPApprovalDecision, error) {
	st := d.activityStore()
	pol := st.Policy()
	if !pol.Enabled {
		return proto.MCPApprovalDecision{ID: req.ID, Decision: "deny"}, errors.New("Kova MCP server is disabled in Settings › Agents")
	}
	// High-risk commands ALWAYS prompt even when an agent has a timed/always grant.
	if req.Risk != "high" && st.IsAgentAllowed(req.Agent) {
		return proto.MCPApprovalDecision{ID: req.ID, Decision: "allow_once"}, nil
	}

	if req.ID == "" {
		req.ID = "apr-" + newID()
	}
	if req.CreatedAt == 0 {
		req.CreatedAt = time.Now().UnixMilli()
	}

	d.mu.Lock()
	n := len(d.subs)
	if n == 0 {
		d.mu.Unlock()
		return proto.MCPApprovalDecision{ID: req.ID, Decision: "deny"}, errors.New("Kova desktop app must be open to approve MCP actions")
	}
	d.mcpMu.Lock()
	if d.mcpPending == nil {
		d.mcpPending = map[string]chan proto.MCPApprovalDecision{}
	}
	ch := make(chan proto.MCPApprovalDecision, 1)
	d.mcpPending[req.ID] = ch
	d.mcpMu.Unlock()

	for sub := range d.subs {
		sub.event(proto.Message{Event: "mcp.approval", MCPApproval: &req})
	}
	d.mu.Unlock()

	defer func() {
		d.mcpMu.Lock()
		delete(d.mcpPending, req.ID)
		d.mcpMu.Unlock()
	}()

	timer := time.NewTimer(mcpApprovalTimeout)
	defer timer.Stop()

	select {
	case dec := <-ch:
		switch dec.Decision {
		case "allow_hour":
			st.GrantAgent(req.Agent, false, time.Hour)
		case "allow_always":
			st.GrantAgent(req.Agent, true, 0)
		}
		return dec, nil
	case <-timer.C:
		return proto.MCPApprovalDecision{ID: req.ID, Decision: "deny"}, errors.New("approval timed out")
	case <-c.done:
		return proto.MCPApprovalDecision{ID: req.ID, Decision: "deny"}, errors.New("canceled")
	case <-d.quit:
		return proto.MCPApprovalDecision{ID: req.ID, Decision: "deny"}, errors.New("kovad exited")
	}
}

func (d *Daemon) mcpApprovalDecide(dec proto.MCPApprovalDecision) bool {
	d.mcpMu.Lock()
	ch := d.mcpPending[dec.ID]
	d.mcpMu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- dec:
		return true
	default:
		return false
	}
}

// mcpProfileStats collects live host metrics for profileID by reusing a
// connected SSH pane or dialing cleanly on demand.
func (d *Daemon) mcpProfileStats(profileID string) (proto.SSHStats, error) {
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return proto.SSHStats{}, err
	}
	if sshprofile.Find(cfg.Profiles, profileID) == nil {
		return proto.SSHStats{}, fmt.Errorf("SSH profile %q not found", profileID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := d.findConnectedSSHClient(profileID)
	if client == nil {
		c, err := sshconn.Dial(ctx, sshconn.DialOptions{
			ProfileID:      profileID,
			Profiles:       cfg.Profiles,
			Identities:     cfg.Identities,
			Secrets:        d.sshSecretStore(),
			KnownHostsPath: d.sshKnownHostsPath(),
		})
		if err != nil {
			return proto.SSHStats{}, err
		}
		defer c.Close()
		client = c.Client()
	}

	raw, err := execSSHCommand(ctx, client, sshStatsProbeCmd(true, true, true))
	if err != nil {
		return proto.SSHStats{}, err
	}
	st, _, err := parseSSHStats(raw, nil, time.Now())
	return st, err
}

// MCPFileParams are used by mcp.file.read and mcp.file.write.
type mcpFileParams struct {
	ProfileID string `json:"profileId"`
	Path      string `json:"path"`
	Content   string `json:"content,omitempty"`
}

func (d *Daemon) mcpFileRead(p mcpFileParams) (string, error) {
	sc, cleanup, err := d.openSFTPForProfile(p.ProfileID)
	if err != nil {
		return "", err
	}
	defer cleanup()
	wd, _ := sc.Getwd()
	target := sftpResolvePath(p.Path, "", wd)
	f, err := sc.Open(target)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return "", fmt.Errorf("%s is not a file", p.Path)
	}
	if st.Size() > mcpMaxFileBytes {
		return "", fmt.Errorf("%s exceeds 1 MiB MCP read limit (%d bytes)", p.Path, st.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, mcpMaxFileBytes))
	return string(data), err
}

func (d *Daemon) mcpFileWrite(p mcpFileParams) error {
	if len(p.Content) > mcpMaxFileBytes {
		return fmt.Errorf("content exceeds 1 MiB MCP write limit")
	}
	sc, cleanup, err := d.openSFTPForProfile(p.ProfileID)
	if err != nil {
		return err
	}
	defer cleanup()
	wd, _ := sc.Getwd()
	target := sftpResolvePath(p.Path, "", wd)
	if err := sc.MkdirAll(path.Dir(target)); err != nil {
		return err
	}
	f, err := sc.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, p.Content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (d *Daemon) openSFTPForProfile(profileID string) (*sftp.Client, func(), error) {
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return nil, nil, err
	}
	if sshprofile.Find(cfg.Profiles, profileID) == nil {
		return nil, nil, fmt.Errorf("SSH profile %q not found", profileID)
	}
	if client := d.findConnectedSSHClient(profileID); client != nil {
		sc, err := sftp.NewClient(client)
		if err == nil {
			return sc, func() { _ = sc.Close() }, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := sshconn.Dial(ctx, sshconn.DialOptions{
		ProfileID:      profileID,
		Profiles:       cfg.Profiles,
		Identities:     cfg.Identities,
		Secrets:        d.sshSecretStore(),
		KnownHostsPath: d.sshKnownHostsPath(),
	})
	if err != nil {
		return nil, nil, err
	}
	sc, err := conn.SFTP()
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	return sc, func() { _ = conn.Close() }, nil
}

// mcpHostsConfig exposes ONLY secret-free SSH config metadata over the local socket.
func (d *Daemon) mcpHostsConfig() (sshprofile.Config, error) {
	cfg, err := d.loadSSHConfig()
	if err != nil {
		return sshprofile.Config{}, err
	}
	// Extra safety: scrub nothing sensitive exists in Config structs, normalize fields.
	for i := range cfg.Profiles {
		cfg.Profiles[i].Name = strings.TrimSpace(cfg.Profiles[i].Name)
	}
	return cfg, nil
}
