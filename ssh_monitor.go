package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kero/internal/proto"

	"kero/locales"
)

const (
	monitorPollInterval = 3 * time.Second
	monitorHistoryMax   = 30
)

// monitorState holds live remote server metrics state for SSH panes in the
// right sidebar's Monitor tab.
type monitorState struct {
	panes map[string]*sshMonitorPane
}

type sshMonitorPane struct {
	stats      *proto.SSHStats
	err        string
	busy       bool
	paused     bool
	fetched    time.Time
	scroll     ui.ScrollState
	cpuHist    []float32
	rxHist     []float32
	txHist     []float32
	procSort   string // "cpu" (default), "mem", "pid"
	dockerBusy map[string]bool
}

func (a *App) monitorPaneState(paneID string) *sshMonitorPane {
	if a.side.monitor.panes == nil {
		a.side.monitor.panes = map[string]*sshMonitorPane{}
	}
	if len(a.side.monitor.panes) > 32 {
		for id := range a.side.monitor.panes {
			if id != paneID && a.paneByID(id) == nil {
				delete(a.side.monitor.panes, id)
			}
		}
	}
	mp := a.side.monitor.panes[paneID]
	if mp == nil {
		mp = &sshMonitorPane{}
		a.side.monitor.panes[paneID] = mp
	}
	return mp
}

// fetchSSHStats collects one remote host metrics snapshot over the SSH pane's
// multiplexed connection on a background goroutine.
func (a *App) fetchSSHStats(h *host, paneID string) {
	if h == nil || h.cl == nil || paneID == "" {
		return
	}
	mp := a.monitorPaneState(paneID)
	if mp.busy {
		return
	}
	mp.busy = true
	cl := h.cl
	go func() {
		var st proto.SSHStats
		err := cl.Call("ssh.stats", proto.SSHStatsParams{Pane: paneID}, &st)
		a.update(func() {
			cur := a.side.monitor.panes[paneID]
			if cur == nil {
				return
			}
			cur.busy = false
			cur.fetched = time.Now()
			if p := a.paneByID(paneID); p == nil || !p.IsSSH() || p.SSH.State != "connected" {
				return
			}
			if err != nil {
				cur.err = err.Error()
				return
			}
			cur.err = ""
			cp := st
			cur.stats = &cp
			cur.cpuHist = appendMetricSample(cur.cpuHist, float32(st.CPUPercent))
			cur.rxHist = appendMetricSample(cur.rxHist, float32(st.NetRxRate))
			cur.txHist = appendMetricSample(cur.txHist, float32(st.NetTxRate))
		})
	}()
}

func appendMetricSample(hist []float32, v float32) []float32 {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 0 {
		v = 0
	}
	hist = append(hist, v)
	if len(hist) > monitorHistoryMax {
		hist = slices.Clone(hist[len(hist)-monitorHistoryMax:])
	}
	return hist
}

