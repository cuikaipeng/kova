package main

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kero/internal/proto"
	"kero/internal/secret"
	"kero/internal/sshbackup"
	"kero/internal/sshprofile"

	"kero/locales"
)

// sshExtrasState holds form and runtime state for the Identities, Snippets,
// Port Forwards, and Backup sub-tabs under Settings › SSH Servers.
type sshExtrasState struct {
	tab string // "", "servers", "identities", "snippets", "forwards", "backup"

	// Identities sub-tab
	idFormOpen    bool
	idEditing     string
	idName        string
	idKind        sshprofile.IdentityKind
	idUser        string
	idKeyPath     string
	idPrivatePEM  string
	idPublicKey   string
	idPassword    string
	idShowPass    bool
	idPassphrase  string
	idShowPhrase  bool
	idHasPassword bool
	idHasPhrase   bool
	idHasInline   bool
	idErr         string

	// Snippets & Batch Exec sub-tab
	snipFormOpen bool
	snipEditing  string
	snipName     string
	snipGroup    string
	snipDesc     string
	snipCommand  string
	snipErr      string
	batchOpen    bool
	batchSnippet string // snippet ID or ""
	batchCmd     string
	batchTargets map[string]bool
	batchBusy    bool
	batchResults []proto.SSHExecHostResult
	batchErr     string

	// Port Forwards sub-tab
	fwdFormOpen   bool
	fwdEditing    string
	fwdName       string
	fwdProfileID  string
	fwdKind       sshprofile.ForwardKind
	fwdBindAddr   string
	fwdLocalPort  string
	fwdRemoteHost string
	fwdRemotePort string
	fwdAutoStart  bool
	fwdErr        string
	fwdStatuses   []proto.SSHForwardStatus
	fwdLoaded     bool
	fwdBusy       map[string]bool

	// Backup sub-tab
	expProfiles   bool
	expIdentities bool
	expSnippets   bool
	expForwards   bool
	expSecrets    bool
	expPass       string
	expShowPass   bool
	expInited     bool
	expErr        string

	impRaw       []byte
	impPath      string
	impInfo      *sshbackup.EnvelopeInfo
	impPass      string
	impShowPass  bool
	impPayload   *sshbackup.Payload
	impMode      sshbackup.ImportMode
	impProfiles  bool
	impIds       bool
	impSnippets  bool
	impForwards  bool
	impSecrets   bool
	impErr       string
}

func (a *App) sshSubTabs(c *ui.Context, pal *palette) string {
	ex := &a.ss.sshExtras
	if ex.tab == "" {
		ex.tab = "servers"
	}
	tabs := []struct {
		id    string
		label string
		icon  *ui.SVG
	}{
		{"servers", locales.SshTabServers(), sshIcon},
		{"identities", locales.SshTabIdentities(), keyIcon},
		{"snippets", locales.SshTabSnippets(), snippetIcon},
		{"forwards", locales.SshTabForwards(), tunnelIcon},
		{"backup", locales.SshTabBackup(), backupIcon},
	}
	ui.Row(c.Key("ssh-subtabs")).Gap(4).Padding(3).Radius(9).Background(pal.text.Alpha(0.05)).AlignItems(ui.Center).Children(func() {
		for _, t := range tabs {
			active := ex.tab == t.id
			b := ui.ButtonBase(c.Key("tab-"+t.id)).Height(28).Padding(0, 10).Gap(5).Radius(7).AlignItems(ui.Center).Label(t.label)
			switch {
			case active:
				b.Background(pal.card).TextColor(pal.text)
			case b.Hovered():
				b.Background(pal.rowHover).TextColor(pal.text)
			default:
				b.TextColor(pal.textMuted)
			}
			b.Children(func() {
				ui.Icon(c, t.icon).Size(13, 13).Shrink(0)
				ui.Text(c, t.label).FontSize(12).FontWeight(500).SingleLine()
			})
			if b.Clicked() {
				ex.tab = t.id
				if t.id == "forwards" {
					a.refreshSSHForwards()
				}
			}
		}
	})
	return ex.tab
}

func (a *App) saveFullSSHConfig(next sshprofile.Config, onOK func()) {
	savePath := a.sshProfilesPath()
	go func() {
		err := sshprofile.SaveConfigTo(savePath, next)
		a.updateBoth(func() {
			if err != nil {
				a.ss.toast = locales.SshSaveFailed(err.Error())
				return
			}
			a.sshProfiles = next.Profiles
			a.sshIdentities = next.Identities
			a.sshSnippets = next.Snippets
			a.sshForwards = next.PortForwards
			a.sshLoaded = true
			if onOK != nil {
				onOK()
			}
		})
	}()
}

func (a *App) currentSSHConfig() sshprofile.Config {
	return sshprofile.Config{
		Profiles:     slices.Clone(a.sshProfiles),
		Identities:   slices.Clone(a.sshIdentities),
		Snippets:     slices.Clone(a.sshSnippets),
		PortForwards: slices.Clone(a.sshForwards),
	}
}

// --- Identities sub-tab ---

