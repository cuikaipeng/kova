package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"kero/internal/proto"
	"kero/internal/sshprofile"

	"kero/locales"
)

// sshCmdPopupState drives the per-server Smart Command History & Snippets modal.
type sshCmdPopupState struct {
	open      bool
	paneID    string
	profileID string
	query     string
	lastQuery string
	index     int
	scroll    ui.ScrollState
	history   []proto.SSHHistoryEntry
	reveal    bool
}

func (a *App) openSSHCmdPopup(paneID, profileID string) {
	a.ensureSSHProfiles()
	a.sshCmdPop = sshCmdPopupState{
		open:      true,
		paneID:    paneID,
		profileID: profileID,
		reveal:    true,
	}
	a.fetchSSHCmdHistory(profileID, "")
}

func (a *App) fetchSSHCmdHistory(profileID, query string) {
	cl := a.local().cl
	if cl == nil || profileID == "" {
		return
	}
	go func() {
		var list []proto.SSHHistoryEntry
		if err := cl.Call("ssh.history", proto.SSHHistoryParams{
			ProfileID: profileID,
			Query:     query,
			Limit:     20,
		}, &list); err == nil {
			a.update(func() {
				if a.sshCmdPop.open && a.sshCmdPop.profileID == profileID && a.sshCmdPop.query == query {
					a.sshCmdPop.history = list
				}
			})
		}
	}()
}

// sendCommandToActiveSSH writes cmd into the focused SSH pane (or paneID).
func (a *App) sendCommandToActiveSSH(cmd string, enter bool) {
	s := a.session(a.selected)
	if s == nil {
		return
	}
	p := s.PaneByID(a.focusOf(s))
	if p == nil || !p.IsSSH() {
		a.toast(locales.SshNoActiveSession())
		return
	}
	a.sendCommandToPane(p.ID, cmd, enter)
}

func (a *App) sendCommandToPane(paneID, cmd string, enter bool) {
	cl := a.local().cl
	if cl == nil || paneID == "" || cmd == "" {
		return
	}
	text := cmd
	if enter && !strings.HasSuffix(text, "\n") {
		text += "\r"
	}
	cl.Go("send", proto.SendParams{ID: paneID, Data: text}, nil)
	a.focusTerminal()
}

func (a *App) toggleSSHRecording(p *proto.Pane) {
	cl := a.local().cl
	if cl == nil || p == nil || !p.IsSSH() {
		return
	}
	pid := p.ID
	stop := p.SSH.Recording
	go func() {
		var res proto.SSHLogResult
		method := "ssh.log.start"
		if stop {
			method = "ssh.log.stop"
		}
		err := cl.Call(method, proto.SSHLogParams{Pane: pid}, &res)
		a.update(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			if res.Recording {
				a.toast(locales.SshLogStarted(proto.ShortDir(res.Path)))
			} else {
				a.toast(locales.SshLogStopped(proto.ShortDir(res.Path)))
			}
		})
	}()
}

func (a *App) setSSHPaneEncoding(paneID, enc string) {
	cl := a.local().cl
	if cl == nil || paneID == "" {
		return
	}
	go func() {
		err := cl.Call("ssh.encoding", proto.SSHEncodingParams{Pane: paneID, Encoding: enc}, nil)
		a.update(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.toast(locales.SshEncodingSwitched(sshEncodingLabel(enc)))
		})
	}()
}

func sshEncodingLabel(enc string) string {
	switch sshprofile.NormalizeEncoding(enc) {
	case "gb18030":
		return "GB18030 / GBK"
	case "big5":
		return "Big5"
	case "shift-jis":
		return "Shift-JIS"
	case "iso-8859-1":
		return "ISO-8859-1"
	default:
		return "UTF-8"
	}
}

func sshEncodingShort(enc string) string {
	switch sshprofile.NormalizeEncoding(enc) {
	case "gb18030":
		return "GBK"
	case "big5":
		return "Big5"
	case "shift-jis":
		return "SJIS"
	case "iso-8859-1":
		return "Latin1"
	default:
		return "UTF-8"
	}
}