// monitorSide draws the right sidebar's Monitor tab for an active SSH pane.
func (a *App) monitorSide(c *ui.Context, pal *palette, s *proto.Session) {
	if s == nil {
		return
	}
	p := s.PaneByID(a.focusOf(s))
	if p == nil || !p.IsSSH() {
		return
	}
	if p.SSH.State != "connected" {
		if p.SSH.State == "connecting" {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Spinner(c)
				ui.Text(c, locales.SshConnecting()).FontSize(12.5).TextColor(pal.textMuted)
			})
			return
		}
		ui.Column(c).Grow(1).Center().Padding(20).Gap(10).Children(func() {
			ui.Text(c, locales.SftpDisconnected()).FontSize(13.5).FontWeight(600).TextColor(pal.text)
			ui.Text(c, locales.SshMonitorDisconnectedDetail()).FontSize(12.5).TextColor(pal.textMuted).TextAlign(ui.Center).LineHeight(1.4)
			if button(c, "mon-reconnect-"+p.ID, locales.SshReconnect(), "", true, pal) {
				a.reconnectSSHPane(p.ID, nil)
			}
		})
		return
	}

	h := a.hostOf(p.ID)
	mp := a.monitorPaneState(p.ID)
	paneID := p.ID

	if !mp.paused && h != nil && h.cl != nil {
		if !mp.busy && (mp.fetched.IsZero() || time.Since(mp.fetched) >= monitorPollInterval) {
			a.fetchSSHStats(h, paneID)
		}
		wait := monitorPollInterval
		if !mp.fetched.IsZero() {
			if rem := monitorPollInterval - time.Since(mp.fetched); rem > 0 {
				wait = rem
			} else {
				wait = 250 * time.Millisecond
			}
		}
		c.After(wait)
	}

	// Compact status & controls bar.
	ui.Row(c.Key("mon-bar-"+paneID)).Height(28).Shrink(0).Padding(0, 10, 4, 14).Gap(6).AlignItems(ui.Center).Children(func() {
		dotCol := metricColor("green", pal)
		statusText := fmt.Sprintf("%s · %ds", locales.SshMonitorLive(), int(monitorPollInterval/time.Second))
		switch {
		case mp.paused:
			dotCol = pal.textFaint
			statusText = locales.SshMonitorPaused()
		case mp.err != "":
			dotCol = pal.danger
		}
		ui.Box(c.Key("dot")).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
		ui.Text(c, statusText).FontSize(11.5).TextColor(pal.textMuted).SingleLine()
		if mp.busy && mp.stats != nil {
			ui.Spinner(c).Size(10, 10)
		}
		ui.Spacer(c)
		if mp.paused {
			iconButton(c, "mon-resume", playIcon, locales.SshMonitorResume(), pal, func() {
				mp.paused = false
				mp.fetched = time.Time{}
				a.fetchSSHStats(h, paneID)
			})
		} else {
			iconButton(c, "mon-pause", pauseIcon, locales.SshMonitorPause(), pal, func() {
				mp.paused = true
			})
		}
		iconButton(c, "mon-refresh", reloadIcon, locales.SshMonitorRefresh(), pal, func() {
			mp.fetched = time.Time{}
			a.fetchSSHStats(h, paneID)
		})
	})

	if mp.stats == nil {
		if mp.err != "" {
			ui.Column(c).Grow(1).Center().Padding(20).Gap(10).Children(func() {
				ui.Text(c, mp.err).FontSize(12).TextColor(pal.danger).TextAlign(ui.Center).LineHeight(1.4)
				if button(c, "mon-retry-"+paneID, locales.SshMonitorRetry(), "", false, pal) {
					mp.err = ""
					mp.fetched = time.Time{}
					a.fetchSSHStats(h, paneID)
				}
			})
			return
		}
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			ui.Spinner(c)
			ui.Text(c, locales.SshMonitorLoading()).FontSize(12.5).TextColor(pal.textMuted)
		})
		return
	}

	st := mp.stats
	ui.Scroll(c.Key("mon-scroll-"+paneID)).Grow(1).MinHeight(0).TrackScroll(&mp.scroll).Children(func() {
		ui.Column(c).Padding(2, 10, 14, 10).Gap(8).AlignItems(ui.Stretch).Children(func() {
			if mp.err != "" {
				monitorCard(c, "mon-err", pal, func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, mp.err).FontSize(11.5).TextColor(pal.danger).Grow(1).MinWidth(0).LineHeight(1.35)
						if fieldButton(c, "mon-err-retry", locales.SshMonitorRetry(), false, pal) {
							mp.err = ""
							mp.fetched = time.Time{}
							a.fetchSSHStats(h, paneID)
						}
					})
				})
			}

			a.monitorHostCard(c, pal, p, st)
			a.monitorCPUCard(c, pal, st, mp.cpuHist)
			if len(st.GPUs) > 0 {
				a.monitorGPUCard(c, pal, st)
			}
			a.monitorMemoryCard(c, pal, st)
			a.monitorNetworkCard(c, pal, st, mp.rxHist, mp.txHist)
			if len(st.Disks) > 0 {
				a.monitorDiskCard(c, pal, st)
			}
			if len(st.Containers) > 0 || st.DockerState == "denied" {
				a.monitorDockerCard(c, pal, h, paneID, mp, st)
			}
			if len(st.TopProcs) > 0 {
				a.monitorProcsCard(c, pal, h, paneID, mp, st)
			}
		})
	})
}

