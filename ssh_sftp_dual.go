package main

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kero/internal/proto"

	"kero/locales"
)

// sftpLocalDrag and sftpRemoteDrag carry paths dragged between the Local and
// Remote panes of the Dual-Pane SFTP view. Using distinct Go types ensures
// MyGo's drop hit-testing only accepts drops on the opposite pane.
type sftpLocalDrag struct {
	paths []string // full local OS paths
}

type sftpRemoteDrag struct {
	pane  string   // SSH pane ID
	paths []string // full remote POSIX paths
}

type sftpLeftRemoteDrag struct {
	pane  string   // left-pane SSH pane ID (for Remote <-> Remote)
	paths []string // full remote POSIX paths
}

// dualFolderActionDelay suppresses flashing the header Upload/Download button
// and selection badge during the first click of a folder double-click.
const dualFolderActionDelay = 280 * time.Millisecond

type sftpDualState struct {
	open           map[string]bool   // session ID -> Dual-Pane SFTP expanded
	restoreRight   map[string]bool   // session ID -> re-open SFTP right sidebar on exit
	leftRemotePane map[string]string // session ID -> optional left-pane SSH pane ID ("" = Local)
	leftSourceSess string            // session ID bound to leftSourceVal
	leftSourceVal  string            // persistent popup binding for left pane source
	showHidden     bool

	localDir       string
	localEdit      string
	localEditKey   string
	localFilter    string
	localBack      []string
	localFwd       []string
	localEntries   []proto.FSEntry
	localErr       string
	localBusy      bool
	localGen       int
	localLoadedGen int
	localLoadedDir string
	localLoadedHid bool
	localSel       map[string]bool
	localAnchor    int
	localActionAt  time.Time
	localList      ui.ListState
	localCreating  bool
	localNewName   string

	remote map[string]*sftpDualRemote
}

type sftpDualRemote struct {
	dir       string
	edit      string
	editKey   string
	filter    string
	back      []string
	fwd       []string
	entries   []proto.FSEntry
	err       string
	busy      bool
	gen       int
	loadedGen int
	loadedDir string
	loadedHid bool
	sel       map[string]bool
	anchor    int
	actionAt  time.Time
	list      ui.ListState
	creating  bool
	newName   string
}

func (a *App) isSFTPDualOpen(s *proto.Session) bool {
	if s == nil || a.sftpDual.open == nil || !a.sftpDual.open[s.ID] {
		return false
	}
	p := s.PaneByID(a.focusOf(s))
	return p != nil && p.IsSSH()
}

func (a *App) openSFTPDual(s *proto.Session) {
	if s == nil {
		return
	}
	p := s.PaneByID(a.focusOf(s))
	if p == nil || !p.IsSSH() {
		return
	}
	if a.sftpDual.open == nil {
		a.sftpDual.open = map[string]bool{}
	}
	if a.sftpDual.restoreRight == nil {
		a.sftpDual.restoreRight = map[string]bool{}
	}
	a.sftpDual.open[s.ID] = true
	// Collapse the single-column SFTP right sidebar while Dual-Pane SFTP is
	// expanded so the workspace gets the full width without duplicating the
	// remote tree; restore it on exit. Keep Monitor open if that tab was shown.
	if a.rightShown() && a.effectiveSideTab(true) == sideFiles {
		a.sftpDual.restoreRight[s.ID] = true
		a.prefs.Side, a.prefs.SideTab = "", sideFiles
		a.side.forced = false
		a.savePrefs()
	}
	if a.sftpDual.localDir == "" {
		a.sftpDual.localDir = proto.Home()
	}
	// Sync remote pane's initial directory with the active SFTP/terminal directory.
	_, root := a.filesRoot(s)
	rem := a.dualRemoteState(p.ID, root)
	if root != "" && root != rem.dir {
		rem.dir = root
		rem.sel = nil
		rem.gen++
	}
	a.sftpDual.localGen++
	rem.gen++
}

func (a *App) closeSFTPDual(s *proto.Session) {
	if s == nil || a.sftpDual.open == nil {
		return
	}
	delete(a.sftpDual.open, s.ID)
	if a.sftpDual.restoreRight[s.ID] {
		delete(a.sftpDual.restoreRight, s.ID)
		if !a.rightShown() {
			a.showTab(sideFiles)
		}
	}
	a.focusTerminal()
}

func (a *App) toggleSFTPDual() {
	s := a.session(a.selected)
	if s == nil {
		return
	}
	p := s.PaneByID(a.focusOf(s))
	if p == nil || !p.IsSSH() {
		return
	}
	if a.isSFTPDualOpen(s) {
		a.closeSFTPDual(s)
	} else {
		a.openSFTPDual(s)
	}
}

func (a *App) refreshSFTPDualRemote(paneID string) {
	if rem := a.sftpDual.remote[paneID]; rem != nil {
		rem.gen++
	}
}

func (a *App) refreshSFTPDualLocal() {
	a.sftpDual.localGen++
}

func (a *App) dualRemoteState(paneID, fallbackDir string) *sftpDualRemote {
	if a.sftpDual.remote == nil {
		a.sftpDual.remote = map[string]*sftpDualRemote{}
	}
	rem := a.sftpDual.remote[paneID]
	if rem == nil {
		dir := fallbackDir
		if dir == "" {
			dir = "~"
		}
		rem = &sftpDualRemote{dir: dir}
		a.sftpDual.remote[paneID] = rem
	}
	if rem.dir == "" && fallbackDir != "" {
		rem.dir = fallbackDir
	}
	return rem
}

func (a *App) setDualLocalDir(raw string) {
	a.setDualLocalDirHist(raw, true)
}

func (a *App) setDualLocalDirHist(raw string, recordHistory bool) {
	dir := strings.TrimSpace(raw)
	if dir == "" || dir == "~" {
		dir = proto.Home()
	} else if strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		dir = filepath.Join(proto.Home(), dir[2:])
	}
	dir = filepath.Clean(dir)
	if recordHistory && a.sftpDual.localDir != "" && a.sftpDual.localDir != dir {
		a.sftpDual.localBack = pushNavHistory(a.sftpDual.localBack, a.sftpDual.localDir)
		a.sftpDual.localFwd = nil
	}
	a.sftpDual.localDir = dir
	a.sftpDual.localEdit = proto.ShortDir(dir)
	a.sftpDual.localEditKey = dir
	a.sftpDual.localSel = nil
	a.sftpDual.localAnchor = 0
	a.sftpDual.localActionAt = time.Time{}
	a.sftpDual.localCreating = false
	a.sftpDual.localGen++
}

func (a *App) dualLocalBack() {
	n := len(a.sftpDual.localBack)
	if n == 0 {
		return
	}
	prev := a.sftpDual.localBack[n-1]
	a.sftpDual.localBack = a.sftpDual.localBack[:n-1]
	if a.sftpDual.localDir != "" {
		a.sftpDual.localFwd = pushNavHistory(a.sftpDual.localFwd, a.sftpDual.localDir)
	}
	a.setDualLocalDirHist(prev, false)
}

func (a *App) dualLocalForward() {
	n := len(a.sftpDual.localFwd)
	if n == 0 {
		return
	}
	next := a.sftpDual.localFwd[n-1]
	a.sftpDual.localFwd = a.sftpDual.localFwd[:n-1]
	if a.sftpDual.localDir != "" {
		a.sftpDual.localBack = pushNavHistory(a.sftpDual.localBack, a.sftpDual.localDir)
	}
	a.setDualLocalDirHist(next, false)
}

func (a *App) setDualRemoteDir(paneID, raw string) {
	a.setDualRemoteDirHist(paneID, raw, true, true)
}

