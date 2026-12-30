package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"kero/internal/proto"
)

const (
	sshStatsTimeout  = 5 * time.Second
	sshStatsMaxBytes = 256 << 10
)

type cpuTicks struct {
	user, nice, system, idle, iowait, irq, softirq, steal uint64
	valid                                                 bool
}

func (c cpuTicks) total() uint64 {
	return c.user + c.nice + c.system + c.idle + c.iowait + c.irq + c.softirq + c.steal
}

func (c cpuTicks) nonIdle() uint64 {
	return c.user + c.nice + c.system + c.irq + c.softirq + c.steal
}

type sshStatsPrev struct {
	at            time.Time
	cpu           cpuTicks
	netRx         uint64
	netTx         uint64
	ifaceRx       map[string]uint64
	ifaceTx       map[string]uint64
	gpuChecked    bool
	hasGPU        bool
	dockerChecked bool
	dockerState   string // "", "ok", "missing", "denied"
}

// sshStatsProbeCmd builds a single POSIX-sh command that prints structured host
// metrics for Linux or macOS without requiring any third-party remote agent.
// It avoids single quotes and exclamation marks so it executes cleanly under
// any remote login shell (sh, bash, zsh, fish, csh, tcsh).
func sshStatsProbeCmd(needCPUDelta, probeGPU, probeDocker bool) string {
	cpu2 := ""
	if needCPUDelta {
		cpu2 = `(sleep 0.2 2>/dev/null || sleep 1); echo ==KOVA:CPU2==; head -n 1 /proc/stat 2>/dev/null; `
	}
	gpuBlock := ""
	if probeGPU {
		gpuBlock = `echo ==KOVA:GPU==; if command -v nvidia-smi >/dev/null 2>&1; then nvidia-smi --query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu --format=csv,noheader,nounits 2>/dev/null || echo __NONE__; else echo __NONE__; fi; `
	}
	dockerBlock := ""
	if probeDocker {
		dockerBlock = `echo ==KOVA:DOCKER==; if command -v docker >/dev/null 2>&1; then docker ps -a --format "{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}" 2>&1 || echo __DOCKER_ERR__; else echo __NONE__; fi; `
	}
	linux := `echo ==KOVA:META==; uname -s; uname -r; uname -m; hostname 2>/dev/null || cat /proc/sys/kernel/hostname 2>/dev/null; ` +
		`echo --OS--; grep -m1 ^PRETTY_NAME= /etc/os-release 2>/dev/null; ` +
		`echo --UP--; cat /proc/uptime 2>/dev/null; ` +
		`echo --LOAD--; cat /proc/loadavg 2>/dev/null; ` +
		`echo --CORES--; nproc 2>/dev/null || grep -c ^processor /proc/cpuinfo 2>/dev/null; ` +
		`echo --MODEL--; grep -m1 "model name" /proc/cpuinfo 2>/dev/null; ` +
		`echo ==KOVA:CPU==; head -n 1 /proc/stat 2>/dev/null; ` +
		cpu2 +
		`echo ==KOVA:MEM==; cat /proc/meminfo 2>/dev/null; ` +
		`echo ==KOVA:DISK==; df -P -k 2>/dev/null; ` +
		`echo ==KOVA:NET==; cat /proc/net/dev 2>/dev/null; ` +
		`echo ==KOVA:PROCS==; (ps -eo pid=,pcpu=,pmem=,comm= --sort=-pcpu 2>/dev/null || ps -eo pid=,pcpu=,pmem=,comm= 2>/dev/null | sort -k2 -rn) | head -n 18; ` +
		gpuBlock +
		dockerBlock +
		`echo ==KOVA:END==`

	darwin := `echo ==KOVA:META==; uname -s; uname -r; uname -m; hostname 2>/dev/null; ` +
		`echo --OS--; echo "$(sw_vers -productName 2>/dev/null) $(sw_vers -productVersion 2>/dev/null)"; ` +
		`echo --BOOT--; sysctl -n kern.boottime 2>/dev/null; ` +
		`echo --LOAD--; sysctl -n vm.loadavg 2>/dev/null; ` +
		`echo --CORES--; sysctl -n hw.ncpu 2>/dev/null; ` +
		`echo --MODEL--; sysctl -n machdep.cpu.brand_string 2>/dev/null; ` +
		`echo --MEMSIZE--; sysctl -n hw.memsize 2>/dev/null; ` +
		`echo --SWAP--; sysctl -n vm.swapusage 2>/dev/null; ` +
		`echo ==KOVA:DARWIN_CPU==; top -l 1 -n 0 -s 0 2>/dev/null | grep "CPU usage"; ` +
		`echo ==KOVA:DARWIN_MEM==; vm_stat 2>/dev/null; ` +
		`echo ==KOVA:DISK==; df -P -k 2>/dev/null; ` +
		`echo ==KOVA:DARWIN_NET==; netstat -ibn 2>/dev/null; ` +
		`echo ==KOVA:PROCS==; ps -Ao pid=,pcpu=,pmem=,comm= -r 2>/dev/null | head -n 18; ` +
		dockerBlock +
		`echo ==KOVA:END==`

	return `sh -c 'if [ -r /proc/stat ]; then ` + linux + `; elif [ "$(uname -s)" = "Darwin" ]; then ` + darwin + `; else echo ==KOVA:UNSUPPORTED==; uname -s; fi'`
}

