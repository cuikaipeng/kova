package proto

// SSHPane describes an active, connecting, or disconnected built-in SSH
// terminal pane hosted inside kerod.
type SSHPane struct {
	ProfileID string   `json:"profileId"`
	Name      string   `json:"name"`
	Host      string   `json:"host"`
	Port      int      `json:"port,omitempty"`
	User      string   `json:"user,omitempty"`
	Group     string   `json:"group,omitempty"`
	Color     string   `json:"color,omitempty"`
	JumpChain []string `json:"jumpChain,omitempty"`
	// State is "connecting", "connected", or "disconnected".
	State string `json:"state"`
	// Home is the remote home directory discovered over SFTP.
	Home string `json:"home,omitempty"`
	// Error holds the last connection failure message, if any.
	Error string `json:"error,omitempty"`
	// HostKeyPrompt is populated when connecting to an unknown host key so
	// the UI can prompt the user for TOFU confirmation.
	HostKeyPrompt *SSHHostKeyPrompt `json:"hostKeyPrompt,omitempty"`
}

// SSHHostKeyPrompt carries an unknown or changed host key's details for user
// approval (TOFU or explicit known_hosts replacement).
type SSHHostKeyPrompt struct {
	ProfileName         string `json:"profileName"`
	Host                string `json:"host"`
	Addr                string `json:"addr"`
	KeyType             string `json:"keyType"`
	Fingerprint         string `json:"fingerprint"`
	KeyLine             string `json:"keyLine"`
	Changed             bool   `json:"changed,omitempty"`
	PreviousKeyType     string `json:"previousKeyType,omitempty"`
	PreviousFingerprint string `json:"previousFingerprint,omitempty"`
	KnownHostsPath      string `json:"knownHostsPath,omitempty"`
}

// SSHTestParams test dialing an SSH profile (and its jump chain).
type SSHTestParams struct {
	ProfileID     string   `json:"profileId"`
	TrustHostKeys []string `json:"trustHostKeys,omitempty"`
}

// SSHTestResult reports the outcome of ssh.test.
type SSHTestResult struct {
	OK            bool              `json:"ok"`
	DurationMs    int64             `json:"durationMs,omitempty"`
	JumpChain     []string          `json:"jumpChain,omitempty"`
	Error         string            `json:"error,omitempty"`
	HostKeyPrompt *SSHHostKeyPrompt `json:"hostKeyPrompt,omitempty"`
}

// SSHTrustParams persist an approved host key line into ~/.ssh/known_hosts.
// When Replace is true, existing regular entries for Addr are removed first.
type SSHTrustParams struct {
	KeyLine string `json:"keyLine"`
	Replace bool   `json:"replace,omitempty"`
	Addr    string `json:"addr,omitempty"`
}

// SSHReconnectParams reconnect an existing SSH pane, optionally trusting or
// replacing a host key first.
type SSHReconnectParams struct {
	ID              string   `json:"id"`
	TrustHostKeys   []string `json:"trustHostKeys,omitempty"`
	ReplaceHostKeys bool     `json:"replaceHostKeys,omitempty"`
	ReplaceAddr     string   `json:"replaceAddr,omitempty"`
}

// SFTPUploadParams upload local files or directories directly from disk to a
// remote folder over an SSH pane's multiplexed SFTP session.
type SFTPUploadParams struct {
	TransferID string   `json:"transferId,omitempty"`
	Pane       string   `json:"pane"`
	LocalPaths []string `json:"localPaths"`
	RemoteDir  string   `json:"remoteDir"`
	Overwrite  bool     `json:"overwrite,omitempty"`
}

// SFTPDownloadParams download a remote file or directory from an SSH pane's
// SFTP session directly to LocalPath on the local disk.
type SFTPDownloadParams struct {
	TransferID string `json:"transferId,omitempty"`
	Pane       string `json:"pane"`
	RemotePath string `json:"remotePath"`
	LocalPath  string `json:"localPath"`
}

// SFTPCancelParams cancel an in-flight SFTP upload or download by ID.
type SFTPCancelParams struct {
	ID string `json:"id"`
}

