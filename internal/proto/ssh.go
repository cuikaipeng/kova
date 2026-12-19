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

// SSHHostKeyPrompt carries an unknown host key's details for TOFU approval.
type SSHHostKeyPrompt struct {
	ProfileName string `json:"profileName"`
	Host        string `json:"host"`
	Addr        string `json:"addr"`
	KeyType     string `json:"keyType"`
	Fingerprint string `json:"fingerprint"`
	KeyLine     string `json:"keyLine"`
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
type SSHTrustParams struct {
	KeyLine string `json:"keyLine"`
}

// SSHReconnectParams reconnect an existing SSH pane, optionally trusting a
// host key first.
type SSHReconnectParams struct {
	ID            string   `json:"id"`
	TrustHostKeys []string `json:"trustHostKeys,omitempty"`
}

// SFTPUploadParams upload local files or directories directly from disk to a
// remote folder over an SSH pane's multiplexed SFTP session.
type SFTPUploadParams struct {
	Pane       string   `json:"pane"`
	LocalPaths []string `json:"localPaths"`
	RemoteDir  string   `json:"remoteDir"`
	Overwrite  bool     `json:"overwrite,omitempty"`
}

// SFTPDownloadParams download a remote file or directory from an SSH pane's
// SFTP session directly to LocalPath on the local disk.
type SFTPDownloadParams struct {
	Pane       string `json:"pane"`
	RemotePath string `json:"remotePath"`
	LocalPath  string `json:"localPath"`
}

// SFTPTransferResult summarizes a completed upload or download.
type SFTPTransferResult struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}
