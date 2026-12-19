package daemon

import (
	"testing"
	"time"

	"kero/internal/proto"
)

func TestExtractSSHTitlePath(t *testing.T) {
	tests := []struct {
		title string
		want  string
		ok    bool
	}{
		{"root@iZ2zegcnu874afygxy5v7tZ:/", "/", true},
		{"root@iZ2zegcnu874afygxy5v7tZ:~", "~", true},
		{"root@iZ2zegcnu874afygxy5v7tZ:~/nginx-1.26.3", "~/nginx-1.26.3", true},
		{"root@iZ2zegcnu874afygxy5v7tZ:/etc/nginx/conf.d", "/etc/nginx/conf.d", true},
		{"ubuntu@web-01: /var/www/html", "/var/www/html", true},
		{"ubuntu@web-01: ~", "~", true},
		{"(debian_chroot)root@box: /opt/app", "/opt/app", true},
		{"(venv) (base) ubuntu@box: ~/my project", "~/my project", true},
		{"~", "~", true},
		{"/", "/", true},
		{"~/projects/kero", "~/projects/kero", true},
		{"/etc/nginx", "/etc/nginx", true},
		// Non-directory titles must be ignored.
		{"", "", false},
		{"vim /etc/nginx/nginx.conf", "", false},
		{"scp root@host:/tmp/a .", "", false},
		{"ssh root@host", "", false},
		{"https://example.com/foo", "", false},
		{"file:///etc/hosts", "", false},
		{"root@host: vim main.go", "", false},
		{"/usr/bin/python3 server.py", "", false},
		{"⠋ Building...", "", false},
		{"..projects/kero", "", false},
		{"//network/share", "", false},
	}
	for _, tc := range tests {
		got, ok := extractSSHTitlePath(tc.title)
		if ok != tc.ok || got != tc.want {
			t.Errorf("extractSSHTitlePath(%q) = (%q, %v), want (%q, %v)", tc.title, got, ok, tc.want, tc.ok)
		}
	}
}