// sshPaneToolbar renders compact SSH-specific actions in the pane header:
// Session Recording (REC), Smart Commands / History / Snippets, and live Encoding switcher.
func (a *App) sshPaneToolbar(c *ui.Context, pal *palette, p *proto.Pane) {
	if p == nil || !p.IsSSH() || p.SSH.State != "connected" {
		return
	}
	pid := p.ID
	profID := p.SSH.ProfileID

	// 1. Recording (REC) toggle pill/button.
	if p.SSH.Recording {
		tip := locales.SshLogStopTip(proto.ShortDir(p.SSH.LogPath))
		recBtn := ui.ButtonBase(c.Key("ssh-rec-"+pid)).Height(20).Padding(0, 7).Gap(4).Radius(6).AlignItems(ui.Center).
			Background(pal.danger.Alpha(0.16)).TextColor(pal.danger).Label(locales.SshLogStop()).Tooltip(tip)
		recBtn.Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(pal.danger).Shrink(0)
			ui.Text(c, "REC").Font("monospace").FontSize(10.5).FontWeight(700).SingleLine()
		})
		if recBtn.Clicked() {
			a.toggleSSHRecording(p)
		}
		recBtn.ContextMenu(func(m *ui.Menu) {
			if m.Item(locales.SshLogStop()).Chosen() {
				a.toggleSSHRecording(p)
			}
			if p.SSH.LogPath != "" && m.Item(locales.FilesRevealIn(fileManager())).Chosen() {
				revealPath(p.SSH.LogPath)
			}
		})
	} else {
		iconButton(c, "ssh-rec-"+pid, recIcon, locales.SshLogStart(), pal, func() {
			a.toggleSSHRecording(p)
		})
	}

	// 2. Smart Command History & Snippets launcher.
	iconButton(c, "ssh-cmds-"+pid, snippetIcon, locales.SshCmdsTitle(), pal, func() {
		a.openSSHCmdPopup(pid, profID)
	})

	// 3. Encoding badge (click to switch UTF-8 / GB18030 / Big5 / Shift-JIS / ISO-8859-1).
	curEnc := p.SSH.Encoding
	encLabel := sshEncodingShort(curEnc)
	encBtn := ui.ButtonBase(c.Key("ssh-enc-"+pid)).Height(20).Padding(0, 6).Radius(5).AlignItems(ui.Center).
		Label(locales.SshEncodingTitle()).Tooltip(locales.SshEncodingTitle() + ": " + sshEncodingLabel(curEnc))
	if curEnc != "" {
		encBtn.Background(pal.accent.Alpha(0.14)).TextColor(pal.accent)
	} else if encBtn.Hovered() {
		encBtn.Background(pal.rowHover).TextColor(pal.text)
	} else {
		encBtn.TextColor(pal.textFaint)
	}
	encBtn.Children(func() {
		ui.Text(c, encLabel).Font("monospace").FontSize(10.5).FontWeight(600).SingleLine()
	})
	encBtn.ContextMenu(func(m *ui.Menu) {
		for _, enc := range sshprofile.SupportedEncodings {
			e := enc
			lbl := sshEncodingLabel(e)
			if sshprofile.NormalizeEncoding(e) == sshprofile.NormalizeEncoding(curEnc) {
				lbl = "✓ " + lbl
			}
			if m.Item(lbl).Chosen() {
				a.setSSHPaneEncoding(pid, e)
			}
		}
	})
	if encBtn.Clicked() {
		// Cycle quickly or open next encoding on click; right-click opens full menu.
		idx := 0
		norm := sshprofile.NormalizeEncoding(curEnc)
		for i, e := range sshprofile.SupportedEncodings {
			if sshprofile.NormalizeEncoding(e) == norm {
				idx = i
				break
			}
		}
		next := sshprofile.SupportedEncodings[(idx+1)%len(sshprofile.SupportedEncodings)]
		a.setSSHPaneEncoding(pid, next)
	}
}

