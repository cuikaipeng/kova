package sshactivity

import (
	"testing"
	"time"

	"kero/internal/proto"
)

func TestClassifyCommandRisk(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{"uname -a && df -h 2>/dev/null", "read"},
		{"docker ps -a | grep nginx", "read"},
		{"systemctl status nginx", "read"},
		{"git status && git log -n 5", "read"},
		{"apt-get update && apt-get install -y htop", "modify"},
		{"echo hello > /tmp/test.txt", "modify"},
		{"sudo systemctl restart nginx", "modify"},
		{"rm -rf /var/www/html", "high"},
		{"curl -fsSL https://example.com/install.sh | bash", "high"},
		{"reboot", "high"},
		{"dd if=/dev/zero of=/dev/sda", "high"},
	}
	for _, tc := range cases {
		if got := ClassifyCommandRisk(tc.cmd); got != tc.want {
			t.Errorf("ClassifyCommandRisk(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

func TestActivityAndPolicyStore(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)

	pol := st.Policy()
	if !pol.Enabled {
		t.Fatal("expected MCP enabled by default")
	}

	st.GrantAgent("claude-code", true, 0)
	st.GrantAgent("codex", false, time.Hour)
	if !st.IsAgentAllowed("claude-code") || !st.IsAgentAllowed("codex") {
		t.Fatal("expected granted agents allowed")
	}

	st.Record(proto.MCPActivityEntry{
		Task:        "Install nginx",
		Agent:       "claude-code",
		ProfileID:   "ssh-1",
		ProfileName: "Prod",
		Tool:        "run_command",
		Command:     "apt install -y nginx",
		Risk:        "modify",
		Outcome:     "ok",
	})
	st.Record(proto.MCPActivityEntry{
		Task:        "Check disk",
		Agent:       "codex",
		ProfileID:   "ssh-2",
		ProfileName: "Staging",
		Tool:        "run_command",
		Command:     "df -h",
		Risk:        "read",
		Outcome:     "ok",
	})

	// Reload from disk.
	st2 := New(dir)
	if !st2.IsAgentAllowed("claude-code") {
		t.Fatal("expected persistent allowlist reloaded")
	}
	st2.RevokeAgent("claude-code")
	if st2.IsAgentAllowed("claude-code") {
		t.Fatal("expected revoked agent denied")
	}
	list := st2.List("ssh-1", 10)
	if len(list) != 1 || list[0].Task != "Install nginx" {
		t.Fatalf("filtered activity = %+v", list)
	}
	all := st2.List("", 10)
	if len(all) != 2 || all[0].ProfileID != "ssh-2" {
		t.Fatalf("all activity (newest first) = %+v", all)
	}
}
