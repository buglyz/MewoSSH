package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"mewossh/assets"
	"mewossh/internal/audit"
	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/storage"
	mewosync "mewossh/internal/sync"
	"mewossh/internal/tunnel"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	gossh "golang.org/x/crypto/ssh"
)

type SessionState string

const (
	SessionConnecting   SessionState = "connecting"
	SessionConnected    SessionState = "connected"
	SessionDisconnected SessionState = "disconnected"
)

type EditorSession struct {
	FilePath        string
	DisplayName     string
	IsRemote        bool
	Encoding        string
	PermText        string
	RemoteSnap      mewosftp.RemoteTextSnapshot
	LocalSnap       mewosftp.LocalTextSnapshot
	OrigBuf         *editor.Buffer
	EditBuf         *editor.Buffer
	EdState         *editor.State
	DiffState       *editor.DiffState
	ShowDiff        bool
	HasConflict     bool
	Saving          bool
	StatusMsg       string
	SaveError       bool
	DiscardOpen     bool
	reviewedContent string
}

type SessionTab struct {
	ID              string
	Title           string
	IsLocal         bool
	ConnCfg         core.Connection
	State           SessionState
	ConnectProgress float32
	StepText        string
	ErrorMsg        string
	RTTText         string
	InBroadcast     bool
	CancelDial      context.CancelFunc
	TabMenuOpen     bool
	dialContext     context.Context
	closeWithWindow bool
	closeGuard      *PendingCloseGuardDialog
	restorePanes    int
	wallpaper       wallpaperSlot

	DialRes      *mewossh.DialResult
	PTY          *mewossh.PTYConn
	Term         *terminal.Terminal
	RootPane     *PaneNode
	ActivePaneID string
	ZoomedPaneID string
	ClipboardReq *terminal.ClipboardRequest
	SFTPSvc      *mewosftp.Service

	RemoteCWD       string
	LocalCWD        string
	PathEditMode    bool
	PathEditInput   string
	ShowHiddenFiles bool
	SFTPFilter      string
	SFTPPullOffset  ui.Point
	RemoteFiles     []mewosftp.FileEntry
	RemoteMenus     []bool
	LocalFiles      []mewosftp.FileEntry
	LocalMenus      []bool
	SFTPError       string
	localFilePane   filePaneState
	remoteFilePane  filePaneState

	Editor           *EditorSession
	EditorLoading    bool
	sftpLocalSide    bool
	Metrics          core.HostMetricsSnapshot
	metricRefresh    chan struct{}
	RefreshingVitals bool
	DetachedWin      *mygo.Window
	DetachedPinned   bool
	favoritesOpen    bool
	StopBgCh         chan struct{}
}

type PendingHostKeyDialog struct {
	Prompt     mewossh.HostKeyPrompt
	RiskAck    bool
	DecisionCh chan mewossh.HostKeyDecision
	Tab        *SessionTab
}

type PendingAuthDialog struct {
	HostLabel   string
	PromptLabel string
	Echo        bool
	ConnID      string
	InputValue  string
	SaveToVault bool
	ReplyCh     chan authReply
	Tab         *SessionTab
}

type authReply struct {
	value string
	ok    bool
}

type conflictReply struct {
	action   mewosftp.ConflictAction
	applyAll bool
}

type PendingConflictDialog struct {
	Tab        *SessionTab
	Prompt     mewosftp.ConflictPrompt
	ApplyToAll bool
	ReplyCh    chan conflictReply
}

type PendingCloseGuardDialog struct {
	Title        string
	Message      string
	ConfirmLabel string
	OnConfirm    func()
}

type transferControl struct {
	mu             sync.Mutex
	cancel         context.CancelFunc
	pauseRequested bool
	tab            *SessionTab
}

type HostFormState struct {
	EditingID     string
	Tab           int
	Name          string
	FolderID      string
	Group         string
	TagsInput     string
	Favorite      bool
	Host          string
	Port          string
	User          string
	AuthTypeIdx   int // 0: 密钥, 1: 密码, 2: 本机 Agent
	SelectedKeyID string
	PasswordInput string
	TOTPSeedInput string
	JumpHost      string
	ProxyID       string
	InitialDir    string
	KeepAlive     bool
	LegacyCrypto  bool
	AllowMCP      bool
	Testing       bool
	Saving        bool
	TestMsg       string
	TestOK        bool
}

type ImportCandidate struct {
	Host     core.SSHConfigHost
	Selected bool
}

type KeyModalState struct {
	Open             bool
	ModeIdx          int // 0: 生成密钥对, 1: 导入/粘贴私钥
	Name             string
	GroupID          string
	AlgoIdx          int // 0: Ed25519, 1: ECDSA P-256, 2: RSA 4096
	Passphrase       string
	RawKeyText       string
	PendingFileBytes []byte
	Busy             bool
	ErrorMsg         string
}

type TunnelDraft struct {
	Open, Busy, Removing, AutoStart, Standalone bool
	RevealAddresses                             bool
	EditingID, Name, ConnectionID               string
	KindIdx                                     int // 0: L, 1: D, 2: R
	BindAddr, BindPort                          string
	TargetHost, TargetPort                      string
	ErrorMsg                                    string
}

type ProxyDraft struct {
	Open      bool
	EditingID string
	Name      string
	ProtoIdx  int // 0: socks5, 1: http
	Host      string
	Port      string
	Username  string
	Password  string
	Busy      bool
	Error     string
}

type FolderDraft struct {
	Open      bool
	EditingID string
	ParentID  string
	Name      string
}

type BackupModalState struct {
	Open       bool
	IsImport   bool
	Passphrase string
	FilePath   string
	StatusMsg  string
	IsErr      bool
	Busy       bool
}

type SFTPPromptState struct {
	Open      bool
	Kind      string // "mkdir" | "touch" | "rename"
	Tab       *SessionTab
	IsRemote  bool
	Dir       string
	OldPath   string
	InputName string
	Busy      bool
	Error     string
}

type ChmodModalState struct {
	Open    bool
	Tab     *SessionTab
	FileIdx int
	Name    string
	IsDir   bool
	Path    string
	Bits    [9]bool
}

type AppPreferences struct {
	Dark                  bool                    `json:"dark"`
	FollowSystemTheme     bool                    `json:"follow_system_theme,omitempty"`
	ColorScheme           theme.ColorScheme       `json:"color_scheme"`
	AccentColor           ui.Color                `json:"accent_color,omitzero"`
	Font                  theme.FontChoice        `json:"font"`
	CustomFonts           theme.CustomFontsConfig `json:"custom_fonts,omitzero"`
	PrivacyMask           bool                    `json:"privacy_mask"`
	TermDarkScheme        string                  `json:"term_dark_scheme"`
	TermLightScheme       string                  `json:"term_light_scheme"`
	TermFontSize          float32                 `json:"term_font_size"`
	TermMinContrast       float32                 `json:"term_min_contrast"`
	TermCursorStyle       string                  `json:"term_cursor_style,omitempty"`
	TermCursorBlink       bool                    `json:"term_cursor_blink,omitempty"`
	SSHKeepAliveSec       int                     `json:"ssh_keep_alive_sec,omitempty"`
	SFTPConflictPolicy    string                  `json:"sftp_conflict_policy,omitempty"`
	LocalDefaultDir       string                  `json:"local_default_dir"`
	UIZoom                float32                 `json:"ui_zoom"`
	PinnedNavBar          bool                    `json:"pinned_nav_bar,omitempty"`       // 常驻导航栏
	PinnedNavBarStyle     string                  `json:"pinned_nav_bar_style,omitempty"` // "full" (展开侧栏) | "rail" (精简图标栏)
	ClipboardClearSec     int                     `json:"clipboard_clear_sec"`
	MinimizeToTray        bool                    `json:"minimize_to_tray"`
	ConfirmMultilinePaste bool                    `json:"confirm_multiline_paste"`
	KeepAwakeOnTransfer   bool                    `json:"keep_awake_on_transfer"`
	RestoreTabsOnLaunch   bool                    `json:"restore_tabs_on_launch"`
	// Backdrop is a read-only snapshot; replace it through SetBackdropConfig.
	Backdrop *theme.BackdropConfig `json:"backdrop"`
}

var defaultBackdropConfig = theme.DefaultBackdropConfig()

func (p *AppPreferences) UnmarshalJSON(data []byte) error {
	type plain AppPreferences
	next := plain(*p)
	// Decode a fresh object so JSON never edits a published snapshot in place.
	next.Backdrop = nil
	if err := json.Unmarshal(data, &next); err != nil {
		return err
	}
	if next.Backdrop == nil {
		next.Backdrop = &defaultBackdropConfig
	} else {
		next.Backdrop = preferenceBackdrop(*next.Backdrop)
	}
	*p = AppPreferences(next)
	return nil
}

func preferenceBackdrop(cfg theme.BackdropConfig) *theme.BackdropConfig {
	cfg = cfg.Normalized()
	// Keep the default comparable across profiles, including legacy
	// preferences that never stored a backdrop. All edits copy before saving.
	if reflect.DeepEqual(cfg, defaultBackdropConfig) {
		return &defaultBackdropConfig
	}
	cfg.HostWallpapers = maps.Clone(cfg.HostWallpapers)
	cfg.HostBannerColors = maps.Clone(cfg.HostBannerColors)
	return &cfg
}

type workbenchLayout struct {
	ShowWing      bool `json:"show_wing"`
	SftpRightSide bool `json:"sftp_right_side"`
}

type Controller struct {
	Win                 *mygo.Window
	postUITest          func(func()) // serial frame dispatcher for a windowless UI tester
	systemDark          bool
	reduceTransparency  bool
	sshPrompt           chan struct{}
	Tray                *mygo.Tray
	Quitting            bool
	DataDir             string
	Store               *storage.Store
	Vault               *vault.EnvelopeVault
	VaultCfg            vault.Meta
	Verifier            *mewossh.HostKeyVerifier
	Tunnels             *tunnel.Manager
	KeepAwake           *mewosftp.KeepAwakeGuard
	Wallpapers          *theme.WallpaperManager
	CustomFonts         *theme.CustomFontManager
	resolvedCustomFonts theme.ResolvedCustomFonts
	customFontBusy      map[theme.FontSlot]bool
	DetachedMap         map[string]*mygo.Window
	wallpaper           wallpaperSlot
	wallpaperPreview    wallpaperSlot
	wallpaperImporting  bool
	terminalThemes      map[string]*terminal.Theme
	appearance          [2]workspaceAppearance // indexed by light/dark; only accessed on the UI thread

	// UI Navigation, Motion & Feedback State
	Prefs               AppPreferences
	Splash              SplashState
	ThemeWipe           ThemeWipeState
	PrivacyMask         bool
	ShowWing            bool
	FocusMode           bool
	ActiveTabIdx        int // 0: 工作台 (Hub), 1..N: Sessions[idx-1]; owns the left split slot
	SplitSessionMode    bool
	SplitRightSessionID string
	SplitFocusRight     bool
	DualSessionSplitPct float32
	TabSlideDir         float32
	HubSection          int // 0: 主机, 1: 密钥与凭据, 2: 端口转发, 3: 设置
	PageSlideDir        float32
	HomeFilter          string
	ActiveFolderID      string
	CollapsedFolders    map[string]bool
	ActiveTagFilter     string
	OnlyFavorites       bool
	StageMode           int // 0: 终端, 1: 分屏 SFTP, 2: 在线编辑
	SftpRightSide       bool
	DualPaneSFTP        bool
	BroadcastMode       bool
	ShowTransfers       bool
	RefreshingHub       bool
	HubPullOffset       ui.Point
	HubScroll           ui.ScrollState
	HelpPopoverHosts    bool
	HelpPopoverKeys     bool
	HelpPopoverTunnel   bool
	PerfPanelTab        int // 0: 核心 (CPU/内存), 1: 存储 (磁盘/交换), 2: 网络 (吞吐/负载)
	PerfSlideDir        float32
	ServerInfoModalOpen bool
	ServerInfoPanel     int
	visibleMetrics      atomic.Pointer[SessionTab]
	CaptureMetrics      bool // Capture real samples when smoke verification keeps its native window hidden.

	Toasts            []ToastNotice
	ConnectingTunnels map[string]bool
	ImportingKeyBusy  bool
	KeyDropStatus     string
	KeyDropIsError    bool

	RightSplitWidth  float32
	BottomDockHeight float32

	// Domain Data Cache
	Folders       []core.Folder
	Connections   []core.Connection
	hostDirectory hostDirectoryCache
	ConnMenus     []bool
	SelectedConn  int
	SSHKeys       []core.SSHKeyRecord
	SSHKeyGroups  []core.SSHKeyGroup
	KeyGroupView  string
	KeyGroupEdit  keyGroupDraft
	KeyGroupMove  keyGroupMove
	KeyRefCounts  map[string][]string
	SelectedKey   int
	KeysSubTab    int
	KnownHosts    []core.KnownHostRecord
	ForwardRules  []core.PortForwardRule
	Proxies       []core.ProxyConfig
	Snippets      []core.Snippet
	TunnelsSub    int // 0: 转发规则, 1: 出站代理
	Sessions      []*SessionTab

	// Transfers Queue & Active Cancel/Pause Handles
	TransfersMu          sync.Mutex
	Transfers            []core.TransferItem
	transferCtrl         map[string]*transferControl
	transferProgressDraw time.Time // guarded by TransfersMu

	// Interactive Inputs & Command History
	SearchQuery            string
	SettingsOpen           bool
	settingsOpenFromTopBar bool
	SettingsPage           int
	SettingsQuery          string
	BackdropPreview        bool
	settingsUpdate         updateCheckResult
	settingsSavedAt        time.Time
	prefsWrites            chan AppPreferences
	prefsDone              chan struct{}
	snapshotWrites         chan core.WorkspaceSnapshot
	layoutWrites           chan workbenchLayout
	snapshotTouched        bool
	shutdownLayout         workbenchLayout
	SkipWorkspaceSnapshots bool // Smoke captures use disposable workspace state.
	CommandInput           string
	favoritesOpen          bool
	CommandHistory         []string
	CommandHistIdx         int
	ActionBanner           string
	TermFindOpen           bool
	TermFindQuery          string
	TermFindStatus         terminal.SearchStatus

	VaultPassInput    string
	VaultNewPassInput string
	VaultErrorMsg     string
	VaultBusy         bool

	CmdPaletteOpen   bool
	CmdPaletteQuery  string
	CmdPaletteCursor int

	HostModalOpen     bool
	HostForm          HostFormState
	PendingHostKey    *PendingHostKeyDialog
	PendingAuth       *PendingAuthDialog
	PendingConflict   *PendingConflictDialog
	PendingPaste      *PendingPasteDialog
	PendingCloseGuard *PendingCloseGuardDialog

	ImportModalOpen  bool
	ImportSourcePath string
	ImportList       []ImportCandidate
	MultiImport      MultiImportModalState
	SnippetDrawer    SnippetDrawerState
	snippetOwner     *SessionTab // nil means the main window

	MCPSettings    MCPSettingsState
	AuditLog       *audit.Logger
	mcpWrites      sync.WaitGroup // Accepted MCP settings and audit writes finish before closing the store.
	auditRequest   uint64
	mcpClientReq   uint64
	mcpTestReq     uint64
	mcpPageVisible bool

	SyncSettings        SyncSettingsState
	SyncConflict        SyncConflictModalState
	syncCfg             mewosync.SyncConfig
	syncEngine          *mewosync.Engine
	syncRemote          mewosync.RemoteProvider
	syncBinding         SyncBackendChoice
	syncContext         context.Context
	syncCancel          context.CancelFunc
	syncJobCancel       context.CancelFunc
	syncWorkers         sync.WaitGroup
	syncSSECancel       context.CancelFunc
	syncSSEDone         <-chan struct{}
	syncAutoQueued      bool
	syncInventoryQueued bool
	syncRefreshNeeded   bool
	pendingPKCE         syncPKCE

	KeyModal        KeyModalState
	TunnelModal     TunnelDraft
	ProxyModal      ProxyDraft
	FolderModal     FolderDraft
	BackupModal     BackupModalState
	SFTPPromptModal *SFTPPromptState
	ChmodModal      ChmodModalState

	standaloneMu    sync.Mutex
	standaloneConns map[string]*mewossh.DialResult
	closed          chan struct{}
}

