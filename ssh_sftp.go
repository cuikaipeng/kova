package main

import (
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kero/internal/proto"

	"kero/locales"
)

// sftpTransfer tracks live progress and optional retry state for an SFTP transfer.
type sftpTransfer struct {
	id          string
	pane        string
	direction   string // "upload" or "download"
	label       string
	currentFile string
	filesDone   int
	filesTotal  int
	bytesDone   int64
	bytesTotal  int64
	speedBps    float64
	streams     int
	resumed     bool
	canceling   bool
	failedErr   string
	retry       func()
}

// paneByID returns a live pane across all sessions, or nil.
func (a *App) paneByID(id string) *proto.Pane {
	if id == "" {
		return nil
	}
	for i := range a.st.Sessions {
		if p := a.st.Sessions[i].PaneByID(id); p != nil {
			return p
		}
	}
	return nil
}

// isSSHPane reports whether pane id is a built-in SSH pane.
func (a *App) isSSHPane(id string) bool {
	p := a.paneByID(id)
	return p != nil && p.IsSSH()
}

// sshPaneArg returns id if it refers to an SSH pane, else "".
func (a *App) sshPaneArg(id string) string {
	if a.isSSHPane(id) {
		return id
	}
	return ""
}

// sshShortDir formats a POSIX remote path using ~ for home.
func sshShortDir(home, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	home = strings.TrimSuffix(strings.TrimSpace(home), "/")
	if home == "" || home == "/" {
		return dir
	}
	if dir == home {
		return "~"
	}
	if strings.HasPrefix(dir, home+"/") {
		return "~" + dir[len(home):]
	}
	return dir
}

// paneShortDir formats a pane's working directory with ~ for its SSH remote
// home when it is a built-in SSH pane, else its host's home.
func (a *App) paneShortDir(sid string, p *proto.Pane) string {
	if p == nil {
		return ""
	}
	if p.IsSSH() {
		return sshShortDir(p.SSH.Home, p.WorkDir())
	}
	return a.hostOf(sid).shortDir(p.WorkDir())
}

// setSFTPRoot switches the browsed SFTP root folder for an SSH pane.
func (a *App) setSFTPRoot(paneID, dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = "~"
	}
	if a.side.files.sftpRoots == nil {
		a.side.files.sftpRoots = map[string]string{}
	}
	if p := a.paneByID(paneID); p != nil && p.Dir != "" {
		if a.side.files.sftpLastTermDir == nil {
			a.side.files.sftpLastTermDir = map[string]string{}
		}
		a.side.files.sftpLastTermDir[paneID] = p.Dir
	}
	a.side.files.sftpRoots[paneID] = dir
	a.side.files.sftpPathEdit = dir
	a.side.files.sftpPathKey = paneID + "\x00" + dir
	a.side.files.gen++
}

// sftpUploadPrompt opens the native multi-file chooser and uploads selected
// files into remoteDir over SFTP.
func (a *App) sftpUploadPrompt(paneID, remoteDir string) {
	a.sftpUploadDialog(paneID, remoteDir, false)
}

// sftpUploadFolderPrompt opens the native folder chooser and recursively
// uploads selected folder(s) into remoteDir over SFTP.
func (a *App) sftpUploadFolderPrompt(paneID, remoteDir string) {
	a.sftpUploadDialog(paneID, remoteDir, true)
}

func (a *App) sftpUploadDialog(paneID, remoteDir string, folder bool) {
	parent := a.win
	title := locales.SftpUploadTitle(remoteDir)
	if folder {
		title = locales.SftpUploadFolderTitle(remoteDir)
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:          parent,
			Title:           title,
			Directory:       folder,
			Multiple:        true,
			ShowHiddenFiles: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.update(func() {
			if p := a.paneByID(paneID); p != nil && p.IsSSH() {
				a.sftpDropInto(p, remoteDir, paths)
			}
		})
	}()
}

// sftpDropInto checks for existing names in remoteDir and confirms Replace /
// Skip before uploading via SFTP.
func (a *App) sftpDropInto(p *proto.Pane, remoteDir string, localFiles []string) {
	h := a.hostOf(p.ID)
	var clash []string
	if l := a.side.files.dirs[filesKeyFor(h, p, remoteDir)]; l != nil {
		existing := map[string]bool{}
		for _, e := range l.entries {
			existing[e.Name] = true
		}
		for _, f := range localFiles {
			base := filepath.Base(f)
			if existing[base] {
				clash = append(clash, base)
			}
		}
	}
	if len(clash) == 0 {
		a.sftpUploadFiles(p.ID, remoteDir, localFiles, true)
		return
	}
	title := locales.FilesReplaceTitle(clash[0])
	if len(clash) > 1 {
		title = locales.FilesReplaceManyTitle(len(clash))
	}
	files := slices.Clone(localFiles)
	paneID := p.ID
	a.confirm = &confirmation{
		open:    true,
		title:   title,
		detail:  locales.FilesReplaceDetail(len(clash)),
		action:  locales.FilesReplace(),
		destroy: true,
		run:     func() { a.sftpUploadFiles(paneID, remoteDir, files, true) },
		alt:     locales.FilesSkip(),
		altRun:  func() { a.sftpUploadFiles(paneID, remoteDir, files, false) },
	}
}