func (a *App) setDualRemoteDirHist(paneID, raw string, recordHistory, syncSidebar bool) {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		dir = "~"
	}
	rem := a.dualRemoteState(paneID, dir)
	if recordHistory && rem.dir != "" && rem.dir != dir {
		rem.back = pushNavHistory(rem.back, rem.dir)
		rem.fwd = nil
	}
	rem.dir = dir
	rem.edit = dir
	rem.editKey = dir
	rem.sel = nil
	rem.anchor = 0
	rem.actionAt = time.Time{}
	rem.creating = false
	rem.gen++
	if syncSidebar {
		a.setSFTPRoot(paneID, dir)
	}
}

func (a *App) dualRemoteBack(paneID string, syncSidebar bool) {
	rem := a.sftpDual.remote[paneID]
	if rem == nil || len(rem.back) == 0 {
		return
	}
	n := len(rem.back)
	prev := rem.back[n-1]
	rem.back = rem.back[:n-1]
	if rem.dir != "" {
		rem.fwd = pushNavHistory(rem.fwd, rem.dir)
	}
	a.setDualRemoteDirHist(paneID, prev, false, syncSidebar)
}

func (a *App) dualRemoteForward(paneID string, syncSidebar bool) {
	rem := a.sftpDual.remote[paneID]
	if rem == nil || len(rem.fwd) == 0 {
		return
	}
	n := len(rem.fwd)
	next := rem.fwd[n-1]
	rem.fwd = rem.fwd[:n-1]
	if rem.dir != "" {
		rem.back = pushNavHistory(rem.back, rem.dir)
	}
	a.setDualRemoteDirHist(paneID, next, false, syncSidebar)
}

func pushNavHistory(stack []string, dir string) []string {
	if len(stack) > 0 && stack[len(stack)-1] == dir {
		return stack
	}
	stack = append(stack, dir)
	if len(stack) > 50 {
		stack = stack[len(stack)-50:]
	}
	return stack
}

func filterDualEntries(entries []proto.FSEntry, query string) []proto.FSEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return entries
	}
	out := make([]proto.FSEntry, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Name), q) {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) otherConnectedSSHPanes(excludePaneID string) []*proto.Pane {
	var out []*proto.Pane
	for i := range a.st.Sessions {
		for j := range a.st.Sessions[i].Panes {
			p := &a.st.Sessions[i].Panes[j]
			if p.ID != excludePaneID && p.IsSSH() && p.SSH.State == "connected" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (a *App) fetchDualLocal() {
	d := &a.sftpDual
	if d.localBusy {
		return
	}
	dir := d.localDir
	if dir == "" {
		dir = proto.Home()
		d.localDir = dir
	}
	gen := d.localGen
	hidden := d.showHidden
	d.localBusy = true
	go func() {
		entries, err := readLocalDirEntries(dir, hidden)
		a.update(func() {
			d.localBusy = false
			if d.localDir != dir || d.localGen != gen || d.showHidden != hidden {
				return
			}
			d.localLoadedDir = dir
			d.localLoadedGen = gen
			d.localLoadedHid = hidden
			if err != nil {
				d.localErr = err.Error()
				d.localEntries = nil
				return
			}
			d.localErr = ""
			d.localEntries = entries
		})
	}()
}

func readLocalDirEntries(dir string, hidden bool) ([]proto.FSEntry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]proto.FSEntry, 0, len(des))
	for _, de := range des {
		name := de.Name()
		if !hidden && strings.HasPrefix(name, ".") {
			continue
		}
		info, ierr := de.Info()
		isDir := de.IsDir()
		var size, mod int64
		if ierr == nil {
			size = info.Size()
			mod = info.ModTime().UnixMilli()
			if info.Mode()&os.ModeSymlink != 0 {
				if st, serr := os.Stat(filepath.Join(dir, name)); serr == nil {
					isDir = st.IsDir()
					size = st.Size()
					mod = st.ModTime().UnixMilli()
				}
			}
		}
		out = append(out, proto.FSEntry{
			Name:    name,
			Dir:     isDir,
			Size:    size,
			ModTime: mod,
		})
	}
	slices.SortFunc(out, func(a, b proto.FSEntry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

func (a *App) fetchDualRemote(h *host, paneID string) {
	if h == nil || h.cl == nil {
		return
	}
	rem := a.dualRemoteState(paneID, "")
	if rem.busy {
		return
	}
	dir := rem.dir
	gen := rem.gen
	hidden := a.sftpDual.showHidden
	rem.busy = true
	cl := h.cl
	go func() {
		var res proto.FSList
		err := cl.Call("fs.list", proto.FSListParams{Pane: paneID, Dir: dir, Hidden: hidden}, &res)
		a.update(func() {
			cur := a.sftpDual.remote[paneID]
			if cur == nil {
				return
			}
			cur.busy = false
			if cur.dir != dir || cur.gen != gen || a.sftpDual.showHidden != hidden {
				return
			}
			if err != nil {
				cur.loadedDir = dir
				cur.loadedGen = gen
				cur.loadedHid = hidden
				cur.err = err.Error()
				cur.entries = nil
				return
			}
			if res.Dir != "" && res.Dir != cur.dir {
				cur.dir = res.Dir
				cur.edit = res.Dir
				cur.editKey = res.Dir
			}
			cur.loadedDir = cur.dir
			cur.loadedGen = gen
			cur.loadedHid = hidden
			cur.err = ""
			cur.entries = res.Entries
		})
	}()
}

// sftpDualDownloadInto checks local filename clashes in targetLocalDir and
// confirms Replace / Skip before downloading one or more remote files/folders.
func (a *App) sftpDualDownloadInto(paneID string, remotePaths []string, targetLocalDir string) {
	if len(remotePaths) == 0 || strings.TrimSpace(targetLocalDir) == "" {
		return
	}
	var clash []string
	for _, rp := range remotePaths {
		base := path.Base(rp)
		if base == "" || base == "/" || base == "." {
			continue
		}
		if _, err := os.Lstat(filepath.Join(targetLocalDir, base)); err == nil {
			clash = append(clash, base)
		}
	}
	paths := slices.Clone(remotePaths)
	if len(clash) == 0 {
		a.sftpDualDownloadBatch(paneID, paths, targetLocalDir, true)
		return
	}
	title := locales.FilesReplaceTitle(clash[0])
	if len(clash) > 1 {
		title = locales.FilesReplaceManyTitle(len(clash))
	}
	a.confirm = &confirmation{
		open:    true,
		title:   title,
		detail:  locales.FilesReplaceDetail(len(clash)),
		action:  locales.FilesReplace(),
		destroy: true,
		run:     func() { a.sftpDualDownloadBatch(paneID, paths, targetLocalDir, true) },
		alt:     locales.FilesSkip(),
		altRun:  func() { a.sftpDualDownloadBatch(paneID, paths, targetLocalDir, false) },
	}
}

func (a *App) sftpDualDownloadBatch(paneID string, remotePaths []string, targetLocalDir string, overwrite bool) {
	cl := a.local().cl
	if cl == nil || len(remotePaths) == 0 {
		return
	}
	type job struct {
		id         string
		remotePath string
		localPath  string
		name       string
	}
	var jobs []job
	for _, rp := range remotePaths {
		base := path.Base(rp)
		if base == "" || base == "/" || base == "." {
			continue
		}
		dst := filepath.Join(targetLocalDir, base)
		if !overwrite {
			if _, err := os.Lstat(dst); err == nil {
				continue
			}
		}
		id := nextSFTPTransferID()
		a.startSFTPTransfer(id, paneID, "download", base)
		jobs = append(jobs, job{id: id, remotePath: rp, localPath: dst, name: base})
	}
	if len(jobs) == 0 {
		return
	}
	go func() {
		succeeded := 0
		canceled := false
		var lastErr error
		for idx, j := range jobs {
			var res proto.SFTPTransferResult
			err := cl.Call("sftp.download", proto.SFTPDownloadParams{
				TransferID: j.id,
				Pane:       paneID,
				RemotePath: j.remotePath,
				LocalPath:  j.localPath,
				Resume:     true,
			}, &res)
			isCanceled := err != nil && strings.Contains(err.Error(), "transfer canceled")
			var cancelRemIDs []string
			if isCanceled {
				canceled = true
				for _, rem := range jobs[idx+1:] {
					cancelRemIDs = append(cancelRemIDs, rem.id)
				}
			}
			jobID := j.id
			jobErr := err
			a.update(func() {
				a.removeSFTPTransfer(jobID)
				for _, rid := range cancelRemIDs {
					a.removeSFTPTransfer(rid)
				}
				if jobErr == nil {
					a.refreshSFTPDualLocal()
				}
			})
			if err != nil {
				if isCanceled {
					break
				}
				lastErr = err
				continue
			}
			succeeded++
		}
		finalCanceled := canceled
		finalSucceeded := succeeded
		finalErr := lastErr
		firstName := jobs[0].name
		totalJobs := len(jobs)
		a.update(func() {
			a.refreshSFTPDualLocal()
			switch {
			case finalCanceled:
				a.toast(locales.SftpTransferCanceled())
			case finalErr != nil && finalSucceeded == 0:
				a.toast(locales.SftpDownloadFailed(finalErr.Error()))
			case totalJobs == 1 && finalSucceeded == 1:
				msg := locales.SftpDownloaded(firstName)
				a.toast(msg)
				a.notifySFTPDone(msg)
			case finalSucceeded > 0:
				msg := locales.SftpDualDownloadedMany(finalSucceeded)
				a.toast(msg)
				a.notifySFTPDone(msg)
			}
		})
	}()
}

// sftpDualCard draws the full-width Local ↔ Remote Dual-Pane SFTP workspace
// in place of the terminal panes while expanded.
func (a *App) sftpDualCard(c *ui.Context, pal *palette, bar ui.TitleBar, shown float32, s *proto.Session) {
	p := s.PaneByID(a.focusOf(s))
	if p == nil || !p.IsSSH() {
		return
	}
	h := a.hostOf(p.ID)
	d := &a.sftpDual
	if d.localDir == "" {
		d.localDir = proto.Home()
	}
	_, sftpRoot := a.filesRoot(s)
	rem := a.dualRemoteState(p.ID, sftpRoot)

	// Check whether the left pane is bound to another connected SSH pane (Remote <-> Remote).
	var leftRemote *proto.Pane
	var leftRemState *sftpDualRemote
	if leftID := d.leftRemotePane[s.ID]; leftID != "" {
		if lp := a.paneByID(leftID); lp != nil && lp.IsSSH() && lp.ID != p.ID {
			leftRemote = lp
			initDir := lp.WorkDir()
			if initDir == "" {
				initDir = lp.SSH.Home
			}
			leftRemState = a.dualRemoteState(lp.ID, initDir)
			lh := a.hostOf(lp.ID)
			if lp.SSH.State == "connected" && lh != nil && lh.cl != nil &&
				!leftRemState.busy && (leftRemState.loadedDir != leftRemState.dir || leftRemState.loadedGen != leftRemState.gen || leftRemState.loadedHid != d.showHidden) {
				a.fetchDualRemote(lh, lp.ID)
			}
		} else {
			delete(d.leftRemotePane, s.ID)
		}
	}

	// Trigger async directory listings whenever path, gen, or hidden filter changed.
	if leftRemote == nil && !d.localBusy && (d.localLoadedDir != d.localDir || d.localLoadedGen != d.localGen || d.localLoadedHid != d.showHidden) {
		a.fetchDualLocal()
	}
	if p.SSH.State == "connected" && h != nil && h.cl != nil &&
		!rem.busy && (rem.loadedDir != rem.dir || rem.loadedGen != rem.gen || rem.loadedHid != d.showHidden) {
		a.fetchDualRemote(h, p.ID)
	}

	card := paned(ui.Column(c.Key("sftp-dual-"+s.ID)).Grow(1).MinHeight(0).Radius(14).Clip().Background(pal.card), pal)
	card.Children(func() {
		a.sftpDualHeader(c, pal, bar, shown, s, p)
		ui.Box(c).Height(1).FillWidth().Background(pal.divider)

		// Dual side-by-side panes: Local or Remote A (left) | Remote B (right).
		ui.Row(c.Key("dual-body")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c.Key("dual-local")).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
				if leftRemote != nil && leftRemState != nil {
					a.sftpDualLeftRemotePane(c, pal, s, leftRemote, leftRemState, p, rem)
				} else {
					a.sftpDualLocalPane(c, pal, s, p, rem)
				}
			})
			ui.Box(c).Width(1).Shrink(0).AlignSelf(ui.Stretch).Background(pal.divider)
			ui.Column(c.Key("dual-remote")).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
				a.sftpDualRemotePane(c, pal, s, p, rem, leftRemote, leftRemState)
			})
		})

		// Live transfer queue strip docked at the bottom when transfers are active.
		a.sftpDualTransferBar(c, pal, p.ID, leftRemote)
	})
}