func NewController(ctx context.Context, dataDir string) (*Controller, error) {
	assets.RegisterFonts()

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "mewossh.db")
	st, err := storage.Open(ctx, dbPath)
	if err != nil {
		return nil, err
	}

	homeDir, _ := os.UserHomeDir()
	defaultLocalDir := homeDir
	if wd, err := os.Getwd(); err == nil && wd != "" {
		defaultLocalDir = wd
	}

	c := &Controller{
		DataDir:     dataDir,
		Store:       st,
		Vault:       vault.New(),
		Tunnels:     tunnel.NewManager(),
		KeepAwake:   mewosftp.NewKeepAwakeGuard(),
		Wallpapers:  theme.NewWallpaperManager(dataDir),
		CustomFonts: theme.NewCustomFontManager(dataDir),
		AuditLog:    audit.NewLogger(filepath.Join(dataDir, audit.FileName)),
		Prefs: AppPreferences{
			Dark:                  true,
			Font:                  theme.FontHarmony,
			TermDarkScheme:        "workspace",
			TermLightScheme:       "workspace",
			TermFontSize:          defaultTerminalFontSize,
			TermMinContrast:       4.8,
			LocalDefaultDir:       defaultLocalDir,
			UIZoom:                1.0,
			ClipboardClearSec:     30,
			MinimizeToTray:        true,
			ConfirmMultilinePaste: true,
			KeepAwakeOnTransfer:   true,
			Backdrop:              &defaultBackdropConfig,
		},
		ShowWing:            true,
		DualSessionSplitPct: 50,
		ActiveTabIdx:        0,
		HomeFilter:          "全部主机",
		SelectedConn:        -1,
		SelectedKey:         -1,
		StageMode:           1,
		DualPaneSFTP:        true,
		RightSplitWidth:     476,
		BottomDockHeight:    248,
		CollapsedFolders:    make(map[string]bool),
		ConnectingTunnels:   make(map[string]bool),
		DetachedMap:         make(map[string]*mygo.Window),
		KeyRefCounts:        make(map[string][]string),
		transferCtrl:        make(map[string]*transferControl),
		CommandHistIdx:      -1,
		KeyModal:            KeyModalState{Name: "mewossh-ed25519"},
		KeyGroupView:        allKeyGroups,
		standaloneConns:     make(map[string]*mewossh.DialResult),
		closed:              make(chan struct{}),
		sshPrompt:           make(chan struct{}, 1),
		prefsWrites:         make(chan AppPreferences, 1),
		prefsDone:           make(chan struct{}),
		snapshotWrites:      make(chan core.WorkspaceSnapshot, 1),
		layoutWrites:        make(chan workbenchLayout, 1),
	}

	_, _ = st.GetPreference(ctx, "ui_prefs", &c.Prefs)
	// Resolve saved fonts before the native event loop or any terminal starts.
	if c.Prefs.CustomFonts.HasAny() {
		c.resolvedCustomFonts = c.CustomFonts.EnsureAll(c.Prefs.CustomFonts)
	}
	c.loadWorkbenchLayout(ctx)
	if c.Prefs.ColorScheme == "" {
		c.Prefs.ColorScheme = theme.SchemeJade
		// Older builds already paired the default Ghostty themes with
		// workspace backgrounds. Preserve that pairing across upgrades.
		if c.Prefs.TermDarkScheme == "Catppuccin Mocha" {
			c.Prefs.TermDarkScheme = "workspace"
		}
		if c.Prefs.TermLightScheme == "Catppuccin Latte" {
			c.Prefs.TermLightScheme = "workspace"
		}
	}
	switch c.Prefs.ColorScheme {
	case theme.SchemeJade, theme.SchemeGlacier, theme.SchemeIris, theme.SchemeAmber:
	default:
		c.Prefs.ColorScheme = theme.SchemeJade
	}
	c.PrivacyMask = c.Prefs.PrivacyMask
	if c.Prefs.TermFontSize < terminalFontSizeMin {
		c.Prefs.TermFontSize = defaultTerminalFontSize
	}
	c.Prefs.TermFontSize = clampTerminalFontSize(c.Prefs.TermFontSize)
	if c.Prefs.TermMinContrast < 1 {
		c.Prefs.TermMinContrast = 4.8
	}
	if c.Prefs.TermDarkScheme == "" {
		c.Prefs.TermDarkScheme = "workspace"
	}
	if c.Prefs.TermDarkScheme == "Tokyo Night" {
		c.Prefs.TermDarkScheme = "TokyoNight"
	}
	if c.Prefs.TermLightScheme == "" {
		c.Prefs.TermLightScheme = "workspace"
	}
	if c.Prefs.UIZoom < 0.8 || c.Prefs.UIZoom > 1.5 {
		c.Prefs.UIZoom = 1.0
	}
	if c.Prefs.ClipboardClearSec <= 0 {
		c.Prefs.ClipboardClearSec = 30
	}
	c.loadTerminalThemes()

	vMeta, exists, err := st.LoadVaultMeta(ctx)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	if !exists {
		vMeta, err = c.Vault.InitDeviceMode(dataDir)
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		if err := st.SaveVaultMeta(ctx, vMeta); err != nil {
			_ = st.Close()
			return nil, err
		}
	} else if vMeta.Mode == vault.ModeDeviceSilent {
		if err := c.Vault.UnlockWithDevice(vMeta, dataDir); err != nil {
			c.VaultErrorMsg = vault.SanitizeLogText(err.Error())
		}
	}
	c.VaultCfg = vMeta

	c.loadMCPSettings(ctx)
	c.syncContext, c.syncCancel = context.WithCancel(context.Background())
	c.LoadSyncState(ctx)
	c.Verifier = mewossh.NewHostKeyVerifier(st, c.promptHostKeyFromWorker)
	c.ReloadAllFromDB(ctx)
	go c.runVaultIdleWatchdog()
	go c.writePreferences()

	return c, nil
}

func (c *Controller) hasBlockingOverlay(detachedTab *SessionTab) bool {
	settingsBlock := c.SettingsOpen && (detachedTab != nil || !c.backdropPreviewActive())
	if c.Splash.Active || settingsBlock || c.IsAuthModalOpen() || c.CmdPaletteOpen ||
		c.HostModalOpen || c.SnippetDrawer.Open || c.MultiImport.Open || c.SyncConflict.Open ||
		c.PendingCloseGuard != nil || c.ImportModalOpen || c.KeyModal.Open ||
		c.TunnelModal.Open || c.ProxyModal.Open || c.FolderModal.Open || c.BackupModal.Open ||
		c.KeyGroupEdit.Open || c.KeyGroupMove.Open || c.SFTPPromptModal != nil && c.SFTPPromptModal.Open ||
		c.ChmodModal.Open || c.ServerInfoModalOpen || c.PendingHostKey != nil ||
		c.PendingAuth != nil || c.PendingConflict != nil || c.PendingPaste != nil || c.ShowTransfers {
		return true
	}
	if detachedTab != nil {
		return detachedTab.closeGuard != nil || detachedTab.favoritesOpen
	}
	if c.ActiveTabIdx == 0 {
		switch c.HubSection {
		case 0:
			return c.HelpPopoverHosts
		case 1:
			return c.HelpPopoverKeys
		case 2:
			return c.HelpPopoverTunnel
		}
	}
	return c.favoritesOpen
}

// --- Unified Toast Feedback & Pull-to-Refresh ---

func (c *Controller) SwitchHubSection(next int) {
	if next == 3 {
		c.OpenSettings()
		return
	}
	if next == c.HubSection {
		return
	}
	if next > c.HubSection {
		c.PageSlideDir = 1
	} else {
		c.PageSlideDir = -1
	}
	c.HubSection = next
}

func (c *Controller) SwitchActiveTab(next int) {
	if next == c.ActiveTabIdx {
		return
	}
	if c.SplitSessionMode {
		defer c.endFindOnSplitSessionChange(c.FocusedSession())
	}
	if next > c.ActiveTabIdx {
		c.TabSlideDir = 1
	} else {
		c.TabSlideDir = -1
	}
	c.ActiveTabIdx = next
	c.SplitFocusRight = false
	if tab := c.indexedSession(); tab == nil || !tabUsesMainWindow(tab) {
		c.FocusMode = false
		c.clearDualSessionSplit()
	} else if tab.ID == c.SplitRightSessionID {
		c.SplitRightSessionID = ""
	}
}

func (c *Controller) OpenSettingsFromTopBar() {
	c.settingsOpenFromTopBar = true
	c.OpenSettings()
}

func normalizePinnedNavBarStyle(style string) string {
	if strings.EqualFold(strings.TrimSpace(style), "rail") {
		return "rail"
	}
	return "full"
}

func (c *Controller) effectivePinnedNavBarStyle() string {
	return normalizePinnedNavBarStyle(c.Prefs.PinnedNavBarStyle)
}

func (c *Controller) SetPinnedNavBar(enabled bool) {
	c.Prefs.PinnedNavBar = enabled
	c.savePinnedNavBarPrefs()
}

func (c *Controller) SetPinnedNavBarStyle(style string) {
	c.Prefs.PinnedNavBarStyle = normalizePinnedNavBarStyle(style)
	c.savePinnedNavBarPrefs()
}

func (c *Controller) savePinnedNavBarPrefs() {
	if c.Prefs.PinnedNavBar && c.effectivePinnedNavBarStyle() == "full" {
		c.ShowWing = true
		c.saveWorkbenchLayoutAsync()
	}
	c.SavePrefsAsync()
	if c.Win != nil && !c.Win.IsDestroyed() {
		c.Win.Invalidate()
	}
}

func (c *Controller) SwitchPerfPanelTab(next int) {
	if next == c.PerfPanelTab {
		return
	}
	if next > c.PerfPanelTab {
		c.PerfSlideDir = 1
	} else {
		c.PerfSlideDir = -1
	}
	c.PerfPanelTab = next
}

func (c *Controller) PushToast(kind ToastKind, text string) string {
	id := storage.NewID("tst")
	c.Toasts = append([]ToastNotice{{ID: id, Kind: kind, Text: text}}, c.Toasts...)
	if len(c.Toasts) > 5 {
		c.Toasts = c.Toasts[:5]
	}
	if kind != ToastLoading {
		c.scheduleToastDismiss(id, 2600*time.Millisecond)
	}
	return id
}

func (c *Controller) FinishToast(id string, kind ToastKind, text string) {
	found := false
	for i := range c.Toasts {
		if c.Toasts[i].ID == id {
			c.Toasts[i].Kind = kind
			c.Toasts[i].Text = text
			found = true
			break
		}
	}
	if !found {
		id = c.PushToast(kind, text)
		return
	}
	c.scheduleToastDismiss(id, 2600*time.Millisecond)
}

func (c *Controller) DismissToast(id string) {
	out := c.Toasts[:0]
	for _, t := range c.Toasts {
		if t.ID != id {
			out = append(out, t)
		}
	}
	c.Toasts = out
}

func (c *Controller) scheduleToastDismiss(id string, d time.Duration) {
	go func() {
		select {
		case <-c.closed:
			return
		case <-time.After(d):
			c.PostUI(func() { c.DismissToast(id) })
		}
	}()
}

func (c *Controller) TriggerHubRefresh() {
	if c.RefreshingHub {
		return
	}
	c.RefreshingHub = true
	go func() {
		time.Sleep(240 * time.Millisecond)
		c.PostUI(func() {
			c.ReloadAllFromDB(context.Background())
			c.RefreshingHub = false
			c.PushToast(ToastSuccess, "列表已刷新")
		})
	}()
}

// --- Drag-and-Drop SSH Private Key Validation & Import (Requirement 4) ---

func ValidatePrivateKeyCandidate(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("密钥文件为空")
	}
	if len(trimmed) > 256*1024 {
		return errors.New("文件体积超过 256 KB，不是有效的 SSH 私钥")
	}
	if bytes.IndexByte(trimmed[:min(len(trimmed), 4096)], 0) >= 0 {
		return errors.New("不支持二进制格式，请拖入 OpenSSH、PEM 或 PuTTY .ppk 私钥文件")
	}
	s := string(trimmed)
	if strings.HasPrefix(s, "ssh-ed25519 ") || strings.HasPrefix(s, "ssh-rsa ") || strings.HasPrefix(s, "ecdsa-sha2-") {
		return errors.New("检测到公钥文件 (.pub)，请拖入对应的私钥文件")
	}
	if strings.HasPrefix(s, "PuTTY-User-Key-File-") ||
		strings.Contains(s, "-----BEGIN ") && strings.Contains(s, "PRIVATE KEY-----") {
		return nil
	}
	return errors.New("不支持的文件格式：仅支持 OpenSSH、PEM 或 PuTTY .ppk 私钥")
}

func (c *Controller) HandleDroppedKeyFiles(paths []string) {
	if len(paths) == 0 || c.ImportingKeyBusy {
		return
	}
	c.Vault.TouchActivity()
	if c.Vault.IsLocked() {
		c.KeyDropIsError = true
		c.KeyDropStatus = "请先解锁凭据保险箱后再导入密钥"
		c.PushToast(ToastError, c.KeyDropStatus)
		return
	}

	c.ImportingKeyBusy = true
	c.KeyDropIsError = false
	c.KeyDropStatus = "正在导入密钥…"

	filesCopy := append([]string(nil), paths...)
	groupID := c.keyGroupForNewKey()
	go func() {
		var importedNames []string
		var lastErr string
		var latestKeyID string

		for _, fp := range filesCopy {
			base := filepath.Base(fp)
			st, err := os.Stat(fp)
			if err != nil {
				lastErr = fmt.Sprintf("读取 %s 失败: %v", base, err)
				continue
			}
			if st.IsDir() {
				lastErr = fmt.Sprintf("不支持导入文件夹 (%s)，请拖入私钥文件", base)
				continue
			}
			if st.Size() == 0 || st.Size() > 256*1024 {
				lastErr = fmt.Sprintf("%s 体积异常，不是有效的 SSH 私钥", base)
				continue
			}
			raw, err := os.ReadFile(fp)
			if err != nil {
				lastErr = fmt.Sprintf("读取 %s 失败: %v", base, err)
				continue
			}
			if vErr := ValidatePrivateKeyCandidate(raw); vErr != nil {
				lastErr = fmt.Sprintf("%s：%v", base, vErr)
				clear(raw)
				continue
			}

			keyName := strings.TrimSuffix(base, filepath.Ext(base))
			if keyName == "" {
				keyName = base
			}
			_, pubLine, fprint, bits, pErr := mewossh.ParsePrivateKeyAny(raw, nil)
			if pErr != nil {
				if errors.Is(pErr, mewossh.ErrEncryptedKeyNeedsPass) {
					rawCopy := append([]byte(nil), raw...)
					clear(raw)
					c.PostUI(func() {
						if latestKeyID != "" {
							c.ReloadAllFromDB(context.Background())
							c.selectManagedKey(latestKeyID)
						}
						c.ImportingKeyBusy = false
						c.KeyDropIsError = false
						c.KeyDropStatus = "检测到受口令保护的私钥，请输入解密口令"
						c.KeyModal = KeyModalState{
							Open:             true,
							ModeIdx:          1,
							Name:             keyName,
							GroupID:          groupID,
							PendingFileBytes: rawCopy,
							ErrorMsg:         "请输入私钥口令完成导入",
						}
					})
					return
				}
				lastErr = fmt.Sprintf("解析 %s 失败: %v", base, pErr)
				clear(raw)
				continue
			}

			ctx := context.Background()
			algo := "Ed25519"
			if strings.HasPrefix(pubLine, "ssh-rsa") {
				algo = "RSA"
			} else if strings.HasPrefix(pubLine, "ecdsa-") {
				algo = "ECDSA"
			}
			saved, kErr := c.Store.CreateSSHKey(ctx, c.Vault, core.SSHKeyRecord{
				Name:              keyName,
				GroupID:           groupID,
				Algorithm:         algo,
				Bits:              bits,
				FingerprintSHA256: fprint,
				PublicKey:         pubLine,
			}, raw, nil)
			clear(raw)
			if kErr != nil {
				lastErr = fmt.Sprintf("写入密钥库失败: %v", kErr)
				continue
			}
			importedNames = append(importedNames, fmt.Sprintf("%s (%s)", saved.Name, saved.Algorithm))
			latestKeyID = saved.ID
		}

		c.PostUI(func() {
			c.ImportingKeyBusy = false
			if len(importedNames) > 0 {
				c.ReloadAllFromDB(context.Background())
				c.selectManagedKey(latestKeyID)
				msg := "已导入密钥：" + strings.Join(importedNames, "、")
				c.KeyDropIsError = false
				c.KeyDropStatus = msg
				c.PushToast(ToastSuccess, msg)
			}
			if lastErr != "" {
				c.KeyDropIsError = true
				c.KeyDropStatus = lastErr
				c.PushToast(ToastError, lastErr)
			}
		})
	}()
}

