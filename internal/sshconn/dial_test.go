package sshconn

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"kero/internal/secret"
	"kero/internal/sshprofile"
)

type testServerOpts struct {
	user          string
	password      string
	kbdOnly       bool
	allowedPubKey ssh.PublicKey
	enableForward bool
	sftpDir       string
	extraHostKeys []ssh.Signer
}

type testSSHServer struct {
	addr    string
	host    string
	port    int
	hostKey ssh.Signer
	ln      net.Listener
}

func startTestSSHServer(t *testing.T, opts testServerOpts) *testSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}

	cfg := &ssh.ServerConfig{}
	if opts.password != "" && !opts.kbdOnly {
		cfg.PasswordCallback = func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == opts.user && string(pass) == opts.password {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad credentials")
		}
	}
	if opts.password != "" && opts.kbdOnly {
		cfg.KeyboardInteractiveCallback = func(c ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			ans, err := client(c.User(), "", []string{"Password: "}, []bool{false})
			if err != nil || len(ans) != 1 || c.User() != opts.user || ans[0] != opts.password {
				return nil, errors.New("bad kbd-interactive password")
			}
			return &ssh.Permissions{}, nil
		}
	}
	if opts.allowedPubKey != nil {
		cfg.PublicKeyCallback = func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == opts.user && string(key.Marshal()) == string(opts.allowedPubKey.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("unknown key")
		}
	}
	cfg.AddHostKey(hostSigner)
	for _, k := range opts.extraHostKeys {
		cfg.AddHostKey(k)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(pStr)
	srv := &testSSHServer{addr: ln.Addr().String(), host: h, port: port, hostKey: hostSigner, ln: ln}

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveTestSSHConn(nc, cfg, opts)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return srv
}

func serveTestSSHConn(nc net.Conn, cfg *ssh.ServerConfig, opts testServerOpts) {
	defer nc.Close()
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		}
	}()
	for newChan := range chans {
		switch newChan.ChannelType() {
		case "direct-tcpip":
			if !opts.enableForward {
				_ = newChan.Reject(ssh.Prohibited, "forwarding disabled")
				continue
			}
			var payload struct {
				Host       string
				Port       uint32
				OriginAddr string
				OriginPort uint32
			}
			if err := ssh.Unmarshal(newChan.ExtraData(), &payload); err != nil {
				_ = newChan.Reject(ssh.UnknownChannelType, "bad payload")
				continue
			}
			targetAddr := net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port)))
			remoteConn, err := net.DialTimeout("tcp", targetAddr, 5*time.Second)
			if err != nil {
				_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			ch, chReqs, err := newChan.Accept()
			if err != nil {
				_ = remoteConn.Close()
				continue
			}
			go ssh.DiscardRequests(chReqs)
			go func() {
				defer ch.Close()
				defer remoteConn.Close()
				go func() {
					_, _ = io.Copy(remoteConn, ch)
				}()
				_, _ = io.Copy(ch, remoteConn)
			}()
		case "session":
			ch, chReqs, err := newChan.Accept()
			if err != nil {
				continue
			}
			go func() {
				defer ch.Close()
				for req := range chReqs {
					switch req.Type {
					case "subsystem":
						if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" && opts.sftpDir != "" {
							_ = req.Reply(true, nil)
							srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(opts.sftpDir))
							if err == nil {
								_ = srv.Serve()
								_ = srv.Close()
							}
							return
						}
						_ = req.Reply(false, nil)
					case "pty-req", "window-change", "env":
						_ = req.Reply(true, nil)
					case "shell":
						_ = req.Reply(true, nil)
						_, _ = io.WriteString(ch, "hello-ssh\r\n")
					default:
						if req.WantReply {
							_ = req.Reply(false, nil)
						}
					}
				}
			}()
		default:
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported")
		}
	}
}