func (a *App) sftpDualHeader(c *ui.Context, pal *palette, bar ui.TitleBar, shown float32, s *proto.Session, p *proto.Pane) {
	col := pal.sshColor(p.SSH.Color, p.SSH.Name)
	target := p.SSH.Host
	if p.SSH.User != "" {
		target = p.SSH.User + "@" + target
	}
	left := a.chrome.headerPad
	ui.Row(c.Key("dual-hdr")).Height(headerH).Shrink(0).AlignItems(ui.Center).Padding(0, 10, 0, left).Gap(8).DragWindow().Children(func() {
		if shown < 0.5 {
			ui.Row(c).Absolute().Left(a.chrome.buttonsLeft(bar)).Top(0).Bottom(0).AlignItems(ui.Center).Gap(2).Opacity(1 - 2*shown).Children(func() {
				iconButton(c, "show-sidebar", sidebarIcon, a.tip(locales.SidebarShow(), "sidebar.toggle"), pal, a.toggleSidebar)
				iconButton(c, "new-session-dual", plusIcon, a.tip(locales.ActionNewSession(), "session.new"), pal, func() { a.newSession("") })
			})
		}
		ui.Icon(c, dualPaneIcon).Size(15, 15).TextColor(col).Shrink(0)
		ui.Text(c, locales.SftpDualTitle()).FontSize(13.5).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(0)
		ui.Row(c.Key("ssh-pill")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
			Background(col.Alpha(0.14)).Children(func() {
			ui.Text(c, target).Font("monospace").FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
		})
		ui.Box(c.Key("drag")).Grow(1).AlignSelf(ui.Stretch).DragWindow()

		hidTip := locales.SftpDualShowHidden()
		hidIcon := eyeOffIcon
		if a.sftpDual.showHidden {
			hidTip = locales.SftpDualHideHidden()
			hidIcon = eyeIcon
		}
		iconButton(c, "dual-hidden", hidIcon, hidTip, pal, func() {
			a.sftpDual.showHidden = !a.sftpDual.showHidden
			a.sftpDual.localGen++
			if rem := a.sftpDual.remote[p.ID]; rem != nil {
				rem.gen++
			}
		})
		if sizedButton(c, "dual-back", locales.SftpDualBack(), "", false, 26, 7, pal) {
			a.defer_(func() { a.closeSFTPDual(s) })
		}
		a.showRightButton(c, pal)
		a.controlsRoom(c, 8)
	})
}

func (a *App) sftpDualLeftSourcePicker(c *ui.Context, pal *palette, s *proto.Session, rightPane *proto.Pane) {
	others := a.otherConnectedSSHPanes(rightPane.ID)
	d := &a.sftpDual
	cur := d.leftRemotePane[s.ID]
	if len(others) == 0 && cur == "" {
		ui.Icon(c, laptopIcon).Size(14, 14).TextColor(pal.textMuted).Shrink(0)
		ui.Text(c, locales.SftpDualLocal()).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine().Shrink(0)
		return
	}
	ids := []string{""}
	labels := map[string]string{"": locales.SftpDualLocal()}
	for _, op := range others {
		ids = append(ids, op.ID)
		lbl := op.SSH.Name
		if lbl == "" {
			lbl = op.SSH.Host
		}
		labels[op.ID] = lbl
	}
	if d.leftSourceSess != s.ID {
		d.leftSourceSess = s.ID
		d.leftSourceVal = cur
	}
	if !slices.Contains(ids, d.leftSourceVal) {
		d.leftSourceVal = ""
	}
	if d.leftSourceVal != cur {
		if d.leftRemotePane == nil {
			d.leftRemotePane = map[string]string{}
		}
		if d.leftSourceVal == "" {
			delete(d.leftRemotePane, s.ID)
		} else {
			d.leftRemotePane[s.ID] = d.leftSourceVal
		}
	}
	popup(c, "dual-left-src", &d.leftSourceVal, ids, func(id string) string {
		if l, ok := labels[id]; ok {
			return l
		}
		return locales.SftpDualLocal()
	}, 145, pal)
}

func (a *App) sftpDualLocalPane(c *ui.Context, pal *palette, s *proto.Session, p *proto.Pane, rem *sftpDualRemote) {
	d := &a.sftpDual
	if d.localEditKey != d.localDir {
		d.localEditKey = d.localDir
		d.localEdit = proto.ShortDir(d.localDir)
	}
	shownEntries := filterDualEntries(d.localEntries, d.localFilter)
	selPaths := dualSelectedPaths(shownEntries, d.localSel, func(name string) string {
		return filepath.Join(d.localDir, name)
	})
	connected := p.SSH.State == "connected"
	actionReady := dualSelectionActionReady(c, len(selPaths), d.localActionAt)
	localStale := d.localDir != d.localLoadedDir

	// Pane header & toolbar
	ui.Column(c.Key("local-head")).Shrink(0).Padding(8, 10, 6, 12).Gap(6).Children(func() {
		ui.Row(c).Height(26).Gap(6).AlignItems(ui.Center).Children(func() {
			a.sftpDualLeftSourcePicker(c, pal, s, p)
			if actionReady {
				ui.Row(c.Key("sel-badge")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).Background(pal.accent.Alpha(0.12)).Children(func() {
					ui.Text(c, locales.SftpDualSelectedCount(len(selPaths))).FontSize(10.5).FontWeight(500).TextColor(pal.accent).SingleLine()
				})
			}
			ui.Spacer(c)
			textField(c, "l-filter", &d.localFilter, locales.SftpFilterPlaceholder(), 110, pal)
			if dualTransferButton(c, "dual-upload-sel", locales.SftpDualUploadSel()+" →", actionReady && connected, pal) {
				a.defer_(func() { a.sftpDropInto(p, rem.dir, selPaths) })
			}
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			navButton(c, "l-back", chevronLeftIcon, locales.SftpBack(), len(d.localBack) > 0, pal, a.dualLocalBack)
			navButton(c, "l-fwd", chevronIcon, locales.SftpForward(), len(d.localFwd) > 0, pal, a.dualLocalForward)
			iconButton(c, "l-up", upFolderIcon, locales.SftpGoUp(), pal, func() {
				a.setDualLocalDir(filepath.Dir(d.localDir))
			})
			iconButton(c, "l-home", homeIcon, locales.SftpGoHome(), pal, func() {
				a.setDualLocalDir(proto.Home())
			})
			textField(c, "l-path", &d.localEdit, locales.SftpDualLocalPathPlaceholder(), 0, pal).Font("monospace").OnSubmit(func() {
				a.setDualLocalDir(d.localEdit)
			})
			iconButton(c, "l-mkdir", newFolderIcon, locales.FilesNewFolder(), pal, func() {
				d.localCreating = true
				d.localNewName = ""
			})
			iconButton(c, "l-refresh", reloadIcon, locales.SftpRefresh(), pal, func() {
				d.localGen++
			})
		})
	})

	dualTableHeader(c, pal)

	if d.localCreating {
		a.dualNewFolderRow(c, pal, "l-new", &d.localNewName, func() {
			name := strings.TrimSpace(d.localNewName)
			d.localCreating = false
			d.localNewName = ""
			if name != "" {
				a.sftpDualCreateLocalDir(d.localDir, name)
			}
		}, func() {
			d.localCreating = false
			d.localNewName = ""
		})
	}

	// Body (also drop target for Remote -> Local downloads)
	body := ui.Column(c.Key("local-list-wrap")).Grow(1).MinHeight(0).AlignItems(ui.Stretch)
	if drop, ok := ui.Drop[sftpRemoteDrag](body); ok && len(drop.paths) > 0 {
		dir := d.localDir
		paths := slices.Clone(drop.paths)
		pid := drop.pane
		a.defer_(func() { a.sftpDualDownloadInto(pid, paths, dir) })
	}
	_, remoteOver := ui.DragOver[sftpRemoteDrag](body)
	if remoteOver {
		teal := metricColor("teal", pal)
		body.Background(teal.Alpha(0.06)).Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Stroke(ui.Rect{X: r.X + 4, Y: r.Y + 2, W: r.W - 8, H: r.H - 4}, teal.Alpha(0.55), 8, 1.5)
		})
	}

	body.Children(func() {
		switch {
		case d.localErr != "":
			a.sideMessage(c, pal, locales.FilesCantReadFolder(), d.localErr)
		case d.localBusy && len(d.localEntries) == 0:
			ui.Column(c).Grow(1).Center().Children(func() { ui.Spinner(c) })
		case len(d.localEntries) == 0:
			a.sideMessage(c, pal, locales.SftpDualEmpty(), "")
		case len(shownEntries) == 0:
			a.sideMessage(c, pal, locales.CommonNoResults(), "")
		default:
			entries := shownEntries
			d.localList.Key = func(i int) any { return entries[i].Name }
			ui.List(c.Key("l-list"), &d.localList, len(entries), func(i int) {
				e := entries[i]
				full := filepath.Join(d.localDir, e.Name)
				selected := d.localSel[e.Name]
				row := a.dualEntryRow(c, pal, e, selected)

				if !localStale {
					if row.DoubleClicked() {
						if e.Dir {
							d.localSel = nil
							d.localActionAt = time.Time{}
							a.defer_(func() { a.setDualLocalDir(full) })
						}
					} else if row.Clicked() {
						prevCount := len(d.localSel)
						d.localSel, d.localAnchor = dualApplyClick(entries, d.localSel, d.localAnchor, i, c.Modifiers())
						if e.Dir && prevCount == 0 && len(d.localSel) == 1 && c.Modifiers() == 0 {
							d.localActionAt = c.Now().Add(dualFolderActionDelay)
							c.After(dualFolderActionDelay)
						} else {
							d.localActionAt = time.Time{}
						}
					}
				}
				if connected {
					dragPaths := []string{full}
					if selected && len(selPaths) > 1 {
						dragPaths = selPaths
					}
					row.Drag(sftpLocalDrag{paths: dragPaths})
				}
				if e.Dir {
					if drop, ok := ui.Drop[sftpRemoteDrag](row); ok && len(drop.paths) > 0 {
						paths := slices.Clone(drop.paths)
						pid := drop.pane
						a.defer_(func() { a.sftpDualDownloadInto(pid, paths, full) })
					}
					if _, over := ui.DragOver[sftpRemoteDrag](row); over {
						row.Background(metricColor("teal", pal).Alpha(0.18))
					}
				}
				row.ContextMenu(func(m *ui.Menu) {
					if connected {
						uploadList := []string{full}
						if selected && len(selPaths) > 1 {
							uploadList = selPaths
						}
						if m.Item(locales.SftpDualUploadSel() + " →").Chosen() {
							a.defer_(func() { a.sftpDropInto(p, rem.dir, uploadList) })
						}
						m.Separator()
					}
					if e.Dir {
						if m.Item(locales.FilesOpenDefault()).Chosen() {
							a.defer_(func() { a.setDualLocalDir(full) })
						}
					} else {
						if m.Item(locales.FilesOpenDefault()).Chosen() {
							openPath(full)
						}
					}
					if m.Item(locales.FilesRevealIn(fileManager())).Chosen() {
						revealPath(full)
					}
					if m.Item(locales.FilesCopyPath()).Chosen() {
						a.copyText = full
					}
					m.Separator()
					if m.Item(locales.FilesDeleteItem()).Chosen() {
						a.askDualDeleteLocal(full, e)
					}
				})
			}).Grow(1).MinHeight(0).Padding(2, 8, 12, 8)
		}
		if remoteOver {
			dualDropBanner(c, pal, locales.SftpDualDropDownload(), metricColor("teal", pal))
		}
	})
}