// --- Vault Idle Watchdog, Persistence & Lifecycle ---

func (c *Controller) runVaultIdleWatchdog() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.closed:
			return
		case <-ticker.C:
			var timeout int
			if c.Win != nil {
				mygo.RunOnMain(func() { timeout = c.VaultCfg.LockTimeoutSec })
			} else {
				timeout = c.VaultCfg.LockTimeoutSec
			}
			if timeout > 0 && c.Vault.CheckIdleTimeout(time.Duration(timeout)*time.Second) {
				c.PostUI(func() {
					if c.Vault.IsLocked() {
						c.syncVaultLocked()
					}
					c.PushToast(ToastInfo, "保险箱因闲置已自动锁定")
					c.RefreshTrayMenu()
				})
			}
		}
	}
}

func (c *Controller) PostUI(fn func()) {
	if c.Win != nil {
		c.Win.Update(fn)
	} else if c.postUITest != nil {
		c.postUITest(fn)
	} else {
		fn()
	}
}

func (c *Controller) PostTabUI(tab *SessionTab, fn func()) {
	c.PostUI(func() {
		fn()
		if tab != nil && tab.DetachedWin != nil && !tab.DetachedWin.IsDestroyed() {
			tab.DetachedWin.Invalidate()
		}
	})
}

func (c *Controller) loadWorkbenchLayout(ctx context.Context) {
	var layout workbenchLayout
	ok, err := c.Store.GetPreference(ctx, "workbench_layout", &layout)
	if err != nil {
		return
	}
	if !ok {
		// Import layout choices independently of terminal tabs from profiles
		// created before the workbench became the only normal startup view.
		snapshot, ok, err := c.Store.LoadWorkspaceSnapshot(ctx)
		if err != nil || !ok || len(snapshot.Tabs) == 0 {
			return
		}
		layout = workbenchLayout{ShowWing: snapshot.ShowWing, SftpRightSide: snapshot.SftpRightSide}
	}
	c.ShowWing, c.SftpRightSide = layout.ShowWing, layout.SftpRightSide
}

func (c *Controller) saveWorkbenchLayoutAsync() {
	select {
	case <-c.closed:
		return
	default:
	}
	layout := workbenchLayout{ShowWing: c.ShowWing, SftpRightSide: c.SftpRightSide}
	select {
	case <-c.layoutWrites:
	default:
	}
	c.layoutWrites <- layout
}

// SaveWorkspaceSnapshotAsync captures UI-owned state before handing it to the
// single persistence worker. The latest pending snapshot replaces older ones.
func (c *Controller) SaveWorkspaceSnapshotAsync() {
	if c.snapshotWrites == nil || c.SkipWorkspaceSnapshots || len(c.Sessions) == 0 && !c.snapshotTouched {
		// Merely launching and closing on the Hub preserves a legacy
		// snapshot. Closing the last tab explicitly saves an empty one.
		return
	}
	select {
	case <-c.closed:
		return
	default:
	}
	c.snapshotTouched = true
	snap := core.WorkspaceSnapshot{
		ActiveTabIdx: c.ActiveTabIdx, ShowWing: c.ShowWing,
		SftpRightSide: c.SftpRightSide, StageMode: c.StageMode,
		Tabs: make([]core.SnapshotTab, 0, len(c.Sessions)),
	}
	for _, tab := range c.Sessions {
		count := tab.restorePanes
		if count == 0 {
			count = max(1, tab.RootPane.LeafCount())
		}
		snap.Tabs = append(snap.Tabs, core.SnapshotTab{
			IsLocal: tab.IsLocal, ConnectionID: tab.ConnCfg.ID,
			LocalCWD: tab.LocalCWD, RemoteCWD: tab.RemoteCWD, PaneCount: count,
		})
	}
	select {
	case c.snapshotWrites <- snap:
	default:
		select {
		case <-c.snapshotWrites:
		default:
		}
		c.snapshotWrites <- snap
	}
}

// RestoreWorkspaceTabs loads the previous snapshot without blocking the
// workbench. The returned channel closes after tabs are installed; SSH
// sessions continue through the ordinary connect/authentication flow.
func (c *Controller) RestoreWorkspaceTabs() <-chan struct{} {
	done := make(chan struct{})
	tid := c.PushToast(ToastLoading, "正在恢复会话标签…")
	go func() {
		snap, ok, err := c.Store.LoadWorkspaceSnapshot(context.Background())
		select {
		case <-c.closed:
			close(done)
			return
		default:
		}
		c.PostUI(func() {
			select {
			case <-c.closed:
				close(done)
				return
			default:
			}
			if err != nil {
				c.FinishToast(tid, ToastError, "读取会话快照失败："+vault.SanitizeLogText(err.Error()))
				close(done)
			} else if !ok {
				c.DismissToast(tid)
				close(done)
			} else {
				c.restoreSnapshot(snap, tid, done)
			}
		})
	}()
	return done
}

type restoreLocalTab struct {
	tab  *SessionTab
	opts terminal.Options
	err  error
}

func (c *Controller) restoreSnapshot(snap core.WorkspaceSnapshot, toast string, done chan<- struct{}) {
	locals := make(map[int]*restoreLocalTab)
	defaultDir := c.Prefs.LocalDefaultDir
	for i, saved := range snap.Tabs {
		if saved.IsLocal {
			tab := c.newLocalTab()
			locals[i] = &restoreLocalTab{tab: tab, opts: c.buildTerminalOptions(tab, nil, "")}
		}
	}
	go func() {
		for i, saved := range snap.Tabs {
			if local := locals[i]; local != nil {
				dir := restoreLocalDirectory(saved.LocalCWD, defaultDir)
				local.err = prepareLocalPanes(local.tab, local.opts, dir, saved.PaneCount)
			}
		}
		select {
		case <-c.closed:
			for _, local := range locals {
				closeTreeResources(local.tab.RootPane)
			}
			close(done)
			return
		default:
		}
		c.PostUI(func() {
			defer close(done)
			select {
			case <-c.closed:
				for _, local := range locals {
					closeTreeResources(local.tab.RootPane)
				}
				return
			default:
			}
			c.installRestoredTabs(snap, locals, defaultDir, toast)
		})
	}()
}

func (c *Controller) installRestoredTabs(snap core.WorkspaceSnapshot, locals map[int]*restoreLocalTab, defaultDir, toast string) {
	resumeSelection := len(c.Sessions) == 0 && !c.snapshotTouched
	if resumeSelection {
		// The saved navigation layout can be newer than the tab snapshot.
		if !c.Prefs.PinnedNavBar {
			c.ShowWing = snap.ShowWing
		}
		c.SftpRightSide = snap.SftpRightSide
		// An editor buffer belongs to the previous process.
		c.StageMode = 0
		if snap.StageMode == 1 {
			c.StageMode = 1
		}
	}
	byID := make(map[string]core.Connection, len(c.Connections))
	for _, conn := range c.Connections {
		byID[conn.ID] = conn
	}
	active, restored, skipped := 0, 0, 0
	for i, saved := range snap.Tabs {
		var tab *SessionTab
		if local := locals[i]; local != nil {
			tab = local.tab
			if tab.RootPane == nil {
				skipped++
				continue
			}
			if local.err != nil {
				c.PushToast(ToastError, "恢复本机分屏失败："+vault.SanitizeLogText(local.err.Error()))
			}
			for _, leaf := range tab.RootPane.AllLeaves() {
				c.applyOpenedTerminalAppearance(leaf.Term, local.opts)
			}
		} else {
			conn, ok := byID[saved.ConnectionID]
			if !ok || saved.ConnectionID == "" {
				skipped++
				continue
			}
			localDir := saved.LocalCWD
			if localDir == "" {
				localDir = defaultDir
			}
			remoteDir := safeSnapshotRemoteDir(saved.RemoteCWD)
			if remoteDir == "" {
				remoteDir = safeSnapshotRemoteDir(conn.InitialDir)
			}
			tab = &SessionTab{
				ID: storage.NewID("sess"), Title: conn.Name, ConnCfg: conn,
				LocalCWD: localDir, RemoteCWD: remoteDir, restorePanes: restoredPaneCount(saved.PaneCount),
				InBroadcast: true,
			}
		}

		c.Sessions = append(c.Sessions, tab)
		restored++
		if i+1 == snap.ActiveTabIdx {
			active = len(c.Sessions)
		}
		c.readSFTPDirectory(tab, tab.LocalCWD, false, false)
		switch {
		case tab.IsLocal:
			c.startSessionMetrics(tab, nil)
		case c.Vault.IsLocked():
			tab.State, tab.ErrorMsg = SessionDisconnected, "请先解锁凭据保险箱"
		default:
			c.startSSHDial(tab, "正在恢复 SSH 连接…")
		}
	}
	if resumeSelection {
		c.SwitchActiveTab(active)
	}
	c.RefreshTrayMenu()
	c.SaveWorkspaceSnapshotAsync()
	switch {
	case skipped > 0:
		c.FinishToast(toast, ToastInfo, fmt.Sprintf("已恢复 %d 个会话标签，跳过 %d 个", restored, skipped))
	case restored > 0:
		c.FinishToast(toast, ToastSuccess, fmt.Sprintf("已恢复 %d 个会话标签", restored))
	default:
		c.DismissToast(toast)
	}
}

