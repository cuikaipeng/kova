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
	// Encoding is the active remote terminal character encoding ("" = UTF-8).
	Encoding string `json:"encoding,omitempty"`
	// Recording reports whether per-session terminal logging is active.
	Recording bool `json:"recording,omitempty"`
	// LogPath is the active or most recent session log file path.
	LogPath string `json:"logPath,omitempty"`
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
	Resume     bool   `json:"resume,omitempty"`
}

// SFTPCopyParams stream files or directories directly from one SSH pane to
// another SSH pane (Remote ↔ Remote transfer).
type SFTPCopyParams struct {
	TransferID string   `json:"transferId,omitempty"`
	SrcPane    string   `json:"srcPane"`
	SrcPaths   []string `json:"srcPaths"`
	DstPane    string   `json:"dstPane"`
	DstDir     string   `json:"dstDir"`
	Overwrite  bool     `json:"overwrite,omitempty"`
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
	Streams     int     `json:"streams,omitempty"`
	Resumed     bool    `json:"resumed,omitempty"`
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
	NetIfaces   []SSHNetStat       `json:"netIfaces,omitempty"`
	TopProcs    []SSHProcStat      `json:"topProcs,omitempty"`
	GPUs        []SSHGPUStat       `json:"gpus,omitempty"`
	Containers  []SSHContainerStat `json:"containers,omitempty"`
	DockerState string             `json:"dockerState,omitempty"` // "", "ok", "missing", "denied"
}

// SSHGPUStat describes one NVIDIA GPU reported by nvidia-smi.
type SSHGPUStat struct {
	Index      int     `json:"index"`
	Name       string  `json:"name"`
	UtilPct    float64 `json:"utilPct"`
	MemUsedMB  float64 `json:"memUsedMB"`
	MemTotalMB float64 `json:"memTotalMB"`
	TempC      float64 `json:"tempC"`
}

// SSHContainerStat describes one Docker container on the remote host.
type SSHContainerStat struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`  // "running", "exited", "paused", ...
	Status string `json:"status"` // "Up 3 days", "Exited (0) ..."
	Ports  string `json:"ports,omitempty"`
}

// SSHProcKillParams send SIGTERM or SIGKILL to a process on an SSH host.
type SSHProcKillParams struct {
	Pane  string `json:"pane"`
	PID   int    `json:"pid"`
	Force bool   `json:"force,omitempty"`
}

// SSHDockerActionParams start, stop, or restart a Docker container over SSH.
type SSHDockerActionParams struct {
	Pane      string `json:"pane"`
	Container string `json:"container"`
	Action    string `json:"action"` // "start", "stop", "restart"
}

// SSHForwardParams identifies a saved port forward rule to start or stop.
type SSHForwardParams struct {
	ID string `json:"id"`
}

// SSHForwardStatus reports a port forward rule alongside its runtime state.
type SSHForwardStatus struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ProfileID   string `json:"profileId"`
	ProfileName string `json:"profileName,omitempty"`
	Kind        string `json:"kind"`
	BindAddr    string `json:"bindAddr"`
	LocalPort   int    `json:"localPort"`
	RemoteHost  string `json:"remoteHost,omitempty"`
	RemotePort  int    `json:"remotePort,omitempty"`
	AutoStart   bool   `json:"autoStart,omitempty"`
	Running     bool   `json:"running"`
	ListenAddr  string `json:"listenAddr,omitempty"`
	ActiveConns int64  `json:"activeConns,omitempty"`
	BytesIn     int64  `json:"bytesIn,omitempty"`
	BytesOut    int64  `json:"bytesOut,omitempty"`
	Error       string `json:"error,omitempty"`
}

// SSHExecParams runs a command or saved snippet across one or more SSH profiles.
type SSHExecParams struct {
	ProfileIDs     []string `json:"profileIds"`
	Command        string   `json:"command,omitempty"`
	SnippetID      string   `json:"snippetId,omitempty"`
	TimeoutSec     int      `json:"timeoutSec,omitempty"`
	Concurrency    int      `json:"concurrency,omitempty"`
	MaxOutputBytes int      `json:"maxOutputBytes,omitempty"`
}

// SSHExecHostResult captures one host's output from ssh.exec.
type SSHExecHostResult struct {
	ProfileID  string `json:"profileId"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	ExitCode   int    `json:"exitCode"`
	Stdout     string `json:"stdout,omitempty"`
	Stderr     string `json:"stderr,omitempty"`
	DurationMs int64  `json:"durationMs"`
	Error      string `json:"error,omitempty"`
}