func (a *App) sshIdentitiesTab(c *ui.Context, pal *palette) {
	ex := &a.ss.sshExtras
	ui.Row(c.Key("id-bar")).Gap(8).AlignItems(ui.Center).Children(func() {
		if fieldButton(c, "id-add", locales.SshIdAdd(), !ex.idFormOpen, pal) {
			ex.idFormOpen = true
			ex.idEditing = ""
			ex.idName, ex.idUser, ex.idKeyPath, ex.idPrivatePEM, ex.idPublicKey = "", "", "", "", ""
			ex.idPassword, ex.idPassphrase, ex.idErr = "", "", ""
			ex.idKind = sshprofile.IdentityKey
			ex.idHasPassword, ex.idHasPhrase, ex.idHasInline = false, false, false
		}
	})

	if ex.idFormOpen {
		title := locales.SshIdAdd()
		if ex.idEditing != "" {
			title = locales.SshIdEdit()
		}
		settingsGroup(c, pal, title, "", func() {
			ui.Column(c.Key("id-form")).Padding(10, 0).Gap(10).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					formCol(c, pal, locales.SshFieldName(), 1.2, func() {
						textField(c, "id-name", &ex.idName, locales.SshIdNamePlaceholder(), 0, pal)
					})
					ui.Column(c).Gap(4).Shrink(0).Children(func() {
						ui.Text(c, locales.SshIdKind()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
						popup(c, "id-kind", &ex.idKind, sshprofile.IdentityKinds, func(k sshprofile.IdentityKind) string {
							if k == sshprofile.IdentityPassword {
								return locales.SshAuthPassword()
							}
							return locales.SshAuthKey()
						}, 140, pal)
					})
					formCol(c, pal, locales.SshFieldUser(), 0.8, func() {
						textField(c, "id-user", &ex.idUser, "root", 0, pal).Font("monospace")
					})
				})

				if ex.idKind == sshprofile.IdentityPassword {
					ph := locales.SshFieldPasswordPlaceholder()
					if ex.idEditing != "" && ex.idHasPassword {
						ph = locales.SshFieldPasswordSaved()
					}
					formCol(c, pal, locales.SshFieldPassword(), 0, func() {
						passwordField(c, "id-pw", &ex.idPassword, &ex.idShowPass, ph, 0, pal)
					})
				} else {
					ui.Row(c).Gap(8).AlignItems(ui.End).Children(func() {
						formCol(c, pal, locales.SshFieldKeyPath(), 1, func() {
							textField(c, "id-keypath", &ex.idKeyPath, locales.SshFieldKeyPathPlaceholder(), 0, pal).Font("monospace")
						})
						if fieldButton(c, "id-gen-ed25519", locales.SshIdGenerateKey(), false, pal) {
							comment := strings.TrimSpace(ex.idName)
							if comment == "" {
								comment = "kova"
							}
							priv, pub, err := sshprofile.GenerateEd25519Key(comment)
							if err != nil {
								ex.idErr = err.Error()
							} else {
								ex.idPrivatePEM = priv
								ex.idPublicKey = pub
								ex.idKeyPath = ""
								ex.idHasInline = true
								ex.idErr = ""
							}
						}
					})
					ph := locales.SshIdPrivateKeyPlaceholder()
					if ex.idEditing != "" && ex.idHasInline && ex.idPrivatePEM == "" {
						ph = locales.SshFieldPasswordSaved()
					}
					formCol(c, pal, locales.SshIdPrivateKey(), 0, func() {
						textField(c, "id-pem", &ex.idPrivatePEM, ph, 0, pal).Font("monospace")
					})
					if ex.idPublicKey != "" {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, ex.idPublicKey).Font("monospace").FontSize(11).TextColor(pal.textMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Selectable().Tooltip(ex.idPublicKey)
							if fieldButton(c, "id-copy-pub", locales.SshIdCopyPublicKey(), false, pal) {
								a.copyText = ex.idPublicKey
								a.ss.toast = locales.SshIdPublicKeyCopied()
							}
						})
					}
					passPH := locales.SshFieldPassphrasePlaceholder()
					if ex.idEditing != "" && ex.idHasPhrase {
						passPH = locales.SshFieldPasswordSaved()
					}
					formCol(c, pal, locales.SshFieldPassphrase(), 0, func() {
						passwordField(c, "id-phrase", &ex.idPassphrase, &ex.idShowPhrase, passPH, 0, pal)
					})
				}

				if ex.idErr != "" {
					ui.Text(c, ex.idErr).FontSize(12).TextColor(pal.danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if fieldButton(c, "id-cancel", locales.CommonCancel(), false, pal) {
						ex.idFormOpen = false
						ex.idPassword, ex.idPassphrase, ex.idPrivatePEM = "", "", ""
					}
					if fieldButton(c, "id-save", locales.CommonSave(), true, pal) {
						a.saveIdentityDraft()
					}
				})
			})
		})
	}

	settingsGroup(c, pal, locales.SshTabIdentities(), locales.SshIdDetail(), func() {
		if len(a.sshIdentities) == 0 {
			settingRow(c, pal, locales.SshIdNone(), locales.SshIdNoneDetail(), func() {})
			return
		}
		for _, id := range a.sshIdentities {
			item := id
			sub := sshAuthLabel(sshprofile.AuthKey)
			if item.Kind == sshprofile.IdentityPassword {
				sub = sshAuthLabel(sshprofile.AuthPassword)
			} else if item.KeyPath != "" {
				sub += " · " + item.KeyPath
			} else if item.HasInlineKey {
				sub += " · Ed25519 / PEM"
			}
			if item.User != "" {
				sub = item.User + " · " + sub
			}
			settingRow(c, pal, item.Name, sub, func() {
				if item.PublicKey != "" {
					iconButton(c, "copy-pub-"+item.ID, copyIcon, locales.SshIdCopyPublicKey(), pal, func() {
						a.copyText = item.PublicKey
						a.ss.toast = locales.SshIdPublicKeyCopied()
					})
				}
				iconButton(c, "edit-id-"+item.ID, editIcon, locales.HostEdit(), pal, func() {
					ex.idFormOpen = true
					ex.idEditing = item.ID
					ex.idName = item.Name
					ex.idKind = item.Kind
					ex.idUser = item.User
					ex.idKeyPath = item.KeyPath
					ex.idPublicKey = item.PublicKey
					ex.idPrivatePEM, ex.idPassword, ex.idPassphrase, ex.idErr = "", "", "", ""
					ex.idHasPassword = item.HasPassword
					ex.idHasPhrase = item.HasPassphrase
					ex.idHasInline = item.HasInlineKey
				})
				iconButton(c, "del-id-"+item.ID, closeIcon, locales.CommonRemove(), pal, func() {
					a.deleteSSHIdentity(item.ID)
				})
			})
		}
	})
}