var sftpXferSeq atomic.Int64

func nextSFTPTransferID() string {
	return fmt.Sprintf("xfer-%d-%d", time.Now().UnixMilli(), sftpXferSeq.Add(1))
}

func (a *App) startSFTPTransfer(id, paneID, direction, label string) *sftpTransfer {
	if id == "" {
		id = nextSFTPTransferID()
	}
	if existing := a.findSFTPTransfer(id); existing != nil {
		return existing
	}
	tr := &sftpTransfer{
		id:        id,
		pane:      paneID,
		direction: direction,
		label:     label,
	}
	a.side.files.sftpTransfers = append(a.side.files.sftpTransfers, tr)
	return tr
}

func (a *App) findSFTPTransfer(id string) *sftpTransfer {
	for _, tr := range a.side.files.sftpTransfers {
		if tr.id == id {
			return tr
		}
	}
	return nil
}

func (a *App) removeSFTPTransfer(id string) {
	a.side.files.sftpTransfers = slices.DeleteFunc(a.side.files.sftpTransfers, func(tr *sftpTransfer) bool {
		return tr.id == id
	})
}

func (a *App) handleSFTPProgress(ev proto.SFTPProgress) {
	if ev.ID == "" {
		return
	}
	if ev.Done {
		if ev.Error != "" && !ev.Canceled {
			if tr := a.findSFTPTransfer(ev.ID); tr != nil && tr.retry != nil {
				tr.failedErr = ev.Error
				tr.canceling = false
				return
			}
		}
		a.removeSFTPTransfer(ev.ID)
		return
	}
	tr := a.findSFTPTransfer(ev.ID)
	if tr == nil {
		tr = &sftpTransfer{
			id:        ev.ID,
			pane:      ev.Pane,
			direction: ev.Direction,
			label:     ev.Label,
		}
		a.side.files.sftpTransfers = append(a.side.files.sftpTransfers, tr)
	}
	if ev.Label != "" {
		tr.label = ev.Label
	}
	tr.currentFile = ev.CurrentFile
	tr.filesDone = ev.FilesDone
	tr.filesTotal = ev.FilesTotal
	tr.bytesDone = ev.BytesDone
	tr.bytesTotal = ev.BytesTotal
	tr.speedBps = ev.SpeedBps
	if ev.Streams > 0 {
		tr.streams = ev.Streams
	}
	if ev.Resumed {
		tr.resumed = true
	}
}

func (a *App) failSFTPTransfer(id, errMsg string, retryFn func()) {
	tr := a.findSFTPTransfer(id)
	if tr == nil || retryFn == nil {
		a.removeSFTPTransfer(id)
		return
	}
	tr.failedErr = errMsg
	tr.canceling = false
	tr.retry = retryFn
}

func (a *App) notifySFTPDone(body string) {
	if a.focused && a.active {
		return
	}
	if a.win == nil {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		Title:  locales.SftpTransferDoneTitle(),
		Body:   body,
		Silent: !a.set.NotifySound,
	})
	go func() { _ = n.Show() }()
}

func (a *App) cancelSFTPTransfer(id string) {
	tr := a.findSFTPTransfer(id)
	if tr == nil || tr.canceling {
		return
	}
	tr.canceling = true
	if cl := a.local().cl; cl != nil {
		cl.Go("sftp.cancel", proto.SFTPCancelParams{ID: id}, nil)
	}
}

