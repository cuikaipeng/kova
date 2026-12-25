package main

import (
	"bytes"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kero/internal/client"
	"kero/internal/git"
	"kero/internal/proto"

	"kero/locales"
)

// The Files tab is the tree of the worktree of the pane the user is in,
// else of its directory, as kerod lists it (fs.list), a folder at a time
// as the user unfolds it: what git ignores shows faded, and .git not at
// all. A click on a file opens it in the viewer, as text the user edits
// (edits.go), which follows the file as it changes.

// filesState is the Files tab's.
type filesState struct {
	// dirs are the folders listed, open the folders unfolded, by host and
	// path (filesKey); places the trees' places, by host and root.
	dirs   map[string]*dirList
	open   map[string]bool
	places map[string]*ui.ListState
	// gen counts the times the tab came to show, each of which lists its
	// folders anew; shown tells it shows this frame, and showed that it
	// did the frame before.
	gen           int
	shown, showed bool
	// edit is the name the user types in the tree (files_ops.go).
	edit *nameEdit
	// SFTP navigation and transfer state for built-in SSH panes.
	sftpRoots       map[string]string
	sftpLastTermDir map[string]string
	sftpPathEdit    string
	sftpPathKey     string
	sftpTransfers   []*sftpTransfer
}

// dirList is a folder as kerod listed it.
type dirList struct {
	entries []proto.FSEntry
	err     string
	busy    bool
	stamp   string // the worktree's status it was listed at (gitStamp)
	gen     int
	fetched time.Time
}

// fileItem is a row of the tree: a file or a folder, depth folders in, or
// why a folder shows nothing, err, or the field the user types a name in,
// edit.
type fileItem struct {
	proto.FSEntry
	path      string // on the host
	rel       string // in the root, with slashes
	parent    string // the folder it is in, on the host
	parentRel string
	depth     int
	open      bool
	err       string
	edit      bool
}

// fileDrag is a file or folder of the tree dragged onto a pane, which
// types its path there (insertPath).
type fileDrag struct{ host, path string }

// fileView is a file the viewer shows, as its text.
type fileView struct {
	pane  string // a pane of the host it is on
	path  string // on the host
	rel   string // in the Files' root, which its header shows
	st    *editor.State
	hash  string // of the file as its text shows it (git.Hash)
	edits edited
	err   string
	// gone, large and binary say why it shows no text: there is no file
	// there any more, or one too large, or one that isn't text.
	gone, large, binary bool
	busy                bool
	stamp               string
	fetched             time.Time
}

// maxView bounds the files the viewer shows as text.
const maxView = 4 << 20

// filesKey keys a path of a host.
func filesKey(h *host, p string) string { return h.name + "\x00" + p }

// filesKeyFor keys a path scoped to an SSH pane when p is an SSH pane, else
// its host, so multiple SSH sessions never collide on paths like /etc or /tmp.
func filesKeyFor(h *host, p *proto.Pane, dir string) string {
	if p != nil && p.IsSSH() {
		return "ssh:" + p.ID + "\x00" + dir
	}
	return filesKey(h, dir)
}

func filesJoin(h *host, p *proto.Pane, dir, name string) string {
	if p != nil && p.IsSSH() {
		return path.Join(dir, name)
	}
	return h.joinPath(dir, name)
}

// filesRoot is the folder the Files tab shows, and the pane it is of: the
// worktree of the one the user is in, else its directory (or browsed SFTP
// root for an SSH pane).
func (a *App) filesRoot(s *proto.Session) (*proto.Pane, string) {
	if p := s.PaneByID(a.focusOf(s)); p != nil && p.IsSSH() {
		fs := &a.side.files
		if p.Dir != "" {
			if fs.sftpLastTermDir == nil {
				fs.sftpLastTermDir = map[string]string{}
			}
			if prev, ok := fs.sftpLastTermDir[p.ID]; !ok || prev != p.Dir {
				fs.sftpLastTermDir[p.ID] = p.Dir
				if fs.sftpRoots == nil {
					fs.sftpRoots = map[string]string{}
				}
				// Automatically follow terminal cd changes unless the user already
				// manually navigated SFTP before the initial terminal Dir arrived.
				if ok || fs.sftpRoots[p.ID] == "" || fs.sftpRoots[p.ID] == "~" || fs.sftpRoots[p.ID] == p.SSH.Home {
					if ok && fs.sftpRoots[p.ID] != p.Dir {
						fs.gen++
					}
					fs.sftpRoots[p.ID] = p.Dir
				}
			}
		}
		if r := fs.sftpRoots[p.ID]; r != "" {
			return p, r
		}
		if p.Dir != "" {
			return p, p.Dir
		}
		if p.SSH.Home != "" {
			return p, p.SSH.Home
		}
		return p, "~"
	}
	p := withGit(s, s.PaneByID(a.focusOf(s)))
	switch {
	case p == nil:
		return nil, ""
	case p.Git != nil:
		return p, p.Git.Root
	case p.ProcessDir != "":
		return p, p.ProcessDir
	}
	return p, p.Dir
}