func restoreLocalDirectory(saved, fallback string) string {
	for _, dir := range []string{saved, fallback} {
		if dir == "" {
			continue
		}
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	home, _ := os.UserHomeDir()
	return home
}

func safeSnapshotRemoteDir(dir string) string {
	// SSH writes the quoted cd to an interactive PTY. Control characters
	// would be processed by that PTY before the shell could quote them.
	if strings.IndexFunc(dir, unicode.IsControl) >= 0 || strings.HasPrefix(dir, "-") {
		return ""
	}
	return dir
}

func (c *Controller) Close() {
	select {
	case <-c.closed:
		return
	default:
	}
	c.SaveWorkspaceSnapshotAsync()
	c.shutdownLayout = workbenchLayout{
		ShowWing: c.ShowWing, SftpRightSide: c.SftpRightSide,
	}
	c.stopSyncSSEWatcher()
	if c.syncCancel != nil {
		c.syncCancel()
	}
	c.pendingPKCE = syncPKCE{}
	close(c.closed)
	if c.KeepAwake != nil {
		c.KeepAwake.Close()
	}
	if c.Tray != nil {
		c.Tray.Destroy()
		c.Tray = nil
	}
	for _, w := range c.DetachedMap {
		if w != nil && !w.IsDestroyed() {
			w.Destroy()
		}
	}
	for _, s := range c.Sessions {
		c.closeSessionResources(s)
	}
	c.standaloneMu.Lock()
	for _, dr := range c.standaloneConns {
		_ = dr.CloseAll()
	}
	c.standaloneMu.Unlock()
	c.Tunnels.StopAll()
	c.mcpWrites.Wait()
	// Flush in order on the persistence worker before releasing the profile.
	close(c.prefsWrites)
	close(c.snapshotWrites)
	close(c.layoutWrites)
	<-c.prefsDone
}

func (c *Controller) ReloadAllFromDB(ctx context.Context) {
	data, _ := c.readWorkspaceCatalog(ctx)
	c.applyWorkspaceCatalog(data)
}

type workspaceCatalog struct {
	folders     []core.Folder
	connections []core.Connection
	keys        []core.SSHKeyRecord
	keyGroups   []core.SSHKeyGroup
	knownHosts  []core.KnownHostRecord
	forwards    []core.PortForwardRule
	proxies     []core.ProxyConfig
	snippets    []core.Snippet
	snippetErr  error
}

func (c *Controller) readWorkspaceCatalog(ctx context.Context) (workspaceCatalog, error) {
	folders, folderErr := c.Store.ListFolders(ctx)
	conns, connErr := c.Store.ListConnections(ctx)
	keys, keyErr := c.Store.ListSSHKeys(ctx)
	groups, groupErr := c.Store.ListSSHKeyGroups(ctx)
	known, knownErr := c.Store.ListKnownHosts(ctx)
	forwards, forwardErr := c.Store.ListPortForwards(ctx)
	proxies, proxyErr := c.Store.ListProxies(ctx)
	snippets, snippetErr := c.Store.ListSnippets(ctx)
	return workspaceCatalog{folders, conns, keys, groups, known, forwards, proxies, snippets, snippetErr},
		errors.Join(folderErr, connErr, keyErr, groupErr, knownErr, forwardErr, proxyErr, snippetErr)
}

func (c *Controller) applyWorkspaceCatalog(data workspaceCatalog) {
	c.Folders = data.folders
	c.applyHostCatalog(data.connections, data.keys)
	c.SSHKeyGroups = data.keyGroups
	c.KnownHosts = data.knownHosts
	c.ForwardRules = data.forwards
	c.Proxies = data.proxies
	if data.snippetErr == nil {
		c.Snippets = data.snippets
	}
	c.RefreshTrayMenu()
}

// applyHostCatalog updates the two lists and their shared UI indexes together.
func (c *Controller) applyHostCatalog(conns []core.Connection, keys []core.SSHKeyRecord) {
	refs := make(map[string][]string, len(keys))
	for _, conn := range conns {
		if conn.KeyID != "" {
			refs[conn.KeyID] = append(refs[conn.KeyID], conn.Name)
		}
	}

	// Keep an explicit selection on the same record when a refresh reorders it.
	if c.SelectedConn >= 0 && c.SelectedConn < len(c.Connections) && c.SelectedConn < len(conns) {
		id := c.Connections[c.SelectedConn].ID
		c.SelectedConn = slices.IndexFunc(conns, func(conn core.Connection) bool { return conn.ID == id })
	} else {
		c.SelectedConn = -1
	}
	if c.SelectedKey >= 0 && c.SelectedKey < len(c.SSHKeys) && c.SelectedKey < len(keys) {
		id := c.SSHKeys[c.SelectedKey].ID
		c.SelectedKey = slices.IndexFunc(keys, func(key core.SSHKeyRecord) bool { return key.ID == id })
	} else {
		c.SelectedKey = -1
	}
	c.Connections = conns
	c.ConnMenus = make([]bool, len(conns))
	c.SSHKeys = keys
	c.KeyRefCounts = refs
}

func (c *Controller) AllUniqueTags() []string {
	seen := make(map[string]bool)
	var out []string
	for _, cn := range c.Connections {
		for _, tg := range cn.Tags {
			tg = strings.TrimSpace(tg)
			if tg != "" && !seen[tg] {
				seen[tg] = true
				out = append(out, tg)
			}
		}
	}
	return out
}

func (c *Controller) SavePrefsAsync() {
	select {
	case <-c.closed:
		return
	default:
	}
	snap := c.Prefs
	select {
	case c.prefsWrites <- snap:
	default:
		// The UI can produce changes faster than SQLite writes. Only the latest
		// pending snapshot is needed; the worker never writes out of order.
		select {
		case <-c.prefsWrites:
		default:
		}
		c.prefsWrites <- snap
	}
	c.settingsSavedAt = time.Now()
}

func (c *Controller) writePreferences() {
	defer close(c.prefsDone)
	defer func() {
		c.syncWorkers.Wait()
		_ = c.Store.Close()
	}()
	ctx := context.Background()
	prefs, snapshots, layouts := c.prefsWrites, c.snapshotWrites, c.layoutWrites
	report := func(label string, err error) {
		select {
		case <-c.closed:
			return
		default:
			c.PostUI(func() { c.PushToast(ToastError, label+vault.SanitizeLogText(err.Error())) })
		}
	}
	for prefs != nil || snapshots != nil || layouts != nil {
		select {
		case p, ok := <-prefs:
			if !ok {
				prefs = nil
			} else if err := c.Store.SetPreference(ctx, "ui_prefs", p); err != nil {
				report("保存设置失败：", err)
			}
		case snap, ok := <-snapshots:
			if !ok {
				snapshots = nil
			} else if err := c.Store.SaveWorkspaceSnapshot(ctx, snap); err != nil {
				report("保存会话快照失败：", err)
			}
		case layout, ok := <-layouts:
			if !ok {
				layouts = nil
			} else if err := c.Store.SetPreference(ctx, "workbench_layout", layout); err != nil {
				report("保存工作台布局失败：", err)
			}
		}
	}
	_ = c.Store.SetPreference(ctx, "workbench_layout", c.shutdownLayout)
}

func (c *Controller) backdropConfig() theme.BackdropConfig {
	if c.Prefs.Backdrop == nil {
		return defaultBackdropConfig
	}
	return c.Prefs.Backdrop.Normalized()
}

func (c *Controller) SetBackdropConfig(cfg theme.BackdropConfig) {
	prev, next := c.backdropConfig(), preferenceBackdrop(cfg)
	c.Prefs.Backdrop = next
	acrylicTintChanged := runtime.GOOS == "windows" && c.ResolvedVibrancy() == mygo.VibrancyAcrylic &&
		prev.ChassisOpacity != next.ChassisOpacity
	if prev.Mode != next.Mode || acrylicTintChanged {
		c.updateWindowAppearance()
	} else {
		c.forWorkspaceWindows(func(w *mygo.Window) { w.Invalidate() })
	}
	c.SavePrefsAsync()
}

func (c *Controller) ResolvedVibrancy() mygo.Vibrancy {
	if c.reduceTransparency {
		return mygo.VibrancyNone
	}
	return theme.ResolveVibrancy(c.backdropConfig().Mode, runtime.GOOS)
}

func (c *Controller) BackgroundColor() string {
	if c.ResolvedVibrancy() != mygo.VibrancyNone {
		return "#00000000"
	}
	bg := c.workspacePalette(c.isDark()).Chassis
	return fmt.Sprintf("#%02x%02x%02x", bg.R, bg.G, bg.B)
}

func (c *Controller) isDark() bool {
	if c.Prefs.FollowSystemTheme {
		return c.systemDark
	}
	return c.Prefs.Dark
}

type workspaceAppearance struct {
	palette           theme.Palette
	scheme            theme.ColorScheme
	accent            ui.Color
	workspaceTerminal *terminal.Theme
	valid             bool
}

func (c *Controller) workspaceAppearance(dark bool) *workspaceAppearance {
	i := 0
	if dark {
		i = 1
	}
	a := &c.appearance[i]
	scheme, accent := c.Prefs.ColorScheme, c.Prefs.AccentColor
	if !a.valid || a.scheme != scheme || a.accent != accent {
		*a = workspaceAppearance{
			palette: theme.WorkspacePalette(dark, scheme).WithCustomAccent(accent),
			scheme:  scheme, accent: accent, valid: true,
		}
	}
	return a
}

func (c *Controller) workspacePalette(dark bool) theme.Palette {
	return c.workspaceAppearance(dark).palette
}

func (c *Controller) SetSystemDark(dark bool) {
	c.SetSystemAppearance(dark, c.reduceTransparency)
}

func (c *Controller) SetSystemAppearance(dark, reduceTransparency bool) {
	prevDark := c.isDark()
	prevPalette := c.workspacePalette(prevDark)
	transparencyChanged := c.reduceTransparency != reduceTransparency
	c.systemDark, c.reduceTransparency = dark, reduceTransparency
	if c.isDark() != prevDark {
		c.ThemeWipe.Trigger(prevPalette, c.isDark(), c.reduceTransparency)
	}
	if c.isDark() != prevDark || transparencyChanged {
		c.updateWindowAppearance()
	}
}

func (c *Controller) SetDarkMode(followSystem, dark bool) {
	if c.Prefs.FollowSystemTheme == followSystem && (followSystem || c.Prefs.Dark == dark) {
		return
	}
	prevDark := c.isDark()
	prevPalette := c.workspacePalette(prevDark)
	c.Prefs.FollowSystemTheme = followSystem
	if !followSystem {
		c.Prefs.Dark = dark
	}
	// Resolve the native appearance before choosing the destination when
	// leaving an explicit light/dark override.
	if c.Win != nil && !c.Win.IsDestroyed() {
		c.SyncNativeThemeSource()
	}
	if c.isDark() != prevDark {
		c.ThemeWipe.Trigger(prevPalette, c.isDark(), c.reduceTransparency)
	}
	c.updateWindowAppearance()
	c.SavePrefsAsync()
}

// SyncNativeThemeSource may run on the startup main thread before App.Run,
// or on the live UI thread. MyGo applies the saved source before its first window.
func (c *Controller) SyncNativeThemeSource() {
	source := mygo.ThemeLight
	if c.Prefs.FollowSystemTheme {
		source = mygo.ThemeSystem
	} else if c.Prefs.Dark {
		source = mygo.ThemeDark
	}
	if mygo.Theme.Source() != source {
		mygo.Theme.SetSource(source)
	}
	if source == mygo.ThemeSystem && c.Win != nil {
		// An override going back to System need not produce a theme event.
		c.systemDark = mygo.Theme.IsDark()
	}
}

func (c *Controller) setWorkspaceScheme(scheme theme.ColorScheme) {
	if c.Prefs.ColorScheme != scheme || c.Prefs.AccentColor.A != 0 {
		c.Prefs.ColorScheme, c.Prefs.AccentColor = scheme, ui.Color{}
		c.ApplyTerminalPreferences()
	}
}

func (c *Controller) setWorkspaceAccent(color ui.Color) {
	if color != c.Prefs.AccentColor {
		c.Prefs.AccentColor = color
		c.ApplyTerminalPreferences()
	}
}

func (c *Controller) SetPrivacyMask(privacy bool) {
	if c.PrivacyMask == privacy {
		return
	}
	c.Prefs.PrivacyMask = privacy
	c.PrivacyMask = privacy
	c.RefreshTrayMenu()
	if c.Win != nil && !c.Win.IsDestroyed() {
		c.Win.Invalidate()
	}
	for _, tab := range c.Sessions {
		if dw := tab.DetachedWin; dw != nil && !dw.IsDestroyed() {
			dw.SetTitle("MewoSSH · " + c.displaySessionName(tab))
			dw.Invalidate()
		}
	}
	c.SavePrefsAsync()
}

func (c *Controller) updateWindowAppearance() {
	c.forWorkspaceWindows(c.applyWindowAppearance)
	for _, tab := range c.Sessions {
		if tab.DetachedPinned {
			applyNativeWindowTopmost(tab.DetachedWin, true)
		}
	}
}

func (c *Controller) ApplyWindowAppearance() {
	c.updateWindowAppearance()
}

func (c *Controller) applyWindowAppearance(w *mygo.Window) {
	cfg := c.backdropConfig()
	mode := cfg.Mode
	if c.reduceTransparency {
		mode = theme.BackdropSolid
	}
	_ = w.SetBackgroundColor(c.BackgroundColor())
	applyNativeWindowBackdrop(w, mode, cfg, c.isDark())
	w.Invalidate()
}

func (c *Controller) forWorkspaceWindows(fn func(*mygo.Window)) {
	if c.Win != nil && !c.Win.IsDestroyed() {
		fn(c.Win)
	}
	for _, dw := range c.DetachedMap {
		if dw != nil && !dw.IsDestroyed() {
			fn(dw)
		}
	}
}

func (c *Controller) CopySensitiveToClipboard(secretText, label string) {
	mygo.Clipboard.WriteText(secretText)
	sec := max(5, c.Prefs.ClipboardClearSec)
	c.PushToast(ToastSuccess, fmt.Sprintf("已复制%s（%ds 后自动清除）", label, sec))
	vault.ScheduleClipboardClear(secretText, time.Duration(sec)*time.Second, mygo.Clipboard.ReadText, func() {
		mygo.Clipboard.WriteText("")
	})
}

func (c *Controller) buildTerminalThemes() (lightTh, darkTh *terminal.Theme) {
	return c.terminalTheme(false), c.terminalTheme(true)
}

var (
	terminalDarkSchemes  = []string{"workspace", "Catppuccin Mocha", "TokyoNight", "Rose Pine"}
	terminalLightSchemes = []string{"workspace", "Catppuccin Latte", "iTerm2 Solarized Light"}
)

// GhosttyTheme probes user theme files even for a bundled name. Resolve
// these once at startup so paints and appearance switches only read memory.
func (c *Controller) loadTerminalThemes() {
	c.terminalThemes = make(map[string]*terminal.Theme)
	for _, names := range [][]string{terminalDarkSchemes[1:], terminalLightSchemes[1:], {c.Prefs.TermDarkScheme, c.Prefs.TermLightScheme}} {
		for _, name := range names {
			if _, ok := c.terminalThemes[name]; ok || name == "workspace" {
				continue
			}
			c.terminalThemes[name], _ = terminal.GhosttyTheme(name)
		}
	}
}

func (c *Controller) selectedTerminalTheme(dark bool) *terminal.Theme {
	if dark {
		return c.terminalThemes[c.Prefs.TermDarkScheme]
	}
	return c.terminalThemes[c.Prefs.TermLightScheme]
}

func (c *Controller) terminalTheme(dark bool) *terminal.Theme {
	if th := c.selectedTerminalTheme(dark); th != nil {
		return th
	}
	a := c.workspaceAppearance(dark)
	if a.workspaceTerminal != nil {
		return a.workspaceTerminal
	}
	defaultName := terminalLightSchemes[1]
	fallback := terminal.LightTheme
	if dark {
		defaultName = terminalDarkSchemes[1]
		fallback = terminal.DarkTheme
	}
	th := c.terminalThemes[defaultName]
	if th == nil {
		th = fallback()
	}
	cp := *th
	p := a.palette
	cp.Background, cp.Foreground = p.Island, p.TextPrimary
	cp.Cursor = p.Accent
	cp.CursorText = p.Island
	cp.Selection, cp.SelectionText = p.Island.Mix(p.Accent, 0.25), p.TextPrimary
	// Open terminals keep their old theme pointer until preferences are applied.
	a.workspaceTerminal = &cp
	return a.workspaceTerminal
}

const (
	defaultTerminalFontSize float32 = 12.5
	terminalFontSizeMin     float32 = 9.5
	terminalFontSizeMax     float32 = 28.5
	terminalFontSizeStep    float32 = 1
)

func clampTerminalFontSize(size float32) float32 {
	return min(max(size, terminalFontSizeMin), terminalFontSizeMax)
}

func (c *Controller) zoomTerminalFont(z terminal.Zoom) bool {
	if z.Reset {
		c.SetTerminalFontSize(defaultTerminalFontSize)
	} else {
		c.SetTerminalFontSize(c.Prefs.TermFontSize + float32(z.Steps)*terminalFontSizeStep)
	}
	// Consume even at a limit so the terminal never keeps a private zoom.
	return true
}

// SetTerminalFontSize applies the same size to open panes and future terminals.
func (c *Controller) SetTerminalFontSize(size float32) {
	size = clampTerminalFontSize(size)
	if size == c.Prefs.TermFontSize {
		return
	}
	c.Prefs.TermFontSize = size
	font := c.terminalFont()
	for _, term := range c.workspaceTerminals() {
		term.SetFont(font)
	}
	c.applyEditorFont()
	c.SavePrefsAsync()
	if c.Win != nil && !c.Win.IsDestroyed() {
		c.Win.Invalidate()
	}
	for _, w := range c.DetachedMap {
		if w != nil && !w.IsDestroyed() {
			w.Invalidate()
		}
	}
}

func (c *Controller) terminalFont() terminal.Font {
	return terminal.Font{
		Family:     c.resolvedCustomFonts.TerminalFamily(c.Prefs.CustomFonts.UseMonoInTerm, assets.TerminalFontName),
		Size:       c.Prefs.TermFontSize,
		CellWidth:  1,
		LineHeight: 1.0,
		Features:   []string{"tnum"},
	}
}

func normalizeTermCursorStyle(style string) string {
	switch style = strings.ToLower(strings.TrimSpace(style)); style {
	case "block", "underline", "bar":
		return style
	default:
		return "bar"
	}
}

func (c *Controller) effectiveTermCursorStyle() string {
	return normalizeTermCursorStyle(c.Prefs.TermCursorStyle)
}

func (c *Controller) terminalCursorStyle() terminal.CursorStyle {
	switch c.effectiveTermCursorStyle() {
	case "block":
		return terminal.CursorBlock
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBar
	}
}

func (c *Controller) terminalCursorDECSCUSR() []byte {
	mode := byte('6')
	switch c.terminalCursorStyle() {
	case terminal.CursorBlock:
		mode = '2'
	case terminal.CursorUnderline:
		mode = '4'
	}
	if c.Prefs.TermCursorBlink {
		mode--
	}
	return []byte{'\x1b', '[', mode, ' ', 'q'}
}

// SetTerminalCursor updates the cursor of open panes and the default for new ones.
func (c *Controller) SetTerminalCursor(style string, blink bool) {
	c.Prefs.TermCursorStyle = normalizeTermCursorStyle(style)
	c.Prefs.TermCursorBlink = blink
	seq := c.terminalCursorDECSCUSR()
	for _, term := range c.workspaceTerminals() {
		term.Feed(seq)
	}
	c.SavePrefsAsync()
	c.forWorkspaceWindows(func(w *mygo.Window) { w.Invalidate() })
}

func (c *Controller) editorFont() ui.Font {
	return ui.Font{Family: c.codeFontFamily(), Size: c.Prefs.TermFontSize, LineHeight: 1.45}
}

func (c *Controller) workspaceTerminals() []*terminal.Terminal {
	var terms []*terminal.Terminal
	for _, s := range c.Sessions {
		if s.RootPane == nil {
			if s.Term != nil {
				terms = append(terms, s.Term)
			}
			continue
		}
		for _, lf := range s.RootPane.AllLeaves() {
			if lf.Term != nil {
				terms = append(terms, lf.Term)
			}
		}
	}
	return terms
}

func (c *Controller) applyTerminalAppearance(terms ...*terminal.Terminal) {
	lightTh, darkTh := c.buildTerminalThemes()
	font := c.terminalFont()
	for _, term := range terms {
		term.SetTheme(lightTh, darkTh)
		term.SetFont(font)
		term.SetMinimumContrast(c.Prefs.TermMinContrast)
	}
}

func (c *Controller) applyOpenedTerminalAppearance(term *terminal.Terminal, opts terminal.Options) {
	c.applyTerminalAppearance(term)
	// Opening a shell may overlap a settings change. Keep the program's cursor
	// requests unless the pane missed a workspace cursor preference update.
	if opts.Cursor != c.terminalCursorStyle() || opts.NoBlink != !c.Prefs.TermCursorBlink {
		term.Feed(c.terminalCursorDECSCUSR())
	}
}

func (c *Controller) applyEditorFont() {
	font := c.editorFont()
	for _, s := range c.Sessions {
		if ed := s.Editor; ed != nil {
			if ed.EdState != nil {
				ed.EdState.Font = font
			}
			if ed.DiffState != nil {
				ed.DiffState.Font = font
			}
		}
	}
}

func (c *Controller) ApplyTerminalPreferences() {
	c.applyTerminalAppearance(c.workspaceTerminals()...)
	c.applyEditorFont()
	c.updateWindowAppearance()
	c.SavePrefsAsync()
}

// ActiveSession is the workspace action target. Layout and persistence use
// ActiveTabIdx independently, so selecting the right terminal leaves the left
// slot in place. Existing AI, snippets, and server-info actions follow focus.
func (c *Controller) ActiveSession() *SessionTab { return c.FocusedSession() }

func (c *Controller) indexedSession() *SessionTab {
	if c.ActiveTabIdx <= 0 || c.ActiveTabIdx > len(c.Sessions) {
		return nil
	}
	return c.Sessions[c.ActiveTabIdx-1]
}

// OpenLocalShellTab launches a real local PowerShell / system login PTY tab paired with local file browser & editor.
func (c *Controller) OpenLocalShellTab() {
	c.OpenLocalShellTabInDir(c.Prefs.LocalDefaultDir)
}

func (c *Controller) OpenLocalShellTabInDir(dir string) {
	c.OpenLocalShellTabAsync(dir)
}

// OpenLocalShellTabAsync returns when the UI has adopted the new tab. Shell
// lookup, directory checks and native terminal loading run on the worker.
func (c *Controller) OpenLocalShellTabAsync(dir string) <-chan struct{} {
	return c.openLocalShellTabAsync(dir, func(tab *SessionTab) {
		c.SwitchActiveTab(c.sessionTabIndex(tab))
		c.StageMode = 1
	})
}

func (c *Controller) openLocalShellTabAsync(dir string, place func(*SessionTab)) <-chan struct{} {
	done := make(chan struct{})
	select {
	case <-c.closed:
		close(done)
		return done
	default:
	}
	if dir == "" {
		dir = c.Prefs.LocalDefaultDir
	}
	tab := c.newLocalTab()
	opts := c.buildTerminalOptions(tab, nil, "")
	tid := c.PushToast(ToastLoading, "正在启动本机终端…")
	go func() {
		localDir := restoreLocalDirectory(dir, "")
		err := prepareLocalPanes(tab, opts, localDir, 1)
		select {
		case <-c.closed:
			closeTreeResources(tab.RootPane)
			close(done)
			return
		default:
		}
		c.PostUI(func() {
			defer close(done)
			select {
			case <-c.closed:
				closeTreeResources(tab.RootPane)
				return
			default:
			}
			if err != nil {
				c.FinishToast(tid, ToastError, "启动本机终端失败："+vault.SanitizeLogText(err.Error()))
				return
			}
			c.DismissToast(tid)
			c.applyOpenedTerminalAppearance(tab.Term, opts)
			c.Sessions = append(c.Sessions, tab)
			place(tab)
			c.RefreshTrayMenu()
			c.readSFTPDirectory(tab, localDir, false, false)
			c.startSessionMetrics(tab, nil)
			c.SaveWorkspaceSnapshotAsync()
		})
	}()
	return done
}

func (c *Controller) newLocalTab() *SessionTab {
	return &SessionTab{
		ID:          storage.NewID("local"),
		Title:       "本机终端",
		IsLocal:     true,
		State:       SessionConnected,
		RTTText:     "local",
		InBroadcast: false,
		StopBgCh:    make(chan struct{}),
	}
}

func prepareLocalPanes(tab *SessionTab, opts terminal.Options, dir string, count int) error {
	tab.LocalCWD, tab.RemoteCWD, opts.Dir = dir, dir, dir
	for range restoredPaneCount(count) {
		term, err := terminal.New(opts)
		if err != nil {
			return err
		}
		leaf := NewLeafPane(storage.NewID("pane"), term, nil)
		if tab.RootPane == nil {
			tab.RootPane, tab.ActivePaneID, tab.Term = leaf, leaf.ID, term
		} else {
			addRestoredPane(tab.RootPane, leaf)
		}
	}
	return nil
}

func restoredPaneCount(count int) int { return min(max(count, 1), maxPanesPerTab) }

// The persisted contract is a pane count, so use a balanced split for
// fresh PTYs; no scrollback or program state is carried across launches.
func addRestoredPane(root, leaf *PaneNode) {
	if !root.IsSplit {
		root.SplitLeaf(root.ID, SplitHorizontal, leaf)
	} else if !root.Left.IsSplit {
		root.SplitLeaf(root.Left.ID, SplitVertical, leaf)
	} else {
		root.SplitLeaf(root.Right.ID, SplitVertical, leaf)
	}
}

func (c *Controller) SplitSessionPane(tab *SessionTab, axis SplitAxis) {
	if tab == nil || tab.RootPane == nil {
		return
	}
	if tab.RootPane.LeafCount() >= maxPanesPerTab {
		c.PushToast(ToastInfo, fmt.Sprintf("单标签最多支持 %d 个分屏", maxPanesPerTab))
		return
	}
	activeLeaf := tab.ActiveLeaf()
	if activeLeaf == nil {
		return
	}
	newPaneID := storage.NewID("pane")

	if tab.IsLocal {
		t2, err := terminal.New(c.buildTerminalOptions(tab, nil, tab.LocalCWD))
		if err != nil {
			c.PushToast(ToastError, "开启分屏失败: "+err.Error())
			return
		}
		leaf := NewLeafPane(newPaneID, t2, nil)
		if tab.RootPane.SplitLeaf(activeLeaf.ID, axis, leaf) {
			tab.ActivePaneID = newPaneID
			tab.ZoomedPaneID = ""
			tab.Term = t2
			c.SaveWorkspaceSnapshotAsync()
		}
		return
	}

	if tab.DialRes != nil && tab.DialRes.Client != nil {
		targetID := activeLeaf.ID
		tid := c.PushToast(ToastLoading, "正在打开分屏终端…")
		opts := c.buildTerminalOptions(tab, nil, "")
		go func() {
			pty2, err := mewossh.OpenPTYSession(tab.DialRes.Client, 90, 28, tab.RemoteCWD)
			if err != nil {
				c.PostUI(func() { c.FinishToast(tid, ToastError, "开启分屏失败: "+err.Error()) })
				return
			}
			opts.Conn = pty2
			t2, err := terminal.New(opts)
			if err != nil {
				_ = pty2.Close()
				c.PostUI(func() { c.DismissToast(tid) })
				return
			}
			c.PostUI(func() {
				c.DismissToast(tid)
				leaf := NewLeafPane(newPaneID, t2, pty2)
				if tab.RootPane != nil && tab.RootPane.SplitLeaf(targetID, axis, leaf) {
					c.applyOpenedTerminalAppearance(t2, opts)
					tab.ActivePaneID = newPaneID
					tab.ZoomedPaneID = ""
					tab.Term = t2
					c.SaveWorkspaceSnapshotAsync()
				} else {
					closeLeafResources(leaf)
				}
			})
		}()
	}
}

func (c *Controller) HasRunningTransfersForSession(sessionID string) int {
	c.TransfersMu.Lock()
	defer c.TransfersMu.Unlock()
	cnt := 0
	for _, xf := range c.Transfers {
		if (sessionID == "" || xf.SessionID == sessionID) && (xf.Status == core.TransferRunning || xf.Status == core.TransferQueued) {
			cnt++
		}
	}
	return cnt
}

func (c *Controller) RequestCloseTab(tabIdx int) {
	if tabIdx <= 0 || tabIdx > len(c.Sessions) {
		return
	}
	s := c.Sessions[tabIdx-1]
	guard := c.sessionCloseGuard(s)
	if guard == nil {
		c.CloseTabForce(tabIdx)
		return
	}
	if tabUsesMainWindow(s) {
		c.PendingCloseGuard = guard
	} else {
		s.closeGuard = guard
		s.DetachedWin.Show()
		s.DetachedWin.Invalidate()
	}
}

func (c *Controller) sessionCloseGuard(s *SessionTab) *PendingCloseGuardDialog {
	unsaved := s.Editor != nil && s.Editor.EditBuf != nil && s.Editor.EditBuf.Modified()
	runningXfer := c.HasRunningTransfersForSession(s.ID)
	if !unsaved && runningXfer == 0 {
		return nil
	}

	var reasons []string
	if runningXfer > 0 {
		reasons = append(reasons, fmt.Sprintf("%d 项进行中的传输", runningXfer))
	}
	if unsaved {
		reasons = append(reasons, fmt.Sprintf("未保存文件 (%s)", s.Editor.DisplayName))
	}
	return &PendingCloseGuardDialog{
		Title:        "确认关闭会话 · " + s.Title,
		Message:      "当前存在 " + strings.Join(reasons, " 与 ") + "，关闭后未完成内容将丢失。",
		ConfirmLabel: "强制关闭",
		OnConfirm:    func() { c.CloseTabForce(c.sessionTabIndex(s)) },
	}
}

func (c *Controller) sessionTabIndex(tab *SessionTab) int {
	for i, s := range c.Sessions {
		if tab == s {
			return i + 1
		}
	}
	return 0
}

func (c *Controller) CloseTabForce(tabIdx int) {
	if tabIdx <= 0 || tabIdx > len(c.Sessions) {
		return
	}
	s := c.Sessions[tabIdx-1]
	if c.SplitSessionMode {
		defer c.endFindOnSplitSessionChange(c.FocusedSession())
	}
	c.removeFromDualSessionSplit(s)
	s.DetachedWin, s.closeGuard = nil, nil
	s.DetachedPinned, s.favoritesOpen = false, false
	if dw, ok := c.DetachedMap[s.ID]; ok {
		delete(c.DetachedMap, s.ID)
		if dw != nil && !dw.IsDestroyed() {
			dw.Destroy()
		}
	}
	c.closeSessionResources(s)
	c.Sessions = append(c.Sessions[:tabIdx-1], c.Sessions[tabIdx:]...)
	if c.ActiveTabIdx > tabIdx {
		c.ActiveTabIdx--
	} else if c.ActiveTabIdx > len(c.Sessions) {
		c.ActiveTabIdx = len(c.Sessions)
	}
	if tab := c.indexedSession(); tab == nil || !tabUsesMainWindow(tab) {
		c.FocusMode = false
	}
	c.snapshotTouched = true
	c.SaveWorkspaceSnapshotAsync()
	c.PushToast(ToastInfo, "已断开并关闭会话："+s.Title)
	c.RefreshTrayMenu()
}

func (c *Controller) closeSessionResources(s *SessionTab) {
	if s == nil {
		return
	}
	s.dialContext = nil
	if s.CancelDial != nil {
		s.CancelDial()
		s.CancelDial = nil
	}
	if s.StopBgCh != nil {
		select {
		case <-s.StopBgCh:
		default:
			close(s.StopBgCh)
		}
	}
	if s.RootPane != nil {
		closeTreeResources(s.RootPane)
	} else if s.Term != nil {
		_ = s.Term.Close()
	}
	if s.PTY != nil {
		_ = s.PTY.Close()
	}
	if s.SFTPSvc != nil {
		_ = s.SFTPSvc.Close()
	}
	if s.DialRes != nil {
		_ = s.DialRes.CloseAll()
	}
}

func (c *Controller) CloneConnection(cn core.Connection) {
	cp := cn
	cp.ID = ""
	cp.Name = cn.Name + " (副本)"
	cp.LastConnectedAt = 0
	if saved, err := c.Store.SaveConnection(context.Background(), cp); err == nil {
		c.ReloadAllFromDB(context.Background())
		c.PushToast(ToastSuccess, "已复制主机配置："+saved.Name)
	}
}

func (c *Controller) ToggleFavoriteConnection(cn core.Connection) {
	cn.Favorite = !cn.Favorite
	if _, err := c.Store.SaveConnection(context.Background(), cn); err == nil {
		c.ReloadAllFromDB(context.Background())
		if cn.Favorite {
			c.PushToast(ToastSuccess, "已置顶收藏："+cn.Name)
		} else {
			c.PushToast(ToastInfo, "已取消收藏："+cn.Name)
		}
	}
}

func (c *Controller) IsConnectionDialing(connID string) bool {
	if connID == "" {
		return false
	}
	for _, s := range c.Sessions {
		if !s.IsLocal && s.ConnCfg.ID == connID && s.State == SessionConnecting {
			return true
		}
	}
	return false
}

// ConnectSSH dials a saved or quick-connect Connection asynchronously with animated step progress & feedback.
func (c *Controller) ConnectSSH(conn core.Connection) {
	if tab := c.connectSSH(conn, false, false); tab != nil {
		if dw := tab.DetachedWin; dw != nil && !dw.IsDestroyed() {
			dw.Show()
			dw.Focus()
		} else {
			c.SelectSessionTab(c.sessionTabIndex(tab))
			c.SaveWorkspaceSnapshotAsync()
		}
	}
}

// ConnectSSHNewTab always allocates a new transport and keeps it in the workbench.
func (c *Controller) ConnectSSHNewTab(conn core.Connection) {
	if tab := c.connectSSH(conn, true, false); tab != nil {
		c.SwitchActiveTab(c.sessionTabIndex(tab))
		c.SaveWorkspaceSnapshotAsync()
	}
}

// ConnectSSHInNewWindow starts a separate connection rather than moving or
// focusing an existing session for this host.
func (c *Controller) ConnectSSHInNewWindow(conn core.Connection) {
	if c.connectSSH(conn, true, true) != nil {
		c.SaveWorkspaceSnapshotAsync()
	}
}

// Main-window callers choose a slot after this returns. In particular, opening
// a connection in the right pane never temporarily selects it on the left.
func (c *Controller) connectSSH(conn core.Connection, forceNew, separateWindow bool) *SessionTab {
	c.Vault.TouchActivity()
	if c.Vault.IsLocked() {
		c.SwitchActiveTab(0)
		c.SwitchHubSection(1)
		c.VaultErrorMsg = "请先解锁凭据保险箱"
		c.PushToast(ToastError, "请先解锁凭据保险箱")
		return nil
	}

	if !forceNew && conn.ID != "" {
		for _, existing := range c.Sessions {
			if !existing.IsLocal && existing.ConnCfg.ID == conn.ID && (existing.State == SessionConnected || existing.State == SessionConnecting) {
				return existing
			}
		}
	}

	localDir := c.Prefs.LocalDefaultDir
	if localDir == "" {
		localDir, _ = os.UserHomeDir()
	}

	tab := &SessionTab{
		ID:              storage.NewID("sess"),
		Title:           conn.Name,
		IsLocal:         false,
		ConnCfg:         conn,
		closeWithWindow: separateWindow,
		LocalCWD:        localDir,
		RemoteCWD:       conn.InitialDir,
		InBroadcast:     true,
	}

	c.Sessions = append(c.Sessions, tab)
	c.startSSHDial(tab, "正在建立 SSH 连接…")
	if separateWindow {
		c.PopOutSessionWindow(tab)
	}
	c.RefreshTrayMenu()
	c.readSFTPDirectory(tab, localDir, false, false)
	return tab
}

func (c *Controller) ReconnectSessionInPlace(tab *SessionTab) {
	if tab == nil || tab.IsLocal {
		return
	}
	if c.Vault.IsLocked() {
		c.PushToast(ToastError, "请先解锁凭据保险箱")
		return
	}
	c.closeSessionResources(tab)
	c.startSSHDial(tab, "正在重新建立 SSH 连接…")
}

type sshPromptTabKey struct{}

func normalizeSSHKeepAliveSec(sec int) int {
	switch sec {
	case -1, 30, 60:
		return sec
	default:
		return 30
	}
}

func (c *Controller) effectiveSSHKeepAliveSec() int {
	return normalizeSSHKeepAliveSec(c.Prefs.SSHKeepAliveSec)
}

func (c *Controller) SetSSHKeepAliveSec(sec int) {
	c.Prefs.SSHKeepAliveSec = normalizeSSHKeepAliveSec(sec)
	c.SavePrefsAsync()
}

func (c *Controller) sshConnectionForDial(conn core.Connection) core.Connection {
	if conn.KeepAliveSec == 0 {
		conn.KeepAliveSec = c.effectiveSSHKeepAliveSec()
	}
	conn.KeepAliveSec = max(0, conn.KeepAliveSec)
	return conn
}

func (c *Controller) startSSHDial(tab *SessionTab, step string) {
	dialCtx, cancel := context.WithCancel(context.WithValue(context.Background(), sshPromptTabKey{}, tab))
	tab.dialContext = dialCtx
	tab.CancelDial = cancel
	tab.StopBgCh = make(chan struct{})
	tab.State = SessionConnecting
	tab.ConnectProgress = 0.25
	tab.ErrorMsg = ""
	tab.StepText = step
	ptyDir, remoteCWD := tab.ConnCfg.InitialDir, tab.RemoteCWD
	if tab.restorePanes > 0 {
		ptyDir = remoteCWD
	}
	conn := c.sshConnectionForDial(tab.ConnCfg)
	go c.runSSHSessionWorker(dialCtx, tab, conn, c.dialCatalog(), c.buildTerminalOptions(tab, nil, ""), ptyDir, remoteCWD, tab.restorePanes)
}

func (c *Controller) isCurrentSSHDial(tab *SessionTab, ctx context.Context) bool {
	if tab.dialContext != ctx {
		return false
	}
	select {
	case <-c.closed:
		return false
	default:
		return true
	}
}

func (c *Controller) finishFailedSSHDial(tab *SessionTab, ctx context.Context, message, notice string) {
	c.PostTabUI(tab, func() {
		if c.isCurrentSSHDial(tab, ctx) {
			c.setSSHDialError(tab, ctx, message, notice)
		}
	})
}

func (c *Controller) setSSHDialError(tab *SessionTab, ctx context.Context, message, notice string) {
	if ctx.Err() != nil {
		tab.ErrorMsg = "已取消连接"
		c.PushToast(ToastInfo, "已取消连接："+tab.Title)
	} else {
		tab.ErrorMsg = message
		c.PushToast(ToastError, notice)
	}
	tab.State = SessionDisconnected
	if tab.CancelDial != nil {
		tab.CancelDial()
		tab.CancelDial = nil
	}
	tab.dialContext = nil
}

func (c *Controller) runSSHSessionWorker(ctx context.Context, tab *SessionTab, conn core.Connection, catalog dialCatalog, opts terminal.Options, ptyDir, remoteCWD string, restorePanes int) {
	chain, err := c.resolveRoute(ctx, conn, catalog, hostDraftSecrets{})
	if err != nil {
		message := vault.SanitizeLogText(err.Error())
		c.finishFailedSSHDial(tab, ctx, message, "连接失败："+message)
		return
	}

	if len(chain) > 1 {
		c.PostTabUI(tab, func() {
			if c.isCurrentSSHDial(tab, ctx) && ctx.Err() == nil {
				tab.ConnectProgress = 0.45
				tab.StepText = fmt.Sprintf("正在通过 %d 级 SSH 跳板…", len(chain)-1)
			}
		})
	}

	res, err := mewossh.DialChain(ctx, chain, c.Verifier, func(hostLabel, question string, echo bool) (string, error) {
		return c.promptInteractiveAuthFromWorker(ctx, authConnectionID(chain, hostLabel), hostLabel, question, echo)
	})
	clearRouteSecrets(chain)
	if err != nil {
		c.finishFailedSSHDial(tab, ctx, vault.SanitizeLogText(err.Error()), "握手失败："+tab.Title)
		return
	}

	// Until the UI adopts the transport, cancel also interrupts PTY/SFTP
	// setup. After adoption the session's close path owns the transport.
	stopCancel := context.AfterFunc(ctx, func() { _ = res.CloseAll() })
	c.PostTabUI(tab, func() {
		if c.isCurrentSSHDial(tab, ctx) && ctx.Err() == nil {
			tab.ConnectProgress = 0.82
			tab.StepText = "认证通过，正在初始化终端与 SFTP 通道..."
		}
	})

	ptyConn, err := mewossh.OpenPTYSession(res.Client, 110, 32, ptyDir)
	if err != nil {
		stopCancel()
		_ = res.CloseAll()
		message := "分配远端 PTY 失败: " + vault.SanitizeLogText(err.Error())
		c.finishFailedSSHDial(tab, ctx, message, message)
		return
	}

	paneID := storage.NewID("pane")
	opts.Conn = ptyConn
	termInst, err := terminal.New(opts)
	if err != nil {
		stopCancel()
		_ = ptyConn.Close()
		_ = res.CloseAll()
		message := "初始化终端失败: " + vault.SanitizeLogText(err.Error())
		c.finishFailedSSHDial(tab, ctx, message, message)
		return
	}

	root := NewLeafPane(paneID, termInst, ptyConn)
	var paneErr error
	for i := 1; i < restorePanes && ctx.Err() == nil; i++ {
		pty, err := mewossh.OpenPTYSession(res.Client, 90, 28, ptyDir)
		if err != nil {
			paneErr = err
			break
		}
		opts.Conn = pty
		term, err := terminal.New(opts)
		if err != nil {
			_ = pty.Close()
			paneErr = err
			break
		}
		addRestoredPane(root, NewLeafPane(storage.NewID("pane"), term, pty))
	}

	sftpSvc, sftpErr := mewosftp.NewService(res.Client)
	if remoteCWD == "" && restorePanes == 0 {
		remoteCWD = tab.ConnCfg.InitialDir
	}
	var remoteList []mewosftp.FileEntry
	if sftpSvc != nil {
		if remoteCWD == "" {
			if wd, err := sftpSvc.Getwd(); err == nil && wd != "" {
				remoteCWD = wd
			} else {
				remoteCWD = "/"
			}
		}
		remoteList, sftpErr = sftpSvc.ListRemoteDir(remoteCWD)
	}

	if tab.ConnCfg.ID != "" && ctx.Err() == nil {
		_ = c.Store.TouchConnectionConnected(context.Background(), tab.ConnCfg.ID)
	}

	c.PostTabUI(tab, func() {
		stopped := stopCancel()
		current := c.isCurrentSSHDial(tab, ctx)
		if !stopped || !current || ctx.Err() != nil {
			_ = res.CloseAll()
			closeTreeResources(root)
			if sftpSvc != nil {
				_ = sftpSvc.Close()
			}
			if current {
				c.setSSHDialError(tab, ctx, "SSH 连接已断开", "SSH 连接已断开")
			}
			return
		}
		// Preferences may have changed in another pane while SSH and SFTP connected.
		for _, leaf := range root.AllLeaves() {
			c.applyOpenedTerminalAppearance(leaf.Term, opts)
		}
		tab.ConnectProgress = 1.0
		tab.DialRes = res
		tab.PTY = ptyConn
		tab.Term = termInst
		tab.RootPane = root
		tab.restorePanes = 0
		tab.ActivePaneID = paneID
		tab.ZoomedPaneID = ""
		tab.SFTPSvc = sftpSvc
		tab.RemoteCWD = remoteCWD
		tab.RemoteFiles = remoteList
		tab.RemoteMenus = make([]bool, len(remoteList))
		if sftpErr != nil {
			tab.SFTPError = sftpErr.Error()
		}
		tab.RTTText = fmt.Sprintf("%dms", max(1, res.HandshakeRTT.Milliseconds()))
		tab.State = SessionConnected
		go c.watchSSHSession(tab, res)
		go c.runSessionOSCSyncLoop(tab, tab.StopBgCh)
		c.ReloadAllFromDB(context.Background())
		c.PushToast(ToastSuccess, fmt.Sprintf("已连接 %s (%s)", tab.Title, tab.RTTText))
		if paneErr != nil {
			c.PushToast(ToastError, "恢复远端分屏失败："+vault.SanitizeLogText(paneErr.Error()))
		}
		c.SaveWorkspaceSnapshotAsync()
		c.startSessionMetrics(tab, res.Client)
		for _, rule := range c.ForwardRules {
			if rule.ConnectionID == tab.ConnCfg.ID && rule.AutoStart {
				c.startTunnelRule(rule)
			}
		}
	})
}

func (c *Controller) watchSSHSession(tab *SessionTab, res *mewossh.DialResult) {
	_ = res.Client.Wait()
	c.Tunnels.StopClient(res.Client)
	c.PostTabUI(tab, func() {
		if tab.DialRes == res && tab.State == SessionConnected {
			tab.State = SessionDisconnected
			tab.ErrorMsg = "SSH 连接已断开"
		}
		c.RefreshTrayMenu()
	})
}

func (c *Controller) startSessionMetrics(tab *SessionTab, client *gossh.Client) {
	tab.metricRefresh = make(chan struct{}, 1)
	tab.RefreshingVitals = false
	tab.Metrics = core.HostMetricsSnapshot{}
	go c.runSessionMetricsLoop(tab, client, c.Win, tab.StopBgCh, tab.metricRefresh)
}

func (c *Controller) RefreshSessionMetricsNow(tab *SessionTab) {
	if !canRefreshMetrics(tab) {
		return
	}
	tab.RefreshingVitals = true
	tab.metricRefresh <- struct{}{}
}

func canRefreshMetrics(tab *SessionTab) bool {
	return tab != nil && tab.metricRefresh != nil && tab.State == SessionConnected &&
		!tab.RefreshingVitals
}

func (c *Controller) runSessionMetricsLoop(tab *SessionTab, client *gossh.Client, win *mygo.Window, stop <-chan struct{}, refresh <-chan struct{}) {
	var sample monitor.SampleState
	collect := func(manual bool) {
		if manual && sample.Unsupported {
			sample.Unsupported, sample.Failures = false, 0
		}
		var snap core.HostMetricsSnapshot
		var err error
		if client == nil {
			snap = monitor.CollectLocal(&sample)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
			snap, err = monitor.CollectOnce(ctx, client, &sample)
			cancel()
		}
		if err != nil && !manual {
			return
		}
		apply := func() {
			// A reconnect replaces the request channel; late data belongs to the old connection.
			if tab.metricRefresh != refresh || tab.State != SessionConnected {
				return
			}
			if !manual && c.visibleMetrics.Load() != tab {
				return
			}
			if err == nil {
				tab.Metrics = snap
			}
			if manual {
				tab.RefreshingVitals = false
				switch {
				case snap.Unsupported:
					c.PushToast(ToastError, "当前环境未提供性能数据")
				case err != nil:
					c.PushToast(ToastError, "刷新服务器信息失败")
				default:
					c.PushToast(ToastSuccess, "已更新服务器信息")
				}
			}
			if win != nil {
				win.Invalidate()
			}
		}
		if win == nil {
			apply()
		} else {
			mygo.RunOnMain(apply)
		}
	}

	interval := 3 * time.Second
	if client == nil {
		interval = 2500 * time.Millisecond
	}
	timer := time.NewTimer(120 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-c.closed:
			return
		case <-stop:
			return
		case <-refresh:
			collect(true)
		case <-timer.C:
			if c.visibleMetrics.Load() != tab || (!c.CaptureMetrics && win != nil && (!win.IsVisible() || win.IsMinimized())) {
				// Restart the delta baseline when the panel is shown again.
				sample.PrevTime = time.Time{}
				sample.PrevCPUTotal = 0
				timer.Reset(interval)
				continue
			}
			if !sample.Unsupported {
				first := sample.PrevCPUTotal == 0 && sample.PrevTime.IsZero()
				collect(false)
				if first && (sample.PrevCPUTotal > 0 || !sample.PrevTime.IsZero()) {
					timer.Reset(350 * time.Millisecond)
					continue
				}
			}
			timer.Reset(interval)
		}
	}
}

