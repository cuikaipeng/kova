package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/settings"
	"kero/internal/sshprofile"

	"kero/locales"
)

// sshDraft holds the Settings › SSH Servers page's form and test state.
type sshDraft struct {
	formOpen      bool
	editing       string // profile ID being edited; "" when adding new
	name          string
	group         string
	color         string
	host          string
	port          string
	user          string
	auth          sshprofile.AuthMethod
	identityID    string
	password      string
	showPass      bool
	keyPath       string
	passphrase    string
	showPhrase    bool
	jumpHost      string
	remoteDir     string
	startupCmd    string
	encoding      string
	forwardAgent  bool
	insecureHost  bool
	hasPassword   bool
	hasPassphrase bool
	err           string

	filter      string
	testing     string
	testResults map[string]sshTestStatus
	browsingKey bool
}

type sshTestStatus struct {
	ok  bool
	msg string
}

func (d *sshDraft) startNew() {
	d.formOpen = true
	d.editing = ""
	d.name = ""
	d.group = ""
	d.color = ""
	d.host = ""
	d.port = "22"
	d.user = ""
	d.auth = sshprofile.AuthAuto
	d.identityID = ""
	d.password = ""
	d.showPass = false
	d.keyPath = ""
	d.passphrase = ""
	d.showPhrase = false
	d.jumpHost = ""
	d.remoteDir = ""
	d.startupCmd = ""
	d.encoding = ""
	d.forwardAgent = false
	d.insecureHost = false
	d.hasPassword = false
	d.hasPassphrase = false
	d.err = ""
}

func (d *sshDraft) startEdit(p sshprofile.Profile) {
	d.formOpen = true
	d.editing = p.ID
	d.name = p.Name
	d.group = p.Group
	d.color = p.Color
	d.host = p.Host
	d.port = strconv.Itoa(p.EffectivePort())
	d.user = p.User
	d.auth = p.Auth
	if d.auth == "" {
		d.auth = sshprofile.AuthAuto
	}
	d.identityID = p.IdentityID
	d.password = ""
	d.showPass = false
	d.keyPath = p.KeyPath
	d.passphrase = ""
	d.showPhrase = false
	d.jumpHost = p.JumpHost
	d.remoteDir = p.RemoteDir
	d.startupCmd = p.StartupCmd
	d.encoding = p.Encoding
	d.forwardAgent = p.ForwardAgent
	d.insecureHost = p.InsecureHost
	d.hasPassword = p.HasPassword
	d.hasPassphrase = p.HasPassphrase
	d.err = ""
}

func (d *sshDraft) cancel() {
	d.formOpen = false
	d.editing = ""
	d.password = ""
	d.passphrase = ""
	d.err = ""
}

// sshPage is Settings › SSH Servers: Tabby-style client-side SSH profiles,
// reusable identities, snippets & batch exec, port forwards, and encrypted backups.
func (a *App) sshPage(c *ui.Context, pal *palette) {
	a.ensureSSHProfiles()
	switch a.sshSubTabs(c, pal) {
	case "identities":
		a.sshIdentitiesTab(c, pal)
		return
	case "snippets":
		a.sshSnippetsTab(c, pal)
		return
	case "forwards":
		a.sshForwardsTab(c, pal)
		return
	case "backup":
		a.sshBackupTab(c, pal)
		return
	}
	d := &a.ss.ssh

	// Top action bar: Add + Import ~/.ssh/config.
	ui.Row(c.Key("ssh-toolbar")).Gap(8).AlignItems(ui.Center).Children(func() {
		if fieldButton(c, "ssh-new-btn", locales.SetSshAdd(), !d.formOpen, pal) {
			d.startNew()
		}
		if fieldButton(c, "ssh-import-btn", locales.SetSshImport(), false, pal) {
			a.importOpenSSHProfiles()
		}
		ui.Spacer(c)
		if len(a.sshProfiles) > 4 {
			textField(c, "ssh-filter", &d.filter, locales.CommonSearch(), 180, pal)
		}
	})

	if d.formOpen {
		a.sshFormGroup(c, pal)
	}

	settingsGroup(c, pal, locales.SetSshTitle(), locales.SetSshDetail(), func() {
		shown := a.filteredSSHProfiles(d.filter)
		if len(a.sshProfiles) == 0 {
			settingRow(c, pal, locales.SetSshNone(), locales.SetSshNoneDetail(), func() {})
			return
		}
		if len(shown) == 0 {
			settingRow(c, pal, locales.CommonNoResults(), "", func() {})
			return
		}
		for _, p := range shown {
			a.sshProfileRow(c, pal, p)
		}
	})
}