// filesSide is the Files tab: the root's tree, a folder listed as it
// unfolds, and again as the worktree changes.
func (a *App) filesSide(c *ui.Context, pal *palette, s *proto.Session) {
	fs := &a.side.files
	if !fs.showed {
		fs.gen++
	}
	fs.shown, fs.showed = true, true
	p, root := a.filesRoot(s)
	if root == "" {
		a.sideMessage(c, pal, locales.FilesNoFolder(), "")
		return
	}
	isSSH := p != nil && p.IsSSH()
	if isSSH && p.SSH.State != "connected" {
		if p.SSH.State == "connecting" {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Spinner(c)
				ui.Text(c, locales.SshConnecting()).FontSize(12.5).TextColor(pal.textMuted)
			})
			return
		}
		ui.Column(c).Grow(1).Center().Padding(20).Gap(10).Children(func() {
			ui.Text(c, locales.SftpDisconnected()).FontSize(13.5).FontWeight(600).TextColor(pal.text)
			ui.Text(c, locales.SftpDisconnectedDetail()).FontSize(12.5).TextColor(pal.textMuted).TextAlign(ui.Center).LineHeight(1.4)
			if button(c, "sftp-reconnect-"+p.ID, locales.SshReconnect(), "", true, pal) {
				a.reconnectSSHPane(p.ID, nil)
			}
		})
		return
	}
	h := a.hostOf(p.ID)
	if fs.dirs == nil || len(fs.dirs) > 2000 {
		fs.dirs = map[string]*dirList{}
	}
	if fs.open == nil {
		fs.open = map[string]bool{}
	}
	stamp := gitStamp(p.Git)
	working := sessionWorking(s)
	if working && !isSSH {
		c.After(5 * time.Second)
	}
	asking := 0
	for _, l := range fs.dirs {
		if l.busy {
			asking++
		}
	}
	// The folders shown, listed again as the worktree's status changes,
	// as the tab shows anew, and every few seconds while an agent works,
	// a few at a time.
	list := func(dir string) *dirList {
		l := fs.dirs[filesKeyFor(h, p, dir)]
		stale := l == nil || !l.busy && (l.stamp != stamp || l.gen != fs.gen || !isSSH && working && time.Since(l.fetched) > 5*time.Second)
		if stale && asking < 4 && h.cl != nil {
			asking++
			l = a.fetchDir(h, p, dir, p.Git != nil, stamp)
		}
		return l
	}
	var items []fileItem
	var walk func(dir, rel string, depth int)
	walk = func(dir, rel string, depth int) {
		l := list(dir)
		if l == nil || l.entries == nil && l.err == "" {
			return
		}
		if l.err != "" && l.entries == nil {
			items = append(items, fileItem{path: dir, rel: rel + "/!", depth: depth, err: l.err})
			return
		}
		// A new entry's name, at the top of its folder.
		if e := fs.edit; e != nil && e.op != editRename && e.host == h.name && (!isSSH || e.pane == p.ID) && e.dir == dir {
			items = append(items, fileItem{FSEntry: proto.FSEntry{Dir: e.op == editNewFolder}, rel: rel + "/+", parent: dir, parentRel: rel, depth: depth, edit: true})
		}
		for _, e := range l.entries {
			if e.Dir && e.Name == ".git" {
				continue
			}
			it := fileItem{FSEntry: e, path: filesJoin(h, p, dir, e.Name), rel: path.Join(rel, e.Name), parent: dir, parentRel: rel, depth: depth}
			it.open = e.Dir && fs.open[filesKeyFor(h, p, it.path)]
			it.edit = fs.edit != nil && fs.edit.op == editRename && fs.edit.host == h.name && (!isSSH || fs.edit.pane == p.ID) && fs.edit.path == it.path
			items = append(items, it)
			if it.open {
				walk(it.path, it.rel, depth+1)
			}
		}
	}
	walk(root, "", 0)

	if isSSH {
		pathKey := p.ID + "\x00" + root
		if fs.sftpPathKey != pathKey {
			fs.sftpPathKey = pathKey
			fs.sftpPathEdit = root
		}
		ui.Column(c.Key("sftp-head")).Shrink(0).Padding(0, 10, 6, 12).Gap(4).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				textField(c, "sftp-path", &fs.sftpPathEdit, locales.SftpPathPlaceholder(), 0, pal).Font("monospace").OnSubmit(func() {
					a.setSFTPRoot(p.ID, fs.sftpPathEdit)
				})
				dualOpen := a.isSFTPDualOpen(s)
				dualTip := a.tip(locales.SftpDualOpen(), "sftpDual.toggle")
				if dualOpen {
					dualTip = a.tip(locales.SftpDualBack(), "sftpDual.toggle")
				}
				dualBtn := ui.ButtonBase(c.Key("sftp-dual")).Size(28, 26).Radius(6).Center().TextColor(pal.textMuted).Label(locales.SftpDualOpen()).Tooltip(dualTip)
				switch {
				case dualOpen:
					dualBtn.Background(pal.accent.Alpha(0.14)).TextColor(pal.accent)
				case dualBtn.Hovered():
					dualBtn.Background(pal.rowHover).TextColor(pal.text)
				}
				dualBtn.Children(func() { ui.Icon(c, dualPaneIcon).Size(16, 16) })
				if dualBtn.Clicked() {
					a.toggleSFTPDual()
				}
			})
			ui.Row(c).Height(26).Gap(0).AlignItems(ui.Center).Children(func() {
				iconButton(c, "sftp-up", upFolderIcon, locales.SftpGoUp(), pal, func() {
					parent := path.Dir(root)
					if parent == "" || parent == "." {
						parent = "/"
					}
					a.setSFTPRoot(p.ID, parent)
				})
				iconButton(c, "sftp-home", homeIcon, locales.SftpGoHome(), pal, func() {
					home := p.SSH.Home
					if home == "" {
						home = "~"
					}
					a.setSFTPRoot(p.ID, home)
				})
				rootBtn := ui.ButtonBase(c.Key("sftp-root")).Size(24, 24).Radius(6).Center().TextColor(pal.textMuted).Label(locales.SftpGoRoot()).Tooltip(locales.SftpGoRoot())
				if rootBtn.Hovered() {
					rootBtn.Background(pal.rowHover).TextColor(pal.text)
				}
				rootBtn.Children(func() { ui.Text(c, "/").Font("monospace").FontSize(12.5).FontWeight(600) })
				if rootBtn.Clicked() {
					a.setSFTPRoot(p.ID, "/")
				}
				iconButton(c, "sftp-refresh", reloadIcon, locales.SftpRefresh(), pal, func() { fs.gen++ })
				ui.Spacer(c)
				iconButton(c, "sftp-upload", uploadIcon, locales.SftpUpload(), pal, func() { a.sftpUploadPrompt(p.ID, root) })
				iconButton(c, "sftp-upload-folder", uploadFolderIcon, locales.SftpUploadFolder(), pal, func() { a.sftpUploadFolderPrompt(p.ID, root) })
				iconButton(c, "new-file", newFileIcon, locales.FilesNewFile(), pal, func() { a.startCreate(s, p.ID, root, "", false) })
				iconButton(c, "new-folder", newFolderIcon, locales.FilesNewFolder(), pal, func() { a.startCreate(s, p.ID, root, "", true) })
				iconButton(c, "fold-folders", collapseIcon, locales.FilesCollapseFolders(), pal, func() {
					prefix := filesKeyFor(h, p, root)
					for k := range fs.open {
						if strings.HasPrefix(k, prefix) {
							delete(fs.open, k)
						}
					}
				})
			})
			if !a.isSFTPDualOpen(s) {
				a.sftpTransfersView(c, pal, p.ID)
			}
		})
	} else {
		ui.Row(c.Key("root")).Height(28).Shrink(0).Padding(0, 10, 6, 16).Gap(0).AlignItems(ui.Center).Children(func() {
			ui.Text(c, h.shortDir(root)).FontSize(12.5).TextColor(pal.textFaint).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(root)
			iconButton(c, "new-file", newFileIcon, locales.FilesNewFile(), pal, func() { a.startCreate(s, p.ID, root, "", false) })
			iconButton(c, "new-folder", newFolderIcon, locales.FilesNewFolder(), pal, func() { a.startCreate(s, p.ID, root, "", true) })
			iconButton(c, "fold-folders", collapseIcon, locales.FilesCollapseFolders(), pal, func() {
				prefix := filesKey(h, root)
				for k := range fs.open {
					if strings.HasPrefix(k, prefix) {
						delete(fs.open, k)
					}
				}
			})
		})
	}
	if l := fs.dirs[filesKeyFor(h, p, root)]; l == nil || l.entries == nil {
		switch {
		case l != nil && l.err != "" && !l.busy:
			a.sideMessage(c, pal, locales.FilesCantReadFolder(), l.err)
		case h.cl != nil:
			ui.Column(c).Grow(1).Center().Children(func() { ui.Spinner(c) })
		}
		return
	}

	if fs.places == nil {
		fs.places = map[string]*ui.ListState{}
	}
	ls := fs.places[filesKeyFor(h, p, root)]
	if ls == nil {
		ls = &ui.ListState{}
		fs.places[filesKeyFor(h, p, root)] = ls
	}
	ls.Key = func(i int) any { return treeKey{root + "\x00" + items[i].rel, items[i].Dir} }
	var shown string
	if v := a.viewOf(s); v != nil && v.kind == sideFiles && v.file != nil {
		shown = v.file.path
	}
	sid, pid := s.ID, p.ID
	tree := ui.List(c.Key("files"), ls, len(items), func(i int) {
		it := items[i]
		switch {
		case it.edit:
			a.nameRow(c, pal, it)
		case it.err != "":
			ui.Text(c, it.err).FontSize(12).TextColor(pal.textFaint).SingleLine().Ellipsis("…").Padding(4, 8, 4, 6+12*float32(it.depth)+28).Tooltip(it.err)
		case it.Dir:
			key := filesKeyFor(h, p, it.path)
			var onDoubleClick func()
			if isSSH {
				targetDir := it.path
				onDoubleClick = func() {
					delete(fs.open, key)
					a.defer_(func() { a.setSFTPRoot(pid, targetDir) })
				}
			}
			row := a.treeFolder(c, pal, it.Name, it.rel, it.depth, it.open, it.Ignored, func() {
				if it.open {
					delete(fs.open, key)
				} else {
					fs.open[key] = true
				}
			}, onDoubleClick)
			row.ContextMenu(func(m *ui.Menu) { a.entryMenu(m, s, pid, it) })
			row.Drag(fileDrag{host: h.name, path: it.path})
			a.dropTarget(row, pal, pid, it.path)
		default:
			row := a.treeEntry(c, pal, it, it.path == shown, func() {
				s := a.session(sid)
				if s == nil {
					return
				}
				v := a.side.views[sid]
				if v != nil && v.file != nil && v.file.path == it.path {
					a.openView(s, sideFiles, nil) // the one it shows
					a.focusViewer()
					return
				}
				// In the place of the one it shows, saved first.
				var ts []editTarget
				if v != nil && v.file != nil {
					if t := a.fileTarget(v.file); t.dirty() {
						ts = append(ts, t)
					}
				}
				a.askToSave(ts, func() {
					if s := a.session(sid); s != nil {
						a.openView(s, sideFiles, &fileView{pane: pid, path: it.path, rel: it.rel})
						a.focusViewer()
					}
				})
			})
			row.ContextMenu(func(m *ui.Menu) { a.entryMenu(m, s, pid, it) })
			row.Drag(fileDrag{host: h.name, path: it.path})
			a.dropTarget(row, pal, pid, it.parent)
		}
	}).Grow(1).MinHeight(0).Padding(0, 10, 16, 10)
	// Dropped below the rows, files go into the root.
	a.dropTarget(tree, pal, pid, root)
}

