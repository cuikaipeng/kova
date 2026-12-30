package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/sshprofile"
)

func TestSSHSettingsPageAddEditAndPasswordStorage(t *testing.T) {
	a := testApp(t)
	store := secret.NewMemoryStore()
	a.sshPath = filepath.Join(t.TempDir(), "ssh.toml")
	a.sshSecrets = store
	a.sshProfiles = nil
	a.sshLoaded = true
	a.ss.page = "ssh"

	tt := ui.NewTester(a.settingsView, 860, 640)
	tt.Frame()

	// Open the Add SSH server form, exercise extra frames while elements appear.
	a.ss.ssh.startNew()
	tt.Frame()
	tt.Frame()

	a.ss.ssh.name = "Prod Web"
	a.ss.ssh.group = "Production"
	a.ss.ssh.host = "10.0.0.5"
	a.ss.ssh.port = "2222"
	a.ss.ssh.user = "deploy"
	a.ss.ssh.auth = sshprofile.AuthPassword
	a.ss.ssh.password = "super-secret-pw"
	a.ss.ssh.showPass = false
	tt.Frame()
	// Toggle password visibility on and off across frames.
	a.ss.ssh.showPass = true
	tt.Frame()
	a.ss.ssh.showPass = false
	tt.Frame()

	a.saveSSHDraft()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !a.ss.ssh.formOpen && len(a.sshProfiles) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(a.sshProfiles) != 1 {
		t.Fatalf("expected 1 saved profile, got %d (err=%q)", len(a.sshProfiles), a.ss.ssh.err)
	}
	p := a.sshProfiles[0]
	if !p.HasPassword || p.Port != 2222 || p.User != "deploy" {
		t.Fatalf("unexpected saved profile: %+v", p)
	}

	// Secret must live in keychain store, NEVER in ssh.toml plaintext.
	gotPw, err := store.Get(secret.PasswordKey(p.ID))
	if err != nil || gotPw != "super-secret-pw" {
		t.Fatalf("keychain password = %q, err = %v", gotPw, err)
	}
	rawToml, err := os.ReadFile(a.sshPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawToml), "super-secret-pw") {
		t.Fatal("plaintext password leaked into ssh.toml")
	}

	// Add a second profile using the first as JumpHost and re-render.
	a.ss.ssh.startNew()
	a.ss.ssh.name = "Internal DB"
	a.ss.ssh.host = "10.0.1.9"
	a.ss.ssh.user = "postgres"
	a.ss.ssh.jumpHost = p.ID
	tt.Frame()
	a.saveSSHDraft()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !a.ss.ssh.formOpen && len(a.sshProfiles) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(a.sshProfiles) != 2 {
		t.Fatalf("expected 2 saved profiles, got %d (err=%q)", len(a.sshProfiles), a.ss.ssh.err)
	}
	if got := a.sshJumpSummary(a.sshProfiles[1]); got != "Prod Web" {
		t.Fatalf("jump summary = %q, want Prod Web", got)
	}
	tt.Frame()
	tt.Frame()
}

func TestSSHQuickConnectPaletteAndTOFU(t *testing.T) {
	a := testApp(t)
	a.sshProfiles = []sshprofile.Profile{
		{ID: "p1", Name: "Bastion", Group: "Prod", Host: "bastion.example.com", Port: 22, User: "ops"},
		{ID: "p2", Name: "App", Group: "Prod", Host: "10.0.0.10", Port: 22, User: "app", JumpHost: "p1"},
	}
	a.sshLoaded = true

	// Palette exposes SSH profiles.
	foundSSH := 0
	for _, it := range a.paletteItems() {
		if it.ssh {
			foundSSH++
		}
	}
	if foundSSH != 2 {
		t.Fatalf("expected 2 SSH items in palette, got %d", foundSSH)
	}

	// Quick Connect modal opens, filters, and closes cleanly across frames.
	a.sshQuick = sshQuickState{open: true, reveal: true}
	tt := ui.NewTester(a.view, 1100, 700)
	tt.Frame()
	a.sshQuick.query = "app"
	tt.Frame()
	a.sshQuick.open = false
	tt.Frame()

	// TOFU host key confirmation surfaces once per keyLine.
	hk := &proto.SSHHostKeyPrompt{
		ProfileName: "Bastion",
		Host:        "bastion.example.com",
		Addr:        "bastion.example.com:22",
		KeyType:     "ssh-ed25519",
		Fingerprint: "SHA256:abcdef123456",
		KeyLine:     "bastion.example.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA",
	}
	a.st.Sessions = append(a.st.Sessions, proto.Session{
		ID:      "ssh-s1",
		Project: "p-ssh",
		Name:    "Bastion",
		Panes: []proto.Pane{{
			ID: "ssh-p1", Shell: "ssh", Status: proto.Exited, Progress: -1,
			SSH: &proto.SSHPane{ProfileID: "p1", Name: "Bastion", Host: "bastion.example.com", State: "disconnected", HostKeyPrompt: hk},
		}},
		Focus: "ssh-p1",
	})
	a.checkSSHHostKeyPrompts()
	if a.confirm == nil || !a.confirm.open {
		t.Fatal("expected TOFU confirmation dialog to open")
	}
	if !strings.Contains(a.confirm.detail, "SHA256:abcdef123456") {
		t.Fatalf("TOFU detail missing fingerprint: %q", a.confirm.detail)
	}
	tt.Frame()
	// Dismissing does not immediately re-prompt for the same keyLine.
	a.confirm = nil
	a.checkSSHHostKeyPrompts()
	if a.confirm != nil {
		t.Fatal("TOFU dialog re-opened for already prompted keyLine")
	}

	// Changed host key surfaces a destructive replacement warning with old & new fingerprints.
	a.st.Sessions[len(a.st.Sessions)-1].Panes[0].SSH.HostKeyPrompt = &proto.SSHHostKeyPrompt{
		ProfileName:         "Bastion",
		Host:                "bastion.example.com",
		Addr:                "bastion.example.com:22",
		KeyType:             "ecdsa-sha2-nistp256",
		Fingerprint:         "SHA256:newkey999",
		KeyLine:             "bastion.example.com ecdsa-sha2-nistp256 AAAAE2VjZHNh",
		Changed:             true,
		PreviousKeyType:     "ssh-ed25519",
		PreviousFingerprint: "SHA256:oldkey111",
		KnownHostsPath:      `C:\Users\User\.ssh\known_hosts`,
	}
	a.checkSSHHostKeyPrompts()
	if a.confirm == nil || !a.confirm.open || !a.confirm.destroy {
		t.Fatalf("expected destructive host-key-changed dialog, got %+v", a.confirm)
	}
	if !strings.Contains(a.confirm.detail, "SHA256:oldkey111") || !strings.Contains(a.confirm.detail, "SHA256:newkey999") {
		t.Fatalf("host-key-changed detail missing old/new fingerprints: %q", a.confirm.detail)
	}
	tt.Frame()
}