func (a *App) sftpTransfersView(c *ui.Context, pal *palette, paneID string) {
	var shown []*sftpTransfer
	for _, tr := range a.side.files.sftpTransfers {
		if tr.pane == paneID {
			shown = append(shown, tr)
		}
	}
	if len(shown) == 0 {
		return
	}
	border := pal.cardBorder
	if pal.dark {
		border = pal.edge
	}
	ui.Column(c.Key("sftp-transfers")).Gap(6).Padding(4, 0, 2, 0).AlignItems(ui.Stretch).Children(func() {
		for _, tr := range shown {
			id := tr.id
			col := pal.accent
			dirIcon := uploadIcon
			if tr.direction == "download" {
				col = metricColor("teal", pal)
				dirIcon = downloadIcon
			}
			pct, hasPct := transferPercent(tr)
			ui.Column(c.Key("xfer-"+id)).Padding(8, 10).Gap(5).Radius(9).Background(pal.card).Border(1, border).Children(func() {
				// Row 1: direction icon, title, percentage/spinner, cancel button.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, dirIcon).Size(13, 13).TextColor(col).Shrink(0)
					titleTip := tr.label
					if tr.currentFile != "" && tr.currentFile != tr.label {
						titleTip = tr.label + "\n" + tr.currentFile
					}
					ui.Text(c, tr.label).FontSize(11.5).FontWeight(600).TextColor(pal.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(titleTip)
					if tr.failedErr != "" {
						if tr.retry != nil {
							retryFn := tr.retry
							retryBtn := ui.ButtonBase(c.Key("retry")).Height(18).Padding(0, 6).Radius(5).Center().Background(pal.accent.Alpha(0.14)).TextColor(pal.accent).
								Label(locales.SftpRetry()).Tooltip(locales.SftpRetry())
							retryBtn.Children(func() { ui.Text(c, locales.SftpRetry()).FontSize(10.5).FontWeight(500).SingleLine() })
							if retryBtn.Clicked() {
								a.removeSFTPTransfer(id)
								a.defer_(retryFn)
							}
						}
						dismissBtn := ui.ButtonBase(c.Key("dismiss")).Size(18, 18).Radius(5).Center().TextColor(pal.textMuted).
							Label(locales.SftpDismiss()).Tooltip(locales.SftpDismiss())
						if dismissBtn.Hovered() {
							dismissBtn.Background(pal.rowHover).TextColor(pal.text)
						}
						dismissBtn.Children(func() { ui.Icon(c, closeIcon).Size(11, 11) })
						if dismissBtn.Clicked() {
							a.removeSFTPTransfer(id)
						}
					} else {
						if tr.canceling {
							ui.Spinner(c).Size(10, 10)
						} else if hasPct {
							ui.Text(c, fmt.Sprintf("%.0f%%", pct)).Font("monospace").FontSize(11).FontWeight(600).TextColor(col).SingleLine().Shrink(0)
						} else {
							ui.Spinner(c).Size(10, 10)
						}
						cancelBtn := ui.ButtonBase(c.Key("cancel")).Size(18, 18).Radius(5).Center().TextColor(pal.textMuted).
							Label(locales.SftpCancelTransfer()).Tooltip(locales.SftpCancelTransfer()).Disabled(tr.canceling)
						if cancelBtn.Hovered() {
							cancelBtn.Background(pal.rowHover).TextColor(pal.text)
						}
						cancelBtn.Children(func() { ui.Icon(c, closeIcon).Size(11, 11) })
						if cancelBtn.Clicked() {
							a.cancelSFTPTransfer(id)
						}
					}
				})

				if tr.failedErr != "" {
					ui.Text(c, tr.failedErr).FontSize(10.5).TextColor(pal.danger).SingleLine().Ellipsis("…").Tooltip(tr.failedErr)
					return
				}

				// Row 2: progress bar.
				progressBar(c, "bar", 4.5, pct, col, pal)

				// Row 3: bytes transferred left, speed + ETA right.
				leftText := locales.SftpPreparing()
				switch {
				case tr.canceling:
					leftText = locales.SftpCanceling()
				case tr.bytesTotal > 0:
					leftText = formatPairIEC(uint64(max(tr.bytesDone, 0)), uint64(tr.bytesTotal))
				case tr.filesTotal > 0:
					leftText = fmt.Sprintf("%d/%d", tr.filesDone, tr.filesTotal)
				}
				if tr.resumed && !tr.canceling {
					leftText += " · " + locales.SftpResumed()
				}
				rightText := ""
				if !tr.canceling && tr.speedBps > 0 {
					rightText = formatRate(tr.speedBps)
					if tr.streams > 1 {
						rightText += fmt.Sprintf(" ×%d", tr.streams)
					}
					if eta := transferETA(tr); eta != "" {
						rightText += " · " + eta
					}
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, leftText).Font("monospace").FontSize(10.5).TextColor(pal.textMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(leftText)
					if rightText != "" {
						ui.Text(c, rightText).Font("monospace").FontSize(10.5).TextColor(pal.textFaint).SingleLine().Shrink(0)
					}
				})

				// Row 4: current file and file counter for multi-file folder transfers.
				showCurrent := tr.currentFile != "" && tr.currentFile != tr.label
				showCount := tr.filesTotal > 1
				if showCurrent || showCount {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						if showCurrent {
							ui.Text(c, tr.currentFile).Font("monospace").FontSize(10).TextColor(pal.textFaint).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(tr.currentFile)
						} else {
							ui.Spacer(c)
						}
						if showCount {
							ui.Text(c, fmt.Sprintf("%d/%d", tr.filesDone, tr.filesTotal)).Font("monospace").FontSize(10).TextColor(pal.textFaint).SingleLine().Shrink(0)
						}
					})
				}
			})
		}
	})
}