// dropTarget makes an element of the Files tab take files dropped from
// the file manager, which go into dir (dropInto), showing it would while
// they are over it.
func (a *App) dropTarget(e ui.Element, pal *palette, pane, dir string) {
	if a.confirm != nil && a.confirm.open {
		return
	}
	if files := e.DroppedFiles(); len(files) > 0 {
		files = slices.Clone(files)
		a.defer_(func() { a.dropInto(pane, dir, files) })
	}
	if e.FileDragOver() {
		e.Background(pal.accent.Alpha(0.12))
	}
}

// treeEntry is a file of the Files tab's tree, which a click opens in the
// viewer; faded, it is one git ignores.
func (a *App) treeEntry(c *ui.Context, pal *palette, it fileItem, current bool, open func()) ui.Element {
	row := treeRow(c, pal, it.depth, current).Tooltip(it.rel)
	if it.Ignored {
		row.Opacity(0.55)
	}
	if row.Clicked() {
		open()
	}
	row.Children(func() {
		ui.Box(c).Size(9, 9).Shrink(0)
		fileIconImage(c, pal, it.Name, false, false)
		ui.Text(c, it.Name).FontSize(12.5).TextColor(pal.text).SingleLine().Ellipsis("…").MinWidth(0)
	})
	return row
}

