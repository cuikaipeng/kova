package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"kero/internal/git"
	"kero/internal/proto"
)

var errSFTPCanceled = errors.New("transfer canceled")

const sftpProgressInterval = 80 * time.Millisecond

func (d *Daemon) registerSFTPTransfer(id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	d.sftpMu.Lock()
	if d.sftpCancels == nil {
		d.sftpCancels = map[string]context.CancelFunc{}
	}
	d.sftpCancels[id] = cancel
	d.sftpMu.Unlock()
	return ctx, func() {
		cancel()
		d.sftpMu.Lock()
		delete(d.sftpCancels, id)
		d.sftpMu.Unlock()
	}
}

func (d *Daemon) sftpCancel(p proto.SFTPCancelParams) bool {
	if p.ID == "" {
		return false
	}
	d.sftpMu.Lock()
	cancel := d.sftpCancels[p.ID]
	d.sftpMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (d *Daemon) emitSFTPProgress(ev proto.SFTPProgress) {
	if d.sftpProgressHook != nil {
		d.sftpProgressHook(ev)
	}
	d.mu.Lock()
	for sub := range d.subs {
		sub.event(proto.Message{Event: "sftp.progress", SFTPProgress: &ev})
	}
	d.mu.Unlock()
}

type sftpTracker struct {
	d          *Daemon
	ev         proto.SFTPProgress
	startedAt  time.Time
	lastEmitAt time.Time
	lastBytes  int64
	emaSpeed   float64
}

func newSFTPTracker(d *Daemon, id, pane, direction, label string) *sftpTracker {
	now := time.Now()
	return &sftpTracker{
		d:          d,
		startedAt:  now,
		lastEmitAt: now,
		ev: proto.SFTPProgress{
			ID:        id,
			Pane:      pane,
			Direction: direction,
			Label:     label,
		},
	}
}

func (t *sftpTracker) setTotals(files int, bytes int64) {
	t.ev.FilesTotal = files
	t.ev.BytesTotal = bytes
	t.emit(true)
}

func (t *sftpTracker) startFile(rel string) {
	t.ev.CurrentFile = rel
	t.emit(true)
}

func (t *sftpTracker) addBytes(n int64) {
	if n <= 0 {
		return
	}
	t.ev.BytesDone += n
	t.emit(false)
}

func (t *sftpTracker) finishFile() {
	t.ev.FilesDone++
	t.emit(true)
}

func (t *sftpTracker) finish(err error) {
	t.ev.Done = true
	if err != nil {
		if errors.Is(err, errSFTPCanceled) || errors.Is(err, context.Canceled) {
			t.ev.Canceled = true
		} else {
			t.ev.Error = err.Error()
		}
	} else {
		if t.ev.BytesDone > t.ev.BytesTotal {
			t.ev.BytesTotal = t.ev.BytesDone
		}
		if t.ev.FilesDone > t.ev.FilesTotal {
			t.ev.FilesTotal = t.ev.FilesDone
		}
	}
	if t.emaSpeed == 0 && t.ev.BytesDone > 0 {
		if dt := time.Since(t.startedAt).Seconds(); dt > 0 {
			t.emaSpeed = float64(t.ev.BytesDone) / dt
		}
	}
	t.ev.SpeedBps = t.emaSpeed
	t.d.emitSFTPProgress(t.ev)
}

func (t *sftpTracker) emit(force bool) {
	now := time.Now()
	dt := now.Sub(t.lastEmitAt)
	if !force && dt < sftpProgressInterval {
		return
	}
	if secs := dt.Seconds(); secs >= 0.05 && t.ev.BytesDone >= t.lastBytes {
		inst := float64(t.ev.BytesDone-t.lastBytes) / secs
		if t.emaSpeed == 0 {
			t.emaSpeed = inst
		} else {
			t.emaSpeed = 0.35*inst + 0.65*t.emaSpeed
		}
		t.lastEmitAt = now
		t.lastBytes = t.ev.BytesDone
	} else if force {
		t.lastEmitAt = now
		t.lastBytes = t.ev.BytesDone
	}
	t.ev.SpeedBps = t.emaSpeed
	t.d.emitSFTPProgress(t.ev)
}

func copyWithProgress(ctx context.Context, dst io.Writer, src io.Reader, onChunk func(int64)) (int64, error) {
	buf := make([]byte, 64<<10)
	var written int64
	for {
		if ctx.Err() != nil {
			return written, errSFTPCanceled
		}
		nr, rerr := src.Read(buf)
		if nr > 0 {
			if ctx.Err() != nil {
				return written, errSFTPCanceled
			}
			nw, werr := dst.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
				if onChunk != nil {
					onChunk(int64(nw))
				}
			}
			if werr != nil {
				return written, werr
			}
			if nw != nr {
				return written, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return written, nil
			}
			return written, rerr
		}
	}
}