func (a *App) saveIdentityDraft() {
	ex := &a.ss.sshExtras
	id := ex.idEditing
	if id == "" {
		id = sshprofile.NewIdentityID()
	}
	pub := ex.idPublicKey
	if ex.idPrivatePEM != "" && pub == "" {
		if derived, err := sshprofile.DerivePublicKey(ex.idPrivatePEM, ex.idPassphrase); err == nil {
			pub = derived
		}
	}
	item := sshprofile.Identity{
		ID:            id,
		Name:          ex.idName,
		Kind:          ex.idKind,
		User:          ex.idUser,
		KeyPath:       ex.idKeyPath,
		PublicKey:     pub,
		HasPassword:   ex.idHasPassword || ex.idPassword != "",
		HasPassphrase: ex.idHasPhrase || ex.idPassphrase != "",
		HasInlineKey:  ex.idHasInline || ex.idPrivatePEM != "",
	}
	if err := sshprofile.ValidateIdentity(item); err != nil {
		ex.idErr = err.Error()
		return
	}
	cfg := a.currentSSHConfig()
	if idx := slices.IndexFunc(cfg.Identities, func(o sshprofile.Identity) bool { return o.ID == item.ID }); idx >= 0 {
		cfg.Identities[idx] = item
	} else {
		cfg.Identities = append(cfg.Identities, item)
	}
	pw, phrase, pem := ex.idPassword, ex.idPassphrase, ex.idPrivatePEM
	store := a.sshSecretStore()
	savePath := a.sshProfilesPath()
	go func() {
		var err error
		if pw != "" {
			err = store.Set(secret.IdentityPasswordKey(item.ID), pw)
		}
		if err == nil && phrase != "" {
			err = store.Set(secret.IdentityPassphraseKey(item.ID), phrase)
		}
		if err == nil && pem != "" {
			err = store.Set(secret.IdentityPrivateKeyKey(item.ID), pem)
		}
		if err == nil {
			err = sshprofile.SaveConfigTo(savePath, cfg)
		}
		a.updateBoth(func() {
			if err != nil {
				ex.idErr = locales.SshSaveFailed(err.Error())
				return
			}
			a.sshIdentities = cfg.Identities
			ex.idFormOpen = false
			ex.idPassword, ex.idPassphrase, ex.idPrivatePEM, ex.idErr = "", "", "", ""
		})
	}()
}

func (a *App) deleteSSHIdentity(id string) {
	cfg := a.currentSSHConfig()
	cfg.Identities = slices.DeleteFunc(cfg.Identities, func(o sshprofile.Identity) bool { return o.ID == id })
	for i := range cfg.Profiles {
		if cfg.Profiles[i].IdentityID == id {
			cfg.Profiles[i].IdentityID = ""
		}
	}
	store := a.sshSecretStore()
	go func() {
		_ = secret.DeleteIdentity(store, id)
		a.saveFullSSHConfig(cfg, nil)
	}()
}

// --- Snippets & Multi-Host Batch Exec sub-tab ---

