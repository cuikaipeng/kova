package daemon

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"math"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/sshprofile"
)

const sampleLinuxProbe1 = `==KOVA:META==
Linux
6.8.0-52-generic
x86_64
prod-api-01
--OS--
PRETTY_NAME="Ubuntu 24.04.2 LTS"
--UP--
1232520.42 4800000.00
--LOAD--
0.38 0.41 0.35 1/412 18942
--CORES--
4
--MODEL--
model name	: AMD EPYC 7R13 Processor
==KOVA:CPU==
cpu  1000 100 400 8000 200 50 50 200 0 0
==KOVA:CPU2==
cpu  1250 100 450 8550 250 50 50 200 0 0
==KOVA:MEM==
MemTotal:       16384000 kB
MemFree:         2048000 kB
MemAvailable:   11264000 kB
Buffers:          512000 kB
Cached:          2560000 kB
SReclaimable:     512000 kB
SwapTotal:       4194304 kB
SwapFree:        3932160 kB
==KOVA:DISK==
Filesystem     1024-blocks      Used Available Capacity Mounted on
tmpfs              1638400      1200   1637200       1% /run
/dev/nvme0n1p1   104857600  50331648  54525952      48% /
/dev/nvme0n1p1   104857600  50331648  54525952      48% /var/lib/containers
/dev/nvme1n1     209715200  73400320 136314880      35% /srv
overlay          104857600  50331648  54525952      48% /var/lib/docker/overlay2/abc/merged
/dev/loop0          131072    131072         0     100% /snap/core22/100
==KOVA:NET==
Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1234567   1000    0    0    0     0          0         0  1234567   1000    0    0    0     0       0          0
  eth0: 100000000 50000   0    0    0     0          0         0  40000000  30000   0    0    0     0       0          0
veth1a: 99999999   1000   0    0    0     0          0         0  99999999   1000   0    0    0     0       0          0
==KOVA:PROCS==
 1234 18.4  4.2 kova-api
 2345  6.1  8.5 postgres
 3456  2.3  1.1 nginx
 9999  0.5  0.1 ps
==KOVA:END==
`

const sampleLinuxProbe2 = `==KOVA:META==
Linux
6.8.0-52-generic
x86_64
prod-api-01
--OS--
PRETTY_NAME="Ubuntu 24.04.2 LTS"
--UP--
1232523.42 4800000.00
--LOAD--
0.52 0.44 0.36 2/415 19001
--CORES--
4
--MODEL--
model name	: AMD EPYC 7R13 Processor
==KOVA:CPU==
cpu  1650 100 550 9050 250 50 50 200 0 0
==KOVA:MEM==
MemTotal:       16384000 kB
MemFree:         2048000 kB
MemAvailable:   11264000 kB
Buffers:          512000 kB
Cached:          2560000 kB
SReclaimable:     512000 kB
SwapTotal:       4194304 kB
SwapFree:        3932160 kB
==KOVA:DISK==
Filesystem     1024-blocks      Used Available Capacity Mounted on
/dev/nvme0n1p1   104857600  50331648  54525952      48% /
==KOVA:NET==
Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1234567   1000    0    0    0     0          0         0  1234567   1000    0    0    0     0       0          0
  eth0: 103000000 52000   0    0    0     0          0         0  41500000  31000   0    0    0     0       0          0
==KOVA:PROCS==
 1234 22.0  4.3 kova-api
==KOVA:END==
`