func countLocalTransfer(ctx context.Context, paths []string) (files int, totalBytes int64, err error) {
	var walk func(p string) error
	walk = func(p string) error {
		if ctx.Err() != nil {
			return errSFTPCanceled
		}
		st, err := os.Stat(p)
		if err != nil {
			return nil // let actual transfer surface the exact error
		}
		if !st.IsDir() {
			files++
			totalBytes += st.Size()
			return nil
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if err := walk(filepath.Join(p, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	for _, p := range paths {
		if err := walk(p); err != nil {
			return 0, 0, err
		}
	}
	return files, totalBytes, nil
}

func countRemoteTransfer(ctx context.Context, sc *sftp.Client, remotePath string) (files int, totalBytes int64, err error) {
	var walk func(p string) error
	walk = func(p string) error {
		if ctx.Err() != nil {
			return errSFTPCanceled
		}
		st, err := sc.Stat(p)
		if err != nil {
			return nil
		}
		if !st.IsDir() {
			files++
			totalBytes += st.Size()
			return nil
		}
		entries, err := sc.ReadDir(p)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if err := walk(path.Join(p, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(remotePath); err != nil {
		return 0, 0, err
	}
	return files, totalBytes, nil
}

func uploadTransferLabel(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	if len(paths) == 1 {
		return filepath.Base(paths[0])
	}
	return fmt.Sprintf("%s (+%d)", filepath.Base(paths[0]), len(paths)-1)
}

func (d *Daemon) sshSFTP(paneID string) (*pane, *sftp.Client, string, error) {
	pn := d.findPane(paneID)
	if pn == nil {
		return nil, nil, "", fmt.Errorf("no pane %q", paneID)
	}
	pn.mu.Lock()
	if !pn.info.IsSSH() {
		pn.mu.Unlock()
		return nil, nil, "", fmt.Errorf("pane %q is not an SSH pane", paneID)
	}
	proc, _ := pn.proc.(*sshProc)
	home := pn.info.SSH.Home
	pn.mu.Unlock()
	if proc == nil {
		return nil, nil, "", errors.New("SSH session is disconnected")
	}
	sc, err := proc.SFTP()
	if err != nil {
		return nil, nil, "", err
	}
	if home == "" {
		if wd, err := sc.Getwd(); err == nil && wd != "" {
			home = path.Clean(wd)
			pn.mu.Lock()
			if pn.info.SSH != nil {
				pn.info.SSH.Home = home
			}
			pn.mu.Unlock()
		}
	}
	if home == "" {
		home = "/"
	}
	return pn, sc, home, nil
}

func (d *Daemon) isSSHPane(paneID string) bool {
	if paneID == "" {
		return false
	}
	pn := d.findPane(paneID)
	if pn == nil {
		return false
	}
	pn.mu.Lock()
	ok := pn.info.IsSSH()
	pn.mu.Unlock()
	return ok
}

func sftpResolvePath(p, base, home string) string {
	p = strings.TrimSpace(p)
	if home == "" {
		home = "/"
	}
	switch {
	case p == "" || p == "~":
		return path.Clean(home)
	case strings.HasPrefix(p, "~/"):
		return path.Clean(path.Join(home, p[2:]))
	case strings.HasPrefix(p, "/"):
		return path.Clean(p)
	}
	if base == "" {
		base = home
	}
	return path.Clean(path.Join(sftpResolvePath(base, "", home), p))
}

func sftpChangeable(p, home string) (string, error) {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%s is not an absolute remote path", p)
	}
	p = path.Clean(p)
	if p == "/" {
		return "", errors.New("/ cannot be modified")
	}
	if home != "" && p == path.Clean(home) {
		return "", fmt.Errorf("%s cannot be modified", p)
	}
	return p, nil
}

func (d *Daemon) sftpList(p proto.FSListParams) (proto.FSList, error) {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return proto.FSList{}, err
	}
	dir := sftpResolvePath(p.Dir, "", home)
	entries, err := sc.ReadDir(dir)
	if err != nil {
		return proto.FSList{}, err
	}
	out := proto.FSList{Dir: dir, Home: home, Entries: []proto.FSEntry{}}
	if parent := path.Dir(dir); parent != dir {
		out.Parent = parent
	}
	for _, e := range entries {
		name := e.Name()
		if !p.Hidden && strings.HasPrefix(name, ".") {
			continue
		}
		isDir := e.IsDir()
		size := e.Size()
		if e.Mode()&os.ModeSymlink != 0 {
			if st, serr := sc.Stat(path.Join(dir, name)); serr == nil {
				isDir = st.IsDir()
				size = st.Size()
			}
		}
		out.Entries = append(out.Entries, proto.FSEntry{
			Name:    name,
			Dir:     isDir,
			Size:    size,
			ModTime: e.ModTime().UnixMilli(),
		})
		if len(out.Entries) >= maxEntries {
			break
		}
	}
	slices.SortFunc(out.Entries, func(a, b proto.FSEntry) int {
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

func (d *Daemon) sftpStat(p proto.FSStatParams) (proto.FSStat, error) {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return proto.FSStat{}, err
	}
	target := sftpResolvePath(p.Path, p.Base, home)
	st, err := sc.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return proto.FSStat{Path: target}, nil
		}
		return proto.FSStat{}, fmt.Errorf("%s: %w", p.Path, err)
	}
	return proto.FSStat{Path: target, Exists: true, Dir: st.IsDir(), Size: st.Size()}, nil
}

func (d *Daemon) sftpRead(p proto.FSReadParams) (proto.FSRead, error) {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return proto.FSRead{}, err
	}
	limit := p.Max
	if limit <= 0 || limit > maxRead {
		limit = maxRead
	}
	target := sftpResolvePath(p.Path, "", home)
	f, err := sc.Open(target)
	if err != nil {
		return proto.FSRead{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return proto.FSRead{}, fmt.Errorf("%s is no file", p.Path)
	}
	if st.Size() > limit {
		return proto.FSRead{}, fmt.Errorf("%s is larger than %d bytes", p.Path, limit)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	return proto.FSRead{Data: b}, err
}

func (d *Daemon) sftpWrite(p proto.FSWriteParams) (string, error) {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return "", err
	}
	target := sftpResolvePath(p.Path, "", home)
	var perm os.FileMode = 0o644
	if !p.Force {
		var cur []byte
		if f, err := sc.Open(target); err == nil {
			if st, serr := f.Stat(); serr == nil {
				perm = st.Mode().Perm()
			}
			cur, _ = io.ReadAll(io.LimitReader(f, maxRead+1))
			_ = f.Close()
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if git.Hash(cur) != p.Hash {
			return "", git.ErrChanged
		}
	} else if st, err := sc.Stat(target); err == nil {
		perm = st.Mode().Perm()
	}

	tmp := path.Join(path.Dir(target), ".kova-tmp-"+newID())
	if f, err := sc.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC); err == nil {
		_, werr := io.WriteString(f, p.Text)
		cerr := f.Close()
		if werr == nil && cerr == nil {
			_ = sc.Chmod(tmp, perm)
			if err := sc.PosixRename(tmp, target); err == nil {
				return git.Hash([]byte(p.Text)), nil
			}
		}
		_ = sc.Remove(tmp)
	}

	// Fallback for SFTP servers without posix-rename@openssh.com.
	f, err := sc.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(f, p.Text); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return git.Hash([]byte(p.Text)), nil
}

func (d *Daemon) sftpCreate(p proto.FSCreateParams) error {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return err
	}
	target, err := sftpChangeable(sftpResolvePath(p.Path, "", home), home)
	if err != nil {
		return err
	}
	if err := sc.MkdirAll(path.Dir(target)); err != nil {
		return err
	}
	if _, err := sc.Lstat(target); err == nil {
		return fmt.Errorf("%s is there already", path.Base(target))
	}
	if p.Dir {
		return sc.Mkdir(target)
	}
	f, err := sc.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	return f.Close()
}

func (d *Daemon) sftpRename(p proto.FSRenameParams) error {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return err
	}
	from, err := sftpChangeable(sftpResolvePath(p.From, "", home), home)
	if err != nil {
		return err
	}
	to, err := sftpChangeable(sftpResolvePath(p.To, "", home), home)
	if err != nil {
		return err
	}
	if from == to {
		return nil
	}
	if _, err := sc.Lstat(to); err == nil {
		return fmt.Errorf("%s is there already", path.Base(to))
	}
	if err := sc.MkdirAll(path.Dir(to)); err != nil {
		return err
	}
	if err := sc.PosixRename(from, to); err != nil {
		return sc.Rename(from, to)
	}
	return nil
}

func (d *Daemon) sftpDelete(p proto.FSDeleteParams) error {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return err
	}
	target, err := sftpChangeable(sftpResolvePath(p.Path, "", home), home)
	if err != nil {
		return err
	}
	return sftpRemoveAll(sc, target)
}

func sftpRemoveAll(sc *sftp.Client, target string) error {
	st, err := sc.Lstat(target)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return sc.Remove(target)
	}
	entries, err := sc.ReadDir(target)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := sftpRemoveAll(sc, path.Join(target, e.Name())); err != nil {
			return err
		}
	}
	return sc.RemoveDirectory(target)
}