func (a *App) sshSnippetsTab(c *ui.Context, pal *palette) {
	ex := &a.ss.sshExtras
	ui.Row(c.Key("snip-bar")).Gap(8).AlignItems(ui.Center).Children(func() {
		if fieldButton(c, "snip-add", locales.SshSnippetAdd(), !ex.snipFormOpen, pal) {
			ex.snipFormOpen = true
			ex.snipEditing = ""
			ex.snipName, ex.snipGroup, ex.snipDesc, ex.snipCommand, ex.snipErr = "", "", "", "", ""
		}
		if fieldButton(c, "snip-batch", locales.SshBatchRun(), false, pal) {
			ex.batchOpen = !ex.batchOpen
			if ex.batchTargets == nil {
				ex.batchTargets = map[string]bool{}
			}
		}
	})

	if ex.snipFormOpen {
		title := locales.SshSnippetAdd()
		if ex.snipEditing != "" {
			title = locales.SshSnippetEdit()
		}
		settingsGroup(c, pal, title, "", func() {
			ui.Column(c.Key("snip-form")).Padding(10, 0).Gap(10).Children(func() {
				ui.Row(c).Gap(8).Children(func() {
					formCol(c, pal, locales.SshFieldName(), 1.2, func() {
						textField(c, "sn-name", &ex.snipName, locales.SshSnippetNamePlaceholder(), 0, pal)
					})
					formCol(c, pal, locales.SshFieldGroup(), 0.8, func() {
						textField(c, "sn-group", &ex.snipGroup, locales.SshFieldGroupPlaceholder(), 0, pal)
					})
				})
				formCol(c, pal, locales.SshSnippetCommand(), 0, func() {
					textField(c, "sn-cmd", &ex.snipCommand, locales.SshSnippetCmdPlaceholder(), 0, pal).Font("monospace")
				})
				formCol(c, pal, locales.SshSnippetDesc(), 0, func() {
					textField(c, "sn-desc", &ex.snipDesc, "", 0, pal)
				})
				if ex.snipErr != "" {
					ui.Text(c, ex.snipErr).FontSize(12).TextColor(pal.danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if fieldButton(c, "sn-cancel", locales.CommonCancel(), false, pal) {
						ex.snipFormOpen = false
					}
					if fieldButton(c, "sn-save", locales.CommonSave(), true, pal) {
						a.saveSnippetDraft()
					}
				})
			})
		})
	}

	if ex.batchOpen {
		a.sshBatchExecGroup(c, pal)
	}

	settingsGroup(c, pal, locales.SshTabSnippets(), locales.SshSnippetDetail(), func() {
		if len(a.sshSnippets) == 0 {
			settingRow(c, pal, locales.SshSnippetNone(), locales.SshSnippetNoneDetail(), func() {})
			return
		}
		for _, sn := range a.sshSnippets {
			item := sn
			title := item.Name
			if item.Group != "" {
				title = item.Group + " · " + title
			}
			settingRow(c, pal, title, item.Command, func() {
				if fieldButton(c, "sn-run-"+item.ID, locales.SshBatchRun(), false, pal) {
					ex.batchOpen = true
					ex.batchSnippet = item.ID
					ex.batchCmd = item.Command
					if ex.batchTargets == nil {
						ex.batchTargets = map[string]bool{}
					}
				}
				iconButton(c, "sn-send-"+item.ID, playIcon, locales.SshSnippetSendActive(), pal, func() {
					a.sendCommandToActiveSSH(item.Command, true)
				})
				iconButton(c, "sn-edit-"+item.ID, editIcon, locales.HostEdit(), pal, func() {
					ex.snipFormOpen = true
					ex.snipEditing = item.ID
					ex.snipName = item.Name
					ex.snipGroup = item.Group
					ex.snipDesc = item.Description
					ex.snipCommand = item.Command
					ex.snipErr = ""
				})
				iconButton(c, "sn-del-"+item.ID, closeIcon, locales.CommonRemove(), pal, func() {
					cfg := a.currentSSHConfig()
					cfg.Snippets = slices.DeleteFunc(cfg.Snippets, func(o sshprofile.Snippet) bool { return o.ID == item.ID })
					a.saveFullSSHConfig(cfg, nil)
				})
			})
		}
	})
}

func (a *App) sshBatchExecGroup(c *ui.Context, pal *palette) {
	ex := &a.ss.sshExtras
	if ex.batchTargets == nil {
		ex.batchTargets = map[string]bool{}
	}
	settingsGroup(c, pal, locales.SshBatchTitle(), locales.SshBatchDetail(), func() {
		ui.Column(c.Key("batch-box")).Padding(10, 0).Gap(10).Children(func() {
			formCol(c, pal, locales.SshSnippetCommand(), 0, func() {
				textField(c, "batch-cmd", &ex.batchCmd, locales.SshSnippetCmdPlaceholder(), 0, pal).Font("monospace")
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.SshBatchTargets()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
				ui.Spacer(c)
				if fieldButton(c, "batch-all", locales.SshBatchSelectAll(), false, pal) {
					for _, p := range a.sshProfiles {
						ex.batchTargets[p.ID] = true
					}
				}
				if fieldButton(c, "batch-none", locales.SshBatchClear(), false, pal) {
					ex.batchTargets = map[string]bool{}
				}
			})
			ui.Row(c).Gap(6).Wrap().Children(func() {
				for _, p := range a.sshProfiles {
					pid := p.ID
					sel := ex.batchTargets[pid]
					b := ui.ButtonBase(c.Key("bt-"+pid)).Height(24).Padding(0, 8).Radius(6).AlignItems(ui.Center).Label(p.EffectiveName())
					if sel {
						b.Background(pal.accent.Alpha(0.16)).TextColor(pal.accent)
					} else {
						b.Background(pal.chip).TextColor(pal.textMuted)
					}
					b.Children(func() { ui.Text(c, p.EffectiveName()).FontSize(11.5).FontWeight(500).SingleLine() })
					if b.Clicked() {
						ex.batchTargets[pid] = !sel
					}
				}
			})
			if ex.batchErr != "" {
				ui.Text(c, ex.batchErr).FontSize(12).TextColor(pal.danger)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				if ex.batchBusy {
					ui.Spinner(c).Size(12, 12)
				}
				if fieldButton(c, "batch-go", locales.SshBatchRun(), true, pal) && !ex.batchBusy {
					a.runBatchSSHExec()
				}
			})
			for _, r := range ex.batchResults {
				ok := r.Error == "" && r.ExitCode == 0
				badgeCol := pal.danger
				if ok {
					badgeCol = metricColor("green", pal)
				}
				ui.Column(c.Key("bres-"+r.ProfileID)).Padding(8, 10).Gap(4).Radius(8).Background(pal.chip).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, r.Name).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
						ui.Text(c, fmt.Sprintf("exit %d · %dms", r.ExitCode, r.DurationMs)).Font("monospace").FontSize(10.5).TextColor(badgeCol).SingleLine()
					})
					body := strings.TrimSpace(r.Stdout)
					if r.Error != "" {
						body = r.Error
					} else if r.Stderr != "" {
						if body != "" {
							body += "\n"
						}
						body += strings.TrimSpace(r.Stderr)
					}
					if body != "" {
						ui.Text(c, body).Font("monospace").FontSize(11).TextColor(pal.textMuted).LineHeight(1.35).Selectable()
					}
				})
			}
		})
	})
}