func TestParseSSHStatsLinuxAndDelta(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	st1, prev1, err := parseSSHStats(sampleLinuxProbe1, nil, t0)
	if err != nil {
		t.Fatalf("parse sample 1: %v", err)
	}
	if st1.Hostname != "prod-api-01" || st1.OS != "Ubuntu 24.04.2 LTS" || st1.Arch != "x86_64" {
		t.Fatalf("unexpected meta: %+v", st1)
	}
	if st1.CPUCores != 4 || st1.UptimeSec != 1232520 {
		t.Fatalf("unexpected cores/uptime: cores=%d uptime=%d", st1.CPUCores, st1.UptimeSec)
	}
	// CPU delta: nonIdle +300 (user +250, sys +50), idle +550, iowait +50 -> total +900 -> busy = 33.3%
	if math.Abs(st1.CPUPercent-33.3) > 0.2 {
		t.Fatalf("CPUPercent = %.1f, want ~33.3", st1.CPUPercent)
	}
	if st1.MemTotal != 16384000*1024 || st1.MemAvail != 11264000*1024 || st1.MemUsed != (16384000-11264000)*1024 {
		t.Fatalf("unexpected mem: %+v", st1)
	}
	if st1.SwapTotal != 4194304*1024 || st1.SwapUsed != (4194304-3932160)*1024 {
		t.Fatalf("unexpected swap: total=%d used=%d", st1.SwapTotal, st1.SwapUsed)
	}
	// Disks: only / and /srv should remain (tmpfs, overlay, loop0, bind mount deduped).
	if len(st1.Disks) != 2 || st1.Disks[0].Mount != "/" || st1.Disks[1].Mount != "/srv" {
		t.Fatalf("unexpected disks: %+v", st1.Disks)
	}
	// Net: lo and veth1a excluded -> only eth0.
	if st1.NetRxBytes != 100000000 || st1.NetTxBytes != 40000000 || len(st1.NetIfaces) != 1 {
		t.Fatalf("unexpected net: rx=%d tx=%d ifaces=%+v", st1.NetRxBytes, st1.NetTxBytes, st1.NetIfaces)
	}
	// Procs: ps filtered out -> 3 processes.
	if len(st1.TopProcs) != 3 || st1.TopProcs[0].Name != "kova-api" {
		t.Fatalf("unexpected procs: %+v", st1.TopProcs)
	}

	// Second sample 3 seconds later: CPU delta +500 nonIdle / +1000 total = 50.0%,
	// Net delta +3MB RX / 3s = 1MB/s, +1.5MB TX / 3s = 500KB/s.
	t1 := t0.Add(3 * time.Second)
	st2, _, err := parseSSHStats(sampleLinuxProbe2, prev1, t1)
	if err != nil {
		t.Fatalf("parse sample 2: %v", err)
	}
	if math.Abs(st2.CPUPercent-50.0) > 0.2 {
		t.Fatalf("sample 2 CPUPercent = %.1f, want 50.0", st2.CPUPercent)
	}
	if math.Abs(st2.NetRxRate-1000000) > 1 || math.Abs(st2.NetTxRate-500000) > 1 {
		t.Fatalf("sample 2 net rates: rx=%.1f tx=%.1f", st2.NetRxRate, st2.NetTxRate)
	}
}

func TestParseSSHStatsLinuxLegacyMeminfo(t *testing.T) {
	raw := `==KOVA:META==
Linux
3.10.0
x86_64
legacy-box
==KOVA:CPU==
cpu 100 0 50 850 0 0 0 0
==KOVA:MEM==
MemTotal: 4000 kB
MemFree: 1000 kB
Buffers: 200 kB
Cached: 800 kB
==KOVA:END==
`
	st, _, err := parseSSHStats(raw, nil, time.Now())
	if err != nil {
		t.Fatalf("parse legacy: %v", err)
	}
	if st.MemTotal != 4000*1024 || st.MemAvail != 2000*1024 || st.MemUsed != 2000*1024 {
		t.Fatalf("legacy mem fallback: total=%d used=%d avail=%d", st.MemTotal, st.MemUsed, st.MemAvail)
	}
}