func monitorCard(c *ui.Context, key string, pal *palette, body func()) {
	border := pal.cardBorder
	if pal.dark {
		border = pal.edge
	}
	ui.Column(c.Key(key)).Padding(10, 12).Gap(7).Radius(10).Background(pal.card).Border(1, border).Children(body)
}

func (a *App) monitorHostCard(c *ui.Context, pal *palette, p *proto.Pane, st *proto.SSHStats) {
	monitorCard(c, "card-host", pal, func() {
		hostName := st.Hostname
		if hostName == "" && p.SSH != nil {
			hostName = p.SSH.Name
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, hostName).FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(hostName)
			if st.Arch != "" {
				ui.Row(c.Key("arch")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).Background(pal.chip).Children(func() {
					ui.Text(c, st.Arch).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine()
				})
			}
		})

		osLine := st.OS
		if k := shortKernel(st.Kernel); k != "" {
			if osLine != "" && !strings.Contains(osLine, k) {
				osLine += " · " + k
			} else if osLine == "" {
				osLine = k
			}
		}
		if osLine != "" {
			osTip := fullOSTooltip(st.OS, st.Kernel)
			ui.Text(c, osLine).FontSize(11.5).TextColor(pal.textMuted).SingleLine().Ellipsis("…").Tooltip(osTip)
		}

		ui.Box(c).Height(1).FillWidth().Background(pal.divider)

		uptimeText := formatUptime(st.UptimeSec)
		loadText := fmt.Sprintf("%.2f %.2f %.2f", st.Load1, st.Load5, st.Load15)
		loadTip := loadTooltip(st)
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(0.9).MinWidth(0).Gap(2).Tooltip(uptimeText).Children(func() {
				ui.Text(c, locales.SshMonitorUptime()).FontSize(10.5).TextColor(pal.textFaint).SingleLine()
				ui.Text(c, uptimeText).Font("monospace").FontSize(11.5).TextColor(pal.text).SingleLine().Ellipsis("…")
			})
			ui.Column(c).Grow(1.3).MinWidth(0).Gap(2).Tooltip(loadTip).Children(func() {
				ui.Text(c, locales.SshMonitorLoad()).FontSize(10.5).TextColor(pal.textFaint).SingleLine()
				ui.Text(c, loadText).Font("monospace").FontSize(11.5).TextColor(pal.text).SingleLine().Ellipsis("…")
			})
		})
	})
}

func (a *App) monitorCPUCard(c *ui.Context, pal *palette, st *proto.SSHStats, hist []float32) {
	col := usageColor(st.CPUPercent, pal)
	monitorCard(c, "card-cpu", pal, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.SshMonitorCpu()).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
			if st.CPUCores > 0 {
				coresChip := ui.Row(c.Key("cores")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).Background(pal.chip)
				if st.CPUModel != "" {
					coresChip.Tooltip(st.CPUModel)
				}
				coresChip.Children(func() {
					ui.Text(c, locales.SshMonitorCores(st.CPUCores)).FontSize(10.5).TextColor(pal.textMuted).SingleLine()
				})
			}
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%.1f%%", st.CPUPercent)).Font("monospace").FontSize(14).FontWeight(600).TextColor(col).SingleLine()
		})

		sparkline(c, "cpu-spark", 42, slices.Clone(hist), 100, col, pal)

		var parts []string
		parts = append(parts, fmt.Sprintf("%s %.1f%%", locales.SshMonitorUser(), st.CPUUserPct))
		parts = append(parts, fmt.Sprintf("%s %.1f%%", locales.SshMonitorSys(), st.CPUSysPct))
		if st.CPUIOWait > 0 {
			parts = append(parts, fmt.Sprintf("%s %.1f%%", locales.SshMonitorIowait(), st.CPUIOWait))
		}
		cpuDetail := strings.Join(parts, " · ")
		ui.Text(c, cpuDetail).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine().Ellipsis("…").Tooltip(cpuDetail)
	})
}