// fetchDir asks kerod for a folder's entries, dotfiles too, marking what
// git ignores in a worktree.
func (a *App) fetchDir(h *host, p *proto.Pane, dir string, ignored bool, stamp string) *dirList {
	fs := &a.side.files
	key := filesKeyFor(h, p, dir)
	l := fs.dirs[key]
	if l == nil {
		l = &dirList{}
		fs.dirs[key] = l
	}
	l.busy = true
	gen, cl := fs.gen, h.cl
	paneArg := ""
	if p != nil && p.IsSSH() {
		paneArg = p.ID
	}
	go func() {
		var res proto.FSList
		err := cl.Call("fs.list", proto.FSListParams{Pane: paneArg, Dir: dir, Hidden: true, Ignored: ignored}, &res)
		a.update(func() {
			l.busy, l.fetched, l.stamp, l.gen = false, time.Now(), stamp, gen
			if err != nil {
				l.err = err.Error()
				return
			}
			l.entries, l.err = res.Entries, ""
			if paneArg != "" && res.Dir != "" && res.Dir != dir {
				if fs.sftpRoots == nil {
					fs.sftpRoots = map[string]string{}
				}
				if fs.sftpRoots[paneArg] == "" || fs.sftpRoots[paneArg] == dir {
					fs.sftpRoots[paneArg] = res.Dir
				}
				// Mirror listing under canonical resolved path so the next frame doesn't refetch immediately.
				fs.dirs[filesKeyFor(h, p, res.Dir)] = &dirList{
					entries: res.Entries,
					stamp:   stamp,
					gen:     gen,
					fetched: l.fetched,
				}
			}
		})
	}()
	return l
}

