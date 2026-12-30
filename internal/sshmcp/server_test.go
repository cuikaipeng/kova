package sshmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/sshactivity"
	"kero/internal/sshprofile"
)

type fakeMCPBackend struct {
	cfg      sshprofile.Config
	secrets  *secret.MemoryStore
	act      *sshactivity.Store
	decision string
	execOut  string
}

func (f *fakeMCPBackend) LoadConfig() (sshprofile.Config, error) { return f.cfg, nil }
func (f *fakeMCPBackend) Policy() (proto.MCPPolicy, error)       { return f.act.Policy(), nil }
func (f *fakeMCPBackend) RequestApproval(req proto.MCPApprovalRequest) (proto.MCPApprovalDecision, error) {
	return proto.MCPApprovalDecision{ID: "apr-1", Decision: f.decision}, nil
}
func (f *fakeMCPBackend) RecordActivity(e proto.MCPActivityEntry) (proto.MCPActivityEntry, error) {
	return f.act.Record(e), nil
}
func (f *fakeMCPBackend) ListActivity(profileID string, limit int) ([]proto.MCPActivityEntry, error) {
	return f.act.List(profileID, limit), nil
}
func (f *fakeMCPBackend) GetMetrics(profileID string) (proto.SSHStats, error) {
	return proto.SSHStats{Hostname: "prod-01", CPUPercent: 14.5, MemTotal: 8 << 30, MemUsed: 3 << 30}, nil
}
func (f *fakeMCPBackend) Exec(p proto.SSHExecParams) (proto.SSHExecResult, error) {
	var res []proto.SSHExecHostResult
	for _, id := range p.ProfileIDs {
		res = append(res, proto.SSHExecHostResult{ProfileID: id, Name: "Prod", Host: "10.0.0.1", ExitCode: 0, Stdout: f.execOut})
	}
	return proto.SSHExecResult{Results: res}, nil
}
func (f *fakeMCPBackend) ListForwards() ([]proto.SSHForwardStatus, error) {
	return []proto.SSHForwardStatus{{ID: "fwd-1", Name: "PG", ProfileID: "ssh-1", Kind: "local", LocalPort: 5432, RemotePort: 5432}}, nil
}
func (f *fakeMCPBackend) StartForward(id string) (proto.SSHForwardStatus, error) {
	return proto.SSHForwardStatus{ID: id, Name: "PG", ProfileID: "ssh-1", Running: true, ListenAddr: "127.0.0.1:5432"}, nil
}
func (f *fakeMCPBackend) StopForward(id string) error { return nil }
func (f *fakeMCPBackend) ReadFile(profileID, path string) (string, error) {
	return "server_name example.com;", nil
}
func (f *fakeMCPBackend) WriteFile(profileID, path, content string) error { return nil }

func TestMCPNeverLeaksSecretsAndLogsApprovedActivity(t *testing.T) {
	store := secret.NewMemoryStore()
	secretPW := "ULTRA-SECRET-PASSWORD-98765"
	secretPEM := "-----BEGIN OPENSSH PRIVATE KEY-----\nTOPSECRETKEYDATA\n-----END OPENSSH PRIVATE KEY-----"
	_ = store.Set(secret.PasswordKey("ssh-1"), secretPW)
	_ = store.Set(secret.IdentityPrivateKeyKey("id-1"), secretPEM)

	fb := &fakeMCPBackend{
		cfg: sshprofile.Config{
			Profiles: []sshprofile.Profile{{
				ID: "ssh-1", Name: "Prod", Group: "Production", Host: "10.0.0.1", User: "deploy",
				IdentityID: "id-1", HasPassword: true, HasPassphrase: true,
			}},
			Identities: []sshprofile.Identity{{
				ID: "id-1", Name: "ProdKey", Kind: sshprofile.IdentityKey, HasInlineKey: true,
			}},
			Snippets: []sshprofile.Snippet{{
				ID: "snip-1", Name: "Check Disk", Command: "df -h",
			}},
		},
		secrets:  store,
		act:      sshactivity.New(t.TempDir()),
		decision: "allow_once",
		execOut:  "Filesystem Size Used\n/dev/vda1 100G 20G\n",
	}

	srv := &Server{AgentName: "claude-code", Backend: fb}
	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"claude-code"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_host","arguments":{"id":"ssh-1"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"kova://hosts"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"kova://hosts/ssh-1"}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"run_command","arguments":{"targets":["ssh-1"],"command":"df -h","task":"Check disk space"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_activity","arguments":{"profile_id":"ssh-1"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	rawOut := out.String()
	// CRITICAL security invariant: zero secrets in any MCP output.
	if strings.Contains(rawOut, secretPW) || strings.Contains(rawOut, "TOPSECRETKEYDATA") || strings.Contains(rawOut, "OPENSSH PRIVATE KEY") {
		t.Fatalf("MCP response leaked a secret:\n%s", rawOut)
	}

	lines := strings.Split(strings.TrimSpace(rawOut), "\n")
	if len(lines) != 8 {
		t.Fatalf("expected 8 JSON-RPC responses, got %d:\n%s", len(lines), rawOut)
	}
	// Response 8 (get_activity) must contain our recorded task.
	var resp8 map[string]any
	if err := json.Unmarshal([]byte(lines[7]), &resp8); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lines[7], "Check disk space") || !strings.Contains(lines[7], "claude-code") {
		t.Fatalf("expected recorded activity in get_activity response: %s", lines[7])
	}

	// Verify denial blocks execution and still records a "denied" audit entry.
	fb.decision = "deny"
	denyReq := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"run_command","arguments":{"targets":["ssh-1"],"command":"rm -rf /tmp/foo","task":"Cleanup"}}}` + "\n"
	var denyOut bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(denyReq), &denyOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(denyOut.String(), `"isError":true`) {
		t.Fatalf("expected denied command to return isError=true: %s", denyOut.String())
	}
	acts := fb.act.List("ssh-1", 10)
	if len(acts) != 2 || acts[0].Outcome != "denied" || acts[0].Risk != "high" {
		t.Fatalf("expected denied high-risk activity entry, got %+v", acts)
	}
}