func (a *App) runBatchSSHExec() {
	ex := &a.ss.sshExtras
	cl := a.local().cl
	if cl == nil {
		ex.batchErr = locales.StatusDisconnected()
		return
	}
	cmd := strings.TrimSpace(ex.batchCmd)
	var targets []string
	for _, p := range a.sshProfiles {
		if ex.batchTargets[p.ID] {
			targets = append(targets, p.ID)
		}
	}
	if cmd == "" || len(targets) == 0 {
		ex.batchErr = locales.SshBatchNeedInput()
		return
	}
	ex.batchErr = ""
	ex.batchBusy = true
	ex.batchResults = nil
	go func() {
		var res proto.SSHExecResult
		err := cl.Call("ssh.exec", proto.SSHExecParams{
			ProfileIDs: targets,
			Command:    cmd,
			TimeoutSec: 60,
		}, &res)
		a.updateBoth(func() {
			ex.batchBusy = false
			if err != nil {
				ex.batchErr = err.Error()
				return
			}
			ex.batchResults = res.Results
		})
	}()
}

func (a *App) saveSnippetDraft() {
	ex := &a.ss.sshExtras
	id := ex.snipEditing
	if id == "" {
		id = sshprofile.NewSnippetID()
	}
	sn := sshprofile.Snippet{
		ID:          id,
		Name:        ex.snipName,
		Group:       ex.snipGroup,
		Command:     ex.snipCommand,
		Description: ex.snipDesc,
	}
	if err := sshprofile.ValidateSnippet(sn); err != nil {
		ex.snipErr = err.Error()
		return
	}
	cfg := a.currentSSHConfig()
	if idx := slices.IndexFunc(cfg.Snippets, func(o sshprofile.Snippet) bool { return o.ID == sn.ID }); idx >= 0 {
		cfg.Snippets[idx] = sn
	} else {
		cfg.Snippets = append(cfg.Snippets, sn)
	}
	a.saveFullSSHConfig(cfg, func() {
		ex.snipFormOpen = false
		ex.snipErr = ""
	})
}

// --- Port Forwards sub-tab ---

func (a *App) refreshSSHForwards() {
	cl := a.local().cl
	if cl == nil {
		return
	}
	go func() {
		var list []proto.SSHForwardStatus
		if err := cl.Call("ssh.forwards.list", nil, &list); err == nil {
			a.updateBoth(func() {
				a.ss.sshExtras.fwdStatuses = list
				a.ss.sshExtras.fwdLoaded = true
			})
		}
	}()
}

