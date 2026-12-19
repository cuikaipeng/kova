package main

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"

	"kero/internal/proto"

	"kero/locales"
)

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

// sftpUploadFiles streams localFiles into remoteDir via kerod's sftp.upload RPC.
func (a *App) sftpUploadFiles(paneID, remoteDir string, localFiles []string, overwrite bool) {
	cl := a.local().cl
	if cl == nil || len(localFiles) == 0 {
		return
	}
	a.side.files.sftpBusy = locales.SftpUploading()
	files := slices.Clone(localFiles)
	go func() {
		var res proto.SFTPTransferResult
		err := cl.Call("sftp.upload", proto.SFTPUploadParams{
			Pane:       paneID,
			LocalPaths: files,
			RemoteDir:  remoteDir,
			Overwrite:  overwrite,
		}, &res)
		a.update(func() {
			a.side.files.sftpBusy = ""
			if err != nil {
				a.toast(locales.SftpUploadFailed(err.Error()))
				return
			}
			a.side.files.gen++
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
			a.toast(locales.SftpUploaded(count))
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

		a.update(func() { a.side.files.sftpBusy = locales.SftpDownloading() })
		var res proto.SFTPTransferResult
		err := cl.Call("sftp.download", proto.SFTPDownloadParams{
			Pane:       paneID,
			RemotePath: it.path,
			LocalPath:  dst,
		}, &res)
		a.update(func() {
			a.side.files.sftpBusy = ""
			if err != nil {
				a.toast(locales.SftpDownloadFailed(err.Error()))
				return
			}
			a.toast(locales.SftpDownloaded(it.Name))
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