func (c *Controller) runSessionOSCSyncLoop(tab *SessionTab, stop <-chan struct{}) {
	oscTicker := time.NewTicker(450 * time.Millisecond)
	defer oscTicker.Stop()

	lastOSC := ""
	for {
		select {
		case <-c.closed:
			return
		case <-stop:
			return
		case <-oscTicker.C:
			term := tab.PrimaryTerminal()
			if term == nil || tab.SFTPSvc == nil || tab.PathEditMode {
				continue
			}
			oscDir := strings.TrimSpace(term.Dir())
			if oscDir != "" && oscDir != lastOSC && strings.HasPrefix(oscDir, "/") {
				lastOSC = oscDir
				c.NavigateRemoteDir(tab, oscDir)
			}
		}
	}
}

func (c *Controller) acquireSSHPrompt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.sshPrompt <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closed:
		return context.Canceled
	}
}

func (c *Controller) promptHostKeyFromWorker(ctx context.Context, prompt mewossh.HostKeyPrompt) (mewossh.HostKeyDecision, error) {
	if err := c.acquireSSHPrompt(ctx); err != nil {
		return mewossh.HostKeyReject, err
	}
	defer func() { <-c.sshPrompt }()
	ch := make(chan mewossh.HostKeyDecision, 1)
	tab, _ := ctx.Value(sshPromptTabKey{}).(*SessionTab)
	c.PostTabUI(tab, func() {
		if ctx.Err() != nil {
			return
		}
		c.PendingHostKey = &PendingHostKeyDialog{
			Prompt:     prompt,
			DecisionCh: ch,
			Tab:        tab,
		}
	})
	select {
	case <-ctx.Done():
		c.PostTabUI(tab, func() {
			if dlg := c.PendingHostKey; dlg != nil && dlg.DecisionCh == ch {
				c.PendingHostKey = nil
			}
		})
		return mewossh.HostKeyReject, ctx.Err()
	case <-c.closed:
		return mewossh.HostKeyReject, context.Canceled
	case dec := <-ch:
		return dec, nil
	}
}

