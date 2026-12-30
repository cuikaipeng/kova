package sshbackup

import (
	"bytes"
	"errors"
	"testing"

	"kero/internal/secret"
	"kero/internal/sshprofile"
)

func TestEncryptedBackupRoundTripTamperAndMerge(t *testing.T) {
	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("ssh-1"), "super-secret-pw")
	_ = store.Set(secret.IdentityPrivateKeyKey("id-1"), "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----")

	cfg := sshprofile.Config{
		Profiles: []sshprofile.Profile{{
			ID: "ssh-1", Name: "Prod", Host: "10.0.0.1", User: "root", HasPassword: true,
		}},
		Identities: []sshprofile.Identity{{
			ID: "id-1", Name: "Ops Key", Kind: sshprofile.IdentityKey, HasInlineKey: true,
		}},
		Snippets: []sshprofile.Snippet{{
			ID: "snip-1", Name: "Reload Nginx", Command: "sudo nginx -s reload",
		}},
		PortForwards: []sshprofile.PortForward{{
			ID: "fwd-1", Name: "Redis", ProfileID: "ssh-1", Kind: sshprofile.ForwardLocal, LocalPort: 6379, RemoteHost: "127.0.0.1", RemotePort: 6379,
		}},
	}

	// Exporting secrets without a passphrase must be refused.
	if _, err := Export(cfg, store, ExportOptions{Categories: AllCategories(true)}); !errors.Is(err, ErrPassphraseNeed) {
		t.Fatalf("expected ErrPassphraseNeed for unencrypted secret export, got %v", err)
	}

	// Encrypted export must not leak any secret in plaintext JSON.
	raw, err := Export(cfg, store, ExportOptions{
		Passphrase: "correct-horse-battery-staple",
		Categories: AllCategories(true),
	})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if bytes.Contains(raw, []byte("super-secret-pw")) || bytes.Contains(raw, []byte("OPENSSH PRIVATE KEY")) || bytes.Contains(raw, []byte("10.0.0.1")) {
		t.Fatal("encrypted backup leaked plaintext content")
	}

	info, err := Inspect(raw)
	if err != nil || !info.Encrypted || info.Format != FormatV1 {
		t.Fatalf("Inspect = %+v, err=%v", info, err)
	}

	// Wrong passphrase fails GCM authentication.
	if _, err := Open(raw, "wrong-passphrase"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("expected ErrWrongPassphrase, got %v", err)
	}

	// Correct passphrase restores everything including secrets.
	pay, err := Open(raw, "correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	dstStore := secret.NewMemoryStore()
	existing := sshprofile.Config{
		Profiles: []sshprofile.Profile{
			{ID: "ssh-existing", Name: "KeepMe", Host: "10.0.0.9"},
			{ID: "ssh-1", Name: "OldProd", Host: "10.0.0.1"},
		},
	}
	next, prev, err := Apply(existing, pay, ImportOptions{Mode: ImportMerge, Categories: AllCategories(true)}, dstStore)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if prev.ProfilesUpdated != 1 || prev.IdentitiesAdded != 1 || prev.SnippetsAdded != 1 || prev.ForwardsAdded != 1 || prev.SecretsIncluded != 2 {
		t.Fatalf("unexpected preview: %+v", prev)
	}
	if len(next.Profiles) != 2 {
		t.Fatalf("expected merged profiles len=2, got %d", len(next.Profiles))
	}
	if gotPW, err := dstStore.Get(secret.PasswordKey("ssh-1")); err != nil || gotPW != "super-secret-pw" {
		t.Fatalf("restored password = %q (%v), want super-secret-pw", gotPW, err)
	}
}

func TestPlaintextBackupStripsSecrets(t *testing.T) {
	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("ssh-1"), "must-not-export")
	cfg := sshprofile.Config{
		Profiles: []sshprofile.Profile{{ID: "ssh-1", Name: "Srv", Host: "1.2.3.4", HasPassword: true}},
	}
	raw, err := Export(cfg, store, ExportOptions{Categories: AllCategories(false)})
	if err != nil {
		t.Fatalf("plaintext Export: %v", err)
	}
	if bytes.Contains(raw, []byte("must-not-export")) {
		t.Fatal("plaintext export included secret")
	}
	pay, err := Open(raw, "")
	if err != nil {
		t.Fatalf("Open plaintext: %v", err)
	}
	if len(pay.Profiles) != 1 || pay.Profiles[0].HasPassword {
		t.Fatalf("expected HasPassword cleared in plaintext export: %+v", pay.Profiles)
	}
}
