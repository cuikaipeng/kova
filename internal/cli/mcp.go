package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"kero/internal/client"
	"kero/internal/proto"
	"kero/internal/sshmcp"
	"kero/internal/sshprofile"
)

func mcpCmd(args []string) error {
	f, err := parse(args, map[string]string{"agent": "agent", "a": "agent"}, nil)
	if err != nil {
		return err
	}
	c, done, err := connect("")
	if err != nil {
		return err
	}
	defer done()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &sshmcp.Server{
		AgentName: f.vals["agent"],
		Backend:   &daemonMCPBackend{cl: c},
	}
	return srv.Serve(ctx, os.Stdin, os.Stdout)
}

type daemonMCPBackend struct {
	cl *client.Client
}

func (b *daemonMCPBackend) LoadConfig() (sshprofile.Config, error) {
	var cfg sshprofile.Config
	err := b.cl.Call("mcp.hosts", nil, &cfg)
	return cfg, err
}

func (b *daemonMCPBackend) Policy() (proto.MCPPolicy, error) {
	var pol proto.MCPPolicy
	err := b.cl.Call("mcp.policy.get", nil, &pol)
	return pol, err
}

func (b *daemonMCPBackend) RequestApproval(req proto.MCPApprovalRequest) (proto.MCPApprovalDecision, error) {
	var dec proto.MCPApprovalDecision
	err := b.cl.Call("mcp.approval.request", req, &dec)
	return dec, err
}

func (b *daemonMCPBackend) RecordActivity(entry proto.MCPActivityEntry) (proto.MCPActivityEntry, error) {
	var out proto.MCPActivityEntry
	err := b.cl.Call("mcp.activity.log", entry, &out)
	return out, err
}

func (b *daemonMCPBackend) ListActivity(profileID string, limit int) ([]proto.MCPActivityEntry, error) {
	var out []proto.MCPActivityEntry
	err := b.cl.Call("mcp.activity.list", proto.MCPActivityListParams{ProfileID: profileID, Limit: limit}, &out)
	return out, err
}

func (b *daemonMCPBackend) GetMetrics(profileID string) (proto.SSHStats, error) {
	var st proto.SSHStats
	err := b.cl.Call("mcp.metrics", map[string]string{"profileId": profileID}, &st)
	return st, err
}

func (b *daemonMCPBackend) Exec(params proto.SSHExecParams) (proto.SSHExecResult, error) {
	var res proto.SSHExecResult
	err := b.cl.Call("ssh.exec", params, &res)
	return res, err
}

func (b *daemonMCPBackend) ListForwards() ([]proto.SSHForwardStatus, error) {
	var out []proto.SSHForwardStatus
	err := b.cl.Call("ssh.forwards.list", nil, &out)
	return out, err
}

func (b *daemonMCPBackend) StartForward(id string) (proto.SSHForwardStatus, error) {
	var st proto.SSHForwardStatus
	err := b.cl.Call("ssh.forwards.start", proto.SSHForwardParams{ID: id}, &st)
	return st, err
}

func (b *daemonMCPBackend) StopForward(id string) error {
	return b.cl.Call("ssh.forwards.stop", proto.SSHForwardParams{ID: id}, nil)
}

func (b *daemonMCPBackend) ReadFile(profileID, p string) (string, error) {
	var text string
	err := b.cl.Call("mcp.file.read", map[string]string{"profileId": profileID, "path": p}, &text)
	return text, err
}

func (b *daemonMCPBackend) WriteFile(profileID, p, content string) error {
	return b.cl.Call("mcp.file.write", map[string]string{"profileId": profileID, "path": p, "content": content}, nil)
}