// sftpDualLeftRemotePane renders another connected SSH server in the left pane
// to enable direct Remote <-> Remote file and folder transfers.
func (a *App) sftpDualLeftRemotePane(c *ui.Context, pal *palette, s *proto.Session, leftPane *proto.Pane, lrem *sftpDualRemote, rightPane *proto.Pane, rrem *sftpDualRemote) {
	if lrem.editKey != lrem.dir {
		lrem.editKey = lrem.dir
		lrem.edit = lrem.dir
	}
	shownEntries := filterDualEntries(lrem.entries, lrem.filter)
	selPaths := dualSelectedPaths(shownEntries, lrem.sel, func(name string) string {
		return path.Join(lrem.dir, name)
	})
	bothConnected := leftPane.SSH.State == "connected" && rightPane.SSH.State == "connected"
	actionReady := dualSelectionActionReady(c, len(selPaths), lrem.actionAt)
	stale := lrem.dir != lrem.loadedDir

	ui.Column(c.Key("lrem-head")).Shrink(0).Padding(8, 10, 6, 12).Gap(6).Children(func() {
		ui.Row(c).Height(26).Gap(6).AlignItems(ui.Center).Children(func() {
			a.sftpDualLeftSourcePicker(c, pal, s, rightPane)
			if actionReady {
				ui.Row(c.Key("sel-badge")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).Background(pal.accent.Alpha(0.12)).Children(func() {
					ui.Text(c, locales.SftpDualSelectedCount(len(selPaths))).FontSize(10.5).FontWeight(500).TextColor(pal.accent).SingleLine()
				})
			}
			ui.Spacer(c)
			textField(c, "lr-filter", &lrem.filter, locales.SftpFilterPlaceholder(), 110, pal)
			if dualTransferButton(c, "dual-copy-r", locales.SftpCopyRemote()+" →", actionReady && bothConnected, pal) {
				a.defer_(func() { a.sftpCopyBetweenServers(leftPane.ID, selPaths, rightPane.ID, rrem.dir, true) })
			}
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			navButton(c, "lr-back", chevronLeftIcon, locales.SftpBack(), len(lrem.back) > 0, pal, func() {
				a.dualRemoteBack(leftPane.ID, false)
			})
			navButton(c, "lr-fwd", chevronIcon, locales.SftpForward(), len(lrem.fwd) > 0, pal, func() {
				a.dualRemoteForward(leftPane.ID, false)
			})
			iconButton(c, "lr-up", upFolderIcon, locales.SftpGoUp(), pal, func() {
				parent := path.Dir(lrem.dir)
				if parent == "" || parent == "." {
					parent = "/"
				}
				a.setDualRemoteDirHist(leftPane.ID, parent, true, false)
			})
			iconButton(c, "lr-home", homeIcon, locales.SftpGoHome(), pal, func() {
				home := leftPane.SSH.Home
				if home == "" {
					home = "~"
				}
				a.setDualRemoteDirHist(leftPane.ID, home, true, false)
			})
			textField(c, "lr-path", &lrem.edit, locales.SftpPathPlaceholder(), 0, pal).Font("monospace").OnSubmit(func() {
				a.setDualRemoteDirHist(leftPane.ID, lrem.edit, true, false)
			})
			iconButton(c, "lr-mkdir", newFolderIcon, locales.FilesNewFolder(), pal, func() {
				lrem.creating = true
				lrem.newName = ""
			})
			iconButton(c, "lr-refresh", reloadIcon, locales.SftpRefresh(), pal, func() {
				lrem.gen++
			})
		})
	})

	dualTableHeader(c, pal)

	if lrem.creating {
		a.dualNewFolderRow(c, pal, "lr-new", &lrem.newName, func() {
			name := strings.TrimSpace(lrem.newName)
			lrem.creating = false
			lrem.newName = ""
			if name != "" {
				a.sftpDualCreateRemoteDir(leftPane.ID, lrem.dir, name)
			}
		}, func() {
			lrem.creating = false
			lrem.newName = ""
		})
	}

	body := ui.Column(c.Key("lrem-list-wrap")).Grow(1).MinHeight(0).AlignItems(ui.Stretch)
	if drop, ok := ui.Drop[sftpRemoteDrag](body); ok && len(drop.paths) > 0 && drop.pane != leftPane.ID {
		paths := slices.Clone(drop.paths)
		src := drop.pane
		dstDir := lrem.dir
		a.defer_(func() { a.sftpCopyBetweenServers(src, paths, leftPane.ID, dstDir, true) })
	}
	_, rightOver := ui.DragOver[sftpRemoteDrag](body)
	if rightOver {
		teal := metricColor("teal", pal)
		body.Background(teal.Alpha(0.06)).Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Stroke(ui.Rect{X: r.X + 4, Y: r.Y + 2, W: r.W - 8, H: r.H - 4}, teal.Alpha(0.55), 8, 1.5)
		})
	}

	body.Children(func() {
		switch {
		case lrem.err != "":
			a.sideMessage(c, pal, locales.FilesCantReadFolder(), lrem.err)
		case lrem.busy && len(lrem.entries) == 0:
			ui.Column(c).Grow(1).Center().Children(func() { ui.Spinner(c) })
		case len(lrem.entries) == 0:
			a.sideMessage(c, pal, locales.SftpDualEmpty(), "")
		case len(shownEntries) == 0:
			a.sideMessage(c, pal, locales.CommonNoResults(), "")
		default:
			entries := shownEntries
			lrem.list.Key = func(i int) any { return lrem.dir + "\x00" + entries[i].Name }
			ui.List(c.Key("lr-list"), &lrem.list, len(entries), func(i int) {
				e := entries[i]
				full := path.Join(lrem.dir, e.Name)
				selected := lrem.sel[e.Name]
				row := a.dualEntryRow(c, pal, e, selected)
				if !stale {
					if row.DoubleClicked() {
						lrem.sel = nil
						lrem.actionAt = time.Time{}
						if e.Dir {
							a.defer_(func() { a.setDualRemoteDirHist(leftPane.ID, full, true, false) })
						}
					} else if row.Clicked() {
						prevCount := len(lrem.sel)
						lrem.sel, lrem.anchor = dualApplyClick(entries, lrem.sel, lrem.anchor, i, c.Modifiers())
						if e.Dir && prevCount == 0 && len(lrem.sel) == 1 && c.Modifiers() == 0 {
							lrem.actionAt = c.Now().Add(dualFolderActionDelay)
							c.After(dualFolderActionDelay)
						} else {
							lrem.actionAt = time.Time{}
						}
					}
				}
				if bothConnected {
					dragPaths := []string{full}
					if selected && len(selPaths) > 1 {
						dragPaths = selPaths
					}
					row.Drag(sftpLeftRemoteDrag{pane: leftPane.ID, paths: dragPaths})
				}
				if e.Dir {
					if drop, ok := ui.Drop[sftpRemoteDrag](row); ok && len(drop.paths) > 0 && drop.pane != leftPane.ID {
						paths := slices.Clone(drop.paths)
						src := drop.pane
						a.defer_(func() { a.sftpCopyBetweenServers(src, paths, leftPane.ID, full, true) })
					}
				}
				row.ContextMenu(func(m *ui.Menu) {
					if bothConnected {
						copyList := []string{full}
						if selected && len(selPaths) > 1 {
							copyList = selPaths
						}
						if m.Item(locales.SftpCopyRemote() + " →").Chosen() {
							a.defer_(func() { a.sftpCopyBetweenServers(leftPane.ID, copyList, rightPane.ID, rrem.dir, true) })
						}
						m.Separator()
					}
					if e.Dir {
						if m.Item(locales.FilesOpenDefault()).Chosen() {
							a.defer_(func() { a.setDualRemoteDirHist(leftPane.ID, full, true, false) })
						}
					}
					if m.Item(locales.FilesCopyPath()).Chosen() {
						a.copyText = full
					}
					m.Separator()
					if m.Item(locales.FilesDeleteItem()).Chosen() {
						a.askDualDeleteRemote(leftPane.ID, full, e)
					}
				})
			}).Grow(1).MinHeight(0).Padding(2, 8, 12, 8)
		}
		if rightOver {
			dualDropBanner(c, pal, locales.SftpCopyRemote(), metricColor("teal", pal))
		}
	})
}

