package main

import (
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/settings"
	"kero/internal/sshprofile"

	"kero/locales"
)

// sshQuickState is the SSH Quick Connect modal's state.
type sshQuickState struct {
	open   bool
	query  string
	index  int
	scroll ui.ScrollState
	reveal bool
}

func (a *App) sshProfilesPath() string {
	if a.sshPath != "" {
		return a.sshPath
	}
	return sshprofile.Path()
}

func (a *App) sshSecretStore() secret.Store {
	if a.sshSecrets != nil {
		return a.sshSecrets
	}
	return secret.Default()
}

func (a *App) ensureSSHProfiles() {
	if a.sshLoaded {
		return
	}
	a.reloadSSHProfiles()
}

func (a *App) reloadSSHProfiles() {
	cfg, err := sshprofile.LoadConfigFrom(a.sshProfilesPath())
	if err == nil {
		a.sshProfiles = cfg.Profiles
		a.sshIdentities = cfg.Identities
		a.sshSnippets = cfg.Snippets
		a.sshForwards = cfg.PortForwards
	}
	a.sshLoaded = true
}

// updateBoth runs fn on the main thread and invalidates both the main window
// and the Settings window if open.
func (a *App) updateBoth(fn func()) {
	if a.win != nil {
		a.win.Update(func() {
			fn()
			if a.setWin != nil {
				a.setWin.Invalidate()
			}
		})
		return
	}
	if a.setWin != nil {
		a.setWin.Update(fn)
		return
	}
	fn()
}

// sshColor returns the badge/icon color for an SSH server profile or pane.
func (pal *palette) sshColor(colorName, fallbackName string) ui.Color {
	name := colorName
	if name == "" {
		f := fnv.New32a()
		f.Write([]byte(strings.ToLower(fallbackName)))
		name = settings.HostColors[f.Sum32()%uint32(len(settings.HostColors))]
	}
	c, ok := hostColors[name]
	if !ok {
		c = hostColors["blue"]
	}
	if pal.dark {
		return c[1]
	}
	return c[0]
}

// sshJumpSummary returns a human-readable jump chain like "Bastion 1 → Bastion 2".
func (a *App) sshJumpSummary(p sshprofile.Profile) string {
	if p.JumpHost == "" {
		return ""
	}
	chain, err := sshprofile.ResolveJumpChain(p.ID, a.sshProfiles)
	if err != nil || len(chain) <= 1 {
		if j := sshprofile.Find(a.sshProfiles, p.JumpHost); j != nil {
			return j.EffectiveName()
		}
		return ""
	}
	names := make([]string, 0, len(chain)-1)
	for _, h := range chain[:len(chain)-1] {
		names = append(names, h.EffectiveName())
	}
	return strings.Join(names, " → ")
}

func (a *App) openSSHQuick() {
	a.reloadSSHProfiles()
	a.sshQuick = sshQuickState{open: true, reveal: true}
}

// connectSSHProfile opens a new SSH terminal session on local kerod for id.
func (a *App) connectSSHProfile(id string) {
	h := a.local()
	cl := h.cl
	if cl == nil {
		a.toast(locales.StatusDisconnected())
		return
	}
	go func() {
		var s proto.Session
		err := cl.Call("create", proto.CreateParams{SSHProfile: id}, &s)
		a.updateBoth(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			delete(a.prefs.Collapsed, s.Project)
			a.addPending(h, s)
			a.selectSession(s.ID)
			a.showWindow()
		})
	}()
}

// reconnectSSHPane reconnects an existing SSH pane, optionally trusting host keys.
func (a *App) reconnectSSHPane(paneID string, trustKeys []string) {
	a.reconnectSSHPaneWith(paneID, trustKeys, false, "")
}

func (a *App) reconnectSSHPaneWith(paneID string, trustKeys []string, replace bool, replaceAddr string) {
	cl := a.local().cl
	if cl == nil {
		a.toast(locales.StatusDisconnected())
		return
	}
	if a.sshPrompted != nil {
		delete(a.sshPrompted, paneID)
	}
	if mp := a.side.monitor.panes[paneID]; mp != nil {
		mp.err = ""
		mp.fetched = time.Time{}
	}
	go func() {
		err := cl.Call("ssh.reconnect", proto.SSHReconnectParams{
			ID:              paneID,
			TrustHostKeys:   trustKeys,
			ReplaceHostKeys: replace,
			ReplaceAddr:     replaceAddr,
		}, nil)
		a.updateBoth(func() {
			if err != nil {
				a.toast(err.Error())
			}
		})
	}()
}