func (d *Daemon) sftpUpload(p proto.SFTPUploadParams) (proto.SFTPTransferResult, error) {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return proto.SFTPTransferResult{}, err
	}
	id := p.TransferID
	if id == "" {
		id = newID()
	}
	ctx, done := d.registerSFTPTransfer(id)
	defer done()

	tr := newSFTPTracker(d, id, p.Pane, "upload", uploadTransferLabel(p.LocalPaths))
	var transferErr error
	defer func() { tr.finish(transferErr) }()

	remoteDir := sftpResolvePath(p.RemoteDir, "", home)
	if err := sc.MkdirAll(remoteDir); err != nil {
		transferErr = err
		return proto.SFTPTransferResult{}, err
	}
	filesTotal, bytesTotal, err := countLocalTransfer(ctx, p.LocalPaths)
	if err != nil {
		transferErr = err
		return proto.SFTPTransferResult{}, err
	}
	tr.setTotals(filesTotal, bytesTotal)

	var res proto.SFTPTransferResult
	for _, local := range p.LocalPaths {
		base := filepath.Base(local)
		if err := sftpUploadOne(ctx, sc, local, path.Join(remoteDir, base), base, p.Overwrite, tr, &res); err != nil {
			transferErr = err
			return res, err
		}
	}
	return res, nil
}