func TestDialPasswordAndKeyboardInteractiveAndTOFU(t *testing.T) {
	kh := filepath.Join(t.TempDir(), "known_hosts")
	srv := startTestSSHServer(t, testServerOpts{user: "alice", password: "secret!", kbdOnly: true})
	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("p1"), "secret!")

	profiles := []sshprofile.Profile{{
		ID: "p1", Name: "Web", Host: srv.host, Port: srv.port, User: "alice",
		Auth: sshprofile.AuthPassword, HasPassword: true,
	}}

	// First connect should fail with HostKeyUnknownError (TOFU).
	_, err := Dial(context.Background(), DialOptions{
		ProfileID: "p1", Profiles: profiles, Secrets: store, KnownHostsPath: kh,
	})
	var unk *HostKeyUnknownError
	if !errors.As(err, &unk) {
		t.Fatalf("expected HostKeyUnknownError, got %v", err)
	}
	if unk.Fingerprint != ssh.FingerprintSHA256(srv.hostKey.PublicKey()) {
		t.Fatalf("fingerprint mismatch: got %s", unk.Fingerprint)
	}

	// Trust key and reconnect -> succeeds via keyboard-interactive auto-login.
	if err := TrustHostKey(kh, unk.KeyLine); err != nil {
		t.Fatalf("TrustHostKey: %v", err)
	}
	conn, err := Dial(context.Background(), DialOptions{
		ProfileID: "p1", Profiles: profiles, Secrets: store, KnownHostsPath: kh,
	})
	if err != nil {
		t.Fatalf("Dial after trust: %v", err)
	}
	_ = conn.Close()

	// Now simulate host key change (MITM) by starting a new server with a
	// different host key on a known_hosts entry matching the new server's port.
	srv2 := startTestSSHServer(t, testServerOpts{user: "alice", password: "secret!"})
	// Pre-record srv1's key under srv2's address to simulate key change.
	fakeLine := "[" + srv2.host + "]:" + strconv.Itoa(srv2.port) + " " + string(ssh.MarshalAuthorizedKey(srv.hostKey.PublicKey()))
	if err := TrustHostKey(kh, fakeLine); err != nil {
		t.Fatalf("TrustHostKey fake: %v", err)
	}
	profiles[0].Port = srv2.port
	_, err = Dial(context.Background(), DialOptions{
		ProfileID: "p1", Profiles: profiles, Secrets: store, KnownHostsPath: kh,
		TrustHostKeys: []string{ssh.FingerprintSHA256(srv2.hostKey.PublicKey())},
	})
	var chg *HostKeyChangedError
	if !errors.As(err, &chg) {
		t.Fatalf("expected HostKeyChangedError even with extraTrust, got %v", err)
	}
}

func TestDialMultiHopJumpHostWithKeyAndSFTP(t *testing.T) {
	// Generate an encrypted Ed25519 client key for jump1.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pemBlock, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test-key", []byte("key-pass"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(pemBlock), 0o600); err != nil {
		t.Fatal(err)
	}

	sftpRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(sftpRoot, "hello.txt"), []byte("from-remote"), 0o644); err != nil {
		t.Fatal(err)
	}

	jump1 := startTestSSHServer(t, testServerOpts{user: "ops", allowedPubKey: sshPub, enableForward: true})
	jump2 := startTestSSHServer(t, testServerOpts{user: "mid", password: "mid-pass", enableForward: true})
	target := startTestSSHServer(t, testServerOpts{user: "app", password: "app-pass", sftpDir: sftpRoot})

	store := secret.NewMemoryStore()
	_ = store.Set(secret.PassphraseKey("j1"), "key-pass")
	_ = store.Set(secret.PasswordKey("j2"), "mid-pass")
	_ = store.Set(secret.PasswordKey("tgt"), "app-pass")

	profiles := []sshprofile.Profile{
		{ID: "j1", Name: "Bastion 1", Host: jump1.host, Port: jump1.port, User: "ops", Auth: sshprofile.AuthKey, KeyPath: keyPath, HasPassphrase: true, InsecureHost: true},
		{ID: "j2", Name: "Bastion 2", Host: jump2.host, Port: jump2.port, User: "mid", Auth: sshprofile.AuthPassword, JumpHost: "j1", HasPassword: true, InsecureHost: true},
		{ID: "tgt", Name: "Prod App", Host: target.host, Port: target.port, User: "app", Auth: sshprofile.AuthPassword, JumpHost: "j2", HasPassword: true, InsecureHost: true},
	}

	var statuses []string
	conn, err := Dial(context.Background(), DialOptions{
		ProfileID: "tgt",
		Profiles:  profiles,
		Secrets:   store,
		OnStatus:  func(s string) { statuses = append(statuses, s) },
	})
	if err != nil {
		t.Fatalf("multi-hop Dial: %v", err)
	}
	defer conn.Close()

	if len(conn.JumpNames) != 2 || conn.JumpNames[0] != "Bastion 1" || conn.JumpNames[1] != "Bastion 2" {
		t.Fatalf("JumpNames = %v", conn.JumpNames)
	}
	if len(statuses) != 3 {
		t.Fatalf("expected 3 hop status messages, got %v", statuses)
	}

	// Verify multiplexed SFTP over the 2-hop jump chain!
	sc, err := conn.SFTP()
	if err != nil {
		t.Fatalf("SFTP: %v", err)
	}
	f, err := sc.Open(filepath.Join(sftpRoot, "hello.txt"))
	if err != nil {
		t.Fatalf("sftp Open: %v", err)
	}
	got, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(got) != "from-remote" {
		t.Fatalf("sftp read = %q, err = %v", string(got), err)
	}
}