// sshCmdPopupView renders the searchable Smart Command History & Snippets modal.
func (a *App) sshCmdPopupView(c *ui.Context, pal *palette) {
	if !a.sshCmdPop.open {
		return
	}
	pop := &a.sshCmdPop
	if pop.query != pop.lastQuery {
		pop.lastQuery = pop.query
		a.fetchSSHCmdHistory(pop.profileID, pop.query)
	}

	type cmdRow struct {
		isSnippet bool
		title     string
		command   string
		meta      string
	}
	var rows []cmdRow
	q := strings.ToLower(strings.TrimSpace(pop.query))
	seen := map[string]bool{}
	for _, h := range pop.history {
		seen[h.Command] = true
		rows = append(rows, cmdRow{
			title:   h.Command,
			command: h.Command,
			meta:    fmt.Sprintf("×%d", h.Count),
		})
	}
	for _, sn := range a.sshSnippets {
		if q != "" && !strings.Contains(strings.ToLower(sn.Name+" "+sn.Group+" "+sn.Command), q) {
			continue
		}
		if seen[sn.Command] {
			continue
		}
		rows = append(rows, cmdRow{
			isSnippet: true,
			title:     sn.Name,
			command:   sn.Command,
			meta:      locales.SshTabSnippets(),
		})
	}
	pop.index = min(max(pop.index, 0), max(len(rows)-1, 0))

	var chosen func()
	ui.DialogBase(c.Key("ssh-cmd-pop"), &pop.open, func(backdrop, panel ui.Element) {
		backdrop.Background(pal.overlay).Justify(ui.Start).Padding(84, 0, 0, 0)
		floating(panel.Width(600).MaxHeight(460).Radius(14).Background(pal.popover), pal).Clip().Label(locales.SshCmdsTitle())

		ui.Row(c).Height(48).Shrink(0).Padding(0, 14, 0, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, snippetIcon).Size(15, 15).TextColor(pal.textMuted)
			in := ui.TextInputBase(c.Key("cmd-q"), &pop.query).Grow(1).FontSize(14.5).Placeholder(locales.SshCmdsPlaceholder()).AutoFocus()
			if in.Changed() {
				pop.index, pop.reveal = 0, true
			}
			if c.Shortcut(0, ui.KeyDown) || c.Shortcut(ui.Ctrl, ui.KeyN) {
				pop.index, pop.reveal = min(pop.index+1, len(rows)-1), true
			}
			if c.Shortcut(0, ui.KeyUp) || c.Shortcut(ui.Ctrl, ui.KeyP) {
				pop.index, pop.reveal = max(pop.index-1, 0), true
			}
			if (in.Submitted() || c.Shortcut(0, ui.KeyEnter)) && len(rows) > 0 {
				cmd := rows[pop.index].command
				pid := pop.paneID
				enter := c.Modifiers()&ui.Shift == 0
				chosen = func() { a.sendCommandToPane(pid, cmd, enter) }
			}
			if fieldButton(c, "manage-snips", locales.SshTabSnippets(), false, pal) {
				chosen = func() {
					a.ss.sshExtras.tab = "snippets"
					a.openSettings("ssh")
				}
			}
		})

		ui.Box(c).Height(1).Shrink(0).Background(pal.text.Alpha(0.07))

		list := ui.Scroll(c.Key("cmd-list")).Grow(1).MinHeight(0).Padding(6).TrackScroll(&pop.scroll)
		reveal := pop.reveal
		pop.reveal = false
		list.Children(func() {
			if len(rows) == 0 {
				ui.Text(c, locales.SshCmdsEmpty()).FontSize(13).TextColor(pal.textMuted).Padding(16, 14)
				return
			}
			for i, r := range rows {
				cmd := r.command
				pid := pop.paneID
				row := ui.Row(c.Key(fmt.Sprintf("cr-%d", i))).Height(38).Padding(0, 10).Gap(8).AlignItems(ui.Center).Radius(8)
				if i == pop.index {
					row.Background(pal.accent.Alpha(0.12))
					if reveal {
						row.ScrollIntoView()
					}
				} else if row.Hovered() {
					row.Background(pal.rowHover)
				}
				if row.Clicked() {
					chosen = func() { a.sendCommandToPane(pid, cmd, true) }
				}
				row.Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						if r.isSnippet {
							ui.Text(c, r.title).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine().Ellipsis("…")
							ui.Text(c, r.command).Font("monospace").FontSize(11).TextColor(pal.textMuted).SingleLine().Ellipsis("…")
						} else {
							ui.Text(c, r.command).Font("monospace").FontSize(12.5).TextColor(pal.text).SingleLine().Ellipsis("…")
						}
					})
					ui.Row(c.Key("m")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Background(pal.chip).Children(func() {
						ui.Text(c, r.meta).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine()
					})
					if fieldButton(c, fmt.Sprintf("ins-%d", i), locales.SshCmdsInsert(), false, pal) {
						chosen = func() { a.sendCommandToPane(pid, cmd, false) }
					}
				})
			}
		})
	})

	if chosen != nil {
		pop.open = false
		chosen()
	}
	if !pop.open && chosen == nil {
		a.focusTerminal()
	}
}

// Keep slices import used cleanly if needed.
var _ = slices.Contains[[]string, string]