func sftpUploadOne(ctx context.Context, sc *sftp.Client, localPath, remotePath, rel string, overwrite bool, tr *sftpTracker, res *proto.SFTPTransferResult) error {
	if ctx.Err() != nil {
		return errSFTPCanceled
	}
	st, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if err := sc.MkdirAll(remotePath); err != nil {
			return err
		}
		entries, err := os.ReadDir(localPath)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := sftpUploadOne(ctx, sc, filepath.Join(localPath, e.Name()), path.Join(remotePath, e.Name()), path.Join(rel, e.Name()), overwrite, tr, res); err != nil {
				return err
			}
		}
		return nil
	}
	if !overwrite {
		if _, err := sc.Stat(remotePath); err == nil {
			tr.addBytes(st.Size())
			tr.finishFile()
			return nil
		}
	}
	tr.startFile(rel)
	in, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := sc.OpenFile(remotePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	n, err := copyWithProgress(ctx, out, in, tr.addBytes)
	cerr := out.Close()
	if err != nil {
		if errors.Is(err, errSFTPCanceled) {
			_ = sc.Remove(remotePath)
		}
		return err
	}
	if cerr != nil {
		return cerr
	}
	if perm := st.Mode().Perm(); perm != 0 {
		_ = sc.Chmod(remotePath, perm)
	}
	res.Files++
	res.Bytes += n
	tr.finishFile()
	return nil
}