// sshHostKeyConfirmation builds the confirmation dialog for either a first-time
// unknown host key (TOFU) or a changed host key (destructive replacement).
func sshHostKeyConfirmation(hk proto.SSHHostKeyPrompt, onAccept func()) *confirmation {
	if hk.Changed {
		prev := strings.TrimSpace(hk.PreviousKeyType + " " + hk.PreviousFingerprint)
		if prev == "" {
			prev = "—"
		}
		next := strings.TrimSpace(hk.KeyType + " " + hk.Fingerprint)
		file := hk.KnownHostsPath
		if file == "" {
			file = "~/.ssh/known_hosts"
		}
		return &confirmation{
			open:    true,
			title:   locales.SshHostKeyChangedTitle(hk.Host),
			detail:  locales.SshHostKeyChangedDetail(hk.Addr, prev, next, file),
			action:  locales.SshHostKeyReplace(),
			destroy: true,
			run:     onAccept,
		}
	}
	return &confirmation{
		open:   true,
		title:  locales.SshHostKeyTitle(hk.Host),
		detail: locales.SshHostKeyDetail(hk.Addr, hk.KeyType, hk.Fingerprint),
		action: locales.SshHostKeyTrust(),
		run:    onAccept,
	}
}

// checkSSHHostKeyPrompts inspects updated sessions for any SSH pane awaiting
// host key confirmation (TOFU or changed host key) and surfaces the modal once.
func (a *App) checkSSHHostKeyPrompts() {
	if a.confirm != nil && a.confirm.open {
		return
	}
	if a.sshPrompted == nil {
		a.sshPrompted = map[string]string{}
	}
	for i := range a.st.Sessions {
		for j := range a.st.Sessions[i].Panes {
			p := &a.st.Sessions[i].Panes[j]
			if !p.IsSSH() || p.SSH.HostKeyPrompt == nil {
				delete(a.sshPrompted, p.ID)
				continue
			}
			hk := p.SSH.HostKeyPrompt
			token := hk.KeyLine
			if hk.Changed {
				token = "changed:" + token
			}
			if a.sshPrompted[p.ID] == token {
				continue
			}
			a.sshPrompted[p.ID] = token
			paneID := p.ID
			prompt := *hk
			a.confirm = sshHostKeyConfirmation(prompt, func() {
				a.reconnectSSHPaneWith(paneID, []string{prompt.KeyLine}, prompt.Changed, prompt.Addr)
			})
			return
		}
	}
}

// sshPaletteItems exposes saved SSH profiles inside the ⌘P command palette.
func (a *App) sshPaletteItems() []paletteItem {
	a.ensureSSHProfiles()
	if len(a.sshProfiles) == 0 {
		return nil
	}
	items := make([]paletteItem, 0, len(a.sshProfiles))
	for _, p := range a.sshProfiles {
		id := p.ID
		detail := p.DisplayTarget()
		if p.Group != "" {
			detail = p.Group + " · " + detail
		}
		if j := a.sshJumpSummary(p); j != "" {
			detail += " · " + locales.SshVia(j)
		}
		items = append(items, paletteItem{
			ssh:    true,
			title:  p.EffectiveName(),
			detail: detail,
			words:  "ssh server connect " + p.Name + " " + p.Group + " " + p.Host + " " + p.User,
			run:    func() { a.connectSSHProfile(id) },
		})
	}
	return items
}

