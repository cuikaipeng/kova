package daemon

// paneProc abstracts the live backend attached to a terminal pane: either a
// local pseudo-terminal process (ptyProc) or a built-in SSH client session
// (sshProc).
type paneProc interface {
	Read(b []byte) (int, error)
	Write(b []byte) (int, error)
	Resize(cols, rows, cellW, cellH int) error
	PID() int
	Foreground() int
	ClearScreen()
	Close() error
	Kill()
	Exited() <-chan struct{}
	ExitCode() int
}