func (a *App) sshForwardsTab(c *ui.Context, pal *palette) {
	ex := &a.ss.sshExtras
	if !ex.fwdLoaded {
		ex.fwdLoaded = true
		a.refreshSSHForwards()
	}
	ui.Row(c.Key("fwd-bar")).Gap(8).AlignItems(ui.Center).Children(func() {
		if fieldButton(c, "fwd-add", locales.SshFwdAdd(), !ex.fwdFormOpen, pal) {
			ex.fwdFormOpen = true
			ex.fwdEditing = ""
			ex.fwdName, ex.fwdErr = "", ""
			ex.fwdKind = sshprofile.ForwardLocal
			ex.fwdBindAddr = "127.0.0.1"
			ex.fwdLocalPort = ""
			ex.fwdRemoteHost = "127.0.0.1"
			ex.fwdRemotePort = ""
			ex.fwdAutoStart = false
			if len(a.sshProfiles) > 0 {
				ex.fwdProfileID = a.sshProfiles[0].ID
			}
		}
		if fieldButton(c, "fwd-refresh", locales.SftpRefresh(), false, pal) {
			a.refreshSSHForwards()
		}
	})

	if ex.fwdFormOpen {
		settingsGroup(c, pal, locales.SshFwdAdd(), "", func() {
			ui.Column(c.Key("fwd-form")).Padding(10, 0).Gap(10).Children(func() {
				ui.Row(c).Gap(8).Children(func() {
					formCol(c, pal, locales.SshFieldName(), 1, func() {
						textField(c, "fw-name", &ex.fwdName, "Postgres / SOCKS5", 0, pal)
					})
					ui.Column(c).Gap(4).Shrink(0).Children(func() {
						ui.Text(c, locales.SshFwdKind()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
						popup(c, "fw-kind", &ex.fwdKind, sshprofile.ForwardKinds, func(k sshprofile.ForwardKind) string {
							switch k {
							case sshprofile.ForwardRemote:
								return locales.SshFwdRemote()
							case sshprofile.ForwardDynamic:
								return locales.SshFwdDynamic()
							default:
								return locales.SshFwdLocal()
							}
						}, 170, pal)
					})
				})
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, locales.SshFwdServer()).FontSize(11.5).FontWeight(500).TextColor(pal.textMuted)
					var pids []string
					plabels := map[string]string{}
					for _, p := range a.sshProfiles {
						pids = append(pids, p.ID)
						plabels[p.ID] = p.EffectiveName() + " (" + p.Host + ")"
					}
					if len(pids) > 0 {
						if !slices.Contains(pids, ex.fwdProfileID) {
							ex.fwdProfileID = pids[0]
						}
						popup(c, "fw-prof", &ex.fwdProfileID, pids, func(id string) string { return plabels[id] }, 280, pal)
					}
				})
				ui.Row(c).Gap(8).Children(func() {
					formCol(c, pal, locales.SshFwdBindAddr(), 1, func() {
						textField(c, "fw-bind", &ex.fwdBindAddr, "127.0.0.1", 0, pal).Font("monospace")
					})
					formCol(c, pal, locales.SshFwdLocalPort(), 0.7, func() {
						textField(c, "fw-lport", &ex.fwdLocalPort, "5432", 0, pal).Font("monospace")
					})
					if ex.fwdKind != sshprofile.ForwardDynamic {
						formCol(c, pal, locales.SshFwdRemoteHost(), 1, func() {
							textField(c, "fw-rhost", &ex.fwdRemoteHost, "127.0.0.1", 0, pal).Font("monospace")
						})
						formCol(c, pal, locales.SshFwdRemotePort(), 0.7, func() {
							textField(c, "fw-rport", &ex.fwdRemotePort, "5432", 0, pal).Font("monospace")
						})
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					toggle(c.Key("fw-auto"), &ex.fwdAutoStart, pal)
					ui.Text(c, locales.SshFwdAutoStart()).FontSize(12.5).TextColor(pal.text)
				})
				if ex.fwdErr != "" {
					ui.Text(c, ex.fwdErr).FontSize(12).TextColor(pal.danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if fieldButton(c, "fw-cancel", locales.CommonCancel(), false, pal) {
						ex.fwdFormOpen = false
					}
					if fieldButton(c, "fw-save", locales.CommonSave(), true, pal) {
						a.saveForwardDraft()
					}
				})
			})
		})
	}

	statusByID := map[string]proto.SSHForwardStatus{}
	for _, st := range ex.fwdStatuses {
		statusByID[st.ID] = st
	}
	settingsGroup(c, pal, locales.SshTabForwards(), locales.SshFwdDetail(), func() {
		if len(a.sshForwards) == 0 {
			settingRow(c, pal, locales.SshFwdNone(), locales.SshFwdNoneDetail(), func() {})
			return
		}
		for _, f := range a.sshForwards {
			rule := f
			st := statusByID[rule.ID]
			sub := rule.Summary()
			if p := sshprofile.Find(a.sshProfiles, rule.ProfileID); p != nil {
				sub = p.EffectiveName() + " · " + sub
			}
			if st.Running {
				sub += fmt.Sprintf(" · %d active", st.ActiveConns)
			} else if st.Error != "" {
				sub += " · " + st.Error
			}
			busy := ex.fwdBusy != nil && ex.fwdBusy[rule.ID]
			settingRow(c, pal, rule.Name, sub, func() {
				if busy {
					ui.Spinner(c).Size(12, 12)
				} else if st.Running {
					if fieldButton(c, "fw-stop-"+rule.ID, locales.SshMonitorDockerStop(), false, pal) {
						a.toggleSSHForward(rule.ID, false)
					}
				} else {
					if fieldButton(c, "fw-start-"+rule.ID, locales.SshMonitorDockerStart(), true, pal) {
						a.toggleSSHForward(rule.ID, true)
					}
				}
				iconButton(c, "fw-del-"+rule.ID, closeIcon, locales.CommonRemove(), pal, func() {
					a.toggleSSHForward(rule.ID, false)
					cfg := a.currentSSHConfig()
					cfg.PortForwards = slices.DeleteFunc(cfg.PortForwards, func(o sshprofile.PortForward) bool { return o.ID == rule.ID })
					a.saveFullSSHConfig(cfg, a.refreshSSHForwards)
				})
			})
		}
	})
}

func (a *App) saveForwardDraft() {
	ex := &a.ss.sshExtras
	lp, _ := strconv.Atoi(strings.TrimSpace(ex.fwdLocalPort))
	rp, _ := strconv.Atoi(strings.TrimSpace(ex.fwdRemotePort))
	id := ex.fwdEditing
	if id == "" {
		id = sshprofile.NewForwardID()
	}
	rule := sshprofile.PortForward{
		ID:         id,
		Name:       ex.fwdName,
		ProfileID:  ex.fwdProfileID,
		Kind:       ex.fwdKind,
		BindAddr:   ex.fwdBindAddr,
		LocalPort:  lp,
		RemoteHost: ex.fwdRemoteHost,
		RemotePort: rp,
		AutoStart:  ex.fwdAutoStart,
	}
	if err := sshprofile.ValidateForward(rule); err != nil {
		ex.fwdErr = err.Error()
		return
	}
	cfg := a.currentSSHConfig()
	if idx := slices.IndexFunc(cfg.PortForwards, func(o sshprofile.PortForward) bool { return o.ID == rule.ID }); idx >= 0 {
		cfg.PortForwards[idx] = rule
	} else {
		cfg.PortForwards = append(cfg.PortForwards, rule)
	}
	a.saveFullSSHConfig(cfg, func() {
		ex.fwdFormOpen = false
		ex.fwdErr = ""
		a.refreshSSHForwards()
	})
}