func (a *App) monitorMemoryCard(c *ui.Context, pal *palette, st *proto.SSHStats) {
	var pct float64
	if st.MemTotal > 0 {
		pct = float64(st.MemUsed) / float64(st.MemTotal) * 100
	}
	col := usageColor(pct, pal)
	monitorCard(c, "card-mem", pal, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.SshMonitorMemory()).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%.1f%%", pct)).Font("monospace").FontSize(13).FontWeight(600).TextColor(col).SingleLine()
		})

		progressBar(c, "mem-bar", 6, pct, col, pal)

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, formatPairIEC(st.MemUsed, st.MemTotal)).Font("monospace").FontSize(11.5).TextColor(pal.text).SingleLine()
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%s %s", locales.SshMonitorAvail(), formatBytesIEC(st.MemAvail))).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine()
		})

		if st.MemCached > 0 {
			ui.Text(c, fmt.Sprintf("%s %s", locales.SshMonitorCache(), formatBytesIEC(st.MemCached))).Font("monospace").FontSize(10.5).TextColor(pal.textFaint).SingleLine()
		}

		if st.SwapTotal > 0 {
			swapPct := float64(st.SwapUsed) / float64(st.SwapTotal) * 100
			swapCol := usageColor(swapPct, pal)
			ui.Box(c).Height(1).FillWidth().Background(pal.divider)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.SshMonitorSwap()).FontSize(11).TextColor(pal.textMuted).SingleLine()
				ui.Spacer(c)
				ui.Text(c, formatPairIEC(st.SwapUsed, st.SwapTotal)).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine()
			})
			progressBar(c, "swap-bar", 4, swapPct, swapCol, pal)
		}
	})
}

func (a *App) monitorNetworkCard(c *ui.Context, pal *palette, st *proto.SSHStats, rxHist, txHist []float32) {
	rxCol := metricColor("teal", pal)
	txCol := pal.accent
	monitorCard(c, "card-net", pal, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.SshMonitorNetwork()).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
			ui.Spacer(c)
			ui.Text(c, "↓ "+formatRate(st.NetRxRate)).Font("monospace").FontSize(11).FontWeight(500).TextColor(rxCol).SingleLine()
			ui.Text(c, "↑ "+formatRate(st.NetTxRate)).Font("monospace").FontSize(11).FontWeight(500).TextColor(txCol).SingleLine()
		})

		dualSparkline(c, "net-spark", 34, slices.Clone(rxHist), slices.Clone(txHist), rxCol, txCol, pal)

		netTotal := fmt.Sprintf("%s ↓ %s · ↑ %s", locales.SshMonitorTotal(), formatBytesIEC(st.NetRxBytes), formatBytesIEC(st.NetTxBytes))
		ui.Text(c, netTotal).Font("monospace").FontSize(10.5).TextColor(pal.textFaint).SingleLine().Ellipsis("…").Tooltip(netTooltip(netTotal, st.NetIfaces))
	})
}

func (a *App) monitorDiskCard(c *ui.Context, pal *palette, st *proto.SSHStats) {
	monitorCard(c, "card-disk", pal, func() {
		ui.Text(c, locales.SshMonitorDisk()).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
		for i, d := range st.Disks {
			col := usageColor(d.UsedPct, pal)
			ui.Column(c.Key(fmt.Sprintf("disk-%d-%s", i, d.Mount))).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, d.Mount).Font("monospace").FontSize(11.5).FontWeight(500).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(d.Filesystem + " → " + d.Mount)
					ui.Text(c, formatPairIEC(d.Used, d.Total)).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine().Shrink(0)
					ui.Text(c, fmt.Sprintf("%.0f%%", d.UsedPct)).Font("monospace").FontSize(10.5).FontWeight(600).TextColor(col).SingleLine().Shrink(0)
				})
				progressBar(c, fmt.Sprintf("disk-bar-%d", i), 4.5, d.UsedPct, col, pal)
			})
		}
	})
}

func (a *App) monitorGPUCard(c *ui.Context, pal *palette, st *proto.SSHStats) {
	monitorCard(c, "card-gpu", pal, func() {
		ui.Text(c, locales.SshMonitorGpu()).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
		for i, g := range st.GPUs {
			col := usageColor(g.UtilPct, pal)
			ui.Column(c.Key(fmt.Sprintf("gpu-%d", i))).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					label := fmt.Sprintf("#%d %s", g.Index, g.Name)
					ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(label)
					if g.TempC > 0 {
						ui.Text(c, fmt.Sprintf("%.0f°C", g.TempC)).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine().Shrink(0)
					}
					ui.Text(c, fmt.Sprintf("%.0f%%", g.UtilPct)).Font("monospace").FontSize(11).FontWeight(600).TextColor(col).SingleLine().Shrink(0)
				})
				progressBar(c, fmt.Sprintf("gpu-bar-%d", i), 4.5, g.UtilPct, col, pal)
				if g.MemTotalMB > 0 {
					vram := fmt.Sprintf("VRAM %.0f / %.0f MiB", g.MemUsedMB, g.MemTotalMB)
					ui.Text(c, vram).Font("monospace").FontSize(10).TextColor(pal.textFaint).SingleLine()
				}
			})
		}
	})
}

