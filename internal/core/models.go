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
	SecretAIAPIKey      SecretKind = "ai_api_key"
)

const (
	SecretSyncAccessToken  SecretKind = "sync_access_token"
	SecretSyncRefreshToken SecretKind = "sync_refresh_token"
	SecretSyncKeyMaterial  SecretKind = "sync_key_material"
	SecretSyncS3Secret     SecretKind = "sync_s3_secret"
	SecretSyncWebDAVPass   SecretKind = "sync_webdav_pass"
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
	Favorite       bool   `json:"favorite,omitempty"`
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

// PaneLayout records only geometry and focus; terminal contents and credentials stay out of snapshots.
type PaneLayout struct {
	Vertical bool        `json:"vertical,omitempty"`
	Percent  float32     `json:"percent,omitempty"`
	Active   bool        `json:"active,omitempty"`
	Zoomed   bool        `json:"zoomed,omitempty"`
	Left     *PaneLayout `json:"left,omitempty"`
	Right    *PaneLayout `json:"right,omitempty"`
}

type SnapshotTab struct {
	Panes        *PaneLayout `json:"panes,omitempty"`
	IsLocal      bool        `json:"is_local"`
	ConnectionID string      `json:"connection_id"`
	LocalCWD     string      `json:"local_cwd"`
	RemoteCWD    string      `json:"remote_cwd"`
	PaneCount    int         `json:"pane_count"`
}

type WorkspaceSnapshot struct {
	Named         bool          `json:"-"`
	RightTabIdx   int           `json:"right_tab_idx,omitempty"`
	FocusRight    bool          `json:"focus_right,omitempty"`
	SplitPercent  float32       `json:"split_percent,omitempty"`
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

// NetworkRouteInfo describes an SSH endpoint and the network registered for its IP.
type NetworkRouteInfo struct {
	PeerIP         string
	IPVersion      string
	ConnectionPath string
	PublicIP       string // A known public endpoint or an independently measured server egress IP.
	ASN            string
	ISP            string
	Location       string
	LineSummary    string
	LookupPending  bool
	LookupNote     string
	EgressIPv4     string          `json:"egress_ipv4,omitempty"`
	EgressIPv6     string          `json:"egress_ipv6,omitempty"`
	ReverseDNS     string          `json:"reverse_dns,omitempty"`
	BGPPrefix      string          `json:"bgp_prefix,omitempty"`
	Organization   string          `json:"organization,omitempty"`
	Region         string          `json:"region,omitempty"`
	Country        string          `json:"country,omitempty"`
	CountryCode    string          `json:"country_code,omitempty"`
	City           string          `json:"city,omitempty"`
	Timezone       string          `json:"timezone,omitempty"`
	RIR            string          `json:"rir,omitempty"`
	Purity         *IPPurityReport `json:"purity,omitempty"`
}

type IPPurityReport struct {
	TargetIP     string `json:"target_ip,omitempty"`
	CheckedAt    int64  `json:"checked_at,omitempty"`
	Pending      bool   `json:"pending,omitempty"`
	Source       string `json:"source,omitempty"`
	ErrorNote    string `json:"error_note,omitempty"`
	Score        int    `json:"score,omitempty"`
	Grade        string `json:"grade,omitempty"`
	UsageType    string `json:"usage_type,omitempty"`
	CompanyType  string `json:"company_type,omitempty"`
	ASNType      string `json:"asn_type,omitempty"`
	ASNCountry   string `json:"asn_country,omitempty"`
	NativeIPHint string `json:"native_ip_hint,omitempty"`
	AbuseScore   string `json:"abuse_score,omitempty"`
	IsProxy      bool   `json:"is_proxy,omitempty"`
	IsVPN        bool   `json:"is_vpn,omitempty"`
	IsTor        bool   `json:"is_tor,omitempty"`
	IsDatacenter bool   `json:"is_datacenter,omitempty"`
	IsAbuser     bool   `json:"is_abuser,omitempty"`
	IsCrawler    bool   `json:"is_crawler,omitempty"`
	IsMobile     bool   `json:"is_mobile,omitempty"`
	IsBogon      bool   `json:"is_bogon,omitempty"`
	IsRelay      bool   `json:"is_relay,omitempty"`
	// KnownRisks records which signals were actually supplied, including false results.
	KnownRisks   []string      `json:"known_risks,omitempty"`
	DNSBLChecked int           `json:"dnsbl_checked,omitempty"`
	DNSBLListed  int           `json:"dnsbl_listed,omitempty"`
	DNSBLResults []DNSBLResult `json:"dnsbl_results,omitempty"`
}

type DNSBLResult struct {
	Zone    string `json:"zone,omitempty"`
	Label   string `json:"label,omitempty"`
	Listed  bool   `json:"listed,omitempty"`
	Checked bool   `json:"checked,omitempty"`
}

type HostMetricsSnapshot struct {
	Hostname       string
	OSRelease      string
	PrettyOS       string
	Arch           string
	CPUModel       string
	CPUCoreModels  string
	CPUIdentifiers string
	CPUCores       int
	SystemModel    string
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
	Route          NetworkRouteInfo
	Detail         *ServerDetailSnapshot `json:"detail,omitempty"`
}

// ServerDetailSnapshot is collected on demand, independently of the live counters.
type ServerDetailSnapshot struct {
	CPUPhysicalCores  int                  `json:"cpu_physical_cores,omitempty"`
	CPUMHz            string               `json:"cpu_mhz,omitempty"`
	CPUCache          string               `json:"cpu_cache,omitempty"`
	Virtualization    string               `json:"virtualization,omitempty"`
	Timezone          string               `json:"timezone,omitempty"`
	SystemTime        string               `json:"system_time,omitempty"`
	SELinuxStatus     string               `json:"selinux_status,omitempty"`
	TCPCongestion     string               `json:"tcp_congestion,omitempty"`
	FileLimit         string               `json:"file_limit,omitempty"`
	MemAvailableBytes uint64               `json:"mem_available_bytes,omitempty"`
	MemCachedBytes    uint64               `json:"mem_cached_bytes,omitempty"`
	MemBuffersBytes   uint64               `json:"mem_buffers_bytes,omitempty"`
	HasMemAvailable   bool                 `json:"has_mem_available,omitempty"`
	HasMemCached      bool                 `json:"has_mem_cached,omitempty"`
	HasMemBuffers     bool                 `json:"has_mem_buffers,omitempty"`
	Inodes            []DiskInodeMetric    `json:"inodes,omitempty"`
	BlockDevices      []BlockDeviceInfo    `json:"block_devices,omitempty"`
	Interfaces        []NetInterfaceInfo   `json:"interfaces,omitempty"`
	ListeningPorts    []ListeningPortInfo  `json:"listening_ports,omitempty"`
	TCPStates         map[string]int       `json:"tcp_states,omitempty"`
	DNSServers        []string             `json:"dns_servers,omitempty"`
	DefaultGateway    string               `json:"default_gateway,omitempty"`
	EgressIPv4        string               `json:"egress_ipv4,omitempty"`
	EgressIPv6        string               `json:"egress_ipv6,omitempty"`
	TotalProcesses    int                  `json:"total_processes,omitempty"`
	RunningProcesses  int                  `json:"running_processes,omitempty"`
	ZombieProcesses   int                  `json:"zombie_processes,omitempty"`
	HasProcessCounts  bool                 `json:"has_process_counts,omitempty"`
	TopCPU            []ProcessMetric      `json:"top_cpu,omitempty"`
	TopMemory         []ProcessMetric      `json:"top_memory,omitempty"`
	ActiveServices    int                  `json:"active_services,omitempty"`
	HasActiveServices bool                 `json:"has_active_services,omitempty"`
	FailedServices    []string             `json:"failed_services,omitempty"`
	LoggedInUsers     []LoggedInUser       `json:"logged_in_users,omitempty"`
	Containers        []ContainerSummary   `json:"containers,omitempty"`
	Runtimes          []RuntimeVersionInfo `json:"runtimes,omitempty"`
	FirewallStatus    string               `json:"firewall_status,omitempty"`
	RecentLogins      []string             `json:"recent_logins,omitempty"`
	UpdatedAt         int64                `json:"updated_at,omitempty"`
	ErrorNote         string               `json:"error_note,omitempty"`
}

type DiskInodeMetric struct {
	Mount   string  `json:"mount,omitempty"`
	Total   uint64  `json:"total,omitempty"`
	Used    uint64  `json:"used,omitempty"`
	UsedPct float64 `json:"used_pct,omitempty"`
}

type BlockDeviceInfo struct {
	Name  string `json:"name,omitempty"`
	Size  string `json:"size,omitempty"`
	Type  string `json:"type,omitempty"`
	Model string `json:"model,omitempty"`
	Mount string `json:"mount,omitempty"`
}

type NetInterfaceInfo struct {
	Name    string   `json:"name,omitempty"`
	State   string   `json:"state,omitempty"`
	MAC     string   `json:"mac,omitempty"`
	MTU     int      `json:"mtu,omitempty"`
	IPv4    []string `json:"ipv4,omitempty"`
	IPv6    []string `json:"ipv6,omitempty"`
	RxBytes uint64   `json:"rx_bytes,omitempty"`
	TxBytes uint64   `json:"tx_bytes,omitempty"`
}

type ListeningPortInfo struct {
	Proto     string `json:"proto,omitempty"`
	LocalAddr string `json:"local_addr,omitempty"`
	Port      int    `json:"port,omitempty"`
	Process   string `json:"process,omitempty"`
	PID       int    `json:"pid,omitempty"`
}

type ProcessMetric struct {
	PID      int     `json:"pid,omitempty"`
	User     string  `json:"user,omitempty"`
	CPUPct   float64 `json:"cpu_pct,omitempty"`
	MemPct   float64 `json:"mem_pct,omitempty"`
	MemBytes uint64  `json:"mem_bytes,omitempty"`
	Command  string  `json:"command,omitempty"`
}

type LoggedInUser struct {
	User    string `json:"user,omitempty"`
	TTY     string `json:"tty,omitempty"`
	From    string `json:"from,omitempty"`
	LoginAt string `json:"login_at,omitempty"`
}

type ContainerSummary struct {
	Name    string `json:"name,omitempty"`
	Image   string `json:"image,omitempty"`
	Status  string `json:"status,omitempty"`
	Ports   string `json:"ports,omitempty"`
	Runtime string `json:"runtime,omitempty"`
}

type RuntimeVersionInfo struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}