type limitedBuf struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuf) Write(p []byte) (int, error) {
	n := len(p)
	if rem := b.max - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	return n, nil
}

func execSSHCommand(ctx context.Context, client *ssh.Client, cmd string) (string, error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("opening SSH exec session: %w", err)
	}
	defer sess.Close()

	stdout := &limitedBuf{max: sshStatsMaxBytes}
	stderr := &limitedBuf{max: 8 << 10}
	sess.Stdout = stdout
	sess.Stderr = stderr

	if err := sess.Start(cmd); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()

	select {
	case err := <-done:
		out := stdout.buf.String()
		if err != nil && out == "" {
			if msg := strings.TrimSpace(stderr.buf.String()); msg != "" {
				return "", fmt.Errorf("%w: %s", err, msg)
			}
			return "", err
		}
		return out, nil
	case <-ctx.Done():
		_ = sess.Close()
		return "", ctx.Err()
	}
}

// sshStats implements the `ssh.stats` control RPC by running a lightweight
// probe over the SSH pane's existing multiplexed SSH connection.
func (d *Daemon) sshStats(p proto.SSHStatsParams) (proto.SSHStats, error) {
	pn := d.findPane(p.Pane)
	if pn == nil {
		return proto.SSHStats{}, fmt.Errorf("no pane %q", p.Pane)
	}
	pn.mu.Lock()
	if !pn.info.IsSSH() {
		pn.mu.Unlock()
		return proto.SSHStats{}, fmt.Errorf("pane %q is not an SSH pane", p.Pane)
	}
	proc, _ := pn.proc.(*sshProc)
	pn.mu.Unlock()
	if proc == nil {
		return proto.SSHStats{}, errors.New("SSH session is disconnected")
	}

	client, err := proc.sshClient()
	if err != nil {
		return proto.SSHStats{}, err
	}

	proc.statsMu.Lock()
	prev := proc.statsPrev
	proc.statsMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), sshStatsTimeout)
	defer cancel()

	needDelta := prev == nil || !prev.cpu.valid
	probeGPU := prev == nil || !prev.gpuChecked || prev.hasGPU
	probeDocker := prev == nil || !prev.dockerChecked || prev.dockerState == "ok"
	raw, err := execSSHCommand(ctx, client, sshStatsProbeCmd(needDelta, probeGPU, probeDocker))
	if err != nil {
		return proto.SSHStats{}, err
	}

	now := time.Now()
	stats, nextPrev, err := parseSSHStats(raw, prev, now)
	if err != nil {
		return proto.SSHStats{}, err
	}

	proc.statsMu.Lock()
	proc.statsPrev = nextPrev
	proc.statsMu.Unlock()

	return stats, nil
}