func (a *App) monitorDockerCard(c *ui.Context, pal *palette, h *host, paneID string, mp *sshMonitorPane, st *proto.SSHStats) {
	monitorCard(c, "card-docker", pal, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.SshMonitorDocker()).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
			if len(st.Containers) > 0 {
				running := 0
				for _, ct := range st.Containers {
					if ct.State == "running" {
						running++
					}
				}
				ui.Row(c.Key("dk-cnt")).Height(17).Padding(0, 6).Radius(5).AlignItems(ui.Center).Background(pal.chip).Children(func() {
					ui.Text(c, fmt.Sprintf("%d/%d", running, len(st.Containers))).Font("monospace").FontSize(10).TextColor(pal.textMuted).SingleLine()
				})
			}
		})
		if st.DockerState == "denied" && len(st.Containers) == 0 {
			ui.Text(c, locales.SshMonitorDockerDenied()).FontSize(11).TextColor(pal.textMuted).LineHeight(1.35)
			return
		}
		for _, ct := range st.Containers {
			cid, cname, running := ct.ID, ct.Name, ct.State == "running"
			busy := mp.dockerBusy != nil && mp.dockerBusy[cid]
			dotCol := pal.textFaint
			if running {
				dotCol = metricColor("green", pal)
			}
			ui.Row(c.Key("dk-"+cid)).Gap(6).AlignItems(ui.Center).Padding(2, 0).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Tooltip(fmt.Sprintf("%s\n%s\n%s", cname, ct.Image, ct.Status)).Children(func() {
					ui.Text(c, cname).Font("monospace").FontSize(11).FontWeight(500).TextColor(pal.text).SingleLine().Ellipsis("…")
					sub := ct.Status
					if sub == "" {
						sub = ct.Image
					}
					ui.Text(c, sub).FontSize(10).TextColor(pal.textFaint).SingleLine().Ellipsis("…")
				})
				if busy {
					ui.Spinner(c).Size(11, 11)
				} else if running {
					iconButton(c, "dk-restart-"+cid, reloadIcon, locales.SshMonitorDockerRestart(), pal, func() {
						a.runDockerAction(h, paneID, cid, cname, "restart")
					})
					iconButton(c, "dk-stop-"+cid, stopIcon, locales.SshMonitorDockerStop(), pal, func() {
						a.runDockerAction(h, paneID, cid, cname, "stop")
					})
				} else {
					iconButton(c, "dk-start-"+cid, playIcon, locales.SshMonitorDockerStart(), pal, func() {
						a.runDockerAction(h, paneID, cid, cname, "start")
					})
				}
			})
		}
	})
}

func (a *App) runDockerAction(h *host, paneID, containerID, containerName, action string) {
	if h == nil || h.cl == nil {
		return
	}
	mp := a.monitorPaneState(paneID)
	if mp.dockerBusy == nil {
		mp.dockerBusy = map[string]bool{}
	}
	mp.dockerBusy[containerID] = true
	cl := h.cl
	go func() {
		err := cl.Call("ssh.docker.action", proto.SSHDockerActionParams{
			Pane:      paneID,
			Container: containerID,
			Action:    action,
		}, nil)
		a.update(func() {
			if cur := a.side.monitor.panes[paneID]; cur != nil {
				delete(cur.dockerBusy, containerID)
				cur.fetched = time.Time{}
			}
			if err != nil {
				a.toast(locales.SshMonitorDockerFailed(action, err.Error()))
				return
			}
			a.toast(locales.SshMonitorDockerDone(containerName, action))
			a.fetchSSHStats(h, paneID)
		})
	}()
}

