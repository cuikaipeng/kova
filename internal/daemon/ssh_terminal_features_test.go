package daemon

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func TestSSHOutputPipeGB18030SplitChunksAndSessionLog(t *testing.T) {
	var termOut bytes.Buffer
	op := newSSHOutputPipe(&termOut, "gb18030")

	logPath := filepath.Join(t.TempDir(), "session.log")
	rec, err := newSessionRecorder(logPath, "# header\n")
	if err != nil {
		t.Fatal(err)
	}
	op.SetRecorder(rec)

	srcText := "\x1b[32m你好世界\x1b[0m\r\n\x1b]0;window title\x07状态正常\r\n"
	gbBytes, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(srcText))
	if err != nil {
		t.Fatal(err)
	}
	// Feed byte-by-byte to prove multibyte GB18030 characters and ANSI escapes split cleanly.
	for i := range gbBytes {
		if _, err := op.Write(gbBytes[i : i+1]); err != nil {
			t.Fatalf("Write byte %d: %v", i, err)
		}
	}
	op.SetRecorder(nil) // closes & flushes recorder synchronously

	if got := termOut.String(); got != srcText {
		t.Fatalf("decoded terminal output = %q, want %q", got, srcText)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	wantLog := "# header\n你好世界\n状态正常\n"
	if string(logged) != wantLog {
		t.Fatalf("session log = %q, want %q", string(logged), wantLog)
	}

	// Verify UTF-8 -> GB18030 input encoding round-trip.
	encIn := encodeSSHInput("gb18030", []byte("测试命令\n"))
	decIn, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), encIn)
	if err != nil || string(decIn) != "测试命令\n" {
		t.Fatalf("encodeSSHInput round-trip = %q (%v)", string(decIn), err)
	}
}

func TestSSHLineTrackerSkipsSensitiveAndEscapes(t *testing.T) {
	var tr sshLineTracker
	// Normal typing with backspace + Enter
	tr.Feed([]byte("ls -laa\x7f"), false)
	cmds := tr.Feed([]byte("\r"), false)
	if len(cmds) != 1 || cmds[0] != "ls -la" {
		t.Fatalf("line tracker = %+v, want [ls -la]", cmds)
	}
	// Sensitive password prompt clears buffer
	cmds = tr.Feed([]byte("mysecret\r"), true)
	if len(cmds) != 0 {
		t.Fatalf("sensitive prompt should capture nothing, got %+v", cmds)
	}
	// Arrow key escape sequence ignored
	cmds = tr.Feed([]byte("git \x1b[Astatus\n"), false)
	if len(cmds) != 1 || cmds[0] != "git status" {
		t.Fatalf("escape sequence handling = %+v, want [git status]", cmds)
	}
	if !looksLikePasswordPrompt([]byte("root@10.0.0.1 请输入密码：")) {
		t.Fatal("expected Chinese password prompt to be detected as sensitive")
	}
	if strings.Contains("normal prompt $ ", "密码") {
		t.Fatal("sanity check")
	}
}