func parseSSHStats(raw string, prev *sshStatsPrev, now time.Time) (proto.SSHStats, *sshStatsPrev, error) {
	sections := splitStatsSections(raw)
	if un, ok := sections["UNSUPPORTED"]; ok {
		osName := strings.TrimSpace(un)
		if osName == "" {
			osName = "unknown"
		}
		return proto.SSHStats{}, prev, fmt.Errorf("server monitor is not supported on %s", osName)
	}
	meta, ok := sections["META"]
	if !ok {
		return proto.SSHStats{}, prev, errors.New("unexpected output from remote stats probe")
	}

	st := proto.SSHStats{Timestamp: now.UnixMilli()}
	next := &sshStatsPrev{
		at:      now,
		ifaceRx: map[string]uint64{},
		ifaceTx: map[string]uint64{},
	}

	var unameS, unameR string
	parseMetaSection(meta, &st, &unameS, &unameR, now)

	isDarwin := strings.EqualFold(unameS, "Darwin")
	if isDarwin {
		parseDarwinCPU(sections["DARWIN_CPU"], &st)
		parseDarwinMem(sections["DARWIN_MEM"], &st)
		parseDarwinNet(sections["DARWIN_NET"], &st, next)
	} else {
		cpu1 := parseProcStatCPU(sections["CPU"])
		cpu2 := parseProcStatCPU(sections["CPU2"])
		switch {
		case cpu1.valid && cpu2.valid:
			applyCPUTicksDelta(&st, cpu1, cpu2)
			next.cpu = cpu2
		case cpu1.valid && prev != nil && prev.cpu.valid:
			applyCPUTicksDelta(&st, prev.cpu, cpu1)
			next.cpu = cpu1
		case cpu1.valid:
			next.cpu = cpu1
		}
		parseLinuxMeminfo(sections["MEM"], &st)
		parseLinuxNetDev(sections["NET"], &st, next)
	}

	applyNetRates(&st, prev, next, now)
	st.Disks = parseDFOutput(sections["DISK"])
	st.TopProcs = parseTopProcs(sections["PROCS"])

	if prev != nil {
		next.gpuChecked = prev.gpuChecked
		next.hasGPU = prev.hasGPU
		next.dockerChecked = prev.dockerChecked
		next.dockerState = prev.dockerState
	}
	if rawGPU, ok := sections["GPU"]; ok {
		next.gpuChecked = true
		gpus := parseNvidiaSMI(rawGPU)
		st.GPUs = gpus
		next.hasGPU = len(gpus) > 0
	} else if isDarwin {
		next.gpuChecked = true
		next.hasGPU = false
	}
	if rawDocker, ok := sections["DOCKER"]; ok {
		next.dockerChecked = true
		containers, dstate := parseDockerPS(rawDocker)
		st.Containers = containers
		st.DockerState = dstate
		next.dockerState = dstate
	} else if prev != nil && prev.dockerChecked {
		st.DockerState = prev.dockerState
	}

	return st, next, nil
}

func splitStatsSections(raw string) map[string]string {
	out := map[string]string{}
	var cur string
	var buf strings.Builder
	flush := func() {
		if cur != "" {
			out[cur] = buf.String()
		}
		buf.Reset()
	}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "==KOVA:") && strings.HasSuffix(trim, "==") {
			flush()
			name := strings.TrimSuffix(strings.TrimPrefix(trim, "==KOVA:"), "==")
			if name == "END" {
				cur = ""
				break
			}
			cur = name
			continue
		}
		if cur != "" {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	flush()
	return out
}