func (a *App) sftpDualRemotePane(c *ui.Context, pal *palette, s *proto.Session, p *proto.Pane, rem *sftpDualRemote, leftRemote *proto.Pane, leftRemState *sftpDualRemote) {
	d := &a.sftpDual
	if rem.editKey != rem.dir {
		rem.editKey = rem.dir
		rem.edit = rem.dir
	}
	col := pal.sshColor(p.SSH.Color, p.SSH.Name)
	shownEntries := filterDualEntries(rem.entries, rem.filter)
	selPaths := dualSelectedPaths(shownEntries, rem.sel, func(name string) string {
		return path.Join(rem.dir, name)
	})
	connected := p.SSH.State == "connected"
	actionReady := dualSelectionActionReady(c, len(selPaths), rem.actionAt)
	remoteStale := rem.dir != rem.loadedDir

	remoteLabel := p.SSH.Name
	if remoteLabel == "" {
		remoteLabel = p.SSH.Host
	}
	if remoteLabel == "" {
		remoteLabel = locales.SftpDualRemote()
	}

	// Pane header & toolbar
	ui.Column(c.Key("remote-head")).Shrink(0).Padding(8, 12, 6, 10).Gap(6).Children(func() {
		ui.Row(c).Height(26).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, sshIcon).Size(14, 14).TextColor(col).Shrink(0)
			ui.Text(c, remoteLabel).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if actionReady {
				teal := metricColor("teal", pal)
				ui.Row(c.Key("sel-badge")).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).Background(teal.Alpha(0.14)).Children(func() {
					ui.Text(c, locales.SftpDualSelectedCount(len(selPaths))).FontSize(10.5).FontWeight(500).TextColor(teal).SingleLine()
				})
			}
			ui.Spacer(c)
			textField(c, "r-filter", &rem.filter, locales.SftpFilterPlaceholder(), 110, pal)
			if leftRemote != nil && leftRemState != nil {
				if dualTransferButton(c, "dual-download-sel", "← "+locales.SftpCopyRemote(), actionReady && connected && leftRemote.SSH.State == "connected", pal) {
					a.defer_(func() { a.sftpCopyBetweenServers(p.ID, selPaths, leftRemote.ID, leftRemState.dir, true) })
				}
			} else {
				if dualTransferButton(c, "dual-download-sel", "← "+locales.SftpDualDownloadSel(), actionReady && connected, pal) {
					a.defer_(func() { a.sftpDualDownloadInto(p.ID, selPaths, d.localDir) })
				}
			}
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			navButton(c, "r-back", chevronLeftIcon, locales.SftpBack(), len(rem.back) > 0, pal, func() {
				a.dualRemoteBack(p.ID, true)
			})
			navButton(c, "r-fwd", chevronIcon, locales.SftpForward(), len(rem.fwd) > 0, pal, func() {
				a.dualRemoteForward(p.ID, true)
			})
			iconButton(c, "r-up", upFolderIcon, locales.SftpGoUp(), pal, func() {
				parent := path.Dir(rem.dir)
				if parent == "" || parent == "." {
					parent = "/"
				}
				a.setDualRemoteDir(p.ID, parent)
			})
			iconButton(c, "r-home", homeIcon, locales.SftpGoHome(), pal, func() {
				home := p.SSH.Home
				if home == "" {
					home = "~"
				}
				a.setDualRemoteDir(p.ID, home)
			})
			rootBtn := ui.ButtonBase(c.Key("r-root")).Size(24, 24).Radius(6).Center().TextColor(pal.textMuted).Label(locales.SftpGoRoot()).Tooltip(locales.SftpGoRoot())
			if rootBtn.Hovered() {
				rootBtn.Background(pal.rowHover).TextColor(pal.text)
			}
			rootBtn.Children(func() { ui.Text(c, "/").Font("monospace").FontSize(12.5).FontWeight(600) })
			if rootBtn.Clicked() {
				a.setDualRemoteDir(p.ID, "/")
			}
			textField(c, "r-path", &rem.edit, locales.SftpPathPlaceholder(), 0, pal).Font("monospace").OnSubmit(func() {
				a.setDualRemoteDir(p.ID, rem.edit)
			})
			iconButton(c, "r-mkdir", newFolderIcon, locales.FilesNewFolder(), pal, func() {
				if connected {
					rem.creating = true
					rem.newName = ""
				}
			})
			iconButton(c, "r-refresh", reloadIcon, locales.SftpRefresh(), pal, func() {
				rem.gen++
			})
		})
	})

	if !connected {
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
			if button(c, "dual-reconnect-"+p.ID, locales.SshReconnect(), "", true, pal) {
				a.reconnectSSHPane(p.ID, nil)
			}
		})
		return
	}

	dualTableHeader(c, pal)

	if rem.creating {
		a.dualNewFolderRow(c, pal, "r-new", &rem.newName, func() {
			name := strings.TrimSpace(rem.newName)
			rem.creating = false
			rem.newName = ""
			if name != "" {
				a.sftpDualCreateRemoteDir(p.ID, rem.dir, name)
			}
		}, func() {
			rem.creating = false
			rem.newName = ""
		})
	}

	// Body (drop target for Local drags, Left-Remote drags, AND macOS Finder drags!)
	body := ui.Column(c.Key("remote-list-wrap")).Grow(1).MinHeight(0).AlignItems(ui.Stretch)
	if drop, ok := ui.Drop[sftpLocalDrag](body); ok && len(drop.paths) > 0 {
		paths := slices.Clone(drop.paths)
		dir := rem.dir
		a.defer_(func() { a.sftpDropInto(p, dir, paths) })
	}
	if drop, ok := ui.Drop[sftpLeftRemoteDrag](body); ok && len(drop.paths) > 0 && drop.pane != p.ID {
		paths := slices.Clone(drop.paths)
		src := drop.pane
		dir := rem.dir
		a.defer_(func() { a.sftpCopyBetweenServers(src, paths, p.ID, dir, true) })
	}
	if files := body.DroppedFiles(); len(files) > 0 {
		files = slices.Clone(files)
		dir := rem.dir
		a.defer_(func() { a.sftpDropInto(p, dir, files) })
	}
	localOver := body.FileDragOver()
	if _, over := ui.DragOver[sftpLocalDrag](body); over {
		localOver = true
	}
	if _, over := ui.DragOver[sftpLeftRemoteDrag](body); over {
		localOver = true
	}
	if localOver {
		body.Background(pal.accent.Alpha(0.06)).Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Stroke(ui.Rect{X: r.X + 4, Y: r.Y + 2, W: r.W - 8, H: r.H - 4}, pal.accent.Alpha(0.55), 8, 1.5)
		})
	}

	body.Children(func() {
		switch {
		case rem.err != "":
			a.sideMessage(c, pal, locales.FilesCantReadFolder(), rem.err)
		case rem.busy && len(rem.entries) == 0:
			ui.Column(c).Grow(1).Center().Children(func() { ui.Spinner(c) })
		case len(rem.entries) == 0:
			a.sideMessage(c, pal, locales.SftpDualEmpty(), "")
		case len(shownEntries) == 0:
			a.sideMessage(c, pal, locales.CommonNoResults(), "")
		default:
			entries := shownEntries
			rem.list.Key = func(i int) any { return rem.dir + "\x00" + entries[i].Name }
			sid, pid := s.ID, p.ID
			ui.List(c.Key("r-list"), &rem.list, len(entries), func(i int) {
				e := entries[i]
				full := path.Join(rem.dir, e.Name)
				selected := rem.sel[e.Name]
				row := a.dualEntryRow(c, pal, e, selected)

				if !remoteStale {
					if row.DoubleClicked() {
						rem.sel = nil
						rem.actionAt = time.Time{}
						if e.Dir {
							a.defer_(func() { a.setDualRemoteDir(pid, full) })
						} else {
							a.defer_(func() { a.openDualRemoteFileInEditor(sid, pid, full, e.Name) })
						}
					} else if row.Clicked() {
						prevCount := len(rem.sel)
						rem.sel, rem.anchor = dualApplyClick(entries, rem.sel, rem.anchor, i, c.Modifiers())
						if e.Dir && prevCount == 0 && len(rem.sel) == 1 && c.Modifiers() == 0 {
							rem.actionAt = c.Now().Add(dualFolderActionDelay)
							c.After(dualFolderActionDelay)
						} else {
							rem.actionAt = time.Time{}
						}
					}
				}
				dragPaths := []string{full}
				if selected && len(selPaths) > 1 {
					dragPaths = selPaths
				}
				row.Drag(sftpRemoteDrag{pane: pid, paths: dragPaths})

				if e.Dir {
					if drop, ok := ui.Drop[sftpLocalDrag](row); ok && len(drop.paths) > 0 {
						paths := slices.Clone(drop.paths)
						a.defer_(func() { a.sftpDropInto(p, full, paths) })
					}
					if drop, ok := ui.Drop[sftpLeftRemoteDrag](row); ok && len(drop.paths) > 0 && drop.pane != pid {
						paths := slices.Clone(drop.paths)
						src := drop.pane
						a.defer_(func() { a.sftpCopyBetweenServers(src, paths, pid, full, true) })
					}
					if files := row.DroppedFiles(); len(files) > 0 {
						files = slices.Clone(files)
						a.defer_(func() { a.sftpDropInto(p, full, files) })
					}
					rowOver := row.FileDragOver()
					if _, over := ui.DragOver[sftpLocalDrag](row); over {
						rowOver = true
					}
					if _, over := ui.DragOver[sftpLeftRemoteDrag](row); over {
						rowOver = true
					}
					if rowOver {
						row.Background(pal.accent.Alpha(0.18))
					}
				}
				row.ContextMenu(func(m *ui.Menu) {
					dlList := []string{full}
					if selected && len(selPaths) > 1 {
						dlList = selPaths
					}
					if leftRemote != nil && leftRemState != nil {
						if m.Item("← " + locales.SftpCopyRemote()).Chosen() {
							a.defer_(func() { a.sftpCopyBetweenServers(pid, dlList, leftRemote.ID, leftRemState.dir, true) })
						}
					} else {
						if m.Item("← " + locales.SftpDualDownloadSel()).Chosen() {
							a.defer_(func() { a.sftpDualDownloadInto(pid, dlList, d.localDir) })
						}
					}
					if !e.Dir {
						if m.Item(locales.SftpDualEditRemote()).Chosen() {
							a.defer_(func() { a.openDualRemoteFileInEditor(sid, pid, full, e.Name) })
						}
					} else {
						if m.Item(locales.FilesOpenDefault()).Chosen() {
							a.defer_(func() { a.setDualRemoteDir(pid, full) })
						}
					}
					if m.Item(locales.FilesCopyPath()).Chosen() {
						a.copyText = full
					}
					m.Separator()
					if m.Item(locales.FilesDeleteItem()).Chosen() {
						a.askDualDeleteRemote(pid, full, e)
					}
				})
			}).Grow(1).MinHeight(0).Padding(2, 8, 12, 8)
		}
		if localOver {
			dualDropBanner(c, pal, locales.SftpDualDropUpload(), pal.accent)
		}
	})
}

