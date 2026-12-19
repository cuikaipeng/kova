package sshprofile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh.toml")
	in := []Profile{
		{
			ID:           "bastion",
			Name:         "Bastion",
			Group:        "Prod",
			Color:        "blue",
			Host:         "bastion.example.com",
			Port:         2222,
			User:         "ops",
			Auth:         AuthKey,
			KeyPath:      "~/.ssh/id_ed25519",
			ForwardAgent: true,
		},
		{
			ID:          "app1",
			Name:        "App 1",
			Group:       "Prod",
			Host:        "10.0.1.10",
			User:        "ubuntu",
			Auth:        AuthPassword,
			JumpHost:    "bastion",
			RemoteDir:   "/srv/app",
			HasPassword: true,
		},
	}
	if err := SaveTo(path, in); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d profiles, want 2", len(got))
	}
	if got[0].Port != 2222 || got[1].Port != 22 || got[1].JumpHost != "bastion" || !got[1].HasPassword {
		t.Fatalf("unexpected roundtrip: %+v", got)
	}
}

func TestResolveJumpChainAndCycles(t *testing.T) {
	all := []Profile{
		{ID: "j1", Name: "Jump 1", Host: "j1.local"},
		{ID: "j2", Name: "Jump 2", Host: "j2.local", JumpHost: "j1"},
		{ID: "target", Name: "Target", Host: "t.local", JumpHost: "j2"},
	}
	chain, err := ResolveJumpChain("target", all)
	if err != nil {
		t.Fatalf("ResolveJumpChain: %v", err)
	}
	if len(chain) != 3 || chain[0].ID != "j1" || chain[1].ID != "j2" || chain[2].ID != "target" {
		t.Fatalf("unexpected chain order: %+v", chain)
	}

	// Self-loop rejected.
	if err := Validate(Profile{ID: "j1", Host: "j1.local", JumpHost: "j1"}, all); err == nil {
		t.Fatal("expected self-cycle validation error")
	}

	// Mutual cycle j1 -> j2 -> j1 rejected.
	if err := Validate(Profile{ID: "j1", Host: "j1.local", JumpHost: "j2"}, all); err == nil {
		t.Fatal("expected mutual cycle validation error")
	}

	// Missing jump host rejected.
	if err := Validate(Profile{ID: "x", Host: "x.local", JumpHost: "nonexistent"}, all); err == nil {
		t.Fatal("expected missing jump host error")
	}
}

func TestParseAndImportOpenSSHConfig(t *testing.T) {
	dir := t.TempDir()
	subPath := filepath.Join(dir, "extra.conf")
	if err := os.WriteFile(subPath, []byte(`
Host db-prod
  HostName 10.0.2.5
  User postgres
  ProxyJump bastion
`), 0o600); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "config")
	mainCfg := `
# Global defaults (wildcard should be skipped)
Host *
  ServerAliveInterval 30

Include extra.conf

Host bastion
  HostName bastion.example.com
  User ops
  Port=2222
  IdentityFile "~/.ssh/id_bastion"
  ForwardAgent yes

Host web1
  HostName 10.0.1.20
  User deploy
  ProxyJump ops@inline-jump.local:2200,bastion
`
	if err := os.WriteFile(mainPath, []byte(mainCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	existing := []Profile{
		{ID: "already", Name: "bastion", Host: "bastion.example.com", Port: 2222, User: "ops"},
	}
	got, err := ImportOpenSSHConfig(mainPath, existing)
	if err != nil {
		t.Fatalf("ImportOpenSSHConfig: %v", err)
	}
	// Should import: inline-jump (synthetic), db-prod, web1 — skipping existing bastion and Host *.
	var names []string
	byName := map[string]Profile{}
	for _, p := range got {
		names = append(names, p.Name)
		byName[p.Name] = p
	}
	if _, ok := byName["bastion"]; ok {
		t.Fatalf("bastion should be deduplicated against existing, got %v", names)
	}
	db, ok := byName["db-prod"]
	if !ok {
		t.Fatalf("missing db-prod in %v", names)
	}
	if db.JumpHost != "already" {
		t.Fatalf("db-prod JumpHost = %q, want already", db.JumpHost)
	}
	web, ok := byName["web1"]
	if !ok {
		t.Fatalf("missing web1 in %v", names)
	}
	if web.JumpHost != "already" {
		t.Fatalf("web1 final jump host = %q, want already", web.JumpHost)
	}
	if !strings.Contains(strings.Join(names, ","), "inline-jump.local") {
		t.Fatalf("expected synthetic inline jump host, got %v", names)
	}
}