func parseMetaSection(raw string, st *proto.SSHStats, unameS, unameR *string, now time.Time) {
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	sub := ""
	var header []string
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "--") && strings.HasSuffix(trim, "--") && len(trim) > 4 {
			sub = strings.TrimSuffix(strings.TrimPrefix(trim, "--"), "--")
			continue
		}
		switch sub {
		case "":
			if trim != "" {
				header = append(header, trim)
			}
		case "OS":
			if trim == "" {
				continue
			}
			if strings.HasPrefix(trim, "PRETTY_NAME=") {
				v := strings.TrimPrefix(trim, "PRETTY_NAME=")
				st.OS = strings.Trim(v, `"'`)
			} else if st.OS == "" {
				st.OS = trim
			}
		case "UP":
			fields := strings.Fields(trim)
			if len(fields) >= 1 {
				if sec, err := strconv.ParseFloat(fields[0], 64); err == nil && sec >= 0 {
					st.UptimeSec = int64(sec)
				}
			}
		case "BOOT":
			// macOS kern.boottime: "{ sec = 1712345678, usec = 0 } ..."
			if i := strings.Index(trim, "sec ="); i >= 0 {
				rest := strings.TrimSpace(trim[i+5:])
				if j := strings.IndexAny(rest, ", }"); j > 0 {
					rest = rest[:j]
				}
				if bootSec, err := strconv.ParseInt(rest, 10, 64); err == nil && bootSec > 0 && now.Unix() > bootSec {
					st.UptimeSec = now.Unix() - bootSec
				}
			}
		case "LOAD":
			cleaned := strings.Trim(trim, "{} ")
			fields := strings.Fields(cleaned)
			if len(fields) >= 3 {
				st.Load1, _ = strconv.ParseFloat(fields[0], 64)
				st.Load5, _ = strconv.ParseFloat(fields[1], 64)
				st.Load15, _ = strconv.ParseFloat(fields[2], 64)
			}
		case "CORES":
			if n, err := strconv.Atoi(trim); err == nil && n > 0 {
				st.CPUCores = n
			}
		case "MODEL":
			if trim == "" {
				continue
			}
			if idx := strings.IndexByte(trim, ':'); idx >= 0 {
				st.CPUModel = strings.TrimSpace(trim[idx+1:])
			} else if st.CPUModel == "" {
				st.CPUModel = trim
			}
		case "MEMSIZE":
			if v, err := strconv.ParseUint(trim, 10, 64); err == nil && v > 0 {
				st.MemTotal = v
			}
		case "SWAP":
			// macOS vm.swapusage: "total = 2048.00M  used = 512.00M  free = 1536.00M  (encrypted)"
			parseDarwinSwap(trim, st)
		}
	}
	if len(header) >= 1 {
		*unameS = header[0]
	}
	if len(header) >= 2 {
		*unameR = header[1]
	}
	if len(header) >= 3 {
		st.Arch = header[2]
	}
	if len(header) >= 4 {
		st.Hostname = header[3]
	}
	if *unameS != "" && *unameR != "" {
		st.Kernel = *unameS + " " + *unameR
	} else if *unameS != "" {
		st.Kernel = *unameS
	}
	if st.OS == "" {
		st.OS = *unameS
	}
}

func parseProcStatCPU(raw string) cpuTicks {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var t cpuTicks
		t.user, _ = strconv.ParseUint(fields[1], 10, 64)
		t.nice, _ = strconv.ParseUint(fields[2], 10, 64)
		t.system, _ = strconv.ParseUint(fields[3], 10, 64)
		t.idle, _ = strconv.ParseUint(fields[4], 10, 64)
		if len(fields) > 5 {
			t.iowait, _ = strconv.ParseUint(fields[5], 10, 64)
		}
		if len(fields) > 6 {
			t.irq, _ = strconv.ParseUint(fields[6], 10, 64)
		}
		if len(fields) > 7 {
			t.softirq, _ = strconv.ParseUint(fields[7], 10, 64)
		}
		if len(fields) > 8 {
			t.steal, _ = strconv.ParseUint(fields[8], 10, 64)
		}
		t.valid = true
		return t
	}
	return cpuTicks{}
}

func applyCPUTicksDelta(st *proto.SSHStats, a, b cpuTicks) {
	ta, tb := a.total(), b.total()
	if tb <= ta {
		return
	}
	dt := float64(tb - ta)
	pct := func(prev, cur uint64) float64 {
		if cur <= prev {
			return 0
		}
		return clampPct(float64(cur-prev) / dt * 100)
	}
	st.CPUPercent = pct(a.nonIdle(), b.nonIdle())
	st.CPUUserPct = pct(a.user+a.nice, b.user+b.nice)
	st.CPUSysPct = pct(a.system+a.irq+a.softirq+a.steal, b.system+b.irq+b.softirq+b.steal)
	st.CPUIOWait = pct(a.iowait, b.iowait)
}