func (a *App) toggleSSHForward(id string, start bool) {
	cl := a.local().cl
	if cl == nil {
		return
	}
	ex := &a.ss.sshExtras
	if ex.fwdBusy == nil {
		ex.fwdBusy = map[string]bool{}
	}
	ex.fwdBusy[id] = true
	go func() {
		var err error
		if start {
			err = cl.Call("ssh.forwards.start", proto.SSHForwardParams{ID: id}, nil)
		} else {
			err = cl.Call("ssh.forwards.stop", proto.SSHForwardParams{ID: id}, nil)
		}
		a.updateBoth(func() {
			delete(ex.fwdBusy, id)
			if err != nil {
				a.ss.toast = err.Error()
			}
			a.refreshSSHForwards()
		})
	}()
}

// --- AES-256-GCM Encrypted Backup & Restore sub-tab ---

func (a *App) sshBackupTab(c *ui.Context, pal *palette) {
	ex := &a.ss.sshExtras
	if !ex.expInited {
		ex.expInited = true
		ex.expProfiles, ex.expIdentities, ex.expSnippets, ex.expForwards, ex.expSecrets = true, true, true, true, true
		ex.impProfiles, ex.impIds, ex.impSnippets, ex.impForwards, ex.impSecrets = true, true, true, true, true
		ex.impMode = sshbackup.ImportMerge
	}

	settingsGroup(c, pal, locales.SshBackupExportTitle(), locales.SshBackupExportDetail(), func() {
		ui.Column(c.Key("bak-exp")).Padding(10, 0).Gap(10).Children(func() {
			ui.Row(c).Gap(14).Wrap().Children(func() {
				backupToggle(c, pal, "ep", &ex.expProfiles, locales.SshTabServers())
				backupToggle(c, pal, "ei", &ex.expIdentities, locales.SshTabIdentities())
				backupToggle(c, pal, "es", &ex.expSnippets, locales.SshTabSnippets())
				backupToggle(c, pal, "ef", &ex.expForwards, locales.SshTabForwards())
				backupToggle(c, pal, "ek", &ex.expSecrets, locales.SshBackupIncludeSecrets())
			})
			formCol(c, pal, locales.SshBackupPassphrase(), 0, func() {
				passwordField(c, "bak-epw", &ex.expPass, &ex.expShowPass, locales.SshBackupPassphrasePlaceholder(), 0, pal)
			})
			if ex.expErr != "" {
				ui.Text(c, ex.expErr).FontSize(12).TextColor(pal.danger)
			}
			ui.Row(c).Justify(ui.End).Children(func() {
				if fieldButton(c, "bak-exp-btn", locales.SshBackupExportBtn(), true, pal) {
					a.exportSSHBackup()
				}
			})
		})
	})

	settingsGroup(c, pal, locales.SshBackupImportTitle(), locales.SshBackupImportDetail(), func() {
		ui.Column(c.Key("bak-imp")).Padding(10, 0).Gap(10).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if fieldButton(c, "bak-pick", locales.SshBackupChooseFile(), ex.impInfo == nil, pal) {
					a.chooseSSHBackupFile()
				}
				if ex.impPath != "" {
					ui.Text(c, proto.ShortDir(ex.impPath)).Font("monospace").FontSize(11.5).TextColor(pal.textMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}
			})

			if ex.impInfo != nil && ex.impPayload == nil {
				if ex.impInfo.Encrypted {
					ui.Row(c).Gap(8).AlignItems(ui.End).Children(func() {
						formCol(c, pal, locales.SshBackupPassphrase(), 1, func() {
							passwordField(c, "bak-ipw", &ex.impPass, &ex.impShowPass, locales.SshBackupPassphrasePlaceholder(), 0, pal).OnSubmit(a.decryptSSHBackup)
						})
						if fieldButton(c, "bak-unlock", locales.SshBackupUnlock(), true, pal) {
							a.decryptSSHBackup()
						}
					})
				}
			}

			if ex.impPayload != nil {
				opts := sshbackup.ImportOptions{
					Mode: ex.impMode,
					Categories: sshbackup.Categories{
						Profiles:   ex.impProfiles,
						Identities: ex.impIds,
						Snippets:   ex.impSnippets,
						Forwards:   ex.impForwards,
						Secrets:    ex.impSecrets,
					},
				}
				prev := sshbackup.Preview(a.currentSSHConfig(), *ex.impPayload, opts)
				ui.Row(c).Gap(14).Wrap().Children(func() {
					backupToggle(c, pal, "ip", &ex.impProfiles, fmt.Sprintf("%s (%d)", locales.SshTabServers(), len(ex.impPayload.Profiles)))
					backupToggle(c, pal, "ii", &ex.impIds, fmt.Sprintf("%s (%d)", locales.SshTabIdentities(), len(ex.impPayload.Identities)))
					backupToggle(c, pal, "is", &ex.impSnippets, fmt.Sprintf("%s (%d)", locales.SshTabSnippets(), len(ex.impPayload.Snippets)))
					backupToggle(c, pal, "if", &ex.impForwards, fmt.Sprintf("%s (%d)", locales.SshTabForwards(), len(ex.impPayload.PortForwards)))
					if len(ex.impPayload.Secrets) > 0 {
						backupToggle(c, pal, "ik", &ex.impSecrets, fmt.Sprintf("%s (%d)", locales.SshBackupIncludeSecrets(), len(ex.impPayload.Secrets)))
					}
				})
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					popup(c, "imp-mode", &ex.impMode, []sshbackup.ImportMode{sshbackup.ImportMerge, sshbackup.ImportReplace}, func(m sshbackup.ImportMode) string {
						if m == sshbackup.ImportReplace {
							return locales.SshBackupModeReplace()
						}
						return locales.SshBackupModeMerge()
					}, 160, pal)
					ui.Text(c, locales.SshBackupPreviewSummary(prev.TotalItems(), prev.SecretsIncluded)).FontSize(12).TextColor(pal.textMuted)
					ui.Spacer(c)
					if fieldButton(c, "bak-apply", locales.SshBackupApply(), true, pal) {
						a.applySSHBackupImport(opts)
					}
				})
			}

			if ex.impErr != "" {
				ui.Text(c, ex.impErr).FontSize(12).TextColor(pal.danger)
			}
		})
	})
}

