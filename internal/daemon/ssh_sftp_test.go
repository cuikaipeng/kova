package daemon

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"kero/internal/git"
	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/sshprofile"
)

func startDaemonTestSSH(t *testing.T, user, password, sftpRoot string, forward bool) (string, int) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == user && string(pass) == password {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	h, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(pStr)

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go func() {
					for r := range reqs {
						if r.WantReply {
							_ = r.Reply(true, nil)
						}
					}
				}()
				for chReq := range chans {
					switch chReq.ChannelType() {
					case "direct-tcpip":
						if !forward {
							_ = chReq.Reject(ssh.Prohibited, "no forward")
							continue
						}
						var payload struct {
							Host       string
							Port       uint32
							OriginAddr string
							OriginPort uint32
						}
						if err := ssh.Unmarshal(chReq.ExtraData(), &payload); err != nil {
							_ = chReq.Reject(ssh.UnknownChannelType, "bad")
							continue
						}
						rc, err := net.DialTimeout("tcp", net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port))), 5*time.Second)
						if err != nil {
							_ = chReq.Reject(ssh.ConnectionFailed, err.Error())
							continue
						}
						ch, reqs, err := chReq.Accept()
						if err != nil {
							_ = rc.Close()
							continue
						}
						go ssh.DiscardRequests(reqs)
						go func() {
							defer ch.Close()
							defer rc.Close()
							go func() { _, _ = io.Copy(rc, ch) }()
							_, _ = io.Copy(ch, rc)
						}()
					case "session":
						ch, reqs, err := chReq.Accept()
						if err != nil {
							continue
						}
						go func() {
							defer ch.Close()
							for r := range reqs {
								switch r.Type {
								case "subsystem":
									if len(r.Payload) >= 4 && string(r.Payload[4:]) == "sftp" && sftpRoot != "" {
										_ = r.Reply(true, nil)
										srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(sftpRoot))
										if err == nil {
											_ = srv.Serve()
											_ = srv.Close()
										}
										return
									}
									_ = r.Reply(false, nil)
								case "pty-req", "window-change", "env":
									_ = r.Reply(true, nil)
								case "shell":
									_ = r.Reply(true, nil)
									// Emit welcome + OSC 7 cwd update, then hold until EOF.
									_, _ = io.WriteString(ch, "welcome-remote\r\n\x1b]7;file://srv/var/log\x07")
									go func() { _, _ = io.Copy(io.Discard, ch) }()
								default:
									if r.WantReply {
										_ = r.Reply(false, nil)
									}
								}
							}
						}()
					default:
						_ = chReq.Reject(ssh.UnknownChannelType, "unknown")
					}
				}
			}(nc)
		}
	}()
	return h, port
}