func TestParseSSHStatsDarwin(t *testing.T) {
	raw := `==KOVA:META==
Darwin
24.3.0
arm64
mac-mini
--OS--
macOS 15.3
--BOOT--
{ sec = 1699900000, usec = 0 } Thu Nov 14 00:00:00 2023
--LOAD--
{ 1.25 1.10 0.95 }
--CORES--
10
--MODEL--
Apple M4
--MEMSIZE--
17179869184
--SWAP--
total = 2048.00M  used = 512.00M  free = 1536.00M  (encrypted)
==KOVA:DARWIN_CPU==
CPU usage: 14.50% user, 6.25% sys, 79.25% idle
==KOVA:DARWIN_MEM==
Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                              100000.
Pages active:                            200000.
Pages inactive:                          150000.
Pages speculative:                        10000.
Pages wired down:                        100000.
Pages occupied by compressor:             50000.
==KOVA:DISK==
Filesystem   1024-blocks      Used Available Capacity Mounted on
/dev/disk3s5   482797652 241398826 241398826      50% /System/Volumes/Data
devfs                400       400         0     100% /dev
==KOVA:DARWIN_NET==
Name  Mtu   Network       Address            Ipkts Ierrs     Ibytes    Opkts Oerrs     Obytes  Coll
lo0   16384 <Link#1>                        100000     0   10000000   100000     0   10000000     0
en0   1500  <Link#6>      aa:bb:cc:dd:ee:ff  50000     0  250000000    40000     0  120000000     0
==KOVA:PROCS==
  421 15.2  3.4 /Applications/Kova.app/Contents/MacOS/Kova
==KOVA:END==
`
	now := time.Unix(1700000000, 0)
	st, _, err := parseSSHStats(raw, nil, now)
	if err != nil {
		t.Fatalf("parse darwin: %v", err)
	}
	if st.OS != "macOS 15.3" || st.Arch != "arm64" || st.CPUCores != 10 || st.UptimeSec != 100000 {
		t.Fatalf("unexpected darwin meta: %+v", st)
	}
	if math.Abs(st.CPUPercent-20.8) > 0.2 {
		t.Fatalf("darwin CPUPercent = %.1f, want ~20.8", st.CPUPercent)
	}
	wantUsed := uint64(350000) * 16384
	if st.MemTotal != 17179869184 || st.MemUsed != wantUsed {
		t.Fatalf("darwin mem: total=%d used=%d wantUsed=%d", st.MemTotal, st.MemUsed, wantUsed)
	}
	if st.SwapTotal != 2048*1024*1024 || st.SwapUsed != 512*1024*1024 {
		t.Fatalf("darwin swap: total=%d used=%d", st.SwapTotal, st.SwapUsed)
	}
	if st.NetRxBytes != 250000000 || st.NetTxBytes != 120000000 {
		t.Fatalf("darwin net: rx=%d tx=%d", st.NetRxBytes, st.NetTxBytes)
	}
	if len(st.TopProcs) != 1 || st.TopProcs[0].Name != "Kova" {
		t.Fatalf("darwin procs: %+v", st.TopProcs)
	}
}

func TestParseSSHStatsUnsupported(t *testing.T) {
	_, _, err := parseSSHStats("==KOVA:UNSUPPORTED==\nAIX\n", nil, time.Now())
	if err == nil || !strings.Contains(err.Error(), "AIX") {
		t.Fatalf("expected unsupported AIX error, got %v", err)
	}
}

func TestSSHStatsProbeCommandHasNoShellHazards(t *testing.T) {
	for _, needDelta := range []bool{false, true} {
		for _, probeExtras := range []bool{false, true} {
			cmd := sshStatsProbeCmd(needDelta, probeExtras, probeExtras)
			if !strings.HasPrefix(cmd, "sh -c '") || !strings.HasSuffix(cmd, "'") {
				t.Fatalf("unexpected wrapper: %s", cmd)
			}
			inner := cmd[len("sh -c '") : len(cmd)-1]
			if strings.ContainsAny(inner, "'!") {
				t.Fatalf("probe body must not contain single quotes or '!': %s", inner)
			}
		}
	}
}