func parseLinuxMeminfo(raw string, st *proto.SSHStats) {
	vals := map[string]uint64{}
	for _, line := range strings.Split(raw, "\n") {
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		fields := strings.Fields(line[idx+1:])
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		// /proc/meminfo reports values in KiB.
		if len(fields) >= 2 && strings.EqualFold(fields[1], "kB") {
			n *= 1024
		}
		vals[key] = n
	}
	total := vals["MemTotal"]
	if total == 0 {
		return
	}
	avail, hasAvail := vals["MemAvailable"]
	buffers := vals["Buffers"]
	cached := vals["Cached"] + vals["SReclaimable"]
	if !hasAvail {
		avail = vals["MemFree"] + buffers + cached
	}
	if avail > total {
		avail = total
	}
	st.MemTotal = total
	st.MemAvail = avail
	st.MemUsed = total - avail
	st.MemCached = buffers + cached

	if swapTotal := vals["SwapTotal"]; swapTotal > 0 {
		swapFree := vals["SwapFree"]
		if swapFree > swapTotal {
			swapFree = swapTotal
		}
		st.SwapTotal = swapTotal
		st.SwapUsed = swapTotal - swapFree
	}
}

func parseLinuxNetDev(raw string, st *proto.SSHStats, next *sshStatsPrev) {
	var totalRx, totalTx uint64
	var ifaces []proto.SSHNetStat
	for _, line := range strings.Split(raw, "\n") {
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "" || name == "lo" || strings.HasPrefix(name, "veth") {
			continue
		}
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 10 {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		totalRx += rx
		totalTx += tx
		next.ifaceRx[name] = rx
		next.ifaceTx[name] = tx
		ifaces = append(ifaces, proto.SSHNetStat{Name: name, RxBytes: rx, TxBytes: tx})
	}
	st.NetRxBytes = totalRx
	st.NetTxBytes = totalTx
	st.NetIfaces = ifaces
	next.netRx = totalRx
	next.netTx = totalTx
}

func parseDarwinCPU(raw string, st *proto.SSHStats) {
	// "CPU usage: 12.34% user, 5.67% sys, 81.99% idle"
	for _, line := range strings.Split(raw, "\n") {
		if !strings.Contains(line, "CPU usage:") {
			continue
		}
		after := strings.TrimSpace(line[strings.Index(line, "CPU usage:")+len("CPU usage:"):])
		for _, part := range strings.Split(after, ",") {
			fields := strings.Fields(strings.TrimSpace(part))
			if len(fields) < 2 {
				continue
			}
			v, err := strconv.ParseFloat(strings.TrimSuffix(fields[0], "%"), 64)
			if err != nil {
				continue
			}
			switch fields[1] {
			case "user":
				st.CPUUserPct = clampPct(v)
			case "sys":
				st.CPUSysPct = clampPct(v)
			case "idle":
				st.CPUPercent = clampPct(100 - v)
			}
		}
		if st.CPUPercent == 0 && (st.CPUUserPct > 0 || st.CPUSysPct > 0) {
			st.CPUPercent = clampPct(st.CPUUserPct + st.CPUSysPct)
		}
		return
	}
}

func parseDarwinMem(raw string, st *proto.SSHStats) {
	var pageSize uint64 = 4096
	pages := map[string]uint64{}
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		if strings.Contains(trim, "page size of") {
			fields := strings.Fields(trim)
			for i, f := range fields {
				if f == "of" && i+1 < len(fields) {
					if ps, err := strconv.ParseUint(fields[i+1], 10, 64); err == nil && ps > 0 {
						pageSize = ps
					}
				}
			}
			continue
		}
		idx := strings.IndexByte(trim, ':')
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(trim[:idx])
		valStr := strings.TrimSuffix(strings.TrimSpace(trim[idx+1:]), ".")
		if n, err := strconv.ParseUint(valStr, 10, 64); err == nil {
			pages[key] = n
		}
	}
	if st.MemTotal == 0 {
		return
	}
	active := pages["Pages active"] * pageSize
	wired := pages["Pages wired down"] * pageSize
	compressed := pages["Pages occupied by compressor"] * pageSize
	used := active + wired + compressed
	if used > st.MemTotal {
		used = st.MemTotal
	}
	st.MemUsed = used
	st.MemAvail = st.MemTotal - used
	st.MemCached = (pages["Pages inactive"] + pages["Pages speculative"]) * pageSize
}