func (a *App) monitorProcsCard(c *ui.Context, pal *palette, h *host, paneID string, mp *sshMonitorPane, st *proto.SSHStats) {
	sortBy := mp.procSort
	if sortBy == "" {
		sortBy = "cpu"
	}
	procs := slices.Clone(st.TopProcs)
	slices.SortStableFunc(procs, func(x, y proto.SSHProcStat) int {
		switch sortBy {
		case "mem":
			if x.Mem != y.Mem {
				if x.Mem > y.Mem {
					return -1
				}
				return 1
			}
		case "pid":
			return x.PID - y.PID
		default:
			if x.CPU != y.CPU {
				if x.CPU > y.CPU {
					return -1
				}
				return 1
			}
		}
		return x.PID - y.PID
	})
	if len(procs) > 10 {
		procs = procs[:10]
	}

	sortHdr := func(key, label string, w float32, align ui.Align) {
		active := sortBy == key
		b := ui.ButtonBase(c.Key("sort-"+key)).Height(18).Radius(4).AlignItems(ui.Center)
		if w > 0 {
			b.Width(w)
		} else {
			b.Padding(0, 4)
		}
		col := pal.textFaint
		if active {
			col = pal.accent
		} else if b.Hovered() {
			col = pal.textMuted
		}
		b.Children(func() {
			lbl := label
			if active {
				lbl += "▾"
			}
			t := ui.Text(c, lbl).Font("monospace").FontSize(10).TextColor(col).SingleLine()
			if w > 0 {
				t.FillWidth().TextAlign(align)
			}
		})
		if b.Clicked() {
			mp.procSort = key
		}
	}

	monitorCard(c, "card-procs", pal, func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.SshMonitorProcesses()).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
			ui.Spacer(c)
			sortHdr("pid", "PID", 40, ui.End)
			sortHdr("cpu", "CPU", 44, ui.End)
			sortHdr("mem", "MEM", 42, ui.End)
		})
		for i, pr := range procs {
			procItem := pr
			row := ui.Row(c.Key(fmt.Sprintf("proc-%d-%d", i, pr.PID))).Height(22).Padding(0, 3).Radius(5).Gap(4).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(pal.rowHover)
			}
			row.ContextMenu(func(m *ui.Menu) {
				if m.Item(locales.SshMonitorKill()).Chosen() {
					a.askKillRemoteProc(h, paneID, procItem, false)
				}
				if m.Item(locales.SshMonitorForceKill()).Chosen() {
					a.askKillRemoteProc(h, paneID, procItem, true)
				}
			})
			row.Children(func() {
				ui.Text(c, pr.Name).Font("monospace").FontSize(11).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(fmt.Sprintf("%s (PID %d)", pr.Name, pr.PID))
				ui.Text(c, fmt.Sprintf("%d", pr.PID)).Font("monospace").FontSize(10).TextColor(pal.textFaint).Width(40).TextAlign(ui.End).SingleLine()
				ui.Text(c, fmt.Sprintf("%.1f%%", pr.CPU)).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).Width(44).TextAlign(ui.End).SingleLine()
				ui.Text(c, fmt.Sprintf("%.1f%%", pr.Mem)).Font("monospace").FontSize(10.5).TextColor(pal.textFaint).Width(42).TextAlign(ui.End).SingleLine()
			})
		}
	})
}

func (a *App) askKillRemoteProc(h *host, paneID string, pr proto.SSHProcStat, force bool) {
	sig := "SIGTERM"
	action := locales.SshMonitorKill()
	if force {
		sig = "SIGKILL"
		action = locales.SshMonitorForceKill()
	}
	a.confirm = &confirmation{
		open:    true,
		title:   locales.SshMonitorKillTitle(pr.PID, pr.Name),
		detail:  locales.SshMonitorKillDetail(sig),
		action:  action,
		destroy: true,
		run: func() {
			if h == nil || h.cl == nil {
				return
			}
			cl := h.cl
			go func() {
				err := cl.Call("ssh.proc.kill", proto.SSHProcKillParams{
					Pane:  paneID,
					PID:   pr.PID,
					Force: force,
				}, nil)
				a.update(func() {
					if err != nil {
						a.toast(locales.SshMonitorKillFailed(pr.PID, err.Error()))
						return
					}
					a.toast(locales.SshMonitorKillDone(pr.PID, sig))
					if cur := a.side.monitor.panes[paneID]; cur != nil {
						cur.fetched = time.Time{}
					}
					a.fetchSSHStats(h, paneID)
				})
			}()
		},
	}
}