// SSHExecResult aggregates per-host results from ssh.exec.
type SSHExecResult struct {
	Results []SSHExecHostResult `json:"results"`
}

// SSHLogParams starts or stops per-session terminal logging for an SSH pane.
type SSHLogParams struct {
	Pane string `json:"pane"`
	Path string `json:"path,omitempty"`
}

// SSHLogResult reports the resulting recording state and log file path.
type SSHLogResult struct {
	Recording bool   `json:"recording"`
	Path      string `json:"path,omitempty"`
}

// SSHEncodingParams switches an active SSH pane's character encoding live.
type SSHEncodingParams struct {
	Pane     string `json:"pane"`
	Encoding string `json:"encoding"`
}

// SSHHistoryParams queries per-server command history suggestions.
type SSHHistoryParams struct {
	ProfileID string `json:"profileId"`
	Query     string `json:"query,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// SSHHistoryEntry is one ranked command suggestion for an SSH profile.
type SSHHistoryEntry struct {
	Command  string `json:"command"`
	Count    int    `json:"count"`
	LastUsed int64  `json:"lastUsed"`
}

// MCPApprovalRequest asks the desktop app to approve a gated MCP agent tool call.
type MCPApprovalRequest struct {
	ID        string   `json:"id"`
	Agent     string   `json:"agent"`
	Tool      string   `json:"tool"`
	Task      string   `json:"task,omitempty"`
	Targets   []string `json:"targets,omitempty"`
	Command   string   `json:"command,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Risk      string   `json:"risk"` // "read", "modify", "high"
	CreatedAt int64    `json:"createdAt"`
}

// MCPApprovalDecision delivers the user's decision for an MCPApprovalRequest.
type MCPApprovalDecision struct {
	ID       string `json:"id"`
	Decision string `json:"decision"` // "allow_once", "allow_hour", "allow_always", "deny"
}

// MCPAllowedAgent represents a temporary or persistent agent allowlist entry.
type MCPAllowedAgent struct {
	Agent     string `json:"agent"`
	Always    bool   `json:"always,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

// MCPPolicy summarizes the MCP server's enabled state and active agent grants.
type MCPPolicy struct {
	Enabled       bool              `json:"enabled"`
	AllowedAgents []MCPAllowedAgent `json:"allowedAgents,omitempty"`
}

// MCPPolicyUpdateParams toggles MCP server access or revokes an allowed agent.
type MCPPolicyUpdateParams struct {
	Enabled     *bool  `json:"enabled,omitempty"`
	RevokeAgent string `json:"revokeAgent,omitempty"`
}

// MCPActivityEntry records one agent action executed or logged on a server.
type MCPActivityEntry struct {
	ID          string `json:"id"`
	Task        string `json:"task,omitempty"`
	Agent       string `json:"agent"`
	ProfileID   string `json:"profileId,omitempty"`
	ProfileName string `json:"profileName,omitempty"`
	Tool        string `json:"tool"`
	Command     string `json:"command,omitempty"`
	Risk        string `json:"risk,omitempty"`
	Outcome     string `json:"outcome"` // "ok", "denied", "error", "logged"
	ExitCode    int    `json:"exitCode,omitempty"`
	Output      string `json:"output,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	Timestamp   int64  `json:"timestamp"`
}

// MCPActivityListParams filters recorded agent activity entries.
type MCPActivityListParams struct {
	ProfileID string `json:"profileId,omitempty"`
	Limit     int    `json:"limit,omitempty"`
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