func (c *Controller) promptInteractiveAuthFromWorker(ctx context.Context, connID, hostLabel, question string, echo bool) (string, error) {
	if err := c.acquireSSHPrompt(ctx); err != nil {
		return "", err
	}
	defer func() { <-c.sshPrompt }()
	q := strings.ToLower(question)
	if echo || strings.Contains(q, "otp") || strings.Contains(q, "one-time") ||
		strings.Contains(q, "动态") || strings.Contains(q, "验证码") ||
		!strings.Contains(q, "password") && !strings.Contains(q, "密码") {
		connID = ""
	}
	ch := make(chan authReply, 1)
	tab, _ := ctx.Value(sshPromptTabKey{}).(*SessionTab)
	c.PostTabUI(tab, func() {
		if ctx.Err() != nil {
			return
		}
		c.PendingAuth = &PendingAuthDialog{
			HostLabel:   hostLabel,
			PromptLabel: question,
			Echo:        echo,
			ConnID:      connID,
			SaveToVault: connID != "",
			ReplyCh:     ch,
			Tab:         tab,
		}
	})
	select {
	case <-ctx.Done():
		c.PostTabUI(tab, func() {
			if dlg := c.PendingAuth; dlg != nil && dlg.ReplyCh == ch {
				c.PendingAuth = nil
			}
		})
		return "", ctx.Err()
	case <-c.closed:
		return "", context.Canceled
	case rep := <-ch:
		if !rep.ok {
			return "", errors.New("用户取消了交互认证输入")
		}
		return rep.value, nil
	}
}

// --- Real SFTP Navigation, Refresh Feedback, Transfer Queue & Built-in Editor ---

func (c *Controller) RefreshSFTPTab(tab *SessionTab) {
	if tab == nil || tab.sftpRefreshing() {
		return
	}
	c.readSFTPDirectory(tab, tab.LocalCWD, false, tab.IsLocal)
	if !tab.IsLocal {
		c.readSFTPDirectory(tab, tab.RemoteCWD, true, true)
	}
}

func (c *Controller) NavigateRemoteDir(tab *SessionTab, targetDir string) {
	if tab != nil {
		c.PostTabUI(tab, func() { c.readSFTPDirectory(tab, targetDir, !tab.IsLocal, false) })
	}
}

func (c *Controller) NavigateLocalDir(tab *SessionTab, targetDir string) {
	if tab != nil {
		c.PostTabUI(tab, func() { c.readSFTPDirectory(tab, targetDir, false, false) })
	}
}

func (c *Controller) UploadLocalFileToTab(tab *SessionTab, localPath string) {
	if tab == nil {
		return
	}
	st, err := os.Stat(localPath)
	if err == nil && st.IsDir() {
		c.StartUploadTreeToTab(tab, localPath, path.Join(tab.RemoteCWD, filepath.Base(localPath)), nil)
		return
	}
	c.StartUploadFileToTab(tab, localPath, tab.RemoteCWD, false, nil)
}