func progressBar(c *ui.Context, key string, height float32, pct float64, col ui.Color, pal *palette) {
	ratio := float32(min(max(pct/100, 0), 1))
	track := pal.text.Alpha(0.08)
	ui.Box(c.Key(key)).Height(height).FillWidth().Draw(func(p *ui.Painter, r ui.Rect) {
		rad := height / 2
		p.Fill(r, track, rad)
		if w := r.W * ratio; w > 0.5 {
			if w < height {
				w = min(height, r.W)
			}
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, col, rad)
		}
	})
}

func sparkline(c *ui.Context, key string, height float32, samples []float32, maxVal float32, col ui.Color, pal *palette) {
	bg := pal.text.Alpha(0.03)
	grid := pal.text.Alpha(0.06)
	ui.Box(c.Key(key)).Height(height).FillWidth().Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, bg, 6)
		p.Clip(r, 6, func() {
			midY := r.Y + r.H*0.5
			p.Line(r.X, midY, r.X+r.W, midY, 1, grid)
			if len(samples) == 0 {
				return
			}
			drawSparkSeries(p, r, samples, maxVal, col, true)
		})
	})
}

func dualSparkline(c *ui.Context, key string, height float32, rx, tx []float32, rxCol, txCol ui.Color, pal *palette) {
	bg := pal.text.Alpha(0.03)
	grid := pal.text.Alpha(0.06)
	maxVal := float32(1024) // 1 KiB/s floor so idle links stay flat at bottom
	for _, v := range rx {
		if v > maxVal {
			maxVal = v
		}
	}
	for _, v := range tx {
		if v > maxVal {
			maxVal = v
		}
	}
	maxVal *= 1.15
	ui.Box(c.Key(key)).Height(height).FillWidth().Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, bg, 6)
		p.Clip(r, 6, func() {
			midY := r.Y + r.H*0.5
			p.Line(r.X, midY, r.X+r.W, midY, 1, grid)
			if len(tx) > 0 {
				drawSparkSeries(p, r, tx, maxVal, txCol, false)
			}
			if len(rx) > 0 {
				drawSparkSeries(p, r, rx, maxVal, rxCol, true)
			}
		})
	})
}

func drawSparkSeries(p *ui.Painter, r ui.Rect, samples []float32, maxVal float32, col ui.Color, fill bool) {
	if len(samples) == 0 || maxVal <= 0 || r.W <= 2 || r.H <= 2 {
		return
	}
	const padY float32 = 3
	usableH := max(r.H-padY*2, 1)
	pts := make([][2]float32, len(samples))
	if len(samples) == 1 {
		y := r.Y + r.H - padY - min(max(samples[0]/maxVal, 0), 1)*usableH
		pts = [][2]float32{{r.X, y}, {r.X + r.W, y}}
	} else {
		// Align most recent sample to the right edge so the sparkline scrolls smoothly left.
		slots := max(monitorHistoryMax-1, len(samples)-1)
		stepX := r.W / float32(slots)
		startX := r.X + r.W - stepX*float32(len(samples)-1)
		for i, v := range samples {
			frac := min(max(v/maxVal, 0), 1)
			pts[i] = [2]float32{
				startX + float32(i)*stepX,
				r.Y + r.H - padY - frac*usableH,
			}
		}
	}
	if fill && len(pts) >= 2 {
		var area ui.Path
		area.MoveTo(pts[0][0], r.Y+r.H)
		for _, pt := range pts {
			area.LineTo(pt[0], pt[1])
		}
		area.LineTo(pts[len(pts)-1][0], r.Y+r.H)
		area.Close()
		p.FillPathGradient(&area, ui.LinearGradient{
			From:  col.Alpha(0.24),
			To:    col.Alpha(0.02),
			Angle: 180,
		})
	}
	p.StrokePolyline(pts, 1.6, col)
	last := pts[len(pts)-1]
	p.Fill(ui.Rect{X: last[0] - 2.25, Y: last[1] - 2.25, W: 4.5, H: 4.5}, col, 2.25)
}