func parseDarwinSwap(line string, st *proto.SSHStats) {
	parseMB := func(tok string) uint64 {
		tok = strings.TrimSpace(tok)
		mult := float64(1)
		switch {
		case strings.HasSuffix(tok, "G"):
			mult = 1024 * 1024 * 1024
			tok = strings.TrimSuffix(tok, "G")
		case strings.HasSuffix(tok, "M"):
			mult = 1024 * 1024
			tok = strings.TrimSuffix(tok, "M")
		case strings.HasSuffix(tok, "K"):
			mult = 1024
			tok = strings.TrimSuffix(tok, "K")
		}
		v, err := strconv.ParseFloat(tok, 64)
		if err != nil || v < 0 {
			return 0
		}
		return uint64(v * mult)
	}
	fields := strings.Fields(line)
	for i := 0; i+2 < len(fields); i++ {
		if fields[i+1] != "=" {
			continue
		}
		switch fields[i] {
		case "total":
			st.SwapTotal = parseMB(fields[i+2])
		case "used":
			st.SwapUsed = parseMB(fields[i+2])
		}
	}
}

func parseDarwinNet(raw string, st *proto.SSHStats, next *sshStatsPrev) {
	seen := map[string]bool{}
	var totalRx, totalTx uint64
	var ifaces []proto.SSHNetStat
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[0] == "Name" {
			continue
		}
		// Only take <Link#...> rows so each interface is counted once.
		if !strings.HasPrefix(fields[2], "<Link#") {
			continue
		}
		name := strings.TrimSuffix(fields[0], "*")
		if name == "" || name == "lo0" || seen[name] {
			continue
		}
		// netstat -ibn: Name Mtu Network Address Ipkts Ierrs Ibytes Opkts Oerrs Obytes [Coll]
		// When Address is absent (utun/lo), Ibytes/Obytes shift left by 1.
		ibIdx, obIdx := 6, 9
		if len(fields) == 10 && !strings.Contains(fields[3], ":") {
			ibIdx, obIdx = 5, 8
		}
		if obIdx >= len(fields) {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[ibIdx], 10, 64)
		tx, err2 := strconv.ParseUint(fields[obIdx], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		seen[name] = true
		totalRx += rx
		totalTx += tx
		next.ifaceRx[name] = rx
		next.ifaceTx[name] = tx
		ifaces = append(ifaces, proto.SSHNetStat{Name: name, RxBytes: rx, TxBytes: tx})
	}
	st.NetRxBytes = totalRx
	st.NetTxBytes = totalTx
	st.NetIfaces = ifaces
	next.netRx = totalRx
	next.netTx = totalTx
}

func applyNetRates(st *proto.SSHStats, prev, next *sshStatsPrev, now time.Time) {
	if prev == nil || prev.at.IsZero() {
		return
	}
	dt := now.Sub(prev.at).Seconds()
	if dt < 0.2 {
		return
	}
	if next.netRx >= prev.netRx {
		st.NetRxRate = float64(next.netRx-prev.netRx) / dt
	}
	if next.netTx >= prev.netTx {
		st.NetTxRate = float64(next.netTx-prev.netTx) / dt
	}
	for i := range st.NetIfaces {
		n := st.NetIfaces[i].Name
		if prx, ok := prev.ifaceRx[n]; ok && st.NetIfaces[i].RxBytes >= prx {
			st.NetIfaces[i].RxRate = float64(st.NetIfaces[i].RxBytes-prx) / dt
		}
		if ptx, ok := prev.ifaceTx[n]; ok && st.NetIfaces[i].TxBytes >= ptx {
			st.NetIfaces[i].TxRate = float64(st.NetIfaces[i].TxBytes-ptx) / dt
		}
	}
}