// sshQuickView draws the Quick Connect modal for saved SSH servers.
func (a *App) sshQuickView(c *ui.Context, pal *palette) {
	if !a.sshQuick.open {
		return
	}
	q := &a.sshQuick
	filtered := a.filteredSSHProfiles(q.query)
	if q.query != "" {
		// Sort closer name matches higher.
		slices.SortStableFunc(filtered, func(x, y sshprofile.Profile) int {
			sx := fuzzy(q.query, x.EffectiveName()+" "+x.Group+" "+x.Host+" "+x.User)
			sy := fuzzy(q.query, y.EffectiveName()+" "+y.Group+" "+y.Host+" "+y.User)
			return sy - sx
		})
	}
	q.index = min(max(q.index, 0), max(len(filtered)-1, 0))

	var chosen func()
	ui.DialogBase(c.Key("ssh-quick"), &q.open, func(backdrop, panel ui.Element) {
		backdrop.Background(pal.overlay).Justify(ui.Start).Padding(84, 0, 0, 0)
		floating(panel.Width(600).MaxHeight(480).Radius(14).Background(pal.popover), pal).Clip().Label(locales.SshQuickTitle())

		// Search header
		ui.Row(c).Height(50).Shrink(0).Padding(0, 14, 0, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, sshIcon).Size(16, 16).TextColor(pal.textMuted)
			in := ui.TextInputBase(c.Key("q"), &q.query).Grow(1).FontSize(15).Placeholder(locales.SshQuickPlaceholder()).AutoFocus()
			if in.Changed() {
				q.index, q.reveal = 0, true
			}
			if c.Shortcut(0, ui.KeyDown) || c.Shortcut(ui.Ctrl, ui.KeyN) {
				q.index, q.reveal = min(q.index+1, len(filtered)-1), true
			}
			if c.Shortcut(0, ui.KeyUp) || c.Shortcut(ui.Ctrl, ui.KeyP) {
				q.index, q.reveal = max(q.index-1, 0), true
			}
			if (in.Submitted() || c.Shortcut(0, ui.KeyEnter)) && len(filtered) > 0 {
				id := filtered[q.index].ID
				chosen = func() { a.connectSSHProfile(id) }
			}
			if fieldButton(c, "manage", locales.SshManage(), false, pal) {
				chosen = func() { a.openSettings("ssh") }
			}
		})

		ui.Box(c).Height(1).Shrink(0).Background(pal.text.Alpha(0.07))

		list := ui.Scroll(c.Key("list")).Grow(1).MinHeight(0).Padding(6).TrackScroll(&q.scroll)
		reveal := q.reveal
		q.reveal = false
		list.Children(func() {
			if len(a.sshProfiles) == 0 {
				ui.Column(c).Padding(18, 16).Gap(10).Children(func() {
					ui.Text(c, locales.SshQuickEmpty()).FontSize(13).TextColor(pal.textMuted).LineHeight(1.45)
					ui.Row(c).Gap(8).Children(func() {
						if fieldButton(c, "empty-add", locales.SetSshAdd(), true, pal) {
							chosen = func() {
								a.ss.ssh.startNew()
								a.openSettings("ssh")
							}
						}
						if fieldButton(c, "empty-import", locales.SetSshImport(), false, pal) {
							a.importOpenSSHProfiles()
						}
					})
				})
				return
			}
			if len(filtered) == 0 {
				ui.Text(c, locales.PaletteNoMatches()).FontSize(13).TextColor(pal.textFaint).Padding(12, 12)
				return
			}
			lastGroup := "\x00"
			for i, p := range filtered {
				if p.Group != lastGroup && p.Group != "" {
					lastGroup = p.Group
					ui.Text(c, p.Group).FontSize(11.5).FontWeight(600).TextColor(pal.textFaint).Padding(8, 10, 4, 10)
				}
				id := p.ID
				row := ui.Row(c.Key("item-"+id)).Height(40).Padding(0, 10).Gap(10).AlignItems(ui.Center).Radius(8)
				if i == q.index {
					row.Background(pal.accent.Alpha(0.12))
					if reveal {
						row.ScrollIntoView()
					}
				} else if row.Hovered() {
					row.Background(pal.rowHover)
				}
				if row.Clicked() {
					chosen = func() { a.connectSSHProfile(id) }
				}
				jumpDesc := a.sshJumpSummary(p)
				row.Children(func() {
					ui.Icon(c, sshIcon).Size(15, 15).TextColor(pal.sshColor(p.Color, p.EffectiveName())).Shrink(0)
					ui.Text(c, p.EffectiveName()).FontSize(13.5).FontWeight(500).TextColor(pal.text).SingleLine().Ellipsis("…").Shrink(0).MaxWidth(220)
					detail := p.DisplayTarget()
					if jumpDesc != "" {
						detail += " · " + locales.SshVia(jumpDesc)
					}
					ui.Text(c, detail).Font("monospace").FontSize(12).TextColor(pal.textFaint).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					if i == q.index {
						kbd(c, pal, "↩")
					}
				})
			}
		})
	})

	if chosen != nil {
		q.open = false
		chosen()
	}
	if !q.open && chosen == nil {
		a.focusTerminal()
	}
}