func usageColor(pct float64, pal *palette) ui.Color {
	switch {
	case pct >= 85:
		return pal.danger
	case pct >= 65:
		return pal.attention
	default:
		return pal.accent
	}
}

func metricColor(name string, pal *palette) ui.Color {
	c, ok := hostColors[name]
	if !ok {
		return pal.accent
	}
	if pal.dark {
		return c[1]
	}
	return c[0]
}

func formatBytesIEC(b uint64) string {
	const (
		kib = 1024.0
		mib = kib * 1024
		gib = mib * 1024
		tib = gib * 1024
	)
	f := float64(b)
	switch {
	case f >= tib:
		return fmt.Sprintf("%.1f TiB", f/tib)
	case f >= gib:
		if f >= 100*gib {
			return fmt.Sprintf("%.0f GiB", f/gib)
		}
		return fmt.Sprintf("%.1f GiB", f/gib)
	case f >= mib:
		if f >= 100*mib {
			return fmt.Sprintf("%.0f MiB", f/mib)
		}
		return fmt.Sprintf("%.1f MiB", f/mib)
	case f >= kib:
		return fmt.Sprintf("%.0f KiB", f/kib)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatPairIEC(used, total uint64) string {
	u, t := formatBytesIEC(used), formatBytesIEC(total)
	uf, tf := strings.Fields(u), strings.Fields(t)
	if len(uf) == 2 && len(tf) == 2 && uf[1] == tf[1] {
		return uf[0] + " / " + t
	}
	return u + " / " + t
}

func formatRate(bps float64) string {
	if math.IsNaN(bps) || math.IsInf(bps, 0) || bps <= 0 {
		return "0 B/s"
	}
	switch {
	case bps >= 1024*1024*1024:
		return fmt.Sprintf("%.1f GB/s", bps/(1024*1024*1024))
	case bps >= 1024*1024:
		return fmt.Sprintf("%.1f MB/s", bps/(1024*1024))
	case bps >= 1024:
		return fmt.Sprintf("%.0f KB/s", bps/1024)
	default:
		return fmt.Sprintf("%.0f B/s", bps)
	}
}

func formatUptime(sec int64) string {
	if sec <= 0 {
		return "—"
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm", days, hours, mins)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", max(mins, 1))
	}
}

func shortKernel(kernel string) string {
	fields := strings.Fields(kernel)
	if len(fields) >= 2 {
		ver := fields[1]
		if idx := strings.IndexByte(ver, '-'); idx > 0 {
			ver = ver[:idx]
		}
		return fields[0] + " " + ver
	}
	return kernel
}

func loadTooltip(st *proto.SSHStats) string {
	v1 := fmt.Sprintf("%.2f", st.Load1)
	v5 := fmt.Sprintf("%.2f", st.Load5)
	v15 := fmt.Sprintf("%.2f", st.Load15)
	if st.CPUCores <= 0 {
		return locales.SshMonitorLoadTip(v1, v5, v15)
	}
	ratio := st.Load1 / float64(st.CPUCores)
	pct := int(math.Round(max(ratio, 0) * 100))
	level := locales.SshMonitorLoadLow()
	switch {
	case ratio > 1.0:
		level = locales.SshMonitorLoadHigh()
	case ratio >= 0.7:
		level = locales.SshMonitorLoadModerate()
	}
	return locales.SshMonitorLoadTipCores(pct, st.CPUCores, v1, v5, v15, level)
}

func fullOSTooltip(osName, kernel string) string {
	osName = strings.TrimSpace(osName)
	kernel = strings.TrimSpace(kernel)
	switch {
	case osName != "" && kernel != "" && !strings.Contains(osName, kernel):
		return osName + "\n" + kernel
	case osName != "":
		return osName
	default:
		return kernel
	}
}

func netTooltip(summary string, ifaces []proto.SSHNetStat) string {
	if len(ifaces) == 0 {
		return summary
	}
	lines := make([]string, 0, len(ifaces)+1)
	lines = append(lines, summary)
	for _, n := range ifaces {
		lines = append(lines, fmt.Sprintf("%s: ↓ %s · ↑ %s", n.Name, formatBytesIEC(n.RxBytes), formatBytesIEC(n.TxBytes)))
	}
	return strings.Join(lines, "\n")
}
