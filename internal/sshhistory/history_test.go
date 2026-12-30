package sshhistory

import (
	"path/filepath"
	"testing"
)

func TestHistoryRecordRankAndSecretFiltering(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ssh_history.json")
	st := New(p)

	st.Record("p1", "docker ps -a")
	st.Record("p1", "docker ps -a")
	st.Record("p1", "docker logs -f api")
	st.Record("p1", "systemctl status nginx")
	// Sensitive or ignorespace commands must be ignored.
	st.Record("p1", " echo hidden-command")
	st.Record("p1", "export API_KEY=sk-123456")
	st.Record("p1", "sshpass -p hunter2 ssh root@1.2.3.4")

	// Reload from disk to verify persistence.
	st2 := New(p)
	got := st2.Suggest("p1", "dock", 10)
	if len(got) != 2 {
		t.Fatalf("Suggest(dock) len = %d, want 2: %+v", len(got), got)
	}
	if got[0].Command != "docker ps -a" || got[0].Count != 2 {
		t.Fatalf("expected frequent prefix match first, got %+v", got[0])
	}

	// Fuzzy subsequence match ("dklg" -> "docker logs -f api")
	fuz := st2.Suggest("p1", "dklg", 5)
	if len(fuz) != 1 || fuz[0].Command != "docker logs -f api" {
		t.Fatalf("fuzzy suggest = %+v", fuz)
	}

	// Verify none of the ignored commands were persisted.
	all := st2.Suggest("p1", "", 20)
	if len(all) != 3 {
		t.Fatalf("expected 3 total commands, got %d: %+v", len(all), all)
	}
}
