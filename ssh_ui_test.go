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