// SFTPProgress reports live byte and file progress for an active or finished
// SFTP transfer.
type SFTPProgress struct {
	ID          string  `json:"id"`
	Pane        string  `json:"pane"`
	Direction   string  `json:"direction"` // "upload" or "download"
	Label       string  `json:"label"`
	CurrentFile string  `json:"currentFile,omitempty"`
	FilesDone   int     `json:"filesDone"`
	FilesTotal  int     `json:"filesTotal"`
	BytesDone   int64   `json:"bytesDone"`
	BytesTotal  int64   `json:"bytesTotal"`
	SpeedBps    float64 `json:"speedBps,omitempty"`
	Done        bool    `json:"done,omitempty"`
	Canceled    bool    `json:"canceled,omitempty"`
	Error       string  `json:"error,omitempty"`
}

// SFTPTransferResult summarizes a completed upload or download.
type SFTPTransferResult struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// SSHStatsParams request live system metrics over an SSH pane's multiplexed
// connection.
type SSHStatsParams struct {
	Pane string `json:"pane"`
}

// SSHStats holds a point-in-time snapshot of a remote SSH host's CPU, memory,
// disk, network, and top process usage.
type SSHStats struct {
	Timestamp  int64         `json:"timestamp"`
	Hostname   string        `json:"hostname,omitempty"`
	OS         string        `json:"os,omitempty"`
	Kernel     string        `json:"kernel,omitempty"`
	Arch       string        `json:"arch,omitempty"`
	UptimeSec  int64         `json:"uptimeSec,omitempty"`
	CPUCores   int           `json:"cpuCores,omitempty"`
	CPUModel   string        `json:"cpuModel,omitempty"`
	CPUPercent float64       `json:"cpuPercent"`
	CPUUserPct float64       `json:"cpuUserPct,omitempty"`
	CPUSysPct  float64       `json:"cpuSysPct,omitempty"`
	CPUIOWait  float64       `json:"cpuIOWait,omitempty"`
	Load1      float64       `json:"load1"`
	Load5      float64       `json:"load5"`
	Load15     float64       `json:"load15"`
	MemTotal   uint64        `json:"memTotal"`
	MemUsed    uint64        `json:"memUsed"`
	MemAvail   uint64        `json:"memAvail"`
	MemCached  uint64        `json:"memCached,omitempty"`
	SwapTotal  uint64        `json:"swapTotal,omitempty"`
	SwapUsed   uint64        `json:"swapUsed,omitempty"`
	Disks      []SSHDiskStat `json:"disks,omitempty"`
	NetRxBytes uint64        `json:"netRxBytes,omitempty"`
	NetTxBytes uint64        `json:"netTxBytes,omitempty"`
	NetRxRate  float64       `json:"netRxRate,omitempty"`
	NetTxRate  float64       `json:"netTxRate,omitempty"`
	NetIfaces  []SSHNetStat  `json:"netIfaces,omitempty"`
	TopProcs   []SSHProcStat `json:"topProcs,omitempty"`
}

// SSHDiskStat describes one mounted remote filesystem's capacity and usage.
type SSHDiskStat struct {
	Mount      string  `json:"mount"`
	Filesystem string  `json:"filesystem,omitempty"`
	Total      uint64  `json:"total"`
	Used       uint64  `json:"used"`
	Avail      uint64  `json:"avail"`
	UsedPct    float64 `json:"usedPct"`
}

// SSHNetStat describes one remote network interface's traffic counters and rates.
type SSHNetStat struct {
	Name    string  `json:"name"`
	RxBytes uint64  `json:"rxBytes"`
	TxBytes uint64  `json:"txBytes"`
	RxRate  float64 `json:"rxRate,omitempty"`
	TxRate  float64 `json:"txRate,omitempty"`
}

// SSHProcStat describes a top remote process by CPU/memory usage.
type SSHProcStat struct {
	PID  int     `json:"pid"`
	Name string  `json:"name"`
	CPU  float64 `json:"cpu"`
	Mem  float64 `json:"mem"`
}