func TestParseGPUAndDockerStatsAndRefValidation(t *testing.T) {
	raw := `==KOVA:META==
Linux
6.6.0
x86_64
gpu-node
--OS--
PRETTY_NAME="Ubuntu 24.04"
--CORES--
8
==KOVA:CPU==
cpu  100 0 50 850 0 0 0 0
==KOVA:MEM==
MemTotal:        16384000 kB
MemAvailable:     8192000 kB
==KOVA:GPU==
0, NVIDIA RTX 4090, 62, 12288, 24576, 67
==KOVA:DOCKER==
abc12345|web-nginx|nginx:latest|running|Up 2 days|0.0.0.0:80->80/tcp
def67890|worker|redis:7|exited|Exited (0) 3 hours ago|
==KOVA:END==
`
	st, next, err := parseSSHStats(raw, nil, time.Now())
	if err != nil {
		t.Fatalf("parseSSHStats: %v", err)
	}
	if len(st.GPUs) != 1 || st.GPUs[0].Name != "NVIDIA RTX 4090" || st.GPUs[0].UtilPct != 62 || st.GPUs[0].TempC != 67 {
		t.Fatalf("unexpected GPUs: %+v", st.GPUs)
	}
	if !next.gpuChecked || !next.hasGPU {
		t.Fatalf("expected GPU capability cached: %+v", next)
	}
	if st.DockerState != "ok" || len(st.Containers) != 2 || st.Containers[0].Name != "web-nginx" || st.Containers[0].State != "running" {
		t.Fatalf("unexpected Docker containers: state=%q containers=%+v", st.DockerState, st.Containers)
	}
	if !validDockerRef("web-nginx_1.0") || validDockerRef("a; rm -rf /") || validDockerRef("-flag") {
		t.Fatal("validDockerRef failed safety check")
	}
}

func TestDaemonSSHStatsOverRealSSH(t *testing.T) {
	d := testDaemon(t)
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
			if c.User() == "ops" && string(pass) == "pw" {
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

	var execCount atomic.Int32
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
				go ssh.DiscardRequests(reqs)
				for chReq := range chans {
					if chReq.ChannelType() != "session" {
						_ = chReq.Reject(ssh.UnknownChannelType, "no")
						continue
					}
					ch, reqs, err := chReq.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for r := range reqs {
							switch r.Type {
							case "pty-req", "window-change", "env":
								_ = r.Reply(true, nil)
							case "shell":
								_ = r.Reply(true, nil)
								go func() { _, _ = io.Copy(io.Discard, ch) }()
							case "exec":
								_ = r.Reply(true, nil)
								if execCount.Add(1) == 1 {
									_, _ = io.WriteString(ch, sampleLinuxProbe1)
								} else {
									_, _ = io.WriteString(ch, sampleLinuxProbe2)
								}
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							default:
								if r.WantReply {
									_ = r.Reply(false, nil)
								}
							}
						}
					}()
				}
			}(nc)
		}
	}()

	host, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(pStr)
	store := secret.NewMemoryStore()
	_ = store.Set(secret.PasswordKey("mon1"), "pw")
	d.sshProfiles = func() ([]sshprofile.Profile, error) {
		return []sshprofile.Profile{{
			ID: "mon1", Name: "MonHost", Host: host, Port: port, User: "ops",
			Auth: sshprofile.AuthPassword, HasPassword: true, InsecureHost: true,
		}}, nil
	}
	d.sshSecrets = store
	d.sshKnownHosts = filepath.Join(t.TempDir(), "known_hosts")

	sess, err := d.create(proto.CreateParams{SSHProfile: "mon1"})
	if err != nil {
		t.Fatalf("create SSH session: %v", err)
	}
	paneID := sess.Panes[0].ID

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pn := d.findPane(paneID)
		pn.mu.Lock()
		connected := pn.info.SSH != nil && pn.info.SSH.State == "connected"
		pn.mu.Unlock()
		if connected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	st1, err := d.sshStats(proto.SSHStatsParams{Pane: paneID})
	if err != nil {
		t.Fatalf("sshStats 1: %v", err)
	}
	if st1.Hostname != "prod-api-01" || st1.CPUCores != 4 || len(st1.Disks) != 2 {
		t.Fatalf("unexpected sshStats 1: %+v", st1)
	}

	// Wait >200ms so the second sample computes live network rates against sample 1.
	time.Sleep(250 * time.Millisecond)
	st2, err := d.sshStats(proto.SSHStatsParams{Pane: paneID})
	if err != nil {
		t.Fatalf("sshStats 2: %v", err)
	}
	if st2.CPUPercent <= 0 || st2.NetRxRate <= 0 || st2.NetTxRate <= 0 {
		t.Fatalf("expected non-zero CPU and net rates on sample 2, got cpu=%.1f rx=%.1f tx=%.1f", st2.CPUPercent, st2.NetRxRate, st2.NetTxRate)
	}
}