func (a *App) openDualRemoteFileInEditor(sid, pid, fullPath, rel string) {
	s := a.session(sid)
	if s == nil {
		return
	}
	delete(a.sftpDual.open, sid)
	if a.sftpDual.restoreRight[sid] {
		delete(a.sftpDual.restoreRight, sid)
		if !a.rightShown() {
			a.showTab(sideFiles)
		}
	}
	a.openView(s, sideFiles, &fileView{pane: pid, path: fullPath, rel: rel})
	a.focusViewer()
}

func dualSelectionActionReady(c *ui.Context, selCount int, readyAt time.Time) bool {
	if selCount == 0 {
		return false
	}
	if readyAt.IsZero() {
		return true
	}
	if rem := readyAt.Sub(c.Now()); rem > 0 {
		c.After(rem)
		return false
	}
	return true
}

func dualTransferButton(c *ui.Context, key, label string, enabled bool, pal *palette) bool {
	b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 11).Radius(6).AlignItems(ui.Center).
		Label(label).Disabled(!enabled)
	if enabled {
		bg := pal.accent
		switch {
		case b.Pressed():
			bg = bg.Mix(ui.Hex("#000000"), 0.08)
		case b.Hovered():
			bg = bg.Mix(ui.Hex("#ffffff"), 0.08)
		}
		b.Background(bg).TextColor(ui.Hex("#ffffff"))
	} else {
		b.Background(pal.text.Alpha(0.045)).TextColor(pal.textFaint.Alpha(0.75))
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).SingleLine()
	})
	return enabled && b.Clicked()
}