func TestSFTPRightSidebarStates(t *testing.T) {
	a := testApp(t)
	sshPane := proto.Pane{
		ID: "ssh-pane-1", Shell: "ssh", Dir: "/srv/app", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "Prod Web", Host: "10.0.0.5", User: "deploy",
			JumpChain: []string{"Bastion"}, State: "disconnected", Home: "/home/deploy",
		},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH · Prod"}},
		Sessions: []proto.Session{{
			ID: "s-ssh", Project: "proj-ssh", Name: "Prod Web",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-ssh"
	a.prefs.Side = sideFiles
	a.prefs.SideTab = sideFiles

	// Disconnected SSH pane shows SFTP disconnected message + Reconnect button.
	tt := ui.NewTester(a.view, 1200, 720)
	tt.Frame()

	// Connected SSH pane with cached directory renders path bar + entries.
	a.st.Sessions[0].Panes[0].SSH.State = "connected"
	a.st.Sessions[0].Pane.SSH.State = "connected"
	p := &a.st.Sessions[0].Panes[0]
	a.side.files.dirs = map[string]*dirList{
		filesKeyFor(a.local(), p, "/srv/app"): {
			entries: []proto.FSEntry{
				{Name: "config", Dir: true},
				{Name: "app.yaml", Dir: false, Size: 512},
			},
			gen:     1,
			fetched: time.Now(),
		},
	}
	a.side.files.gen = 1
	a.side.files.showed = true
	tt.Frame()
	tt.Frame()
}

func TestSFTPFollowsTerminalDirAndRespectsManualBrowse(t *testing.T) {
	a := testApp(t)
	sshPane := proto.Pane{
		ID: "ssh-pane-cwd", Shell: "ssh", Dir: "/root", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "Aliyun", Host: "112.126.28.184", User: "root",
			State: "connected", Home: "/root",
		},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH"}},
		Sessions: []proto.Session{{
			ID: "s-ssh", Project: "proj-ssh", Name: "Aliyun",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	s := &a.st.Sessions[0]

	// Initial root follows p.Dir (/root), and sidebar shortDir formats remote home as ~.
	if _, root := a.filesRoot(s); root != "/root" {
		t.Fatalf("initial filesRoot = %q, want /root", root)
	}
	if got := a.paneShortDir(s.ID, &s.Pane); got != "~" {
		t.Fatalf("paneShortDir at /root = %q, want ~", got)
	}

	// Simulate terminal `cd /` updating p.Dir -> SFTP root and sidebar dir follow.
	s.Panes[0].Dir = "/"
	s.Pane.Dir = "/"
	if _, root := a.filesRoot(s); root != "/" {
		t.Fatalf("filesRoot after terminal cd / = %q, want /", root)
	}
	if got := a.paneShortDir(s.ID, &s.Pane); got != "/" {
		t.Fatalf("paneShortDir at / = %q, want /", got)
	}

	// Manual SFTP navigation stays pinned while terminal Dir does not change.
	a.setSFTPRoot(sshPane.ID, "/var/log")
	if _, root := a.filesRoot(s); root != "/var/log" {
		t.Fatalf("filesRoot after manual setSFTPRoot = %q, want /var/log", root)
	}

	// Subsequent terminal `cd /etc/nginx` re-syncs SFTP root to /etc/nginx.
	s.Panes[0].Dir = "/etc/nginx"
	s.Pane.Dir = "/etc/nginx"
	if _, root := a.filesRoot(s); root != "/etc/nginx" {
		t.Fatalf("filesRoot after terminal cd /etc/nginx = %q, want /etc/nginx", root)
	}
	if got := a.paneShortDir(s.ID, &s.Pane); got != "/etc/nginx" {
		t.Fatalf("paneShortDir at /etc/nginx = %q, want /etc/nginx", got)
	}

	// Subdirectory of remote home shortens to ~/nginx-1.26.3.
	s.Panes[0].Dir = "/root/nginx-1.26.3"
	s.Pane.Dir = "/root/nginx-1.26.3"
	if got := a.paneShortDir(s.ID, &s.Pane); got != "~/nginx-1.26.3" {
		t.Fatalf("paneShortDir at /root/nginx-1.26.3 = %q, want ~/nginx-1.26.3", got)
	}
}

func TestNewSessionSkipsSSHProjectsAndSessions(t *testing.T) {
	a := testApp(t)
	a.local().conn = connReady
	a.set.NewSessionDir = "current"

	gotParams := make(chan proto.CreateParams, 4)
	cl, stop := projectClient(t, func(method string, raw json.RawMessage) (any, error) {
		if method != "create" {
			return nil, errors.New("unexpected method " + method)
		}
		var p proto.CreateParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		gotParams <- p
		return proto.Session{ID: "local-1", Project: "home", Dir: p.Dir}, nil
	})
	a.local().cl = cl
	defer stop()

	// Case 1: only an empty legacy SSH project exists -> newSession("") targets Home, not SSH.
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH"}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = ""
	a.newSession("")
	select {
	case p := <-gotParams:
		if p.Project != "" || p.Dir != proto.Home() {
			t.Fatalf("case 1 CreateParams = %+v, want Project=\"\" Dir=%q", p, proto.Home())
		}
	case <-time.After(time.Second):
		t.Fatal("case 1: timed out waiting for create call")
	}

	// Case 2: SSH session is currently selected (with remote /root) -> newSession("")
	// must NOT inherit SSH project, After, or remote /root directory.
	sshPane := proto.Pane{
		ID: "ssh-pane-1", Shell: "ssh", Dir: "/root", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{ProfileID: "p1", Name: "Aliyun", Host: "1.2.3.4", User: "root", State: "connected", Home: "/root"},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH", SSH: true}},
		Sessions: []proto.Session{{
			ID: "s-ssh", Project: "proj-ssh", Name: "Aliyun",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-ssh"
	a.newSession("")
	select {
	case p := <-gotParams:
		if p.Project != "" || p.After != "" || p.Dir != proto.Home() {
			t.Fatalf("case 2 CreateParams = %+v, want Project=\"\" After=\"\" Dir=%q", p, proto.Home())
		}
	case <-time.After(time.Second):
		t.Fatal("case 2: timed out waiting for create call")
	}

	// Case 3: both local Home project and SSH session exist, SSH selected -> newSession("")
	// leaves Project and Dir empty so daemon chooses Home instead of SSH.
	a.st = proto.State{
		Projects: []proto.Project{
			{ID: "proj-ssh", Name: "SSH", SSH: true},
			{ID: "proj-home", Name: "Home", Dir: proto.Home()},
		},
		Sessions: []proto.Session{{
			ID: "s-ssh", Project: "proj-ssh", Name: "Aliyun",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-ssh"
	a.newSession("")
	select {
	case p := <-gotParams:
		if p.Project != "" || p.After != "" || p.Dir != "" {
			t.Fatalf("case 3 CreateParams = %+v, want Project=\"\" After=\"\" Dir=\"\"", p)
		}
	case <-time.After(time.Second):
		t.Fatal("case 3: timed out waiting for create call")
	}

	// Case 4: Command Palette does not offer "New Session in SSH" for virtual SSH projects.
	for _, it := range a.paletteItems() {
		if strings.Contains(it.words, "New Session in SSH") {
			t.Fatalf("palette unexpectedly offered local new-session command for SSH project: %+v", it)
		}
	}
}

func TestSSHMonitorRightSidebarStates(t *testing.T) {
	a := testApp(t)
	sshPane := proto.Pane{
		ID: "ssh-mon-1", Shell: "ssh", Dir: "/srv/kova-api", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "prod-api-01", Host: "10.24.0.12", User: "deploy",
			JumpChain: []string{"US Bastion"}, State: "disconnected", Home: "/home/deploy",
		},
	}
	localPane := proto.Pane{
		ID: "local-1", Shell: "zsh", Dir: proto.Home(), Status: proto.Idle, Progress: -1,
	}
	a.st = proto.State{
		Projects: []proto.Project{
			{ID: "proj-local", Name: "Home", Dir: proto.Home()},
			{ID: "proj-ssh", Name: "SSH · Production", SSH: true},
		},
		Sessions: []proto.Session{
			{ID: "s-local", Project: "proj-local", Name: "shell", Pane: localPane, Panes: []proto.Pane{localPane}, Focus: localPane.ID},
			{ID: "s-ssh", Project: "proj-ssh", Name: "prod-api-01", Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID},
		},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-ssh"
	a.prefs.Side = sideMonitor
	a.prefs.SideTab = sideMonitor

	tt := ui.NewTester(a.view, 1280, 760)
	// 1. Disconnected SSH pane shows reconnect prompt.
	tt.Frame()
	if !tt.HasText("Monitor") || !tt.HasText("SFTP") {
		t.Fatal("expected both SFTP and Monitor tabs on SSH right sidebar")
	}

	// 2. Connecting state.
	a.st.Sessions[1].Panes[0].SSH.State = "connecting"
	a.st.Sessions[1].Pane.SSH.State = "connecting"
	tt.Frame()

	// 3. Connected loading state (no stats yet).
	a.st.Sessions[1].Panes[0].SSH.State = "connected"
	a.st.Sessions[1].Pane.SSH.State = "connected"
	tt.Frame()

	// 4. Populated stats with history across light and dark themes.
	mp := a.monitorPaneState(sshPane.ID)
	mp.fetched = time.Now()
	mp.stats = &proto.SSHStats{
		Timestamp:  time.Now().UnixMilli(),
		Hostname:   "prod-api-01",
		OS:         "Ubuntu 24.04.2 LTS",
		Kernel:     "Linux 6.8.0-52-generic",
		Arch:       "x86_64",
		UptimeSec:  1232520,
		CPUCores:   4,
		CPUPercent: 34.6,
		CPUUserPct: 24.1,
		CPUSysPct:  8.5,
		CPUIOWait:  2.0,
		Load1:      0.42,
		Load5:      0.38,
		Load15:     0.35,
		MemTotal:   16 << 30,
		MemUsed:    5400 << 20,
		MemAvail:   10984 << 20,
		MemCached:  3200 << 20,
		SwapTotal:  4 << 30,
		SwapUsed:   256 << 20,
		NetRxBytes: 42 << 30,
		NetTxBytes: 18 << 30,
		NetRxRate:  1.4 * 1024 * 1024,
		NetTxRate:  380 * 1024,
		Disks: []proto.SSHDiskStat{
			{Mount: "/", Filesystem: "/dev/nvme0n1p1", Total: 100 << 30, Used: 48 << 30, Avail: 52 << 30, UsedPct: 48},
			{Mount: "/srv", Filesystem: "/dev/nvme1n1", Total: 200 << 30, Used: 70 << 30, Avail: 130 << 30, UsedPct: 35},
		},
		TopProcs: []proto.SSHProcStat{
			{PID: 1234, Name: "kova-api", CPU: 18.4, Mem: 4.2},
			{PID: 2345, Name: "postgres", CPU: 6.1, Mem: 8.5},
		},
	}
	mp.cpuHist = []float32{22, 26, 31, 29, 38, 35, 34.6}
	mp.rxHist = []float32{400e3, 820e3, 1.1e6, 950e3, 1.4e6}
	mp.txHist = []float32{120e3, 240e3, 310e3, 290e3, 380e3}
	tt.Frame()
	if !tt.HasText("prod-api-01") || !tt.HasText("34.6%") || !tt.HasText("kova-api") {
		t.Fatal("expected populated monitor metrics in UI")
	}
	shot(t, tt, "ssh-monitor-light")

	// Render dark mode with populated stats as well.
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	shot(t, tt, "ssh-monitor-dark")
	tt.SetDark(false)
	tt.Frame()

	// Pause and resume, plus error banner while retaining last known stats.
	mp.paused = true
	mp.err = "temporary timeout"
	tt.Frame()
	mp.paused = false
	mp.err = ""
	tt.Frame()

	// Switching to a local session falls back safely to Changes (never shows SSH Monitor).
	a.selected = "s-local"
	tt.Frame()
	if tt.HasText("Top Processes") || !tt.HasText("Changes") {
		t.Fatal("local session should show Changes tab instead of SSH Monitor")
	}

	// monitor.toggle on SSH pane toggles sidebar closed and re-opens on Monitor.
	a.selected = "s-ssh"
	tt.Frame()
	a.run("monitor.toggle", nil)
	if a.prefs.Side != "" {
		t.Fatalf("monitor.toggle should hide sidebar when already on Monitor, got Side=%q", a.prefs.Side)
	}
	tt.Frame()
	a.run("monitor.toggle", nil)
	if a.prefs.Side != sideMonitor {
		t.Fatalf("monitor.toggle should re-open Monitor tab, got Side=%q", a.prefs.Side)
	}
	tt.Frame()
}

func TestSFTPTransferProgressCardsUI(t *testing.T) {
	a := testApp(t)
	sshPane := proto.Pane{
		ID: "ssh-xfer-1", Shell: "ssh", Dir: "/srv/kova-api", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "prod-api-01", Host: "10.24.0.12", User: "deploy",
			JumpChain: []string{"US Bastion"}, State: "connected", Home: "/home/deploy",
		},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH · Production", SSH: true}},
		Sessions: []proto.Session{{
			ID: "s-ssh", Project: "proj-ssh", Name: "prod-api-01",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-ssh"
	a.prefs.Side = sideFiles
	a.prefs.SideTab = sideFiles
	p := &a.st.Sessions[0].Panes[0]
	a.side.files.dirs = map[string]*dirList{
		filesKeyFor(a.local(), p, "/srv/kova-api"): {
			entries: []proto.FSEntry{
				{Name: "config", Dir: true},
				{Name: "docker-compose.yml", Dir: false, Size: 1024},
				{Name: "nginx.conf", Dir: false, Size: 640},
			},
			gen:     1,
			fetched: time.Now(),
		},
	}
	a.side.files.gen = 1
	a.side.files.showed = true

	a.handleSFTPProgress(proto.SFTPProgress{
		ID:          "xfer-up-1",
		Pane:        sshPane.ID,
		Direction:   "upload",
		Label:       "release-bundle",
		CurrentFile: "release-bundle/assets/app.wasm",
		FilesDone:   4,
		FilesTotal:  12,
		BytesDone:   6400 << 10,
		BytesTotal:  10240 << 10,
		SpeedBps:    2.8 * 1024 * 1024,
	})
	a.handleSFTPProgress(proto.SFTPProgress{
		ID:          "xfer-dl-1",
		Pane:        sshPane.ID,
		Direction:   "download",
		Label:       "backup-2026-12.sql.gz",
		CurrentFile: "backup-2026-12.sql.gz",
		FilesDone:   0,
		FilesTotal:  1,
		BytesDone:   48 << 20,
		BytesTotal:  128 << 20,
		SpeedBps:    14.6 * 1024 * 1024,
	})

	tt := ui.NewTester(a.view, 1280, 760)
	tt.Frame()
	if !tt.HasText("release-bundle") || !tt.HasText("62%") || !tt.HasText("backup-2026-12.sql.gz") || !tt.HasText("38%") {
		t.Fatal("expected upload and download progress cards in SFTP panel")
	}
	shot(t, tt, "sftp-transfers-light")

	tt.SetDark(true)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	shot(t, tt, "sftp-transfers-dark")
	tt.SetDark(false)
	tt.Frame()

	// Cancel marks transfer canceling; Done removes it cleanly.
	a.cancelSFTPTransfer("xfer-up-1")
	tt.Frame()
	if !tt.HasText("Canceling…") {
		t.Fatal("expected Canceling… label after cancelSFTPTransfer")
	}
	a.handleSFTPProgress(proto.SFTPProgress{ID: "xfer-up-1", Pane: sshPane.ID, Done: true, Canceled: true})
	a.handleSFTPProgress(proto.SFTPProgress{ID: "xfer-dl-1", Pane: sshPane.ID, Done: true})
	tt.Frame()
	if len(a.side.files.sftpTransfers) != 0 {
		t.Fatalf("expected all transfers cleared after Done events, got %d", len(a.side.files.sftpTransfers))
	}
}

func TestSFTPDualPaneUIAndInteractions(t *testing.T) {
	// 1. Multi-select helpers: plain click, Cmd toggle, Shift range.
	sample := []proto.FSEntry{
		{Name: "assets", Dir: true},
		{Name: "app.go"},
		{Name: "config.toml"},
		{Name: "README.md"},
	}
	sel, anchor := dualApplyClick(sample, nil, 0, 1, 0)
	if len(sel) != 1 || !sel["app.go"] || anchor != 1 {
		t.Fatalf("plain click got sel=%v anchor=%d", sel, anchor)
	}
	sel, anchor = dualApplyClick(sample, sel, anchor, 3, ui.Cmd)
	if len(sel) != 2 || !sel["app.go"] || !sel["README.md"] || anchor != 3 {
		t.Fatalf("cmd toggle add got sel=%v anchor=%d", sel, anchor)
	}
	sel, anchor = dualApplyClick(sample, sel, anchor, 1, ui.Cmd)
	if len(sel) != 1 || !sel["README.md"] || anchor != 1 {
		t.Fatalf("cmd toggle remove got sel=%v anchor=%d", sel, anchor)
	}
	sel, _ = dualApplyClick(sample, sel, 1, 3, ui.Shift)
	if len(sel) != 3 || !sel["app.go"] || !sel["config.toml"] || !sel["README.md"] {
		t.Fatalf("shift range got sel=%v", sel)
	}
	gotPaths := dualSelectedPaths(sample, sel, func(n string) string { return "/srv/" + n })
	if len(gotPaths) != 3 || gotPaths[0] != "/srv/app.go" || gotPaths[2] != "/srv/README.md" {
		t.Fatalf("dualSelectedPaths got %v", gotPaths)
	}

	// 2. Local directory reader: dirs first, hidden filtering.
	localDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(localDir, "releases"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(localDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "deploy.sh"), []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, ".env.local"), []byte("KEY=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "kova-linux-amd64.tar.gz"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := readLocalDirEntries(localDir, false)
	if err != nil {
		t.Fatalf("readLocalDirEntries(hidden=false): %v", err)
	}
	if len(entries) != 3 || !entries[0].Dir || entries[0].Name != "releases" || entries[1].Name != "deploy.sh" {
		t.Fatalf("unexpected non-hidden entries: %+v", entries)
	}
	allEntries, err := readLocalDirEntries(localDir, true)
	if err != nil {
		t.Fatalf("readLocalDirEntries(hidden=true): %v", err)
	}
	if len(allEntries) != 5 || allEntries[0].Name != ".git" {
		t.Fatalf("unexpected all entries: %+v", allEntries)
	}

	// 3. Full Dual-Pane SFTP UI + toggle + conflict confirmation.
	a := testApp(t)
	sshPane := proto.Pane{
		ID: "ssh-dual-1", Shell: "ssh", Dir: "/srv/kova-api", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "prod-api-01", Host: "10.24.0.12", User: "deploy",
			State: "connected", Home: "/home/deploy",
		},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH · Production", SSH: true}},
		Sessions: []proto.Session{{
			ID: "s-ssh", Project: "proj-ssh", Name: "prod-api-01",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-ssh"
	a.prefs.Side = sideFiles
	a.prefs.SideTab = sideFiles

	// Toggling Dual-Pane SFTP from SFTP right sidebar expands Dual-Pane and auto-hides SFTP sidebar.
	a.run("sftpDual.toggle", nil)
	if !a.isSFTPDualOpen(&a.st.Sessions[0]) {
		t.Fatal("expected sftpDual.toggle to open Dual-Pane SFTP")
	}
	if a.prefs.Side != "" {
		t.Fatalf("expected SFTP right sidebar to auto-collapse when Dual-Pane opens, got Side=%q", a.prefs.Side)
	}

	// Pre-populate deterministic local & remote directory listings so no background I/O races rendering.
	nowMs := time.Now().UnixMilli()
	a.sftpDual.localDir = localDir
	a.sftpDual.localEdit = "~/workspace/kova"
	a.sftpDual.localEditKey = localDir
	a.sftpDual.localLoadedDir = localDir
	a.sftpDual.localLoadedGen = a.sftpDual.localGen
	a.sftpDual.localLoadedHid = a.sftpDual.showHidden
	a.sftpDual.localEntries = []proto.FSEntry{
		{Name: "releases", Dir: true, ModTime: nowMs - 3600_000},
		{Name: "configs", Dir: true, ModTime: nowMs - 86400_000},
		{Name: "deploy.sh", Size: 2140, ModTime: nowMs - 600_000},
		{Name: "kova-linux-amd64.tar.gz", Size: 24 << 20, ModTime: nowMs - 120_000},
		{Name: "docker-compose.prod.yml", Size: 4820, ModTime: nowMs - 7200_000},
	}
	a.sftpDual.localSel = map[string]bool{"kova-linux-amd64.tar.gz": true, "deploy.sh": true}

	rem := a.dualRemoteState(sshPane.ID, "/srv/kova-api")
	rem.dir = "/srv/kova-api"
	rem.edit = "/srv/kova-api"
	rem.editKey = "/srv/kova-api"
	rem.loadedDir = rem.dir
	rem.loadedGen = rem.gen
	rem.loadedHid = a.sftpDual.showHidden
	rem.entries = []proto.FSEntry{
		{Name: "backups", Dir: true, ModTime: nowMs - 7200_000},
		{Name: "logs", Dir: true, ModTime: nowMs - 60_000},
		{Name: "docker-compose.yml", Size: 3120, ModTime: nowMs - 86400_000},
		{Name: "nginx.conf", Size: 1890, ModTime: nowMs - 43200_000},
		{Name: "backup-2026-12.sql.gz", Size: 128 << 20, ModTime: nowMs - 1800_000},
	}
	rem.sel = map[string]bool{"backup-2026-12.sql.gz": true}

	a.handleSFTPProgress(proto.SFTPProgress{
		ID:          "dual-xfer-up-1",
		Pane:        sshPane.ID,
		Direction:   "upload",
		Label:       "kova-linux-amd64.tar.gz",
		CurrentFile: "kova-linux-amd64.tar.gz",
		FilesDone:   0,
		FilesTotal:  1,
		BytesDone:   15 << 20,
		BytesTotal:  24 << 20,
		SpeedBps:    8.4 * 1024 * 1024,
	})

	tt := ui.NewTester(a.view, 1280, 760)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("Dual-Pane SFTP") || !tt.HasText("kova-linux-amd64.tar.gz") || !tt.HasText("backup-2026-12.sql.gz") || !tt.HasText("Upload →") || !tt.HasText("← Download") {
		t.Fatal("expected dual-pane SFTP header, local/remote files, and upload/download actions")
	}
	shot(t, tt, "sftp-dual-light")

	tt.SetDark(true)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	shot(t, tt, "sftp-dual-dark")
	tt.SetDark(false)
	tt.Frame()

	// Conflict confirmation when downloading a remote file that already exists locally.
	a.sftpDualDownloadInto(sshPane.ID, []string{"/srv/kova-api/deploy.sh"}, localDir)
	if a.confirm == nil || !a.confirm.open || !strings.Contains(a.confirm.title, "deploy.sh") {
		t.Fatalf("expected conflict confirmation dialog for deploy.sh, got %+v", a.confirm)
	}
	a.confirm = nil
	tt.Frame()

	// Folder double-click must NOT flash the selection badge / active Upload button.
	a.sftpDual.localSel = nil
	a.sftpDual.localActionAt = time.Time{}
	rem.sel = nil
	rem.actionAt = time.Time{}
	tt.Frame()
	shot(t, tt, "sftp-dual-idle-light")
	tt.SetDark(true)
	tt.Frame()
	shot(t, tt, "sftp-dual-idle-dark")
	tt.SetDark(false)
	tt.Frame()

	// Click 1 on folder "releases": row highlights, but "1 selected" badge stays suppressed
	// during the double-click window.
	if err := tt.Click("releases"); err != nil {
		t.Fatalf("click releases: %v", err)
	}
	if !a.sftpDual.localSel["releases"] {
		t.Fatal("expected folder row highlighted immediately on first click")
	}
	if tt.HasText("1 selected") {
		t.Fatal("selection badge should not flash immediately on first click of a folder")
	}
	// Click 2 within 120ms completes the double-click and enters releases without ever flashing.
	tt.Advance(120 * time.Millisecond)
	if err := tt.Click("releases"); err != nil {
		t.Fatalf("second click releases: %v", err)
	}
	if a.sftpDual.localDir != filepath.Join(localDir, "releases") {
		t.Fatalf("expected double-click to navigate into releases, got localDir=%q", a.sftpDual.localDir)
	}
	if len(a.sftpDual.localSel) != 0 || tt.HasText("1 selected") {
		t.Fatalf("expected clean selection after double-clicking folder, got sel=%v", a.sftpDual.localSel)
	}

	// Single-clicking a folder and waiting past the double-click window activates selection cleanly.
	a.sftpDual.localDir = localDir
	a.sftpDual.localLoadedDir = localDir
	a.sftpDual.localLoadedGen = a.sftpDual.localGen
	a.sftpDual.localEntries = []proto.FSEntry{
		{Name: "releases", Dir: true, ModTime: nowMs - 3600_000},
		{Name: "deploy.sh", Size: 2140, ModTime: nowMs - 600_000},
	}
	a.sftpDual.localSel = nil
	a.sftpDual.localActionAt = time.Time{}
	tt.Advance(time.Second)
	tt.Frame()
	if err := tt.Click("releases"); err != nil {
		t.Fatalf("single click releases: %v", err)
	}
	if tt.HasText("1 selected") {
		t.Fatal("expected 1 selected suppressed before debounce expires")
	}
	tt.Advance(dualFolderActionDelay + 20*time.Millisecond)
	tt.Frame()
	if !tt.HasText("1 selected") {
		t.Fatal("expected 1 selected badge after single-click folder debounce elapsed")
	}

	// Disconnected remote state still renders cleanly alongside the local pane.
	a.st.Sessions[0].Panes[0].SSH.State = "disconnected"
	tt.Frame()
	if !tt.HasText("Reconnect") {
		t.Fatal("expected Reconnect button in disconnected remote pane")
	}
	a.st.Sessions[0].Panes[0].SSH.State = "connected"
	tt.Frame()

	// Toggling Dual-Pane SFTP closed restores the SFTP right sidebar.
	a.run("sftpDual.toggle", nil)
	if a.isSFTPDualOpen(&a.st.Sessions[0]) {
		t.Fatal("expected sftpDual.toggle to close Dual-Pane SFTP")
	}
	if a.prefs.Side != sideFiles {
		t.Fatalf("expected SFTP right sidebar restored on close, got Side=%q", a.prefs.Side)
	}
	tt.Frame()
}

func TestSFTPSidebarTreeExpandAndDoubleClickEnter(t *testing.T) {
	a := testApp(t)
	a.local().conn = connReady
	sshPane := proto.Pane{
		ID: "ssh-pane-tree-1", Shell: "ssh", Dir: "/root", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "Prod", Host: "10.0.0.10", User: "root",
			State: "connected", Home: "/root",
		},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH", SSH: true}},
		Sessions: []proto.Session{{
			ID: "s-ssh", Project: "proj-ssh", Name: "Prod",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-ssh"
	a.prefs.Side = sideFiles

	now := time.Now()
	seedDir := func(dir string, entries []proto.FSEntry) {
		if a.side.files.dirs == nil {
			a.side.files.dirs = map[string]*dirList{}
		}
		a.side.files.dirs[filesKeyFor(a.local(), &sshPane, dir)] = &dirList{
			entries: entries,
			gen:     a.side.files.gen,
			fetched: now,
		}
	}
	seedDir("/root", []proto.FSEntry{
		{Name: "projects", Dir: true},
		{Name: "notes.txt"},
	})
	seedDir("/root/projects", []proto.FSEntry{
		{Name: "app", Dir: true},
		{Name: "README.md"},
	})
	seedDir("/root/projects/app", []proto.FSEntry{
		{Name: "app", Dir: true},
		{Name: "main.go"},
	})
	seedDir("/root/projects/app/app", []proto.FSEntry{
		{Name: "nested.txt"},
	})

	tt := ui.NewTester(a.view, 1180, 760)
	tt.Frame()
	if !tt.HasText("projects") || tt.HasText("README.md") {
		t.Fatal("expected /root entries shown and /root/projects initially collapsed")
	}

	// Single click on "projects" expands the folder inline without changing SFTP root.
	if err := tt.Click("projects"); err != nil {
		t.Fatalf("single click projects: %v", err)
	}
	tt.Frame()
	if _, root := a.filesRoot(&a.st.Sessions[0]); root != "/root" {
		t.Fatalf("single click changed SFTP root to %q, want /root", root)
	}
	if !tt.HasText("README.md") || !tt.HasText("app") {
		t.Fatal("expected single click to expand projects and reveal its children")
	}

	// Wait past the double-click window, then single click again to collapse.
	tt.Advance(time.Second)
	if err := tt.Click("projects"); err != nil {
		t.Fatalf("second single click projects: %v", err)
	}
	tt.Frame()
	if tt.HasText("README.md") {
		t.Fatal("expected second single click to collapse projects")
	}

	// Double-click "projects" to enter /root/projects directly.
	tt.Advance(time.Second)
	if err := tt.Click("projects"); err != nil {
		t.Fatalf("double-click 1 projects: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if err := tt.Click("projects"); err != nil {
		t.Fatalf("double-click 2 projects: %v", err)
	}
	tt.Frame()
	if _, root := a.filesRoot(&a.st.Sessions[0]); root != "/root/projects" {
		t.Fatalf("expected double-click to set SFTP root=/root/projects, got %q", root)
	}
	if a.side.files.sftpPathEdit != "/root/projects" {
		t.Fatalf("expected sftpPathEdit=/root/projects, got %q", a.side.files.sftpPathEdit)
	}
	if a.side.files.open[filesKeyFor(a.local(), &sshPane, "/root/projects")] {
		t.Fatal("expected transient open state cleared when entering folder via double-click")
	}
	if !tt.HasText("README.md") || !tt.HasText("app") || tt.HasText("notes.txt") {
		t.Fatal("expected /root/projects entries at root level after double-click")
	}

	// Double-click "app" (which contains a same-named child folder "app") and verify
	// root enters /root/projects/app without accidentally expanding /root/projects/app/app.
	tt.Advance(time.Second)
	if err := tt.Click("app"); err != nil {
		t.Fatalf("double-click 1 app: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if err := tt.Click("app"); err != nil {
		t.Fatalf("double-click 2 app: %v", err)
	}
	tt.Frame()
	if _, root := a.filesRoot(&a.st.Sessions[0]); root != "/root/projects/app" {
		t.Fatalf("expected double-click to set SFTP root=/root/projects/app, got %q", root)
	}
	if !tt.HasText("main.go") || !tt.HasText("app") {
		t.Fatal("expected /root/projects/app entries after double-click")
	}
	if tt.HasText("nested.txt") {
		t.Fatal("expected inner same-named app folder to stay collapsed after double-click release")
	}
}

func TestSSHSettingsExtrasSubTabs(t *testing.T) {
	a := testApp(t)
	store := secret.NewMemoryStore()
	a.sshPath = filepath.Join(t.TempDir(), "ssh.toml")
	a.sshSecrets = store
	a.sshProfiles = []sshprofile.Profile{
		{ID: "p1", Name: "Prod Web", Host: "10.0.0.5", Port: 22, User: "deploy"},
	}
	a.sshLoaded = true
	a.ss.page = "ssh"

	tt := ui.NewTester(a.settingsView, 920, 680)
	tt.Frame()
	if !tt.HasText("Servers") || !tt.HasText("Identities") || !tt.HasText("Snippets") || !tt.HasText("Port Forwards") || !tt.HasText("Backup") {
		t.Fatal("expected all 5 SSH Settings sub-tabs to render")
	}

	// 1. Identities tab: open form, generate Ed25519 key pair, save, verify keychain-only secret storage.
	a.ss.sshExtras.tab = "identities"
	tt.Frame()
	if err := tt.Click("New Identity"); err != nil {
		t.Fatalf("click New Identity: %v", err)
	}
	tt.Frame()
	a.ss.sshExtras.idName = "Prod Ed25519"
	a.ss.sshExtras.idUser = "deploy"
	if err := tt.Click("Generate Ed25519"); err != nil {
		t.Fatalf("click Generate Ed25519: %v", err)
	}
	tt.Frame()
	if !strings.HasPrefix(a.ss.sshExtras.idPublicKey, "ssh-ed25519 ") || !strings.Contains(a.ss.sshExtras.idPrivatePEM, "PRIVATE KEY") {
		t.Fatalf("expected generated Ed25519 keypair, got pub=%q", a.ss.sshExtras.idPublicKey)
	}
	if err := tt.Click("Save"); err != nil {
		t.Fatalf("click Save identity: %v", err)
	}
	tt.Frame()
	if len(a.sshIdentities) != 1 || !a.sshIdentities[0].HasInlineKey {
		t.Fatalf("expected 1 saved identity with inline key, got %+v", a.sshIdentities)
	}
	rawToml, err := os.ReadFile(a.sshPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawToml), "PRIVATE KEY") {
		t.Fatal("private key PEM leaked into ssh.toml")
	}
	gotKey, err := store.Get(secret.IdentityPrivateKeyKey(a.sshIdentities[0].ID))
	if err != nil || !strings.Contains(gotKey, "PRIVATE KEY") {
		t.Fatalf("expected private key in keychain store, got err=%v", err)
	}

	// 2. Snippets + Batch Execution tab.
	a.ss.sshExtras.tab = "snippets"
	tt.Frame()
	if err := tt.Click("New Snippet"); err != nil {
		t.Fatalf("click New Snippet: %v", err)
	}
	tt.Frame()
	a.ss.sshExtras.snipName = "Disk Check"
	a.ss.sshExtras.snipCommand = "df -h"
	if err := tt.Click("Save"); err != nil {
		t.Fatalf("click Save snippet: %v", err)
	}
	tt.Frame()
	if len(a.sshSnippets) != 1 || a.sshSnippets[0].Name != "Disk Check" {
		t.Fatalf("expected saved snippet, got %+v", a.sshSnippets)
	}
	a.ss.sshExtras.batchOpen = true
	tt.Frame()
	if !tt.HasText("Batch Execution") {
		t.Fatal("expected Batch Execution panel")
	}

	// 3. Port Forwards tab.
	a.ss.sshExtras.tab = "forwards"
	tt.Frame()
	if err := tt.Click("New Forward"); err != nil {
		t.Fatalf("click New Forward: %v", err)
	}
	tt.Frame()
	a.ss.sshExtras.fwdName = "Postgres Tunnel"
	a.ss.sshExtras.fwdProfileID = "p1"
	a.ss.sshExtras.fwdLocalPort = "15432"
	a.ss.sshExtras.fwdRemoteHost = "127.0.0.1"
	a.ss.sshExtras.fwdRemotePort = "5432"
	if err := tt.Click("Save"); err != nil {
		t.Fatalf("click Save forward: %v", err)
	}
	tt.Frame()
	if len(a.sshForwards) != 1 || a.sshForwards[0].LocalPort != 15432 {
		t.Fatalf("expected saved port forward, got %+v", a.sshForwards)
	}

	// 4. Backup tab renders export & restore sections cleanly.
	a.ss.sshExtras.tab = "backup"
	tt.Frame()
	if !tt.HasText("Export Backup") || !tt.HasText("Restore Backup") {
		t.Fatal("expected Export Backup and Restore Backup sections")
	}
}

func TestSSHMonitorGPUAndDockerUI(t *testing.T) {
	a := testApp(t)
	sshPane := proto.Pane{
		ID: "ssh-gpu-1", Shell: "ssh", Dir: "/srv", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "gpu-node-01", Host: "10.10.0.8", User: "root",
			State: "connected", Home: "/root",
		},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH", SSH: true}},
		Sessions: []proto.Session{{
			ID: "s-gpu", Project: "proj-ssh", Name: "gpu-node-01",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-gpu"
	a.prefs.Side = sideMonitor
	a.prefs.SideTab = sideMonitor

	mp := a.monitorPaneState(sshPane.ID)
	mp.fetched = time.Now()
	mp.stats = &proto.SSHStats{
		Timestamp:  time.Now().UnixMilli(),
		Hostname:   "gpu-node-01",
		OS:         "Ubuntu 24.04 LTS",
		CPUCores:   16,
		CPUPercent: 22.0,
		MemTotal:   64 << 30,
		MemUsed:    16 << 30,
		GPUs: []proto.SSHGPUStat{
			{Index: 0, Name: "NVIDIA RTX 4090", UtilPct: 78, MemUsedMB: 18432, MemTotalMB: 24576, TempC: 67},
		},
		DockerState: "ok",
		Containers: []proto.SSHContainerStat{
			{ID: "abc123def456", Name: "vllm-server", Image: "vllm/vllm-openai:latest", State: "running", Status: "Up 3 hours"},
			{ID: "fed654cba321", Name: "redis-cache", Image: "redis:7", State: "exited", Status: "Exited (0)"},
		},
		TopProcs: []proto.SSHProcStat{
			{PID: 4001, Name: "python3", CPU: 85.2, Mem: 12.1},
			{PID: 1020, Name: "postgres", CPU: 4.0, Mem: 35.4},
		},
	}

	tt := ui.NewTester(a.view, 1280, 900)
	tt.Frame()
	if !tt.HasText("NVIDIA RTX 4090") || !tt.HasText("vllm-server") || !tt.HasText("redis-cache") {
		t.Fatal("expected GPU card and Docker containers in Monitor panel")
	}

	// Sort switch by MEM and PID renders cleanly.
	mp.procSort = "mem"
	tt.Frame()
	mp.procSort = "pid"
	tt.Frame()

	// Permission denied Docker state renders cleanly.
	mp.stats.DockerState = "denied"
	mp.stats.Containers = nil
	tt.Frame()
	if !tt.HasText("docker group") {
		t.Fatal("expected Docker permission denied hint")
	}
}

func TestMCPApprovalDialogAndSettingsUI(t *testing.T) {
	a := testApp(t)
	a.sshProfiles = []sshprofile.Profile{
		{ID: "p1", Name: "Prod Web", Host: "10.0.0.5", Port: 22, User: "deploy"},
	}
	a.sshLoaded = true

	// 1. High-risk approval hides "Always Allow" and "Allow 1 Hour".
	a.handleMCPApproval(proto.MCPApprovalRequest{
		ID:      "req-high",
		Agent:   "claude-code",
		Tool:    "execute_command",
		Task:    "Clean old logs",
		Targets: []string{"Prod Web"},
		Command: "rm -rf /var/log/old",
		Risk:    "high",
	})
	tt := ui.NewTester(a.view, 1180, 720)
	tt.Frame()
	if !tt.HasText("AI Agent SSH Approval") || !tt.HasText("HIGH RISK") || !tt.HasText("rm -rf /var/log/old") {
		t.Fatal("expected high-risk MCP approval dialog content")
	}
	if tt.HasText("Always Allow") || tt.HasText("Allow 1 Hour") {
		t.Fatal("high-risk MCP approval must NEVER offer Always Allow or Allow 1 Hour")
	}
	if err := tt.Click("Deny"); err != nil {
		t.Fatalf("click Deny: %v", err)
	}
	tt.Frame()
	if len(a.mcpApprovals) != 0 {
		t.Fatalf("expected approval queue drained after Deny, got %d", len(a.mcpApprovals))
	}

	// 2. Read/Modify approval offers all 4 decision buttons.
	a.handleMCPApproval(proto.MCPApprovalRequest{
		ID:      "req-read",
		Agent:   "codex",
		Tool:    "execute_command",
		Task:    "Inspect nginx status",
		Targets: []string{"Prod Web"},
		Command: "systemctl status nginx",
		Risk:    "read",
	})
	tt.Frame()
	if !tt.HasText("Allow Once") || !tt.HasText("Allow 1 Hour") || !tt.HasText("Always Allow") {
		t.Fatal("expected all allow options for read-risk MCP approval")
	}
	if err := tt.Click("Allow Once"); err != nil {
		t.Fatalf("click Allow Once: %v", err)
	}
	tt.Frame()
	if len(a.mcpApprovals) != 0 {
		t.Fatalf("expected approval queue drained after Allow Once, got %d", len(a.mcpApprovals))
	}

	// 3. Settings › Agents MCP section renders policy, trusted agent, and audit activity.
	a.ss.page = "agents"
	a.ss.mcp = mcpUIState{
		loaded: true,
		policy: proto.MCPPolicy{
			Enabled: true,
			AllowedAgents: []proto.MCPAllowedAgent{
				{Agent: "claude-code", Always: true},
			},
		},
		activities: []proto.MCPActivityEntry{
			{
				ID:          "act-1",
				Timestamp:   time.Now().UnixMilli(),
				Agent:       "claude-code",
				Tool:        "execute_command",
				ProfileID:   "p1",
				ProfileName: "Prod Web",
				Task:        "Check uptime",
				Command:     "uptime",
				Risk:        "read",
				Outcome:     "ok",
			},
		},
	}
	st := ui.NewTester(a.settingsView, 920, 720)
	st.Frame()
	if !st.HasText("Built-in MCP Server") || !st.HasText("Agent Activity Audit Log") || !st.HasText("Check uptime") || !st.HasText("Revoke") {
		t.Fatal("expected MCP settings section, trusted agent revoke button, and activity log row")
	}
}

func TestSSHPaneToolbarAndCmdPopupUI(t *testing.T) {
	a := testApp(t)
	a.sshLoaded = true
	a.sshSnippets = []sshprofile.Snippet{
		{ID: "sn-1", Name: "Nginx Reload", Group: "Web", Command: "sudo nginx -t && sudo systemctl reload nginx"},
	}
	sshPane := proto.Pane{
		ID: "ssh-tool-1", Shell: "ssh", Dir: "/etc/nginx", Status: proto.Idle, Progress: -1,
		SSH: &proto.SSHPane{
			ProfileID: "p1", Name: "Web01", Host: "10.0.0.1", User: "root",
			State: "connected", Home: "/root", Encoding: "gb18030", Recording: true, LogPath: "/tmp/web01.log",
		},
	}
	a.st = proto.State{
		Projects: []proto.Project{{ID: "proj-ssh", Name: "SSH", SSH: true}},
		Sessions: []proto.Session{{
			ID: "s-tool", Project: "proj-ssh", Name: "Web01",
			Pane: sshPane, Panes: []proto.Pane{sshPane}, Focus: sshPane.ID,
		}},
	}
	a.mergeState(a.local(), a.st)
	a.selected = "s-tool"

	tt := ui.NewTester(a.view, 1200, 720)
	tt.Frame()
	if !tt.HasText("REC") || !tt.HasText("GBK") {
		t.Fatal("expected active REC pill and GBK encoding badge in SSH pane header")
	}

	// Open Smart History & Snippets popup with both history and snippet rows.
	a.sshCmdPop = sshCmdPopupState{
		open:      true,
		paneID:    sshPane.ID,
		profileID: "p1",
		history: []proto.SSHHistoryEntry{
			{Command: "tail -n 100 /var/log/nginx/error.log", Count: 5},
		},
		reveal: true,
	}
	tt.Frame()
	if !tt.HasText("tail -n 100 /var/log/nginx/error.log") || !tt.HasText("Nginx Reload") {
		t.Fatal("expected history entry and snippet in Smart Command popup")
	}
	// Filter query narrows cleanly and closes cleanly.
	a.sshCmdPop.query = "nginx"
	tt.Frame()
	a.sshCmdPop.open = false
	tt.Frame()
}