func parseDFOutput(raw string) []proto.SSHDiskStat {
	byFS := map[string]proto.SSHDiskStat{}
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[0] == "Filesystem" {
			continue
		}
		fsName := fields[0]
		mount := strings.Join(fields[5:], " ")
		if skipDisk(fsName, mount) {
			continue
		}
		totalK, err1 := strconv.ParseUint(fields[1], 10, 64)
		usedK, err2 := strconv.ParseUint(fields[2], 10, 64)
		availK, err3 := strconv.ParseUint(fields[3], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || totalK == 0 {
			continue
		}
		pct := float64(usedK) / float64(totalK) * 100
		if pStr := strings.TrimSuffix(fields[4], "%"); pStr != "" {
			if parsed, err := strconv.ParseFloat(pStr, 64); err == nil {
				pct = parsed
			}
		}
		d := proto.SSHDiskStat{
			Mount:      mount,
			Filesystem: fsName,
			Total:      totalK * 1024,
			Used:       usedK * 1024,
			Avail:      availK * 1024,
			UsedPct:    clampPct(pct),
		}
		if existing, ok := byFS[fsName]; !ok || len(mount) < len(existing.Mount) {
			byFS[fsName] = d
		}
	}
	out := make([]proto.SSHDiskStat, 0, len(byFS))
	for _, d := range byFS {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b proto.SSHDiskStat) int {
		if a.Mount == "/" && b.Mount != "/" {
			return -1
		}
		if b.Mount == "/" && a.Mount != "/" {
			return 1
		}
		return strings.Compare(a.Mount, b.Mount)
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func skipDisk(fsName, mount string) bool {
	if mount == "" {
		return true
	}
	lowFS := strings.ToLower(fsName)
	for _, prefix := range []string{
		"tmpfs", "devtmpfs", "udev", "overlay", "squashfs", "proc", "sysfs",
		"cgroup", "efivarfs", "devfs", "map", "none", "shm", "nsfs", "tracefs",
		"fuse.portal", "fuse.gvfsd", "portal",
	} {
		if lowFS == prefix || strings.HasPrefix(lowFS, prefix) {
			return true
		}
	}
	if strings.HasPrefix(lowFS, "/dev/loop") {
		return true
	}
	for _, mp := range []string{
		"/dev", "/proc", "/sys", "/run", "/snap", "/boot/efi",
		"/var/lib/docker", "/var/lib/containerd",
		"/System/Volumes/VM", "/System/Volumes/Preboot", "/System/Volumes/Update",
		"/System/Volumes/Hardware", "/System/Volumes/xarts", "/System/Volumes/iSCPreboot",
		"/System/Volumes/Recovery", "/private/var/vm",
	} {
		if mount == mp || strings.HasPrefix(mount, mp+"/") {
			return true
		}
	}
	return false
}

func parseTopProcs(raw string) []proto.SSHProcStat {
	var out []proto.SSHProcStat
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		cpu, err2 := strconv.ParseFloat(fields[1], 64)
		mem, err3 := strconv.ParseFloat(fields[2], 64)
		if err1 != nil || err2 != nil || err3 != nil || pid <= 0 {
			continue
		}
		name := strings.Join(fields[3:], " ")
		if strings.Contains(name, "/") {
			name = path.Base(name)
		}
		// Skip our own transient stats probe commands.
		if name == "ps" || name == "head" || name == "sort" {
			continue
		}
		out = append(out, proto.SSHProcStat{
			PID:  pid,
			Name: name,
			CPU:  math.Max(0, cpu),
			Mem:  math.Max(0, mem),
		})
		if len(out) >= 15 {
			break
		}
	}
	return out
}

func parseNvidiaSMI(raw string) []proto.SSHGPUStat {
	var out []proto.SSHGPUStat
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || trim == "__NONE__" {
			continue
		}
		parts := strings.Split(trim, ",")
		if len(parts) < 6 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		util, _ := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
		memUsed, _ := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
		memTotal, _ := strconv.ParseFloat(strings.TrimSpace(parts[4]), 64)
		temp, _ := strconv.ParseFloat(strings.TrimSpace(parts[5]), 64)
		out = append(out, proto.SSHGPUStat{
			Index:      idx,
			Name:       strings.TrimSpace(parts[1]),
			UtilPct:    clampPct(util),
			MemUsedMB:  math.Max(0, memUsed),
			MemTotalMB: math.Max(0, memTotal),
			TempC:      math.Max(0, temp),
		})
	}
	return out
}

