package core

// AuthMethod defines how an SSH connection authenticates.
type AuthMethod string

const (
	AuthKey      AuthMethod = "key"
	AuthPassword AuthMethod = "password"
	AuthAgent    AuthMethod = "agent"
)

// SecretKind isolates sensitive material types stored in the encrypted secrets table.
type SecretKind string

const (
	SecretPassword      SecretKind = "password"
	SecretPrivateKey    SecretKind = "private_key"
	SecretKeyPassphrase SecretKind = "key_passphrase"
	SecretTOTPSeed      SecretKind = "totp_seed"
	SecretProxyPassword SecretKind = "proxy_password"
)

type Folder struct {
	ID        string `json:"id"`
	ParentID  string `json:"parent_id"`
	Name      string `json:"name"`
	SortOrder int    `json:"sort_order"`
	CreatedAt int64  `json:"created_at"`
}

type Connection struct {
	ID                 string     `json:"id"`
	FolderID           string     `json:"folder_id"`
	GroupName          string     `json:"group_name"`
	Name               string     `json:"name"`
	Host               string     `json:"host"`
	Port               int        `json:"port"`
	Username           string     `json:"username"`
	AuthType           AuthMethod `json:"auth_type"`
	CredentialSecretID string     `json:"credential_secret_id"`
	KeyID              string     `json:"key_id"`
	TOTPSecretID       string     `json:"totp_secret_id"`
	TOTPPromptHint     string     `json:"totp_prompt_hint"`
	JumpChain          []string   `json:"jump_chain"` // Connection IDs or user@host:port hops
	ProxyID            string     `json:"proxy_id"`
	Tags               []string   `json:"tags"`
	Favorite           bool       `json:"favorite"`
	SortOrder          int        `json:"sort_order"`
	InitialDir         string     `json:"initial_dir"`
	KeepAliveSec       int        `json:"keep_alive_sec"`
	AllowLegacyCrypto  bool       `json:"allow_legacy_crypto"`
	MonitorEnabled     bool       `json:"monitor_enabled"`
	AllowMCP           bool       `json:"allow_mcp"`
	LastConnectedAt    int64      `json:"last_connected_at"`
	UpdatedAt          int64      `json:"updated_at"`
}

type SSHKeyGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type SSHKeyRecord struct {
	ID                 string `json:"id"`
	GroupID            string `json:"group_id"`
	Name               string `json:"name"`
	Algorithm          string `json:"algorithm"`
	Bits               int    `json:"bits"`
	FingerprintSHA256  string `json:"fingerprint_sha256"`
	PublicKey          string `json:"public_key"`
	PrivateKeySecretID string `json:"private_key_secret_id"`
	PassphraseSecretID string `json:"passphrase_secret_id"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

type KnownHostRecord struct {
	HostPort          string `json:"host_port"`
	KeyType           string `json:"key_type"`
	FingerprintSHA256 string `json:"fingerprint_sha256"`
	PublicKeyBase64   string `json:"public_key_base64"`
	FirstSeenAt       int64  `json:"first_seen_at"`
	UpdatedAt         int64  `json:"updated_at"`
}

type PortForwardRule struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connection_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"` // "L", "R", "D"
	BindAddr     string `json:"bind_addr"`
	BindPort     int    `json:"bind_port"`
	TargetHost   string `json:"target_host"`
	TargetPort   int    `json:"target_port"`
	AutoStart    bool   `json:"auto_start"`
	Standalone   bool   `json:"standalone"`
	UpdatedAt    int64  `json:"updated_at"`
}

type ProxyConfig struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"` // "socks5" or "http"
	Host             string `json:"host"`
	Port             int    `json:"port"`
	Username         string `json:"username"`
	PasswordSecretID string `json:"password_secret_id"`
	UpdatedAt        int64  `json:"updated_at"`
}

type Snippet struct {
	ID             string `json:"id"`
	Category       string `json:"category"`
	Title          string `json:"title"`
	Template       string `json:"template"`
	RequireConfirm bool   `json:"require_confirm"`
	AutoEnter      bool   `json:"auto_enter"`
	SortOrder      int    `json:"sort_order"`
	UpdatedAt      int64  `json:"updated_at"`
}

type TransferStatus string

const (
	TransferQueued   TransferStatus = "queued"
	TransferRunning  TransferStatus = "running"
	TransferPaused   TransferStatus = "paused"
	TransferDone     TransferStatus = "done"
	TransferFailed   TransferStatus = "failed"
	TransferCanceled TransferStatus = "canceled"
)

type TransferItem struct {
	ID          string         `json:"id"`
	SessionID   string         `json:"session_id"`
	HostName    string         `json:"host_name"`
	Direction   string         `json:"direction"` // "upload" | "download"
	IsDir       bool           `json:"is_dir"`
	LocalPath   string         `json:"local_path"`
	RemotePath  string         `json:"remote_path"`
	CurrentFile string         `json:"current_file"`
	TotalBytes  int64          `json:"total_bytes"`
	DoneBytes   int64          `json:"done_bytes"`
	SpeedBps    int64          `json:"speed_bps"`
	TotalFiles  int            `json:"total_files"`
	DoneFiles   int            `json:"done_files"`
	Status      TransferStatus `json:"status"`
	Paused      bool           `json:"paused"`
	ErrorMsg    string         `json:"error_msg"`
	Resumed     bool           `json:"resumed"`
}

type SnapshotTab struct {
	IsLocal      bool   `json:"is_local"`
	ConnectionID string `json:"connection_id"`
	LocalCWD     string `json:"local_cwd"`
	RemoteCWD    string `json:"remote_cwd"`
	PaneCount    int    `json:"pane_count"`
}

type WorkspaceSnapshot struct {
	Tabs          []SnapshotTab `json:"tabs"`
	ActiveTabIdx  int           `json:"active_tab_idx"`
	ShowWing      bool          `json:"show_wing"`
	StageMode     int           `json:"stage_mode"`
	SftpRightSide bool          `json:"sftp_right_side"`
}

type ProcessSnapshot struct {
	PID     int
	User    string
	CPUPct  float64
	MemPct  float64
	Command string
}

type DiskMountSnapshot struct {
	Mount      string
	Filesystem string
	UsedBytes  uint64
	TotalBytes uint64
	UsedPct    float64
}

type HostMetricsSnapshot struct {
	Hostname       string
	OSRelease      string
	PrettyOS       string
	Arch           string
	CPUModel       string
	CPUCores       int
	UptimeSec      int64
	Load1          float64
	Load5          float64
	Load15         float64
	CPUPercent     float64
	MemUsedBytes   uint64
	MemTotalBytes  uint64
	SwapUsedBytes  uint64
	SwapTotalBytes uint64
	DiskMount      string
	DiskUsedBytes  uint64
	DiskTotalBytes uint64
	DiskUsedPct    float64
	Disks          []DiskMountSnapshot
	NetInterface   string
	NetRxBps       uint64
	NetTxBps       uint64
	NetRxTotal     uint64
	NetTxTotal     uint64
	Processes      []ProcessSnapshot
	UpdatedAt      int64
	Unsupported    bool
	CPUAvailable   bool
	LoadAvailable  bool
	NetAvailable   bool
	NetRateReady   bool
}