func (c *Controller) registerTransferItem(tab *SessionTab, item core.TransferItem) (context.Context, *transferControl) {
	ctx, cancel := context.WithCancel(context.Background())
	ctrl := &transferControl{cancel: cancel, tab: tab}
	c.TransfersMu.Lock()
	c.Transfers = append([]core.TransferItem{item}, c.Transfers...)
	c.transferCtrl[item.ID] = ctrl
	c.TransfersMu.Unlock()
	c.PostUI(func() { c.ShowTransfers = true })
	return ctx, ctrl
}

func normalizeSFTPConflictPolicy(policy string) string {
	switch policy = strings.ToLower(strings.TrimSpace(policy)); policy {
	case "ask", "overwrite", "skip":
		return policy
	default:
		return "ask"
	}
}

func (c *Controller) effectiveSFTPConflictPolicy() string {
	c.TransfersMu.Lock()
	defer c.TransfersMu.Unlock()
	return normalizeSFTPConflictPolicy(c.Prefs.SFTPConflictPolicy)
}

func (c *Controller) SetSFTPConflictPolicy(policy string) {
	c.TransfersMu.Lock()
	c.Prefs.SFTPConflictPolicy = normalizeSFTPConflictPolicy(policy)
	c.TransfersMu.Unlock()
	c.SavePrefsAsync()
}

func (c *Controller) setKeepAwakeOnTransfer(enabled bool) {
	c.TransfersMu.Lock()
	c.Prefs.KeepAwakeOnTransfer = enabled
	c.TransfersMu.Unlock()
	c.SavePrefsAsync()
}

func (c *Controller) acquireTransferWakeLock() func() {
	c.TransfersMu.Lock()
	enabled := c.Prefs.KeepAwakeOnTransfer
	c.TransfersMu.Unlock()
	if !enabled || c.KeepAwake == nil {
		return func() {}
	}
	return c.KeepAwake.Acquire()
}

func (c *Controller) StartUploadFileToTab(tab *SessionTab, localPath, targetDir string, allowTmpFallback bool, onDone func(remotePath string, usedFallback bool)) {
	if tab == nil || tab.IsLocal || tab.SFTPSvc == nil {
		return
	}
	remotePath := path.Join(targetDir, filepath.Base(localPath))
	xferID := storage.NewID("xf")

	ctx, ctrl := c.registerTransferItem(tab, core.TransferItem{
		ID:         xferID,
		SessionID:  tab.ID,
		HostName:   tab.Title,
		Direction:  "upload",
		LocalPath:  localPath,
		RemotePath: remotePath,
		TotalFiles: 1,
		Status:     core.TransferRunning,
	})

	go c.execSingleUpload(ctx, ctrl, tab, xferID, localPath, remotePath, 0, time.Time{}, false, allowTmpFallback, onDone)
}

func (c *Controller) execSingleUpload(ctx context.Context, ctrl *transferControl, tab *SessionTab, xferID, localPath, remotePath string, total int64, localMod time.Time, forceResume, allowTmpFallback bool, onDone func(string, bool)) {
	release := c.acquireTransferWakeLock()
	defer release()
	if !forceResume {
		if st, err := os.Stat(localPath); err == nil {
			total, localMod = st.Size(), st.ModTime()
			c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferRunning, "", false)
		}
	}
	resume := forceResume
	if rst, err := tab.SFTPSvc.StatRemote(remotePath); err == nil {
		if rst.IsDir() {
			c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, "目标已是文件夹", false)
			return
		}
		act, _, cErr := c.resolveSFTPConflict(ctx, tab, mewosftp.ConflictPrompt{
			Direction:   "upload",
			RelPath:     path.Base(remotePath),
			LocalPath:   localPath,
			RemotePath:  remotePath,
			LocalSize:   total,
			RemoteSize:  rst.Size(),
			LocalMTime:  localMod,
			RemoteMTime: rst.ModTime(),
		})
		if cErr != nil || act == mewosftp.ConflictAbort || act == mewosftp.ConflictSkip {
			c.updateTransferFull(xferID, total, total, 1, 1, 0, "", core.TransferCanceled, "已跳过同名文件", false)
			return
		}
		resume = act == mewosftp.ConflictResume
		if act == mewosftp.ConflictRename {
			candidate, err := tab.SFTPSvc.NextAvailableRemotePath(remotePath)
			if err != nil {
				c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, err.Error(), false)
				return
			}
			remotePath = candidate
			c.recordTransferPath(xferID, "", remotePath)
		}
	} else if !errors.Is(err, os.ErrNotExist) && !(allowTmpFallback && mewosftp.IsPermissionDeniedError(err)) {
		c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, err.Error(), false)
		return
	}

	start := time.Now()
	var lastPost time.Time
	progressCb := func(done, tot int64) {
		if time.Since(lastPost) < 160*time.Millisecond && done < tot {
			return
		}
		lastPost = time.Now()
		dt := max(time.Since(start).Seconds(), 0.05)
		c.updateTransferFull(xferID, done, tot, 0, 1, int64(float64(done)/dt), "", core.TransferRunning, "", resume)
	}

	usedFallback := false
	resumed, err := tab.SFTPSvc.UploadFileOpts(ctx, localPath, remotePath, mewosftp.TransferOptions{
		Resume:           resume,
		KeepPartOnCancel: true,
	}, progressCb)
	if err != nil && allowTmpFallback && mewosftp.IsPermissionDeniedError(err) && path.Dir(remotePath) != "/tmp" {
		fbPath := path.Join("/tmp", filepath.Base(localPath))
		if fbResumed, fbErr := tab.SFTPSvc.UploadFileOpts(ctx, localPath, fbPath, mewosftp.TransferOptions{KeepPartOnCancel: true}, progressCb); fbErr == nil {
			remotePath = fbPath
			c.recordTransferPath(xferID, "", remotePath)
			resumed = fbResumed
			usedFallback = true
			err = nil
		}
	}

	if err != nil {
		ctrl.mu.Lock()
		paused := ctrl.pauseRequested
		ctrl.mu.Unlock()
		if paused {
			c.updateTransferPaused(xferID)
			return
		}
		if errors.Is(err, context.Canceled) {
			_ = tab.SFTPSvc.RemoveRemote(remotePath + ".mewopart")
			c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferCanceled, "已取消", resumed)
			return
		}
		c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, err.Error(), resumed)
		c.PostUI(func() { c.PushToast(ToastError, "上传失败: "+filepath.Base(localPath)) })
		return
	}

	c.updateTransferFull(xferID, total, total, 1, 1, 0, "", core.TransferDone, "", resumed)
	c.NavigateRemoteDir(tab, tab.RemoteCWD)
	c.PostUI(func() {
		c.PushToast(ToastSuccess, "上传完成："+filepath.Base(localPath))
		if onDone != nil {
			onDone(remotePath, usedFallback)
		}
	})
}

func (c *Controller) StartUploadTreeToTab(tab *SessionTab, localRoot, remoteRoot string, onDone func(remoteRoot string)) {
	if tab == nil || tab.IsLocal || tab.SFTPSvc == nil {
		return
	}
	xferID := storage.NewID("xftree")
	ctx, ctrl := c.registerTransferItem(tab, core.TransferItem{
		ID:         xferID,
		SessionID:  tab.ID,
		HostName:   tab.Title,
		Direction:  "upload",
		IsDir:      true,
		LocalPath:  localRoot,
		RemotePath: remoteRoot,
		Status:     core.TransferRunning,
	})

	go func() {
		release := c.acquireTransferWakeLock()
		defer release()
		start := time.Now()
		var lastPost time.Time
		prog, err := tab.SFTPSvc.UploadTree(ctx, localRoot, remoteRoot, mewosftp.TransferOptions{
			Resume:           true,
			KeepPartOnCancel: true,
		}, c.sftpConflictPrompt(tab), func(tp mewosftp.TreeProgress) {
			if time.Since(lastPost) < 160*time.Millisecond && tp.DoneBytes < tp.TotalBytes {
				return
			}
			lastPost = time.Now()
			dt := max(time.Since(start).Seconds(), 0.05)
			bps := int64(float64(tp.DoneBytes) / dt)
			c.updateTransferFull(xferID, tp.DoneBytes, tp.TotalBytes, tp.DoneFiles, tp.TotalFiles, bps, tp.CurrentFile, core.TransferRunning, "", tp.ResumedAny)
		})
		if err != nil {
			ctrl.mu.Lock()
			paused := ctrl.pauseRequested
			ctrl.mu.Unlock()
			if paused {
				c.updateTransferPaused(xferID)
				return
			}
			st := core.TransferFailed
			msg := err.Error()
			if errors.Is(err, context.Canceled) {
				st = core.TransferCanceled
				msg = "已取消"
			}
			c.updateTransferFull(xferID, prog.DoneBytes, prog.TotalBytes, prog.DoneFiles, prog.TotalFiles, 0, prog.CurrentFile, st, msg, prog.ResumedAny)
			return
		}
		note := ""
		if prog.SkippedSymlinks > 0 {
			note = fmt.Sprintf("跳过 %d 个循环软链", prog.SkippedSymlinks)
		}
		c.updateTransferFull(xferID, prog.TotalBytes, prog.TotalBytes, prog.TotalFiles, prog.TotalFiles, 0, "", core.TransferDone, note, prog.ResumedAny)
		c.NavigateRemoteDir(tab, tab.RemoteCWD)
		c.PostUI(func() {
			c.PushToast(ToastSuccess, "文件夹上传完成："+filepath.Base(localRoot))
			if onDone != nil {
				onDone(remoteRoot)
			}
		})
	}()
}

func (c *Controller) DownloadRemoteFileFromTab(tab *SessionTab, entry mewosftp.FileEntry, saveDest string) {
	if tab == nil || tab.IsLocal || tab.SFTPSvc == nil {
		return
	}
	if entry.IsDir {
		c.StartDownloadTreeFromTab(tab, entry, saveDest)
		return
	}
	xferID := storage.NewID("xf")
	ctx, ctrl := c.registerTransferItem(tab, core.TransferItem{
		ID:         xferID,
		SessionID:  tab.ID,
		HostName:   tab.Title,
		Direction:  "download",
		LocalPath:  saveDest,
		RemotePath: entry.FullPath,
		TotalBytes: entry.SizeBytes,
		TotalFiles: 1,
		Status:     core.TransferRunning,
	})

	go c.execSingleDownload(ctx, ctrl, tab, xferID, entry.FullPath, saveDest, entry.SizeBytes, entry.ModTime, false)
}

func (c *Controller) execSingleDownload(ctx context.Context, ctrl *transferControl, tab *SessionTab, xferID, remotePath, saveDest string, total int64, remoteMod time.Time, forceResume bool) {
	release := c.acquireTransferWakeLock()
	defer release()
	resume := forceResume
	if lst, err := os.Stat(saveDest); err == nil {
		if lst.IsDir() {
			c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, "目标已是文件夹", false)
			return
		}
		act, _, cErr := c.resolveSFTPConflict(ctx, tab, mewosftp.ConflictPrompt{
			Direction:   "download",
			RelPath:     filepath.Base(saveDest),
			LocalPath:   saveDest,
			RemotePath:  remotePath,
			LocalSize:   lst.Size(),
			RemoteSize:  total,
			LocalMTime:  lst.ModTime(),
			RemoteMTime: remoteMod,
		})
		if cErr != nil || act == mewosftp.ConflictAbort || act == mewosftp.ConflictSkip {
			c.updateTransferFull(xferID, total, total, 1, 1, 0, "", core.TransferCanceled, "已跳过同名文件", false)
			return
		}
		resume = act == mewosftp.ConflictResume
		if act == mewosftp.ConflictRename {
			candidate, err := mewosftp.NextAvailableLocalPath(saveDest)
			if err != nil {
				c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, err.Error(), false)
				return
			}
			saveDest = candidate
			c.recordTransferPath(xferID, saveDest, "")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, err.Error(), false)
		return
	}

	start := time.Now()
	var lastPost time.Time
	resumed, err := tab.SFTPSvc.DownloadFileOpts(ctx, remotePath, saveDest, mewosftp.TransferOptions{
		Resume:           resume,
		KeepPartOnCancel: true,
	}, func(done, tot int64) {
		if time.Since(lastPost) < 160*time.Millisecond && done < tot {
			return
		}
		lastPost = time.Now()
		dt := max(time.Since(start).Seconds(), 0.05)
		c.updateTransferFull(xferID, done, tot, 0, 1, int64(float64(done)/dt), "", core.TransferRunning, "", resume)
	})
	if err != nil {
		ctrl.mu.Lock()
		paused := ctrl.pauseRequested
		ctrl.mu.Unlock()
		if paused {
			c.updateTransferPaused(xferID)
			return
		}
		if errors.Is(err, context.Canceled) {
			_ = os.Remove(saveDest + ".mewopart")
			c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferCanceled, "已取消", resumed)
			return
		}
		c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, err.Error(), resumed)
		c.PostUI(func() { c.PushToast(ToastError, "下载失败: "+filepath.Base(saveDest)) })
		return
	}
	c.updateTransferFull(xferID, total, total, 1, 1, 0, "", core.TransferDone, "", resumed)
	c.NavigateLocalDir(tab, tab.LocalCWD)
	c.PostUI(func() { c.PushToast(ToastSuccess, "下载完成："+filepath.Base(saveDest)) })
}

func (c *Controller) StartDownloadTreeFromTab(tab *SessionTab, entry mewosftp.FileEntry, localRoot string) {
	if tab == nil || tab.IsLocal || tab.SFTPSvc == nil {
		return
	}
	xferID := storage.NewID("xftree")
	ctx, ctrl := c.registerTransferItem(tab, core.TransferItem{
		ID:         xferID,
		SessionID:  tab.ID,
		HostName:   tab.Title,
		Direction:  "download",
		IsDir:      true,
		LocalPath:  localRoot,
		RemotePath: entry.FullPath,
		Status:     core.TransferRunning,
	})

	go func() {
		release := c.acquireTransferWakeLock()
		defer release()
		start := time.Now()
		var lastPost time.Time
		prog, err := tab.SFTPSvc.DownloadTree(ctx, entry.FullPath, localRoot, mewosftp.TransferOptions{
			Resume:           true,
			KeepPartOnCancel: true,
		}, c.sftpConflictPrompt(tab), func(tp mewosftp.TreeProgress) {
			if time.Since(lastPost) < 160*time.Millisecond && tp.DoneBytes < tp.TotalBytes {
				return
			}
			lastPost = time.Now()
			dt := max(time.Since(start).Seconds(), 0.05)
			bps := int64(float64(tp.DoneBytes) / dt)
			c.updateTransferFull(xferID, tp.DoneBytes, tp.TotalBytes, tp.DoneFiles, tp.TotalFiles, bps, tp.CurrentFile, core.TransferRunning, "", tp.ResumedAny)
		})
		if err != nil {
			ctrl.mu.Lock()
			paused := ctrl.pauseRequested
			ctrl.mu.Unlock()
			if paused {
				c.updateTransferPaused(xferID)
				return
			}
			st := core.TransferFailed
			msg := err.Error()
			if errors.Is(err, context.Canceled) {
				st = core.TransferCanceled
				msg = "已取消"
			}
			c.updateTransferFull(xferID, prog.DoneBytes, prog.TotalBytes, prog.DoneFiles, prog.TotalFiles, 0, prog.CurrentFile, st, msg, prog.ResumedAny)
			return
		}
		c.updateTransferFull(xferID, prog.TotalBytes, prog.TotalBytes, prog.TotalFiles, prog.TotalFiles, 0, "", core.TransferDone, "", prog.ResumedAny)
		c.NavigateLocalDir(tab, tab.LocalCWD)
		c.PostUI(func() { c.PushToast(ToastSuccess, "文件夹下载完成："+entry.Name) })
	}()
}