func (a *App) filteredSSHProfiles(query string) []sshprofile.Profile {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]sshprofile.Profile, 0, len(a.sshProfiles))
	for _, p := range a.sshProfiles {
		if q != "" {
			hay := strings.ToLower(p.Name + " " + p.Group + " " + p.Host + " " + p.User)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(x, y sshprofile.Profile) int {
		if c := cmp.Compare(strings.ToLower(x.Group), strings.ToLower(y.Group)); c != 0 {
			return c
		}
		return cmp.Compare(strings.ToLower(x.EffectiveName()), strings.ToLower(y.EffectiveName()))
	})
	return out
}

func (a *App) sshProfileRow(c *ui.Context, pal *palette, p sshprofile.Profile) {
	d := &a.ss.ssh
	if groupRows++; groupRows > 1 {
		ui.Box(c).Height(1).Shrink(0).Background(pal.text.Alpha(0.07))
	}
	jumpDesc := a.sshJumpSummary(p)
	res, hasRes := d.testResults[p.ID]
	testing := d.testing == p.ID

	ui.Column(c.Key("ssh-row-"+p.ID)).Padding(11, 0).Gap(6).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, sshIcon).Size(16, 16).TextColor(pal.sshColor(p.Color, p.EffectiveName())).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, p.EffectiveName()).FontSize(13.5).FontWeight(600).TextColor(pal.text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					if p.Group != "" {
						ui.Row(c.Key("grp")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
							Background(pal.text.Alpha(0.07)).Children(func() {
							ui.Text(c, p.Group).FontSize(11).FontWeight(500).TextColor(pal.textMuted).SingleLine()
						})
					}
					if p.HasPassword {
						ui.Row(c.Key("pw")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
							Background(pal.accent.Alpha(0.12)).Children(func() {
							ui.Text(c, locales.SshAuthPassword()).FontSize(11).FontWeight(500).TextColor(pal.accent).SingleLine()
						})
					}
				})
				sub := p.DisplayTarget()
				if jumpDesc != "" {
					sub += " · " + locales.SshVia(jumpDesc)
				}
				ui.Text(c, sub).Font("monospace").FontSize(12).TextColor(pal.textMuted).SingleLine().Ellipsis("…").MinWidth(0).Selectable()
				if testing {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(11, 11)
						ui.Text(c, locales.SshTesting()).FontSize(12).TextColor(pal.textMuted)
					})
				} else if hasRes {
					col := pal.danger
					if res.ok {
						col = hostColors["green"][0]
						if pal.dark {
							col = hostColors["green"][1]
						}
					}
					ui.Text(c, res.msg).FontSize(12).TextColor(col).LineHeight(1.35).Selectable()
				}
			})

			prof := p
			if fieldButton(c, "connect", locales.SshConnect(), true, pal) {
				a.connectSSHProfile(prof.ID)
			}
			if fieldButton(c, "test", locales.SshTest(), false, pal) && !testing {
				a.testSSHProfile(prof.ID, nil)
			}
			iconButton(c, "edit", editIcon, locales.HostEdit(), pal, func() { d.startEdit(prof) })
			iconButton(c, "dup", copyIcon, locales.SshDuplicate(), pal, func() { a.duplicateSSHProfile(prof) })
			iconButton(c, "del", closeIcon, locales.CommonRemove(), pal, func() { a.askDeleteSSHProfile(prof) })
		})
	})
}