func TestDaemonSSHJumpHostSFTPAndRestore(t *testing.T) {
	d := testDaemon(t)
	remoteRoot := t.TempDir()
	// Use forward slashes for SFTP paths; on Unix TempDir starts with /.
	if err := os.WriteFile(filepath.Join(remoteRoot, "readme.txt"), []byte("hello remote"), 0o644); err != nil {
		t.Fatal(err)
	}

	jHost, jPort := startDaemonTestSSH(t, "jump", "jpass", "", true)
	tHost, tPort := startDaemonTestSSH(t, "app", "apass", remoteRoot, false)

	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("jump1"), "jpass")
	_ = store.Set(secret.PasswordKey("srv1"), "apass")

	profiles := []sshprofile.Profile{
		{ID: "jump1", Name: "Bastion", Host: jHost, Port: jPort, User: "jump", Auth: sshprofile.AuthPassword, HasPassword: true},
		{ID: "srv1", Name: "AppServer", Group: "Prod", Host: tHost, Port: tPort, User: "app", Auth: sshprofile.AuthPassword, JumpHost: "jump1", HasPassword: true},
	}
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	d.sshProfiles = func() ([]sshprofile.Profile, error) { return profiles, nil }
	d.sshSecrets = store
	d.sshKnownHosts = khPath

	// 1. Test TOFU on jump host then target host.
	res, err := d.sshTest(proto.SSHTestParams{ProfileID: "srv1"})
	if err != nil {
		t.Fatalf("sshTest 1: %v", err)
	}
	if res.OK || res.HostKeyPrompt == nil {
		t.Fatalf("expected TOFU prompt for jump host, got %+v", res)
	}
	if err := d.sshTrust(proto.SSHTrustParams{KeyLine: res.HostKeyPrompt.KeyLine}); err != nil {
		t.Fatalf("sshTrust jump: %v", err)
	}
	res, err = d.sshTest(proto.SSHTestParams{ProfileID: "srv1"})
	if err != nil {
		t.Fatalf("sshTest 2: %v", err)
	}
	if res.OK || res.HostKeyPrompt == nil {
		t.Fatalf("expected TOFU prompt for target host, got %+v", res)
	}
	if err := d.sshTrust(proto.SSHTrustParams{KeyLine: res.HostKeyPrompt.KeyLine}); err != nil {
		t.Fatalf("sshTrust target: %v", err)
	}
	res, err = d.sshTest(proto.SSHTestParams{ProfileID: "srv1"})
	if err != nil || !res.OK {
		t.Fatalf("expected sshTest OK after trusting both hops, got %+v, err=%v", res, err)
	}

	// 2. Create an SSH pane through the jump host and wait for connected + OSC 7.
	sess, err := d.create(proto.CreateParams{SSHProfile: "srv1"})
	if err != nil {
		t.Fatalf("create SSH session: %v", err)
	}
	paneID := sess.Panes[0].ID
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pn := d.findPane(paneID)
		pn.mu.Lock()
		state := ""
		if pn.info.SSH != nil {
			state = pn.info.SSH.State
		}
		dir := pn.info.Dir
		pn.mu.Unlock()
		if state == "connected" && dir == "/var/log" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	pn := d.findPane(paneID)
	pn.mu.Lock()
	if pn.info.SSH == nil || pn.info.SSH.State != "connected" {
		pn.mu.Unlock()
		t.Fatalf("pane did not reach connected state: %+v", pn.info.SSH)
	}
	if pn.info.Dir != "/var/log" {
		pn.mu.Unlock()
		t.Fatalf("expected OSC 7 dir /var/log, got %q", pn.info.Dir)
	}
	pn.mu.Unlock()

	// 3. SFTP list, read, write (with hash conflict check), create, rename, upload, download, delete.
	sftpDir := filepath.ToSlash(remoteRoot)
	list, err := d.sftpList(proto.FSListParams{Pane: paneID, Dir: sftpDir, Hidden: true})
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "readme.txt" {
		t.Fatalf("sftpList: %+v err=%v", list, err)
	}

	readmePath := path.Join(sftpDir, "readme.txt")
	rd, err := d.sftpRead(proto.FSReadParams{Pane: paneID, Path: readmePath})
	if err != nil || string(rd.Data) != "hello remote" {
		t.Fatalf("sftpRead: %q err=%v", string(rd.Data), err)
	}

	// Conflict check with wrong hash must return git.ErrChanged.
	if _, err := d.sftpWrite(proto.FSWriteParams{Pane: paneID, Path: readmePath, Hash: "badhash", Text: "nope"}); !errors.Is(err, git.ErrChanged) {
		t.Fatalf("expected git.ErrChanged, got %v", err)
	}
	newHash, err := d.sftpWrite(proto.FSWriteParams{Pane: paneID, Path: readmePath, Hash: git.Hash(rd.Data), Text: "updated!"})
	if err != nil || newHash != git.Hash([]byte("updated!")) {
		t.Fatalf("sftpWrite: hash=%q err=%v", newHash, err)
	}

	// Create folder & file, rename, delete.
	if err := d.sftpCreate(proto.FSCreateParams{Pane: paneID, Path: path.Join(sftpDir, "sub"), Dir: true}); err != nil {
		t.Fatalf("sftpCreate dir: %v", err)
	}
	if err := d.sftpCreate(proto.FSCreateParams{Pane: paneID, Path: path.Join(sftpDir, "sub/a.txt")}); err != nil {
		t.Fatalf("sftpCreate file: %v", err)
	}
	if err := d.sftpRename(proto.FSRenameParams{Pane: paneID, From: path.Join(sftpDir, "sub/a.txt"), To: path.Join(sftpDir, "sub/b.txt")}); err != nil {
		t.Fatalf("sftpRename: %v", err)
	}

	// Upload a local nested directory.
	localSrc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localSrc, "bundle/nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSrc, "bundle/nested/data.bin"), []byte("payload-123"), 0o644); err != nil {
		t.Fatal(err)
	}
	upRes, err := d.sftpUpload(proto.SFTPUploadParams{
		Pane:       paneID,
		LocalPaths: []string{filepath.Join(localSrc, "bundle")},
		RemoteDir:  sftpDir,
		Overwrite:  true,
	})
	if err != nil || upRes.Files != 1 || upRes.Bytes != int64(len("payload-123")) {
		t.Fatalf("sftpUpload: %+v err=%v", upRes, err)
	}

	// Download that directory back to another local folder.
	localDst := filepath.Join(t.TempDir(), "downloaded-bundle")
	dlRes, err := d.sftpDownload(proto.SFTPDownloadParams{
		Pane:       paneID,
		RemotePath: path.Join(sftpDir, "bundle"),
		LocalPath:  localDst,
	})
	if err != nil || dlRes.Files != 1 {
		t.Fatalf("sftpDownload: %+v err=%v", dlRes, err)
	}
	dlBytes, err := os.ReadFile(filepath.Join(localDst, "nested/data.bin"))
	if err != nil || string(dlBytes) != "payload-123" {
		t.Fatalf("downloaded file mismatch: %q err=%v", string(dlBytes), err)
	}

	// Recursive delete.
	if err := d.sftpDelete(proto.FSDeleteParams{Pane: paneID, Path: path.Join(sftpDir, "bundle")}); err != nil {
		t.Fatalf("sftpDelete: %v", err)
	}

	// 4. Verify restorePane does NOT auto-reconnect SSH sessions.
	sp := savedPane{
		ID:      "restored-ssh-1",
		Dir:     "/var/log",
		Created: time.Now().UnixMilli(),
		Cols:    80,
		Rows:    24,
		SSH:     &proto.SSHPane{ProfileID: "srv1", Name: "AppServer", Host: tHost, Port: tPort, User: "app"},
	}
	restored := d.restorePane(sess.ID, sp, "Mon Jan 2 15:04", false)
	if restored == nil {
		t.Fatal("restorePane returned nil")
	}
	t.Cleanup(func() { restored.close() })
	restored.mu.Lock()
	if restored.proc != nil {
		restored.mu.Unlock()
		t.Fatal("restored SSH pane should NOT auto-reconnect")
	}
	if restored.info.Status != proto.Exited || restored.info.SSH.State != "disconnected" {
		restored.mu.Unlock()
		t.Fatalf("unexpected restored state: status=%s ssh=%+v", restored.info.Status, restored.info.SSH)
	}
	text := restored.term.Text()
	restored.mu.Unlock()
	if !strings.Contains(text, "SSH session restored") {
		t.Fatalf("expected restored banner, got %q", text)
	}
}