func backupToggle(c *ui.Context, pal *palette, key string, v *bool, label string) {
	ui.Row(c.Key("bt-"+key)).Gap(6).AlignItems(ui.Center).Children(func() {
		toggle(c.Key("t"), v, pal)
		ui.Text(c, label).FontSize(12).TextColor(pal.text).SingleLine()
	})
}

func (a *App) exportSSHBackup() {
	ex := &a.ss.sshExtras
	ex.expErr = ""
	opts := sshbackup.ExportOptions{
		Passphrase: ex.expPass,
		Categories: sshbackup.Categories{
			Profiles:   ex.expProfiles,
			Identities: ex.expIdentities,
			Snippets:   ex.expSnippets,
			Forwards:   ex.expForwards,
			Secrets:    ex.expSecrets,
		},
	}
	if opts.Categories.Secrets && strings.TrimSpace(opts.Passphrase) == "" {
		ex.expErr = locales.SshBackupNeedPassphrase()
		return
	}
	cfg := a.currentSSHConfig()
	store := a.sshSecretStore()
	parent := a.setWin
	defaultName := fmt.Sprintf("kova-backup-%s.kovabackup.json", time.Now().Format("20060102"))
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            parent,
			Title:             locales.SshBackupExportTitle(),
			DefaultPath:       defaultName,
			CreateDirectories: true,
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		raw, err := sshbackup.Export(cfg, store, opts)
		if err == nil {
			err = os.WriteFile(dst, raw, 0o600)
		}
		a.updateBoth(func() {
			if err != nil {
				ex.expErr = err.Error()
				return
			}
			ex.expPass = ""
			a.ss.toast = locales.SshBackupExported()
		})
	}()
}

func (a *App) chooseSSHBackupFile() {
	ex := &a.ss.sshExtras
	parent := a.setWin
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: parent,
			Title:  locales.SshBackupImportTitle(),
		})
		if err != nil || len(paths) == 0 {
			return
		}
		raw, err := os.ReadFile(paths[0])
		if err != nil {
			a.updateBoth(func() { ex.impErr = err.Error() })
			return
		}
		info, err := sshbackup.Inspect(raw)
		if err != nil {
			a.updateBoth(func() { ex.impErr = err.Error() })
			return
		}
		var plain *sshbackup.Payload
		if !info.Encrypted {
			if p, oerr := sshbackup.Open(raw, ""); oerr == nil {
				plain = &p
			} else {
				err = oerr
			}
		}
		a.updateBoth(func() {
			if err != nil {
				ex.impErr = err.Error()
				return
			}
			ex.impRaw = raw
			ex.impPath = paths[0]
			ex.impInfo = &info
			ex.impPayload = plain
			ex.impPass = ""
			ex.impErr = ""
		})
	}()
}

func (a *App) decryptSSHBackup() {
	ex := &a.ss.sshExtras
	raw := ex.impRaw
	pass := ex.impPass
	go func() {
		pay, err := sshbackup.Open(raw, pass)
		a.updateBoth(func() {
			if err != nil {
				ex.impErr = err.Error()
				return
			}
			ex.impPayload = &pay
			ex.impPass = ""
			ex.impErr = ""
		})
	}()
}

func (a *App) applySSHBackupImport(opts sshbackup.ImportOptions) {
	ex := &a.ss.sshExtras
	if ex.impPayload == nil {
		return
	}
	cur := a.currentSSHConfig()
	pay := *ex.impPayload
	store := a.sshSecretStore()
	savePath := a.sshProfilesPath()
	go func() {
		next, prev, err := sshbackup.Apply(cur, pay, opts, store)
		if err == nil {
			err = sshprofile.SaveConfigTo(savePath, next)
		}
		a.updateBoth(func() {
			if err != nil {
				ex.impErr = err.Error()
				return
			}
			a.sshProfiles = next.Profiles
			a.sshIdentities = next.Identities
			a.sshSnippets = next.Snippets
			a.sshForwards = next.PortForwards
			a.sshLoaded = true
			ex.impRaw, ex.impPath, ex.impInfo, ex.impPayload, ex.impErr = nil, "", nil, nil, ""
			a.ss.toast = locales.SshBackupImported(prev.TotalItems())
		})
	}()
}