func (a *App) sshFormGroup(c *ui.Context, pal *palette) {
	d := &a.ss.ssh
	title := locales.SetSshAdd()
	if d.editing != "" {
		title = locales.SetSshEdit()
	}
	save := func() { a.saveSSHDraft() }

	settingsGroup(c, pal, title, "", func() {
		ui.Column(c.Key("ssh-form")).Padding(10, 0).Gap(10).Children(func() {
			// Row 1: Name, Group, Color
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				formCol(c, pal, locales.SshFieldName(), 1, func() {
					textField(c, "f-name", &d.name, locales.SshFieldNamePlaceholder(), 0, pal).OnSubmit(save)
				})
				formCol(c, pal, locales.SshFieldGroup(), 0.7, func() {
					textField(c, "f-group", &d.group, locales.SshFieldGroupPlaceholder(), 0, pal).OnSubmit(save)
				})
				ui.Column(c).Gap(4).Shrink(0).Children(func() {
					ui.Text(c, locales.SshFieldColor()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
					colorOpts := append([]string{""}, settings.HostColors...)
					popup(c, "f-color", &d.color, colorOpts, func(v string) string {
						if v == "" {
							return locales.HostColorAuto()
						}
						return colorLabel(v)
					}, 110, pal)
				})
			})

			// Row 2: Host, Port, Username
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				formCol(c, pal, locales.SshFieldHost(), 1.5, func() {
					textField(c, "f-host", &d.host, locales.SshFieldHostPlaceholder(), 0, pal).Font("monospace").OnSubmit(save)
				})
				ui.Column(c).Gap(4).Width(74).Shrink(0).Children(func() {
					ui.Text(c, locales.SshFieldPort()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
					textField(c, "f-port", &d.port, "22", 74, pal).Font("monospace").OnSubmit(save)
				})
				formCol(c, pal, locales.SshFieldUser(), 0.85, func() {
					defaultUser := (sshprofile.Profile{}).EffectiveUser()
					textField(c, "f-user", &d.user, defaultUser, 0, pal).Font("monospace").OnSubmit(save)
				})
			})

			// Row 3: Auth method & Jump host
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, locales.SshFieldAuth()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
					popup(c, "f-auth", &d.auth, sshprofile.AuthMethods, sshAuthLabel, 240, pal)
				})
				ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, locales.SshFieldJumpHost()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
					jumpIDs := []string{""}
					jumpLabels := map[string]string{"": locales.SshJumpNone()}
					for _, o := range a.sshProfiles {
						if o.ID == d.editing {
							continue
						}
						jumpIDs = append(jumpIDs, o.ID)
						jumpLabels[o.ID] = o.EffectiveName() + " (" + o.Host + ")"
					}
					if !slices.Contains(jumpIDs, d.jumpHost) {
						d.jumpHost = ""
					}
					popup(c, "f-jump", &d.jumpHost, jumpIDs, func(id string) string {
						if l, ok := jumpLabels[id]; ok {
							return l
						}
						return locales.SshJumpNone()
					}, 260, pal)
				})
			})

			// Row 3b: Reusable Identity & Terminal Encoding
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if len(a.sshIdentities) > 0 {
					ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, locales.SshTabIdentities()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
						idOpts := []string{""}
						idLabels := map[string]string{"": locales.SshIdUseProfile()}
						for _, id := range a.sshIdentities {
							idOpts = append(idOpts, id.ID)
							idLabels[id.ID] = id.Name
						}
						if !slices.Contains(idOpts, d.identityID) {
							d.identityID = ""
						}
						popup(c, "f-ident", &d.identityID, idOpts, func(v string) string {
							if l, ok := idLabels[v]; ok {
								return l
							}
							return locales.SshIdUseProfile()
						}, 220, pal)
					})
				}
				ui.Column(c).Gap(4).Shrink(0).Children(func() {
					ui.Text(c, locales.SshEncodingTitle()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
					encOpts := append([]string{""}, sshprofile.SupportedEncodings[1:]...)
					popup(c, "f-enc", &d.encoding, encOpts, sshEncodingLabel, 170, pal)
				})
			})

			// Row 4: Password (for Password or Auto, when not using a shared Identity)
			if d.identityID == "" && (d.auth == sshprofile.AuthPassword || d.auth == sshprofile.AuthAuto) {
				ph := locales.SshFieldPasswordPlaceholder()
				if d.editing != "" && d.hasPassword {
					ph = locales.SshFieldPasswordSaved()
				}
				formCol(c, pal, locales.SshFieldPassword(), 0, func() {
					passwordField(c, "f-pass", &d.password, &d.showPass, ph, 0, pal).OnSubmit(save)
				})
			}

			// Row 5: Private key + passphrase (for Key or Auto, when not using a shared Identity)
			if d.identityID == "" && (d.auth == sshprofile.AuthKey || d.auth == sshprofile.AuthAuto) {
				ui.Row(c).Gap(8).AlignItems(ui.End).Children(func() {
					formCol(c, pal, locales.SshFieldKeyPath(), 1, func() {
						textField(c, "f-key", &d.keyPath, locales.SshFieldKeyPathPlaceholder(), 0, pal).Font("monospace").OnSubmit(save)
					})
					if fieldButton(c, "f-browse-key", locales.SshBrowseKey(), false, pal) && !d.browsingKey {
						a.browseSSHKey()
					}
				})
				ph := locales.SshFieldPassphrasePlaceholder()
				if d.editing != "" && d.hasPassphrase {
					ph = locales.SshFieldPasswordSaved()
				}
				formCol(c, pal, locales.SshFieldPassphrase(), 0, func() {
					passwordField(c, "f-phrase", &d.passphrase, &d.showPhrase, ph, 0, pal).OnSubmit(save)
				})
			}

			// Row 6: Initial folder & Startup command
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				formCol(c, pal, locales.SshFieldRemoteDir(), 1, func() {
					textField(c, "f-dir", &d.remoteDir, locales.SshFieldRemoteDirPlaceholder(), 0, pal).Font("monospace").OnSubmit(save)
				})
				formCol(c, pal, locales.SshFieldStartupCmd(), 1, func() {
					textField(c, "f-cmd", &d.startupCmd, locales.SshFieldStartupCmdPlaceholder(), 0, pal).Font("monospace").OnSubmit(save)
				})
			})

			// Row 7: Toggles
			ui.Row(c).Gap(16).AlignItems(ui.Center).Padding(2, 0).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					toggle(c.Key("f-fwd"), &d.forwardAgent, pal)
					ui.Text(c, locales.SshFieldForwardAgent()).FontSize(12.5).TextColor(pal.text)
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Tooltip(locales.SshFieldInsecureHostDetail()).Children(func() {
					toggle(c.Key("f-insecure"), &d.insecureHost, pal)
					ui.Text(c, locales.SshFieldInsecureHost()).FontSize(12.5).TextColor(pal.textMuted)
				})
			})

			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(pal.danger).LineHeight(1.35)
			}

			ui.Row(c).Gap(8).Justify(ui.End).Padding(2, 0, 0, 0).Children(func() {
				if fieldButton(c, "f-cancel", locales.CommonCancel(), false, pal) {
					d.cancel()
				}
				if fieldButton(c, "f-save", locales.CommonSave(), true, pal) {
					save()
				}
			})
		})
	})
}