func TestSSHProjectIsolatedAndPrunedWhenEmpty(t *testing.T) {
	t.Run("projectFor skips SSH groups and falls back to Home", func(t *testing.T) {
		d := projectDaemon(t)
		// Include both a legacy SSH project (saved without SSH:true) and a marked one.
		d.projects = []proto.Project{{ID: "legacy-ssh", Name: "SSH"}}
		prodID := d.sshProjectFor("SSH · Prod")
		if prodID == "" {
			t.Fatal("sshProjectFor returned empty id")
		}
		if got := d.projectFor("", ""); got == "legacy-ssh" || got == prodID {
			t.Fatalf("projectFor(\"\", \"\") picked SSH project %q", got)
		} else {
			var found *proto.Project
			for i := range d.projects {
				if d.projects[i].ID == got {
					found = &d.projects[i]
				}
			}
			if found == nil || found.IsSSH() || found.Name != "Home" || found.Dir != proto.Home() {
				t.Fatalf("projectFor(\"\", \"\") created %+v, want Home (%q)", found, proto.Home())
			}
		}
	})

	t.Run("closing last SSH session prunes empty SSH project", func(t *testing.T) {
		d := projectDaemon(t)
		d.log = log.New(io.Discard, "", 0)
		sshProj := d.sshProjectFor("SSH")
		s := &session{id: "s-ssh", project: sshProj}
		d.sessions = []*session{s}
		if err := d.removeSession("s-ssh"); err != nil {
			t.Fatalf("removeSession: %v", err)
		}
		if got := d.state().Projects; len(got) != 0 {
			t.Fatalf("projects after closing last SSH session = %+v, want empty", got)
		}
	})

	t.Run("restore prunes empty legacy SSH project", func(t *testing.T) {
		d := projectDaemon(t)
		d.log = log.New(io.Discard, "", 0)
		d.projects = []proto.Project{
			{ID: "legacy-ssh", Name: "SSH"},
			{ID: "home", Name: "Home", Dir: proto.Home()},
		}
		d.saveState()

		restored := &Daemon{dir: d.dir, log: log.New(io.Discard, "", 0)}
		restored.viewed.Store(new(string))
		restored.restore()
		got := restored.state().Projects
		if len(got) != 1 || got[0].ID != "home" {
			t.Fatalf("restored projects = %+v, want only [home]", got)
		}
	})

	t.Run("local create ignores SSH project ref", func(t *testing.T) {
		d := projectDaemon(t)
		d.log = log.New(io.Discard, "", 0)
		d.panes = make(map[string]*pane)
		sshProj := d.sshProjectFor("SSH")
		sess, err := d.create(proto.CreateParams{Project: sshProj, Command: []string{"true"}})
		if err != nil {
			t.Fatalf("d.create: %v", err)
		}
		t.Cleanup(func() { _ = d.removeSession(sess.ID) })
		if sess.Project == sshProj {
			t.Fatalf("local session landed in SSH project %q", sshProj)
		}
	})
}

