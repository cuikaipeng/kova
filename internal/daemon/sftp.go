package daemon

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pkg/sftp"

	"kero/internal/git"
	"kero/internal/proto"
)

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
	remoteDir := sftpResolvePath(p.RemoteDir, "", home)
	if err := sc.MkdirAll(remoteDir); err != nil {
		return proto.SFTPTransferResult{}, err
	}
	var res proto.SFTPTransferResult
	for _, local := range p.LocalPaths {
		if err := sftpUploadOne(sc, local, path.Join(remoteDir, filepath.Base(local)), p.Overwrite, &res); err != nil {
			return res, err
		}
	}
	return res, nil
}

func sftpUploadOne(sc *sftp.Client, localPath, remotePath string, overwrite bool, res *proto.SFTPTransferResult) error {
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
			if err := sftpUploadOne(sc, filepath.Join(localPath, e.Name()), path.Join(remotePath, e.Name()), overwrite, res); err != nil {
				return err
			}
		}
		return nil
	}
	if !overwrite {
		if _, err := sc.Stat(remotePath); err == nil {
			return nil
		}
	}
	in, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := sc.OpenFile(remotePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	cerr := out.Close()
	if err != nil {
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
	var res proto.SFTPTransferResult
	if err := sftpDownloadOne(sc, remotePath, p.LocalPath, &res); err != nil {
		return res, err
	}
	return res, nil
}

func sftpDownloadOne(sc *sftp.Client, remotePath, localPath string, res *proto.SFTPTransferResult) error {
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
			if err := sftpDownloadOne(sc, path.Join(remotePath, e.Name()), filepath.Join(localPath, e.Name()), res); err != nil {
				return err
			}
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}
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
	n, err := io.Copy(out, in)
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
	return nil
}