func formCol(c *ui.Context, pal *palette, label string, grow float32, fn func()) {
	col := ui.Column(c).Gap(4).MinWidth(0)
	if grow > 0 {
		col.Grow(grow)
	} else {
		col.FillWidth()
	}
	col.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
		fn()
	})
}

func sshAuthLabel(m sshprofile.AuthMethod) string {
	switch m {
	case sshprofile.AuthPassword:
		return locales.SshAuthPassword()
	case sshprofile.AuthKey:
		return locales.SshAuthKey()
	case sshprofile.AuthAgent:
		return locales.SshAuthAgent()
	}
	return locales.SshAuthAuto()
}

func (a *App) browseSSHKey() {
	d := &a.ss.ssh
	d.browsingKey = true
	parent := a.setWin
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:          parent,
			Title:           locales.SshFieldKeyPath(),
			ShowHiddenFiles: true,
		})
		a.updateBoth(func() {
			d.browsingKey = false
			if err == nil && len(paths) > 0 {
				d.keyPath = proto.ShortDir(paths[0])
			}
		})
	}()
}

func (a *App) saveSSHDraft() {
	d := &a.ss.ssh
	port := 22
	if s := strings.TrimSpace(d.port); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 65535 {
			d.err = fmt.Sprintf("port %q must be 1–65535", s)
			return
		}
		port = n
	}
	id := d.editing
	if id == "" {
		id = sshprofile.NewID()
	}
	hasPass := d.hasPassword || d.password != ""
	hasPhrase := d.hasPassphrase || d.passphrase != ""
	p := sshprofile.Profile{
		ID:            id,
		Name:          d.name,
		Group:         d.group,
		Color:         d.color,
		Host:          d.host,
		Port:          port,
		User:          d.user,
		Auth:          d.auth,
		IdentityID:    d.identityID,
		KeyPath:       d.keyPath,
		JumpHost:      d.jumpHost,
		RemoteDir:     d.remoteDir,
		StartupCmd:    d.startupCmd,
		Encoding:      d.encoding,
		ForwardAgent:  d.forwardAgent,
		InsecureHost:  d.insecureHost,
		HasPassword:   hasPass,
		HasPassphrase: hasPhrase,
	}
	p.Normalize()
	if err := sshprofile.Validate(p, a.sshProfiles); err != nil {
		d.err = err.Error()
		return
	}

	next := slices.Clone(a.sshProfiles)
	if idx := slices.IndexFunc(next, func(o sshprofile.Profile) bool { return o.ID == p.ID }); idx >= 0 {
		next[idx] = p
	} else {
		next = append(next, p)
	}
	pw, phrase := d.password, d.passphrase
	store := a.sshSecretStore()
	savePath := a.sshProfilesPath()

	go func() {
		var err error
		if pw != "" {
			err = store.Set(secret.PasswordKey(p.ID), pw)
		}
		if err == nil && phrase != "" {
			err = store.Set(secret.PassphraseKey(p.ID), phrase)
		}
		if err == nil {
			err = sshprofile.SaveTo(savePath, next)
		}
		a.updateBoth(func() {
			if err != nil {
				d.err = locales.SshSaveFailed(err.Error())
				return
			}
			a.sshProfiles = next
			a.sshLoaded = true
			if d.testResults != nil {
				delete(d.testResults, p.ID)
			}
			d.cancel()
		})
	}()
}