func dualTableHeader(c *ui.Context, pal *palette) {
	ui.Row(c).Height(24).Shrink(0).Padding(0, 16, 0, 16).Gap(8).AlignItems(ui.Center).
		Background(pal.text.Alpha(0.025)).Children(func() {
		ui.Text(c, locales.SftpDualColName()).FontSize(11).FontWeight(500).TextColor(pal.textFaint).Grow(1).MinWidth(0).SingleLine()
		ui.Text(c, locales.SftpDualColSize()).FontSize(11).FontWeight(500).TextColor(pal.textFaint).Width(68).TextAlign(ui.End).SingleLine()
		ui.Text(c, locales.SftpDualColModified()).FontSize(11).FontWeight(500).TextColor(pal.textFaint).Width(86).TextAlign(ui.End).SingleLine()
	})
	ui.Box(c).Height(1).FillWidth().Background(pal.divider)
}

func (a *App) dualEntryRow(c *ui.Context, pal *palette, e proto.FSEntry, selected bool) ui.Element {
	row := ui.Row(c.Key("ent-"+e.Name)).Height(28).Padding(0, 8).Gap(8).Radius(6).AlignItems(ui.Center)
	switch {
	case selected:
		row.Background(pal.accent.Alpha(0.14))
	case row.Hovered():
		row.Background(pal.rowHover)
	}
	sizeStr := "—"
	if !e.Dir {
		sizeStr = formatBytesIEC(uint64(max(e.Size, 0)))
	}
	modStr := formatModTime(e.ModTime)
	row.Children(func() {
		fileIconImage(c, pal, e.Name, e.Dir, false)
		ui.Text(c, e.Name).FontSize(12.5).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(e.Name)
		ui.Text(c, sizeStr).Font("monospace").FontSize(11).TextColor(pal.textMuted).Width(68).TextAlign(ui.End).SingleLine()
		ui.Text(c, modStr).Font("monospace").FontSize(11).TextColor(pal.textFaint).Width(86).TextAlign(ui.End).SingleLine()
	})
	return row
}