func TestExtractSSHPromptPath(t *testing.T) {
	tests := []struct {
		name   string
		screen string
		want   string
		ok     bool
	}{
		{"centos-root", "total 60\ndrwxr-xr-x var\n[root@iZ2zegcnu874afygxy5v7tZ /]# \n", "/", true},
		{"centos-home", "[root@iZ2zegcnu874afygxy5v7tZ ~]# \n", "~", true},
		{"centos-abs-cmd", "[root@host /etc/nginx]# ll\n", "/etc/nginx", true},
		{"centos-tilde-sub", "(venv) [deploy@host ~/app]$ ", "~/app", true},
		{"centos-basename-ignored", "[root@iZ2zegcnu874afygxy5v7tZ nginx]# \n", "", false},
		{"debian-root", "root@ubuntu:/etc/nginx# \n", "/etc/nginx", true},
		{"debian-home-cmd", "ubuntu@web:~/app$ ls -la\n", "~/app", true},
		{"alpine-venv", "(base) root@alpine:/var/log# \n", "/var/log", true},
		{"ls-output", "lrwxrwxrwx. 1 root root 7 bin -> usr/bin\n", "", false},
		{"password-prompt", "root@112.126.28.184's password: ", "", false},
		{"git-remote", "git@github.com:egoist/kero.git\n", "", false},
	}
	for _, tc := range tests {
		got, ok := extractSSHPromptPath(tc.screen)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: extractSSHPromptPath = (%q, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestResolveRemotePath(t *testing.T) {
	if got := resolveRemotePath("~", "/root"); got != "/root" {
		t.Fatalf("resolve ~ = %q", got)
	}
	if got := resolveRemotePath("~/nginx-1.26.3/", "/root"); got != "/root/nginx-1.26.3" {
		t.Fatalf("resolve ~/nginx-1.26.3/ = %q", got)
	}
	if got := resolveRemotePath("~", ""); got != "" {
		t.Fatalf("resolve ~ without home = %q, want empty", got)
	}
	if got := resolveRemotePath("/etc/nginx/../ssh/", ""); got != "/etc/ssh" {
		t.Fatalf("resolve /etc/nginx/../ssh/ = %q", got)
	}
}

func newTestSSHPane(t *testing.T, home, dir string) *pane {
	t.Helper()
	d := &Daemon{
		changeCh: make(chan struct{}, 1),
		saveCh:   make(chan struct{}, 1),
	}
	p, err := newPane(d, "s1", proto.Pane{
		ID:     "p1",
		Dir:    dir,
		Shell:  "ssh",
		Status: proto.Idle,
		Cols:   80,
		Rows:   24,
		SSH: &proto.SSHPane{
			ProfileID: "prof1",
			Name:      "Aliyun",
			Host:      "112.126.28.184",
			Port:      22,
			User:      "root",
			State:     "connected",
			Home:      home,
		},
	})
	if err != nil {
		t.Fatalf("newPane: %v", err)
	}
	t.Cleanup(func() {
		if p.term != nil {
			p.term.Close()
		}
	})
	return p
}

func TestSSHPaneCWDTrackingOSC0AndOSC7(t *testing.T) {
	p := newTestSSHPane(t, "/root", "/root")

	// CentOS / Alibaba Cloud Linux default PROMPT_COMMAND emits OSC 0.
	p.output([]byte("\x1b]0;root@iZ2zegcnu874afygxy5v7tZ:/\x07[root@iZ2zegcnu874afygxy5v7tZ /]# "))
	p.mu.Lock()
	got := p.info.Dir
	p.mu.Unlock()
	if got != "/" {
		t.Fatalf("after OSC 0 cd /, dir = %q, want /", got)
	}

	// Home-relative path expands against SSH.Home.
	p.output([]byte("\x1b]0;root@iZ2zegcnu874afygxy5v7tZ:~/nginx-1.26.3\x07"))
	p.mu.Lock()
	got = p.info.Dir
	p.mu.Unlock()
	if got != "/root/nginx-1.26.3" {
		t.Fatalf("after OSC 0 ~/nginx-1.26.3, dir = %q, want /root/nginx-1.26.3", got)
	}

	// Non-path titles (like vim) must not clobber Dir.
	p.output([]byte("\x1b]0;vim nginx.conf\x07"))
	p.mu.Lock()
	got = p.info.Dir
	p.mu.Unlock()
	if got != "/root/nginx-1.26.3" {
		t.Fatalf("after non-path title, dir = %q, want /root/nginx-1.26.3", got)
	}

	// OSC 2 with ST terminator (Ubuntu style).
	p.output([]byte("\x1b]2;ubuntu@web-1: /etc/nginx\x1b\\"))
	p.mu.Lock()
	got = p.info.Dir
	p.mu.Unlock()
	if got != "/etc/nginx" {
		t.Fatalf("after OSC 2, dir = %q, want /etc/nginx", got)
	}

	// OSC 7 takes authoritative precedence over subsequent OSC 0 titles.
	p.output([]byte("\x1b]7;file://web-1/var/log/nginx\x07"))
	p.output([]byte("\x1b]0;root@web-1:/tmp\x07"))
	p.mu.Lock()
	got = p.info.Dir
	p.mu.Unlock()
	if got != "/var/log/nginx" {
		t.Fatalf("after OSC 7 + OSC 0, dir = %q, want /var/log/nginx", got)
	}

	// OSC 9;9 also updates Dir.
	p.output([]byte("\x1b]9;9;/opt/app\x07"))
	p.mu.Lock()
	got = p.info.Dir
	p.mu.Unlock()
	if got != "/opt/app" {
		t.Fatalf("after OSC 9;9, dir = %q, want /opt/app", got)
	}
}

func TestSSHPaneCWDTrackingPromptFallback(t *testing.T) {
	p := newTestSSHPane(t, "/root", "/root")
	// Attach a non-nil dummy proc so tick() does not short-circuit.
	p.proc = &sshProc{exited: make(chan struct{})}

	// Plain prompt without OSC 0 or OSC 7.
	p.output([]byte("[root@iZ2zegcnu874afygxy5v7tZ /]# "))
	if !p.tick(time.Now()) {
		t.Fatal("expected tick to report change on prompt fallback")
	}
	p.mu.Lock()
	got := p.info.Dir
	p.mu.Unlock()
	if got != "/" {
		t.Fatalf("prompt fallback dir = %q, want /", got)
	}

	// Debian/Ubuntu full-path prompt without OSC 0.
	p.output([]byte("\r\nroot@debian:/etc/nginx# "))
	if !p.tick(time.Now()) {
		t.Fatal("expected tick to report change on debian prompt")
	}
	p.mu.Lock()
	got = p.info.Dir
	p.mu.Unlock()
	if got != "/etc/nginx" {
		t.Fatalf("debian prompt dir = %q, want /etc/nginx", got)
	}

	// Ambiguous basename prompt must NOT overwrite Dir.
	p.output([]byte("\r\n[root@iZ2zegcnu874afygxy5v7tZ conf.d]# "))
	p.tick(time.Now())
	p.mu.Lock()
	got = p.info.Dir
	p.mu.Unlock()
	if got != "/etc/nginx" {
		t.Fatalf("basename prompt overwrote dir to %q, want /etc/nginx", got)
	}
}