func (a *App) duplicateSSHProfile(p sshprofile.Profile) {
	cp := p
	cp.ID = sshprofile.NewID()
	cp.Name = p.EffectiveName() + " Copy"
	cp.HasPassword = false
	cp.HasPassphrase = false
	next := append(slices.Clone(a.sshProfiles), cp)
	savePath := a.sshProfilesPath()
	go func() {
		err := sshprofile.SaveTo(savePath, next)
		a.updateBoth(func() {
			if err != nil {
				a.ss.toast = locales.SshSaveFailed(err.Error())
				return
			}
			a.sshProfiles = next
			a.ss.ssh.startEdit(cp)
		})
	}()
}

func (a *App) askDeleteSSHProfile(p sshprofile.Profile) {
	a.ss.confirm = &confirmation{
		open:    true,
		title:   locales.SshDeleteTitle(p.EffectiveName()),
		detail:  locales.SshDeleteDetail(),
		action:  locales.CommonRemove(),
		destroy: true,
		run:     func() { a.deleteSSHProfile(p.ID) },
	}
}

func (a *App) deleteSSHProfile(id string) {
	next := slices.DeleteFunc(slices.Clone(a.sshProfiles), func(p sshprofile.Profile) bool { return p.ID == id })
	for i := range next {
		if next[i].JumpHost == id {
			next[i].JumpHost = ""
		}
	}
	store := a.sshSecretStore()
	savePath := a.sshProfilesPath()
	go func() {
		_ = secret.DeleteProfile(store, id)
		err := sshprofile.SaveTo(savePath, next)
		a.updateBoth(func() {
			if err != nil {
				a.ss.toast = locales.SshSaveFailed(err.Error())
				return
			}
			a.sshProfiles = next
			if a.ss.ssh.editing == id {
				a.ss.ssh.cancel()
			}
		})
	}()
}