func (c *Controller) PauseTransfer(id string) {
	c.TransfersMu.Lock()
	ctrl := c.transferCtrl[id]
	c.TransfersMu.Unlock()
	if ctrl == nil {
		return
	}
	ctrl.mu.Lock()
	ctrl.pauseRequested = true
	cancel := ctrl.cancel
	ctrl.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Controller) CancelTransfer(id string) {
	c.TransfersMu.Lock()
	ctrl := c.transferCtrl[id]
	for i := range c.Transfers {
		if c.Transfers[i].ID == id && c.Transfers[i].Status == core.TransferPaused {
			c.Transfers[i].Status = core.TransferCanceled
			c.Transfers[i].Paused = false
			c.Transfers[i].ErrorMsg = "已取消"
		}
	}
	c.TransfersMu.Unlock()
	if ctrl == nil {
		return
	}
	ctrl.mu.Lock()
	ctrl.pauseRequested = false
	cancel := ctrl.cancel
	ctrl.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Controller) ResumeOrRetryTransfer(id string) {
	c.TransfersMu.Lock()
	var target *core.TransferItem
	for i := range c.Transfers {
		if c.Transfers[i].ID == id {
			cp := c.Transfers[i]
			target = &cp
			break
		}
	}
	ctrl := c.transferCtrl[id]
	c.TransfersMu.Unlock()
	if target == nil || (target.Status != core.TransferPaused && target.Status != core.TransferFailed) ||
		ctrl == nil || ctrl.tab == nil || ctrl.tab.SFTPSvc == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	newCtrl := &transferControl{cancel: cancel, tab: ctrl.tab}
	c.TransfersMu.Lock()
	c.transferCtrl[id] = newCtrl
	for i := range c.Transfers {
		if c.Transfers[i].ID == id {
			c.Transfers[i].Status = core.TransferRunning
			c.Transfers[i].Paused = false
			c.Transfers[i].ErrorMsg = ""
		}
	}
	c.TransfersMu.Unlock()

	tab := ctrl.tab
	if target.IsDir {
		if target.Direction == "upload" {
			go func() {
				release := c.acquireTransferWakeLock()
				defer release()
				prog, err := tab.SFTPSvc.UploadTree(ctx, target.LocalPath, target.RemotePath, mewosftp.TransferOptions{Resume: true, KeepPartOnCancel: true}, c.sftpConflictPrompt(tab), func(tp mewosftp.TreeProgress) {
					c.updateTransferFull(id, tp.DoneBytes, tp.TotalBytes, tp.DoneFiles, tp.TotalFiles, 0, tp.CurrentFile, core.TransferRunning, "", true)
				})
				if c.finishRetriedTree(id, newCtrl, prog, err) {
					c.NavigateRemoteDir(tab, tab.RemoteCWD)
				}
			}()
		} else {
			go func() {
				release := c.acquireTransferWakeLock()
				defer release()
				prog, err := tab.SFTPSvc.DownloadTree(ctx, target.RemotePath, target.LocalPath, mewosftp.TransferOptions{Resume: true, KeepPartOnCancel: true}, c.sftpConflictPrompt(tab), func(tp mewosftp.TreeProgress) {
					c.updateTransferFull(id, tp.DoneBytes, tp.TotalBytes, tp.DoneFiles, tp.TotalFiles, 0, tp.CurrentFile, core.TransferRunning, "", true)
				})
				if c.finishRetriedTree(id, newCtrl, prog, err) {
					c.NavigateLocalDir(tab, tab.LocalCWD)
				}
			}()
		}
		return
	}

	if target.Direction == "upload" {
		go c.execSingleUpload(ctx, newCtrl, tab, id, target.LocalPath, target.RemotePath, target.TotalBytes, time.Now(), true, false, nil)
	} else {
		go c.execSingleDownload(ctx, newCtrl, tab, id, target.RemotePath, target.LocalPath, target.TotalBytes, time.Now(), true)
	}
}

func (c *Controller) finishRetriedTree(id string, ctrl *transferControl, prog mewosftp.TreeProgress, err error) bool {
	if err == nil {
		c.updateTransferFull(id, prog.TotalBytes, prog.TotalBytes, prog.TotalFiles, prog.TotalFiles, 0, "", core.TransferDone, "", prog.ResumedAny)
		return true
	}
	ctrl.mu.Lock()
	paused := ctrl.pauseRequested
	ctrl.mu.Unlock()
	if paused {
		c.updateTransferPaused(id)
		return false
	}
	state, msg := core.TransferFailed, err.Error()
	if errors.Is(err, context.Canceled) {
		state, msg = core.TransferCanceled, "已取消"
	}
	c.updateTransferFull(id, prog.DoneBytes, prog.TotalBytes, prog.DoneFiles, prog.TotalFiles, 0, prog.CurrentFile, state, msg, prog.ResumedAny)
	return false
}

func (c *Controller) recordTransferPath(id, local, remote string) {
	c.TransfersMu.Lock()
	defer c.TransfersMu.Unlock()
	for i := range c.Transfers {
		if c.Transfers[i].ID == id {
			if local != "" {
				c.Transfers[i].LocalPath = local
			}
			if remote != "" {
				c.Transfers[i].RemotePath = remote
			}
			return
		}
	}
}

func (c *Controller) updateTransferPaused(id string) {
	c.TransfersMu.Lock()
	for i := range c.Transfers {
		if c.Transfers[i].ID == id {
			c.Transfers[i].Status = core.TransferPaused
			c.Transfers[i].Paused = true
			c.Transfers[i].SpeedBps = 0
			c.Transfers[i].ErrorMsg = "已暂停"
			break
		}
	}
	c.TransfersMu.Unlock()
	c.PostUI(func() {})
}

func (c *Controller) updateTransferFull(id string, done, total int64, doneFiles, totalFiles int, bps int64, curFile string, status core.TransferStatus, errMsg string, resumed bool) {
	redraw := false
	c.TransfersMu.Lock()
	for i := range c.Transfers {
		if c.Transfers[i].ID == id {
			// Keep the actual byte counts current without queuing a UI frame for every packet.
			// Status changes, including terminal states, always redraw immediately.
			if now := time.Now(); c.Transfers[i].Status != status || status != core.TransferRunning ||
				now.Sub(c.transferProgressDraw) >= 100*time.Millisecond {
				c.transferProgressDraw = now
				redraw = true
			}
			if done > 0 || status == core.TransferDone {
				c.Transfers[i].DoneBytes = done
			}
			if total > 0 {
				c.Transfers[i].TotalBytes = total
			}
			if totalFiles > 0 {
				c.Transfers[i].TotalFiles = totalFiles
			}
			if doneFiles >= 0 {
				c.Transfers[i].DoneFiles = doneFiles
			}
			c.Transfers[i].CurrentFile = curFile
			c.Transfers[i].SpeedBps = bps
			c.Transfers[i].Status = status
			c.Transfers[i].Paused = false
			c.Transfers[i].ErrorMsg = errMsg
			if resumed {
				c.Transfers[i].Resumed = true
			}
			break
		}
	}
	c.TransfersMu.Unlock()
	if redraw {
		c.PostUI(func() {})
	}
}

func (c *Controller) OpenFileInEditor(tab *SessionTab, entry mewosftp.FileEntry, isRemote bool) {
	c.OpenFileInEditorAt(tab, entry, isRemote, 1, 1)
}

func (c *Controller) showFileEditor(tab *SessionTab) {
	// A transfer from an inactive session must not take over the active view.
	if c.Win == nil || c.ActiveSession() == tab || tab.DetachedWin != nil {
		c.StageMode = 2
	}
}

func (c *Controller) OpenFileInEditorAt(tab *SessionTab, entry mewosftp.FileEntry, isRemote bool, line, col int) {
	if tab == nil || entry.IsDir || tab.EditorLoading {
		return
	}
	isRemote = isRemote && !tab.IsLocal
	if ed := tab.Editor; ed != nil {
		if ed.FilePath == entry.FullPath && ed.IsRemote == isRemote {
			jumpEditorToLine(ed.EdState, line, col)
			c.showFileEditor(tab)
			return
		}
		if ed.Saving || ed.EditBuf.Modified() {
			c.showFileEditor(tab)
			c.PushToast(ToastInfo, "请先保存或放弃当前文件的更改")
			return
		}
	}
	tab.EditorLoading = true
	tid := c.PushToast(ToastLoading, "正在读取 "+entry.Name)
	svc := tab.SFTPSvc
	go func() {
		var content, eol, permTxt string
		var rSnap mewosftp.RemoteTextSnapshot
		var lSnap mewosftp.LocalTextSnapshot
		var err error
		if isRemote {
			if svc == nil {
				err = errors.New("SFTP 通道未就绪")
			} else {
				rSnap, err = svc.LoadRemoteTextFile(entry.FullPath)
				content, eol, permTxt = rSnap.Content, rSnap.LineEnding, fmt.Sprintf("%04o", rSnap.Mode.Perm())
			}
		} else {
			lSnap, err = mewosftp.LoadLocalTextFile(entry.FullPath)
			content, eol, permTxt = lSnap.Content, lSnap.LineEnding, "本机"
		}

		c.PostTabUI(tab, func() {
			tab.EditorLoading = false
			if err != nil {
				msg := vault.RedactDisplay(err.Error(), c.PrivacyMask)
				if isRemote && (errors.Is(err, mewosftp.ErrBinaryFile) || errors.Is(err, mewosftp.ErrFileTooLarge)) {
					msg = "请下载后打开此文件"
				}
				c.FinishToast(tid, ToastError, "打开失败："+msg)
				return
			}
			if ed := tab.Editor; ed != nil && (ed.Saving || ed.EditBuf.Modified()) {
				c.FinishToast(tid, ToastInfo, "请先保存或放弃当前文件的更改")
				return
			}
			c.DismissToast(tid)
			orig, curr := editor.NewBuffer(content), editor.NewBuffer(content)
			lang := editor.LanguageForText(entry.Name, content)
			orig.SetLanguage(lang)
			curr.SetLanguage(lang)
			codeFont := c.editorFont()
			edSt := &editor.State{Buffer: curr, DiffBase: orig, Font: codeFont, LineHeight: 1.45, SoftWrap: true}
			jumpEditorToLine(edSt, line, col)
			tab.Editor = &EditorSession{
				FilePath: entry.FullPath, DisplayName: entry.Name, IsRemote: isRemote,
				Encoding: "UTF-8 · " + eol, PermText: permTxt, LocalSnap: lSnap, RemoteSnap: rSnap,
				OrigBuf: orig, EditBuf: curr, EdState: edSt,
				DiffState: &editor.DiffState{Old: orig, New: curr, Font: codeFont, LineHeight: 1.45,
					Layout: editor.DiffSplit, Indicators: editor.DiffClassic, Wrap: true, Editable: true, HunkActions: true},
			}
			tab.filePane(isRemote).selectedPath = entry.FullPath
			c.showFileEditor(tab)
		})
	}()
}

func (c *Controller) SaveActiveEditor(tab *SessionTab, confirmedConflict bool) {
	if tab == nil || tab.Editor == nil || tab.Editor.Saving || !tab.Editor.EditBuf.Modified() {
		return
	}
	ed := tab.Editor
	if ed.HasConflict && !confirmedConflict {
		ed.ShowDiff = true
		c.PushToast(ToastInfo, "核对差异后点击「确认覆盖」")
		return
	}
	ed.Saving, ed.SaveError = true, false
	ed.EdState.ReadOnly = true
	ed.DiffState.Editable, ed.DiffState.HunkActions = false, false
	tid := c.PushToast(ToastLoading, "正在保存 "+ed.DisplayName)
	version := ed.EditBuf.Version()
	var outBuf bytes.Buffer
	_, _ = ed.EditBuf.WriteTo(&outBuf)
	newText := outBuf.String()
	svc, rSnap, lSnap := tab.SFTPSvc, ed.RemoteSnap, ed.LocalSnap
	if ed.HasConflict {
		// Bind the overwrite to what the user reviewed, so another edit after
		// the warning must be reviewed separately.
		rSnap.Content, lSnap.Content = ed.reviewedContent, ed.reviewedContent
	}

	go func() {
		var err error
		if ed.IsRemote {
			if svc == nil {
				err = errors.New("SFTP 通道未就绪")
			} else {
				rSnap, err = svc.SaveRemoteTextFile(rSnap, newText, false)
			}
		} else {
			lSnap, err = mewosftp.SaveLocalTextFile(lSnap, newText)
		}
		c.PostTabUI(tab, func() {
			ed.Saving = false
			ed.EdState.ReadOnly = false
			ed.DiffState.Editable, ed.DiffState.HunkActions = true, true
			var conflict *mewosftp.TextConflictError
			switch {
			case errors.As(err, &conflict):
				ed.reviewedContent = conflict.LatestContent
				ed.OrigBuf.Reset(conflict.LatestContent)
				ed.ShowDiff, ed.HasConflict, ed.SaveError = true, true, true
				ed.StatusMsg = "文件已被修改，请核对差异"
				c.FinishToast(tid, ToastError, ed.StatusMsg)
			case err != nil:
				ed.SaveError = true
				ed.StatusMsg = "保存失败：" + vault.RedactDisplay(err.Error(), c.PrivacyMask)
				c.FinishToast(tid, ToastError, ed.StatusMsg)
			default:
				ed.RemoteSnap, ed.LocalSnap = rSnap, lSnap
				ed.OrigBuf.Reset(newText)
				if ed.EditBuf.Version() == version {
					ed.EditBuf.MarkSaved()
				}
				ed.HasConflict, ed.SaveError = false, false
				ed.StatusMsg = "已保存 " + time.Now().Format("15:04:05")
				c.FinishToast(tid, ToastSuccess, "已保存 "+ed.DisplayName)
				pane := tab.filePane(ed.IsRemote)
				if !pane.loading {
					c.readSFTPDirectory(tab, tab.fileDirectory(ed.IsRemote), ed.IsRemote, false)
				}
			}
		})
	}()
}

func (c *Controller) discardActiveEditor(ed *EditorSession) {
	content := ed.LocalSnap.Content
	if ed.IsRemote {
		content = ed.RemoteSnap.Content
	}
	if ed.HasConflict {
		content = ed.reviewedContent
		ed.RemoteSnap.Content, ed.LocalSnap.Content = content, content
	}
	ed.OrigBuf.Reset(content)
	ed.EditBuf.Reset(content)
	ed.ShowDiff, ed.HasConflict, ed.SaveError, ed.DiscardOpen = false, false, false, false
	ed.StatusMsg = ""
}

func (c *Controller) SendCommandToSession(cmd string) {
	c.sendCommandToTab(cmd, c.FocusedSession())
}

func (c *Controller) sendCommandToTab(cmd string, tab *SessionTab) {
	c.Vault.TouchActivity()
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return
	}
	c.rememberCommand(cmd)

	payload := []byte(cmd + "\r")
	if c.BroadcastMode {
		sent := 0
		for _, s := range c.Sessions {
			if s.InBroadcast && s.State == SessionConnected {
				if t := s.PrimaryTerminal(); t != nil {
					t.Send(payload)
					sent++
				}
			}
		}
		c.PushToast(ToastSuccess, fmt.Sprintf("已广播至 %d 个会话", sent))
		return
	}
	if tab != nil && tab.State == SessionConnected {
		if t := tab.PrimaryTerminal(); t != nil {
			t.Send(payload)
		}
	}
}

func (c *Controller) rememberCommand(cmd string) {
	if len(c.CommandHistory) == 0 || c.CommandHistory[len(c.CommandHistory)-1] != cmd {
		c.CommandHistory = append(c.CommandHistory, cmd)
		if len(c.CommandHistory) > 100 {
			c.CommandHistory = c.CommandHistory[len(c.CommandHistory)-100:]
		}
	}
	c.CommandHistIdx = -1
}

func (c *Controller) ActiveTunnelCount() int {
	n := 0
	for _, pf := range c.ForwardRules {
		if c.Tunnels.Stats(pf.ID).Active {
			n++
		}
	}
	return n
}

func (c *Controller) ScanLocalSSHConfig() {
	home, _ := os.UserHomeDir()
	defaultCfg := filepath.Join(home, ".ssh", "config")
	c.ImportSourcePath = defaultCfg
	hosts, err := core.ParseSSHConfigFile(defaultCfg)
	c.ImportList = nil
	if err == nil {
		for _, h := range hosts {
			c.ImportList = append(c.ImportList, ImportCandidate{Host: h, Selected: true})
		}
	}
	c.ImportModalOpen = true
}