func transferPercent(tr *sftpTransfer) (float64, bool) {
	if tr.bytesTotal > 0 {
		return min(max(float64(tr.bytesDone)/float64(tr.bytesTotal)*100, 0), 100), true
	}
	if tr.filesTotal > 0 {
		return min(max(float64(tr.filesDone)/float64(tr.filesTotal)*100, 0), 100), true
	}
	return 0, false
}

func transferETA(tr *sftpTransfer) string {
	if tr.speedBps <= 0 || tr.bytesTotal <= tr.bytesDone {
		return ""
	}
	sec := float64(tr.bytesTotal-tr.bytesDone) / tr.speedBps
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 1 {
		return ""
	}
	s := int64(math.Ceil(sec))
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh%dm", s/3600, (s%3600)/60)
	case s >= 60:
		return fmt.Sprintf("%dm%ds", s/60, s%60)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func sftpUploadLabel(localFiles []string) string {
	if len(localFiles) == 0 {
		return locales.SftpUploading()
	}
	if len(localFiles) == 1 {
		return filepath.Base(localFiles[0])
	}
	return fmt.Sprintf("%s (+%d)", filepath.Base(localFiles[0]), len(localFiles)-1)
}

// sftpUploadFiles streams localFiles into remoteDir via kerod's sftp.upload RPC.
func (a *App) sftpUploadFiles(paneID, remoteDir string, localFiles []string, overwrite bool) {
	cl := a.local().cl
	if cl == nil || len(localFiles) == 0 {
		return
	}
	xferID := nextSFTPTransferID()
	files := slices.Clone(localFiles)
	tr := a.startSFTPTransfer(xferID, paneID, "upload", sftpUploadLabel(files))
	tr.retry = func() { a.sftpUploadFiles(paneID, remoteDir, files, overwrite) }
	go func() {
		var res proto.SFTPTransferResult
		err := cl.Call("sftp.upload", proto.SFTPUploadParams{
			TransferID: xferID,
			Pane:       paneID,
			LocalPaths: files,
			RemoteDir:  remoteDir,
			Overwrite:  overwrite,
		}, &res)
		a.update(func() {
			wasCanceled := false
			if cur := a.findSFTPTransfer(xferID); cur != nil {
				wasCanceled = cur.canceling
			}
			if err != nil {
				if wasCanceled || strings.Contains(err.Error(), "transfer canceled") {
					a.removeSFTPTransfer(xferID)
					a.side.files.gen++
					a.refreshSFTPDualRemote(paneID)
					a.toast(locales.SftpTransferCanceled())
					return
				}
				a.failSFTPTransfer(xferID, err.Error(), func() { a.sftpUploadFiles(paneID, remoteDir, files, overwrite) })
				a.toast(locales.SftpUploadFailed(err.Error()))
				return
			}
			a.removeSFTPTransfer(xferID)
			a.side.files.gen++
			a.refreshSFTPDualRemote(paneID)
			if p := a.paneByID(paneID); p != nil {
				if a.side.files.open == nil {
					a.side.files.open = map[string]bool{}
				}
				a.side.files.open[filesKeyFor(a.local(), p, remoteDir)] = true
			}
			count := res.Files
			if count == 0 {
				count = len(files)
			}
			msg := locales.SftpUploaded(count)
			a.toast(msg)
			a.notifySFTPDone(msg)
		})
	}()
}

// sftpDownloadEntry opens a native Save (file) or Directory (folder) dialog
// and streams the remote entry directly to local disk via sftp.download.
func (a *App) sftpDownloadEntry(paneID string, it fileItem) {
	cl := a.local().cl
	if cl == nil {
		return
	}
	parent := a.win
	defaultDir := defaultDownloadDir()
	go func() {
		var dst string
		if it.Dir {
			dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:            parent,
				Title:             locales.SftpDownloadTitle(it.Name),
				DefaultPath:       defaultDir,
				Directory:         true,
				CreateDirectories: true,
			})
			if err != nil || len(dirs) == 0 {
				return
			}
			dst = filepath.Join(dirs[0], it.Name)
		} else {
			p, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:            parent,
				Title:             locales.SftpDownloadTitle(it.Name),
				DefaultPath:       filepath.Join(defaultDir, it.Name),
				CreateDirectories: true,
			})
			if err != nil || strings.TrimSpace(p) == "" {
				return
			}
			dst = p
		}

		a.runSFTPDownload(paneID, it.path, dst, it.Name)
	}()
}