func (a *App) importOpenSSHProfiles() {
	existing := slices.Clone(a.sshProfiles)
	savePath := a.sshProfilesPath()
	go func() {
		added, err := sshprofile.ImportOpenSSHConfig("", existing)
		if err != nil {
			a.updateBoth(func() {
				a.ss.toast = locales.SetSshImportFailed(err.Error())
				a.toast(locales.SetSshImportFailed(err.Error()))
			})
			return
		}
		if len(added) == 0 {
			a.updateBoth(func() {
				a.ss.toast = locales.SetSshImportNone()
				a.toast(locales.SetSshImportNone())
			})
			return
		}
		next := append(existing, added...)
		if err := sshprofile.SaveTo(savePath, next); err != nil {
			a.updateBoth(func() {
				a.ss.toast = locales.SshSaveFailed(err.Error())
			})
			return
		}
		a.updateBoth(func() {
			a.sshProfiles = next
			a.sshLoaded = true
			msg := locales.SetSshImported(len(added))
			a.ss.toast = msg
			a.toast(msg)
		})
	}()
}

func (a *App) testSSHProfile(id string, trustKeys []string) {
	cl := a.local().cl
	if cl == nil {
		a.ss.toast = locales.StatusDisconnected()
		return
	}
	d := &a.ss.ssh
	d.testing = id
	go func() {
		var res proto.SSHTestResult
		err := cl.Call("ssh.test", proto.SSHTestParams{ProfileID: id, TrustHostKeys: trustKeys}, &res)
		a.updateBoth(func() {
			if d.testing == id {
				d.testing = ""
			}
			if d.testResults == nil {
				d.testResults = map[string]sshTestStatus{}
			}
			if err != nil {
				d.testResults[id] = sshTestStatus{ok: false, msg: locales.SshTestFailed(err.Error())}
				return
			}
			if res.HostKeyPrompt != nil {
				hk := *res.HostKeyPrompt
				a.ss.confirm = sshHostKeyConfirmation(hk, func() {
					go func() {
						_ = cl.Call("ssh.trust", proto.SSHTrustParams{
							KeyLine: hk.KeyLine,
							Replace: hk.Changed,
							Addr:    hk.Addr,
						}, nil)
						a.updateBoth(func() {
							a.testSSHProfile(id, append(slices.Clone(trustKeys), hk.KeyLine))
						})
					}()
				})
				return
			}
			if !res.OK {
				d.testResults[id] = sshTestStatus{ok: false, msg: locales.SshTestFailed(res.Error)}
				return
			}
			d.testResults[id] = sshTestStatus{ok: true, msg: locales.SshTestOk(int(res.DurationMs))}
		})
	}()
}