func TestAutoAuthWithEmptyAgentAndMultipleKeys(t *testing.T) {
	// Simulate macOS default launchd SSH_AUTH_SOCK with 0 identities loaded,
	// plus an unaccepted id_ed25519 alongside an accepted id_rsa in HOME/.ssh.
	tmpHome := t.TempDir()
	sshDir := filepath.Join(tmpHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Start an empty Unix SSH agent.
	sock := filepath.Join("/tmp", "kero-empty-agent-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix socket unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	})
	ring := agent.NewKeyring()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = agent.ServeAgent(ring, conn)
			}(c)
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
	t.Setenv("HOME", tmpHome)

	// Write a decoy id_ed25519 (not accepted by server) and a valid id_rsa (accepted).
	_, decoyPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	decoyPEM, err := ssh.MarshalPrivateKey(decoyPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519"), pem.EncodeToMemory(decoyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	goodPub, goodPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	goodSSHPub, err := ssh.NewPublicKey(goodPub)
	if err != nil {
		t.Fatal(err)
	}
	goodPEM, err := ssh.MarshalPrivateKey(goodPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "id_rsa"), pem.EncodeToMemory(goodPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := startTestSSHServer(t, testServerOpts{user: "root", allowedPubKey: goodSSHPub})
	profiles := []sshprofile.Profile{{
		ID: "p1", Name: "Aliyun", Host: srv.host, Port: srv.port, User: "root",
		Auth: sshprofile.AuthAuto, InsecureHost: true,
	}}

	conn, err := Dial(context.Background(), DialOptions{
		ProfileID: "p1", Profiles: profiles, Secrets: secret.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("AuthAuto with empty agent + 2nd default key failed: %v", err)
	}
	_ = conn.Close()
}

func TestDialMatchesKnownHostsKeyAlgorithm(t *testing.T) {
	// Start a server offering 3 distinct host key types (ed25519, ecdsa-p256,
	// rsa), matching a standard OpenSSH Linux server.
	ecdsaPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdsaSigner, err := ssh.NewSignerFromKey(ecdsaPriv)
	if err != nil {
		t.Fatal(err)
	}
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaSigner, err := ssh.NewSignerFromKey(rsaPriv)
	if err != nil {
		t.Fatal(err)
	}

	srv := startTestSSHServer(t, testServerOpts{
		user:          "ops",
		password:      "pass123",
		extraHostKeys: []ssh.Signer{ecdsaSigner, rsaSigner},
	})
	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("p1"), "pass123")
	profiles := []sshprofile.Profile{{
		ID: "p1", Name: "MultiKey", Host: srv.host, Port: srv.port, User: "ops",
		Auth: sshprofile.AuthPassword, HasPassword: true,
	}}
	norm := knownhosts.Normalize(srv.addr)

	cases := []struct {
		name  string
		entry string
	}{
		{
			name:  "ed25519 recorded by OpenSSH",
			entry: knownhosts.Line([]string{norm}, srv.hostKey.PublicKey()) + "\n",
		},
		{
			name:  "rsa recorded with Windows CRLF",
			entry: knownhosts.Line([]string{norm}, rsaSigner.PublicKey()) + "\r\n",
		},
		{
			name:  "ecdsa-p256 recorded previously",
			entry: knownhosts.Line([]string{norm}, ecdsaSigner.PublicKey()) + "\n",
		},
		{
			name:  "hashed hostname ed25519 entry",
			entry: knownhosts.Line([]string{knownhosts.HashHostname(norm)}, srv.hostKey.PublicKey()) + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kh := filepath.Join(t.TempDir(), "known_hosts")
			if err := os.WriteFile(kh, []byte(tc.entry), 0o600); err != nil {
				t.Fatal(err)
			}
			conn, err := Dial(context.Background(), DialOptions{
				ProfileID: "p1", Profiles: profiles, Secrets: store, KnownHostsPath: kh,
			})
			if err != nil {
				t.Fatalf("Dial failed despite matching known_hosts key (%s): %v", tc.name, err)
			}
			_ = conn.Close()
		})
	}
}

func TestReplaceHostKeyPreservesOtherEntries(t *testing.T) {
	srvOld := startTestSSHServer(t, testServerOpts{user: "ops", password: "pw"})
	srvNew := startTestSSHServer(t, testServerOpts{user: "ops", password: "pw"})
	srvOther := startTestSSHServer(t, testServerOpts{user: "ops", password: "pw"})

	kh := filepath.Join(t.TempDir(), "known_hosts")
	normNew := knownhosts.Normalize(srvNew.addr)
	hashedNew := knownhosts.HashHostname(normNew)
	initial := strings.Join([]string{
		"# user comment",
		knownhosts.Line([]string{"keep.example.com"}, srvOther.hostKey.PublicKey()),
		knownhosts.Line([]string{normNew, "alias.example.com"}, srvOld.hostKey.PublicKey()),
		knownhosts.Line([]string{hashedNew}, srvOld.hostKey.PublicKey()),
		"@revoked " + knownhosts.Line([]string{"revoked.example.com"}, srvOther.hostKey.PublicKey()),
	}, "\r\n") + "\r\n"
	if err := os.WriteFile(kh, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("p1"), "pw")
	profiles := []sshprofile.Profile{{
		ID: "p1", Name: "Reinstalled", Host: srvNew.host, Port: srvNew.port, User: "ops",
		Auth: sshprofile.AuthPassword, HasPassword: true,
	}}

	_, err := Dial(context.Background(), DialOptions{
		ProfileID: "p1", Profiles: profiles, Secrets: store, KnownHostsPath: kh,
	})
	var chg *HostKeyChangedError
	if !errors.As(err, &chg) {
		t.Fatalf("expected HostKeyChangedError, got %v", err)
	}
	if chg.KeyLine == "" || chg.PreviousKeyType == "" || chg.PreviousFingerprint == "" {
		t.Fatalf("HostKeyChangedError missing metadata: %+v", chg)
	}

	if err := ReplaceHostKey(kh, chg.Addr, chg.KeyLine); err != nil {
		t.Fatalf("ReplaceHostKey: %v", err)
	}

	// Re-dialing succeeds now that the old conflicting entries were replaced.
	conn, err := Dial(context.Background(), DialOptions{
		ProfileID: "p1", Profiles: profiles, Secrets: store, KnownHostsPath: kh,
	})
	if err != nil {
		t.Fatalf("Dial after ReplaceHostKey failed: %v", err)
	}
	_ = conn.Close()

	after, err := os.ReadFile(kh)
	if err != nil {
		t.Fatal(err)
	}
	text := string(after)
	for _, mustKeep := range []string{"# user comment", "keep.example.com", "alias.example.com", "@revoked revoked.example.com"} {
		if !strings.Contains(text, mustKeep) {
			t.Fatalf("ReplaceHostKey dropped %q from known_hosts:\n%s", mustKeep, text)
		}
	}
	if strings.Contains(text, hashedNew) {
		t.Fatalf("ReplaceHostKey left stale hashed entry %q in known_hosts:\n%s", hashedNew, text)
	}
}