func TestSFTPTransferProgressAndCancel(t *testing.T) {
	d := testDaemon(t)
	remoteRoot := t.TempDir()
	host, port := startDaemonTestSSH(t, "ops", "pw", remoteRoot, false)

	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("xfer1"), "pw")
	d.sshProfiles = func() ([]sshprofile.Profile, error) {
		return []sshprofile.Profile{{
			ID: "xfer1", Name: "XferHost", Host: host, Port: port, User: "ops",
			Auth: sshprofile.AuthPassword, HasPassword: true, InsecureHost: true,
		}}, nil
	}
	d.sshSecrets = store
	d.sshKnownHosts = filepath.Join(t.TempDir(), "known_hosts")

	sess, err := d.create(proto.CreateParams{SSHProfile: "xfer1"})
	if err != nil {
		t.Fatalf("create SSH session: %v", err)
	}
	paneID := sess.Panes[0].ID

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pn := d.findPane(paneID)
		pn.mu.Lock()
		ok := pn.info.SSH != nil && pn.info.SSH.State == "connected"
		pn.mu.Unlock()
		if ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	var mu sync.Mutex
	var events []proto.SFTPProgress
	d.sftpProgressHook = func(ev proto.SFTPProgress) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	// 1. Multi-file upload emits totals, progress, and final Done event.
	localSrc := t.TempDir()
	bundleDir := filepath.Join(localSrc, "release")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 256<<10)
	if err := os.WriteFile(filepath.Join(bundleDir, "a.bin"), chunk, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "b.bin"), chunk, 0o644); err != nil {
		t.Fatal(err)
	}

	sftpDir := filepath.ToSlash(remoteRoot)
	res, err := d.sftpUpload(proto.SFTPUploadParams{
		TransferID: "up-1",
		Pane:       paneID,
		LocalPaths: []string{bundleDir},
		RemoteDir:  sftpDir,
		Overwrite:  true,
	})
	if err != nil {
		t.Fatalf("sftpUpload: %v", err)
	}
	if res.Files != 2 || res.Bytes != int64(2*len(chunk)) {
		t.Fatalf("upload res = %+v", res)
	}
	mu.Lock()
	lastUp := events[len(events)-1]
	upCount := len(events)
	events = nil
	mu.Unlock()
	if upCount < 3 || lastUp.ID != "up-1" || lastUp.Direction != "upload" || !lastUp.Done || lastUp.FilesDone != 2 || lastUp.FilesTotal != 2 || lastUp.BytesDone != lastUp.BytesTotal {
		t.Fatalf("unexpected upload progress: count=%d last=%+v", upCount, lastUp)
	}

	// 2. Recursive download emits progress and Done event.
	localDst := filepath.Join(t.TempDir(), "downloaded")
	dlRes, err := d.sftpDownload(proto.SFTPDownloadParams{
		TransferID: "dl-1",
		Pane:       paneID,
		RemotePath: path.Join(sftpDir, "release"),
		LocalPath:  localDst,
	})
	if err != nil {
		t.Fatalf("sftpDownload: %v", err)
	}
	if dlRes.Files != 2 || dlRes.Bytes != int64(2*len(chunk)) {
		t.Fatalf("download res = %+v", dlRes)
	}
	mu.Lock()
	lastDl := events[len(events)-1]
	dlCount := len(events)
	events = nil
	mu.Unlock()
	if dlCount < 3 || lastDl.ID != "dl-1" || lastDl.Direction != "download" || !lastDl.Done || lastDl.FilesDone != 2 || lastDl.BytesDone != lastDl.BytesTotal {
		t.Fatalf("unexpected download progress: count=%d last=%+v", dlCount, lastDl)
	}

	// 3. Cancel mid-upload stops promptly, emits Canceled=true, and removes partial remote file.
	bigLocal := filepath.Join(localSrc, "big.bin")
	bigData := make([]byte, 4<<20)
	if err := os.WriteFile(bigLocal, bigData, 0o644); err != nil {
		t.Fatal(err)
	}
	cancelOnce := false
	d.sftpProgressHook = func(ev proto.SFTPProgress) {
		mu.Lock()
		events = append(events, ev)
		shouldCancel := !cancelOnce && ev.ID == "up-cancel" && ev.CurrentFile != ""
		if shouldCancel {
			cancelOnce = true
		}
		mu.Unlock()
		if shouldCancel {
			d.sftpCancel(proto.SFTPCancelParams{ID: "up-cancel"})
		}
	}
	_, err = d.sftpUpload(proto.SFTPUploadParams{
		TransferID: "up-cancel",
		Pane:       paneID,
		LocalPaths: []string{bigLocal},
		RemoteDir:  sftpDir,
		Overwrite:  true,
	})
	if !errors.Is(err, errSFTPCanceled) {
		t.Fatalf("expected errSFTPCanceled, got %v", err)
	}
	mu.Lock()
	lastCancel := events[len(events)-1]
	mu.Unlock()
	if !lastCancel.Done || !lastCancel.Canceled {
		t.Fatalf("expected Done+Canceled final event, got %+v", lastCancel)
	}
	if _, statErr := os.Stat(filepath.Join(remoteRoot, "big.bin")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial canceled remote file should be removed, stat err = %v", statErr)
	}
}

