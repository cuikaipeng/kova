package sshprofile

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigRoundTripAndPreservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh.toml")
	cfg := Config{
		Profiles: []Profile{{
			ID:         "ssh-prod",
			Name:       "Prod",
			Host:       "10.0.0.1",
			User:       "deploy",
			IdentityID: "id-main",
			Encoding:   "GBK",
		}},
		Identities: []Identity{{
			ID:           "id-main",
			Name:         "Main Ed25519",
			Kind:         IdentityKey,
			User:         "ubuntu",
			PublicKey:    "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAtest",
			HasInlineKey: true,
		}},
		Snippets: []Snippet{{
			ID:          "snip-1",
			Name:        "Disk Usage",
			Group:       "Ops",
			Command:     "df -h",
			Description: "Show mounted filesystems",
		}},
		PortForwards: []PortForward{{
			ID:         "fwd-pg",
			Name:       "Postgres",
			ProfileID:  "ssh-prod",
			Kind:       ForwardLocal,
			LocalPort:  15432,
			RemoteHost: "127.0.0.1",
			RemotePort: 5432,
			AutoStart:  true,
		}},
	}
	if err := SaveConfigTo(path, cfg); err != nil {
		t.Fatalf("SaveConfigTo: %v", err)
	}
	got, err := LoadConfigFrom(path)
	if err != nil {
		t.Fatalf("LoadConfigFrom: %v", err)
	}
	if len(got.Profiles) != 1 || got.Profiles[0].IdentityID != "id-main" || got.Profiles[0].Encoding != "gb18030" {
		t.Fatalf("unexpected profiles: %+v", got.Profiles)
	}
	if len(got.Identities) != 1 || got.Identities[0].Name != "Main Ed25519" {
		t.Fatalf("unexpected identities: %+v", got.Identities)
	}
	if len(got.Snippets) != 1 || got.Snippets[0].Command != "df -h" {
		t.Fatalf("unexpected snippets: %+v", got.Snippets)
	}
	if len(got.PortForwards) != 1 || got.PortForwards[0].LocalPort != 15432 || !got.PortForwards[0].AutoStart {
		t.Fatalf("unexpected forwards: %+v", got.PortForwards)
	}

	// Saving only profiles via SaveTo must preserve identities, snippets, and forwards.
	got.Profiles = append(got.Profiles, Profile{ID: "ssh-dev", Name: "Dev", Host: "10.0.0.2"})
	if err := SaveTo(path, got.Profiles); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}
	after, err := LoadConfigFrom(path)
	if err != nil {
		t.Fatalf("LoadConfigFrom after SaveTo: %v", err)
	}
	if len(after.Profiles) != 2 || len(after.Identities) != 1 || len(after.Snippets) != 1 || len(after.PortForwards) != 1 {
		t.Fatalf("SaveTo dropped assets: %+v", after)
	}
}

func TestGenerateEd25519KeyAndDerivePublicKey(t *testing.T) {
	priv, pub, err := GenerateEd25519Key("kova@test")
	if err != nil {
		t.Fatalf("GenerateEd25519Key: %v", err)
	}
	if !strings.Contains(priv, "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("unexpected private PEM: %q", priv)
	}
	if !strings.HasPrefix(pub, "ssh-ed25519 ") || !strings.HasSuffix(pub, " kova@test") {
		t.Fatalf("unexpected public key: %q", pub)
	}
	derived, err := DerivePublicKey(priv, "")
	if err != nil {
		t.Fatalf("DerivePublicKey: %v", err)
	}
	if !strings.HasPrefix(pub, derived) {
		t.Fatalf("derived %q does not match pub %q", derived, pub)
	}
}