func (a *App) dualNewFolderRow(c *ui.Context, pal *palette, key string, name *string, commit, cancel func()) {
	ui.Row(c.Key(key)).Height(32).Shrink(0).Padding(2, 12).Gap(8).AlignItems(ui.Center).Background(pal.accent.Alpha(0.06)).Children(func() {
		fileIconImage(c, pal, "folder", true, false)
		in := ui.TextInputBase(c.Key("in"), name).Grow(1).MinWidth(0).FontSize(12.5).Placeholder(locales.SftpDualNewFolderPlaceholder()).AutoFocus()
		if in.Shortcut(0, ui.KeyEscape) {
			cancel()
		} else if in.Submitted() {
			commit()
		}
		if fieldButton(c, "ok", locales.CommonSave(), true, pal) {
			commit()
		}
		if fieldButton(c, "cancel", locales.CommonCancel(), false, pal) {
			cancel()
		}
	})
	ui.Box(c).Height(1).FillWidth().Background(pal.divider)
}

func dualDropBanner(c *ui.Context, pal *palette, label string, col ui.Color) {
	ui.Row(c).Absolute().Left(12).Right(12).Bottom(10).Height(28).Radius(7).Center().
		Background(col.Alpha(0.14)).Border(1, col.Alpha(0.45)).Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(col).SingleLine()
	})
}

func (a *App) sftpDualTransferBar(c *ui.Context, pal *palette, paneID string, leftRemote *proto.Pane) {
	leftID := ""
	if leftRemote != nil {
		leftID = leftRemote.ID
	}
	hasRight, hasLeft := false, false
	for _, tr := range a.side.files.sftpTransfers {
		if tr.pane == paneID {
			hasRight = true
		} else if leftID != "" && tr.pane == leftID {
			hasLeft = true
		}
	}
	if !hasRight && !hasLeft {
		return
	}
	ui.Box(c).Height(1).FillWidth().Background(pal.divider)
	ui.Column(c.Key("dual-xfers")).Shrink(0).Padding(6, 12, 8, 12).Background(pal.text.Alpha(0.02)).AlignItems(ui.Stretch).Children(func() {
		if hasRight {
			a.sftpTransfersView(c, pal, paneID)
		}
		if hasLeft {
			a.sftpTransfersView(c, pal, leftID)
		}
	})
}

func dualApplyClick(entries []proto.FSEntry, sel map[string]bool, anchor, idx int, mods ui.Modifiers) (map[string]bool, int) {
	if idx < 0 || idx >= len(entries) {
		return sel, anchor
	}
	if sel == nil {
		sel = map[string]bool{}
	}
	name := entries[idx].Name
	switch {
	case mods&ui.Shift != 0 && len(sel) > 0:
		lo, hi := min(anchor, idx), max(anchor, idx)
		if lo < 0 {
			lo = 0
		}
		if hi >= len(entries) {
			hi = len(entries) - 1
		}
		next := map[string]bool{}
		for k := lo; k <= hi; k++ {
			next[entries[k].Name] = true
		}
		return next, anchor
	case mods&(ui.Cmd|ui.Ctrl) != 0:
		next := map[string]bool{}
		for k, v := range sel {
			if v {
				next[k] = true
			}
		}
		if next[name] {
			delete(next, name)
		} else {
			next[name] = true
		}
		return next, idx
	default:
		return map[string]bool{name: true}, idx
	}
}

func dualSelectedPaths(entries []proto.FSEntry, sel map[string]bool, join func(string) string) []string {
	if len(sel) == 0 {
		return nil
	}
	out := make([]string, 0, len(sel))
	for _, e := range entries {
		if sel[e.Name] {
			out = append(out, join(e.Name))
		}
	}
	return out
}

func (a *App) sftpDualCreateLocalDir(parent, name string) {
	target := filepath.Join(parent, name)
	go func() {
		err := os.MkdirAll(target, 0o755)
		a.update(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.refreshSFTPDualLocal()
		})
	}()
}

func (a *App) sftpDualCreateRemoteDir(paneID, parent, name string) {
	cl := a.local().cl
	if cl == nil {
		return
	}
	target := path.Join(parent, name)
	go func() {
		err := cl.Call("fs.create", proto.FSCreateParams{Pane: paneID, Path: target, Dir: true}, nil)
		a.update(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.side.files.gen++
			a.refreshSFTPDualRemote(paneID)
		})
	}()
}

func (a *App) askDualDeleteLocal(fullPath string, e proto.FSEntry) {
	title := locales.FilesDeleteFileTitle(e.Name)
	if e.Dir {
		title = locales.FilesDeleteFolderTitle(e.Name)
	}
	detail := locales.FilesDeleteTrashDetail()
	if runtime.GOOS == "windows" {
		detail = locales.FilesDeleteRecycleDetail()
	}
	a.confirm = &confirmation{
		open:    true,
		title:   title,
		detail:  detail,
		action:  locales.FilesDelete(),
		destroy: true,
		run: func() {
			go func() {
				err := mygo.Shell.TrashItem(fullPath)
				a.update(func() {
					if err != nil {
						a.toast(locales.FilesDeleteFailed(e.Name, err.Error()))
						return
					}
					delete(a.sftpDual.localSel, e.Name)
					a.refreshSFTPDualLocal()
				})
			}()
		},
	}
}

func (a *App) askDualDeleteRemote(paneID, fullPath string, e proto.FSEntry) {
	title := locales.FilesDeleteFileTitle(e.Name)
	if e.Dir {
		title = locales.FilesDeleteFolderTitle(e.Name)
	}
	a.confirm = &confirmation{
		open:    true,
		title:   title,
		detail:  locales.FilesDeleteForGoodDetail(),
		action:  locales.FilesDelete(),
		destroy: true,
		run: func() {
			cl := a.local().cl
			if cl == nil {
				return
			}
			go func() {
				err := cl.Call("fs.delete", proto.FSDeleteParams{Pane: paneID, Path: fullPath}, nil)
				a.update(func() {
					if err != nil {
						a.toast(locales.FilesDeleteFailed(e.Name, err.Error()))
						return
					}
					if rem := a.sftpDual.remote[paneID]; rem != nil {
						delete(rem.sel, e.Name)
					}
					a.side.files.gen++
					a.refreshSFTPDualRemote(paneID)
				})
			}()
		},
	}
}

func formatModTime(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	t := time.UnixMilli(ms)
	if t.Year() == time.Now().Year() {
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02")
}