func TestSFTPMultiStreamResumableDownloadAndRemoteCopy(t *testing.T) {
	// Lower multi-stream thresholds for fast deterministic testing.
	oldMin, oldChunk := sftpMultiStreamMinSize, sftpMultiStreamChunkSize
	sftpMultiStreamMinSize = 16 << 10
	sftpMultiStreamChunkSize = 4 << 10
	t.Cleanup(func() {
		sftpMultiStreamMinSize = oldMin
		sftpMultiStreamChunkSize = oldChunk
	})

	d := testDaemon(t)
	rootA := t.TempDir()
	rootB := t.TempDir()
	hostA, portA := startDaemonTestSSH(t, "u1", "p1", rootA, false)
	hostB, portB := startDaemonTestSSH(t, "u2", "p2", rootB, false)

	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("srvA"), "p1")
	_ = store.Set(secret.PasswordKey("srvB"), "p2")
	d.sshProfiles = func() ([]sshprofile.Profile, error) {
		return []sshprofile.Profile{
			{ID: "srvA", Name: "Alpha", Host: hostA, Port: portA, User: "u1", Auth: sshprofile.AuthPassword, HasPassword: true, InsecureHost: true},
			{ID: "srvB", Name: "Beta", Host: hostB, Port: portB, User: "u2", Auth: sshprofile.AuthPassword, HasPassword: true, InsecureHost: true},
		}, nil
	}
	d.sshSecrets = store
	d.sshKnownHosts = filepath.Join(t.TempDir(), "known_hosts")

	waitConnected := func(paneID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			pn := d.findPane(paneID)
			pn.mu.Lock()
			ok := pn.info.SSH != nil && pn.info.SSH.State == "connected"
			pn.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("pane %s did not connect in time", paneID)
	}

	sessA, err := d.create(proto.CreateParams{SSHProfile: "srvA"})
	if err != nil {
		t.Fatalf("create srvA: %v", err)
	}
	sessB, err := d.create(proto.CreateParams{SSHProfile: "srvB"})
	if err != nil {
		t.Fatalf("create srvB: %v", err)
	}
	paneA := sessA.Panes[0].ID
	paneB := sessB.Panes[0].ID
	waitConnected(paneA)
	waitConnected(paneB)

	// Write a 32 KiB file on srvA with deterministic random bytes.
	payload := make([]byte, 32<<10)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	remoteFileA := filepath.Join(rootA, "archive.bin")
	if err := os.WriteFile(remoteFileA, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	stA, err := os.Stat(remoteFileA)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []proto.SFTPProgress
	d.sftpProgressHook = func(ev proto.SFTPProgress) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	// 1. Fresh multi-stream download uses multiple streams and matches byte-for-byte.
	dst1 := filepath.Join(t.TempDir(), "archive.bin")
	res1, err := d.sftpDownload(proto.SFTPDownloadParams{
		TransferID: "ms-1",
		Pane:       paneA,
		RemotePath: filepath.ToSlash(remoteFileA),
		LocalPath:  dst1,
	})
	if err != nil {
		t.Fatalf("multi-stream sftpDownload: %v", err)
	}
	if res1.Files != 1 || res1.Bytes != int64(len(payload)) {
		t.Fatalf("unexpected res1: %+v", res1)
	}
	got1, err := os.ReadFile(dst1)
	if err != nil || !bytes.Equal(got1, payload) {
		t.Fatalf("multi-stream downloaded bytes mismatch (err=%v, len=%d)", err, len(got1))
	}
	mu.Lock()
	sawMulti := false
	for _, ev := range events {
		if ev.ID == "ms-1" && ev.Streams > 1 {
			sawMulti = true
		}
	}
	events = nil
	mu.Unlock()
	if !sawMulti {
		t.Fatal("expected multi-stream download to report Streams > 1")
	}

	// 2. Resumable download reuses pre-completed chunks from .kova-part + .meta and cleans up.
	dst2 := filepath.Join(t.TempDir(), "resumed.bin")
	partPath := dst2 + ".kova-part"
	metaPath := partPath + ".meta"
	partial := make([]byte, len(payload))
	copy(partial[:16<<10], payload[:16<<10]) // first 4 chunks of 4 KiB already completed
	if err := os.WriteFile(partPath, partial, 0o644); err != nil {
		t.Fatal(err)
	}
	meta := sftpPartMeta{
		RemotePath: filepath.ToSlash(remoteFileA),
		Size:       stA.Size(),
		ModTime:    stA.ModTime().Truncate(time.Second).UnixMilli(),
		ChunkSize:  sftpMultiStreamChunkSize,
		Done:       []bool{true, true, true, true, false, false, false, false},
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPath, metaJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.sftpDownload(proto.SFTPDownloadParams{
		TransferID: "ms-resume",
		Pane:       paneA,
		RemotePath: filepath.ToSlash(remoteFileA),
		LocalPath:  dst2,
		Resume:     true,
	}); err != nil {
		t.Fatalf("resumable sftpDownload: %v", err)
	}
	got2, err := os.ReadFile(dst2)
	if err != nil || !bytes.Equal(got2, payload) {
		t.Fatalf("resumed download bytes mismatch (err=%v, len=%d)", err, len(got2))
	}
	if _, err := os.Stat(partPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".kova-part should be renamed/cleaned up, stat err=%v", err)
	}
	if _, err := os.Stat(metaPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".meta should be removed after completion, stat err=%v", err)
	}
	mu.Lock()
	sawResumed := false
	for _, ev := range events {
		if ev.ID == "ms-resume" && ev.Resumed {
			sawResumed = true
		}
	}
	mu.Unlock()
	if !sawResumed {
		t.Fatal("expected resumed download to report Resumed=true")
	}

	// 3. Remote <-> Remote sftpCopy transfers nested directory + binary file from srvA to srvB.
	if err := os.MkdirAll(filepath.Join(rootA, "deploy/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "deploy/sub/app.conf"), []byte("listen=8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	copyRes, err := d.sftpCopy(proto.SFTPCopyParams{
		TransferID: "r2r-1",
		SrcPane:    paneA,
		SrcPaths:   []string{filepath.ToSlash(remoteFileA), filepath.ToSlash(filepath.Join(rootA, "deploy"))},
		DstPane:    paneB,
		DstDir:     filepath.ToSlash(rootB),
		Overwrite:  true,
	})
	if err != nil {
		t.Fatalf("sftpCopy: %v", err)
	}
	if copyRes.Files != 2 {
		t.Fatalf("sftpCopy files = %d, want 2", copyRes.Files)
	}
	gotBArchive, err := os.ReadFile(filepath.Join(rootB, "archive.bin"))
	if err != nil || !bytes.Equal(gotBArchive, payload) {
		t.Fatalf("remote-to-remote archive.bin mismatch: err=%v len=%d", err, len(gotBArchive))
	}
	gotBConf, err := os.ReadFile(filepath.Join(rootB, "deploy/sub/app.conf"))
	if err != nil || string(gotBConf) != "listen=8080\n" {
		t.Fatalf("remote-to-remote nested file mismatch: %q err=%v", string(gotBConf), err)
	}
}