func parseDockerPS(raw string) ([]proto.SSHContainerStat, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "__NONE__" {
		return nil, "missing"
	}
	if trimmed == "" {
		return nil, "ok"
	}
	low := strings.ToLower(trimmed)
	if strings.Contains(low, "permission denied") || strings.Contains(low, "got permission denied") {
		return nil, "denied"
	}
	if strings.Contains(trimmed, "__DOCKER_ERR__") && !strings.Contains(trimmed, "|") {
		if strings.Contains(low, "cannot connect to the docker daemon") || strings.Contains(low, "daemon running") {
			return nil, "missing"
		}
		return nil, "denied"
	}
	var out []proto.SSHContainerStat
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "__DOCKER_ERR__" || line == "__NONE__" {
			continue
		}
		parts := strings.SplitN(line, "|", 6)
		if len(parts) < 5 {
			continue
		}
		c := proto.SSHContainerStat{
			ID:     strings.TrimSpace(parts[0]),
			Name:   strings.TrimSpace(parts[1]),
			Image:  strings.TrimSpace(parts[2]),
			State:  strings.ToLower(strings.TrimSpace(parts[3])),
			Status: strings.TrimSpace(parts[4]),
		}
		if len(parts) >= 6 {
			c.Ports = strings.TrimSpace(parts[5])
		}
		if c.ID != "" {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b proto.SSHContainerStat) int {
		ar := a.State == "running"
		br := b.State == "running"
		if ar != br {
			if ar {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, "ok"
}

// sshProcKill sends SIGTERM (or SIGKILL when Force is true) to PID on the
// SSH pane's host.
func (d *Daemon) sshProcKill(p proto.SSHProcKillParams) error {
	if p.PID <= 1 {
		return fmt.Errorf("refusing to kill invalid PID %d", p.PID)
	}
	client, err := d.sshPaneClient(p.Pane)
	if err != nil {
		return err
	}
	sig := "-TERM"
	if p.Force {
		sig = "-KILL"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = execSSHCommand(ctx, client, fmt.Sprintf("kill %s %d", sig, p.PID))
	return err
}

// sshDockerAction starts, stops, or restarts a Docker container on the SSH pane's host.
func (d *Daemon) sshDockerAction(p proto.SSHDockerActionParams) error {
	action := strings.ToLower(strings.TrimSpace(p.Action))
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unsupported docker action %q", p.Action)
	}
	container := strings.TrimSpace(p.Container)
	if !validDockerRef(container) {
		return fmt.Errorf("invalid container reference %q", p.Container)
	}
	client, err := d.sshPaneClient(p.Pane)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = execSSHCommand(ctx, client, fmt.Sprintf("docker %s %s", action, container))
	return err
}

func validDockerRef(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i > 0 {
			ok = ok || r == '_' || r == '.' || r == '-'
		}
		if !ok {
			return false
		}
	}
	return true
}

func (d *Daemon) sshPaneClient(paneID string) (*ssh.Client, error) {
	pn := d.findPane(paneID)
	if pn == nil {
		return nil, fmt.Errorf("no pane %q", paneID)
	}
	pn.mu.Lock()
	if !pn.info.IsSSH() {
		pn.mu.Unlock()
		return nil, fmt.Errorf("pane %q is not an SSH pane", paneID)
	}
	proc, _ := pn.proc.(*sshProc)
	pn.mu.Unlock()
	if proc == nil {
		return nil, errors.New("SSH session is disconnected")
	}
	return proc.sshClient()
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*10) / 10
}