func (d *Daemon) sftpDownload(p proto.SFTPDownloadParams) (proto.SFTPTransferResult, error) {
	_, sc, home, err := d.sshSFTP(p.Pane)
	if err != nil {
		return proto.SFTPTransferResult{}, err
	}
	remotePath := sftpResolvePath(p.RemotePath, "", home)
	if strings.TrimSpace(p.LocalPath) == "" {
		return proto.SFTPTransferResult{}, errors.New("local destination path is required")
	}
	id := p.TransferID
	if id == "" {
		id = newID()
	}
	ctx, done := d.registerSFTPTransfer(id)
	defer done()

	base := path.Base(remotePath)
	tr := newSFTPTracker(d, id, p.Pane, "download", base)
	var transferErr error
	defer func() { tr.finish(transferErr) }()

	filesTotal, bytesTotal, err := countRemoteTransfer(ctx, sc, remotePath)
	if err != nil {
		transferErr = err
		return proto.SFTPTransferResult{}, err
	}
	tr.setTotals(filesTotal, bytesTotal)

	var res proto.SFTPTransferResult
	if err := sftpDownloadOne(ctx, sc, remotePath, p.LocalPath, base, tr, &res); err != nil {
		transferErr = err
		return res, err
	}
	return res, nil
}

func sftpDownloadOne(ctx context.Context, sc *sftp.Client, remotePath, localPath, rel string, tr *sftpTracker, res *proto.SFTPTransferResult) error {
	if ctx.Err() != nil {
		return errSFTPCanceled
	}
	st, err := sc.Stat(remotePath)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if err := os.MkdirAll(localPath, 0o755); err != nil {
			return err
		}
		entries, err := sc.ReadDir(remotePath)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := sftpDownloadOne(ctx, sc, path.Join(remotePath, e.Name()), filepath.Join(localPath, e.Name()), path.Join(rel, e.Name()), tr, res); err != nil {
				return err
			}
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}
	tr.startFile(rel)
	in, err := sc.Open(remotePath)
	if err != nil {
		return err
	}
	defer in.Close()
	perm := st.Mode().Perm()
	if perm == 0 {
		perm = fs.FileMode(0o644)
	}
	tmp := localPath + ".kova-dl-" + newID()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	n, err := copyWithProgress(ctx, out, in, tr.addBytes)
	cerr := out.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		return cerr
	}
	if err := os.Rename(tmp, localPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	res.Files++
	res.Bytes += n
	tr.finishFile()
	return nil
}