// fileViewer is the viewer of a file of Files: its text, which it reads
// again as the worktree changes, and every few seconds while an agent
// works, while the user has no edits of it to save.
func (a *App) fileViewer(c *ui.Context, pal *palette, s *proto.Session, fv *fileView) {
	h := a.hostOf(fv.pane)
	stamp := ""
	if p := withGit(s, s.PaneByID(fv.pane)); p != nil {
		stamp = gitStamp(p.Git)
	}
	working := sessionWorking(s)
	if working {
		c.After(3 * time.Second)
	}
	editing := fv.st != nil && (fv.st.Buffer.Modified() || fv.edits.saving)
	if !fv.busy && !editing && h.cl != nil && (fv.fetched.IsZero() || fv.stamp != stamp || working && time.Since(fv.fetched) > 3*time.Second) {
		a.loadFile(h.cl, fv, stamp)
	}

	dir, name := path.Split(fv.rel)
	a.viewerHeader(c, pal, s, fileIcon, name, editing, func() {
		if dir = strings.TrimSuffix(dir, "/"); dir != "" {
			ui.Text(c, dir).FontSize(13).TextColor(pal.textFaint).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0).Tooltip(fv.path)
		}
	}, func() {
		a.wrapButton(c, pal)
		if a.isSSHPane(fv.pane) && !fv.gone {
			pid, full := fv.pane, fv.path
			iconButton(c, "sftp-dl", downloadIcon, locales.SftpDownload(), pal, func() { a.sftpDownloadPath(pid, full) })
		} else if !h.remote() && !fv.gone {
			full := fv.path
			iconButton(c, "open", openFileIcon, locales.ChangesOpenFile(), pal, func() { openPath(full) })
		}
	})
	switch {
	case fv.gone:
		a.sideMessage(c, pal, locales.FilesGone(), fv.rel)
	case fv.large:
		a.sideMessage(c, pal, locales.ChangesTooLarge(), "")
	case fv.binary:
		a.sideMessage(c, pal, locales.ChangesBinary(), "")
	case fv.st == nil && fv.err != "":
		a.sideMessage(c, pal, locales.FilesCantReadFile(), fv.err)
	case fv.st == nil:
		ui.Column(c).Grow(1).Center().Children(func() { ui.Spinner(c) })
	default:
		fv.st.Font = ui.Font{Family: a.termFamily(), Size: max(a.set.FontSize-1, 10)}
		fv.st.Theme = a.codeTheme(c, pal)
		fv.st.NoScrollPastEnd = true
		fv.st.SoftWrap = a.set.WrapLines
		editor.View(c.Key("text-"+fv.path), fv.st).Grow(1).FillWidth().MinHeight(0)
	}
}