func (a *App) runSFTPDownload(paneID, remotePath, dst, name string) {
	cl := a.local().cl
	if cl == nil {
		return
	}
	xferID := nextSFTPTransferID()
	a.update(func() {
		tr := a.startSFTPTransfer(xferID, paneID, "download", name)
		tr.retry = func() { go a.runSFTPDownload(paneID, remotePath, dst, name) }
	})

	var res proto.SFTPTransferResult
	err := cl.Call("sftp.download", proto.SFTPDownloadParams{
		TransferID: xferID,
		Pane:       paneID,
		RemotePath: remotePath,
		LocalPath:  dst,
		Resume:     true,
	}, &res)
	a.update(func() {
		wasCanceled := false
		if cur := a.findSFTPTransfer(xferID); cur != nil {
			wasCanceled = cur.canceling
		}
		if err != nil {
			if wasCanceled || strings.Contains(err.Error(), "transfer canceled") {
				a.removeSFTPTransfer(xferID)
				a.toast(locales.SftpTransferCanceled())
				return
			}
			a.failSFTPTransfer(xferID, err.Error(), func() { go a.runSFTPDownload(paneID, remotePath, dst, name) })
			a.toast(locales.SftpDownloadFailed(err.Error()))
			return
		}
		a.removeSFTPTransfer(xferID)
		a.refreshSFTPDualLocal()
		msg := locales.SftpDownloaded(name)
		a.toast(msg)
		a.notifySFTPDone(msg)
	})
}

// sftpCopyBetweenServers streams remote paths directly from srcPane to dstPane.
func (a *App) sftpCopyBetweenServers(srcPane string, srcPaths []string, dstPane, dstDir string, overwrite bool) {
	cl := a.local().cl
	if cl == nil || len(srcPaths) == 0 {
		return
	}
	xferID := nextSFTPTransferID()
	paths := slices.Clone(srcPaths)
	label := path.Base(paths[0])
	if len(paths) > 1 {
		label = fmt.Sprintf("%s (+%d)", label, len(paths)-1)
	}
	tr := a.startSFTPTransfer(xferID, dstPane, "upload", label)
	tr.retry = func() { a.sftpCopyBetweenServers(srcPane, paths, dstPane, dstDir, overwrite) }
	go func() {
		var res proto.SFTPTransferResult
		err := cl.Call("sftp.copy", proto.SFTPCopyParams{
			TransferID: xferID,
			SrcPane:    srcPane,
			SrcPaths:   paths,
			DstPane:    dstPane,
			DstDir:     dstDir,
			Overwrite:  overwrite,
		}, &res)
		a.update(func() {
			wasCanceled := false
			if cur := a.findSFTPTransfer(xferID); cur != nil {
				wasCanceled = cur.canceling
			}
			if err != nil {
				if wasCanceled || strings.Contains(err.Error(), "transfer canceled") {
					a.removeSFTPTransfer(xferID)
					a.refreshSFTPDualRemote(dstPane)
					a.toast(locales.SftpTransferCanceled())
					return
				}
				a.failSFTPTransfer(xferID, err.Error(), func() { a.sftpCopyBetweenServers(srcPane, paths, dstPane, dstDir, overwrite) })
				a.toast(locales.SftpUploadFailed(err.Error()))
				return
			}
			a.removeSFTPTransfer(xferID)
			a.side.files.gen++
			a.refreshSFTPDualRemote(dstPane)
			count := res.Files
			if count == 0 {
				count = len(paths)
			}
			msg := locales.SftpCopiedRemote(count)
			a.toast(msg)
			a.notifySFTPDone(msg)
		})
	}()
}

// sftpDownloadPath downloads a single remote file given its path (used from the viewer header).
func (a *App) sftpDownloadPath(paneID, remotePath string) {
	a.sftpDownloadEntry(paneID, fileItem{
		FSEntry: proto.FSEntry{Name: path.Base(remotePath), Dir: false},
		path:    remotePath,
	})
}

func defaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	dl := filepath.Join(home, "Downloads")
	if st, err := os.Stat(dl); err == nil && st.IsDir() {
		return dl
	}
	return home
}