// loadFile reads a file of the viewer: its text into its editor, anew for
// its first, else as an edit, so that it stays scrolled where it was.
func (a *App) loadFile(cl *client.Client, fv *fileView, stamp string) {
	fv.busy = true
	paneArg := a.sshPaneArg(fv.pane)
	go func() {
		var st proto.FSStat
		var data []byte
		err := cl.Call("fs.stat", proto.FSStatParams{Pane: paneArg, Path: fv.path}, &st)
		if err == nil && st.Exists && !st.Dir && st.Size <= maxView {
			var r proto.FSRead
			err = cl.Call("fs.read", proto.FSReadParams{Pane: paneArg, Path: fv.path, Max: maxView}, &r)
			data = r.Data
		}
		a.update(func() {
			fv.busy, fv.fetched, fv.stamp = false, time.Now(), stamp
			if err != nil {
				fv.err = err.Error()
				return
			}
			fv.err = ""
			fv.gone = !st.Exists || st.Dir
			fv.large = !fv.gone && st.Size > maxView
			fv.binary = !fv.gone && !fv.large && isBinary(data)
			if fv.gone || fv.large || fv.binary {
				return
			}
			// Not over what the user typed as it came.
			if fv.st != nil && (fv.st.Buffer.Modified() || fv.edits.saving) {
				return
			}
			a.showFile(fv, data)
		})
	}()
}

// showFile puts a file as read in its viewer, and with its first text the
// user's edit of it backed up as the app last quit, if any.
func (a *App) showFile(fv *fileView, data []byte) {
	first := fv.st == nil
	fv.hash = git.Hash(data)
	showFileText(fv, string(data))
	if first {
		a.restoreEdit(sideFiles, a.hostOf(fv.pane), "", fv.path, fv.st.Buffer, &fv.hash)
	}
}

// showFileText puts a file's text in its viewer's editor, as saved.
func showFileText(fv *fileView, text string) {
	if fv.st == nil {
		buf := editor.NewBuffer(text)
		buf.SetLanguage(editor.LanguageFor(path.Base(fv.rel)))
		fv.st = &editor.State{Buffer: buf}
		return
	}
	replaceText(fv.st.Buffer, text)
	fv.st.Buffer.MarkSaved()
}

// isBinary tells a file that isn't text, as git does: a NUL in its first
// 8000 bytes.
func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}
