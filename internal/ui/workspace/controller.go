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
	pendingLayout   *core.PaneLayout
	reconnect       *time.Timer
	retries         int
	reconnectAt     time.Time
	visits          directoryVisits
	history         metricHistory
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
	lastOSC         string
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

const (
	CloseBehaviorAsk  = "ask"
	CloseBehaviorTray = "tray"
	CloseBehaviorQuit = "quit"
)

type PendingCloseGuardDialog struct {
	Title        string
	Message      string
	ConfirmLabel string
	OnConfirm    func()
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
	MonitorOff    bool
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
	AutoReconnect         bool                    `json:"auto_reconnect"`
	Language              string                  `json:"language,omitempty"`
	Keymap                *shortcutMap            `json:"keymap,omitempty"`
	Dark                  bool                    `json:"dark"`
	FollowSystemTheme     bool                    `json:"follow_system_theme,omitempty"`
	ColorScheme           theme.ColorScheme       `json:"color_scheme"`
	AccentColor           ui.Color                `json:"accent_color,omitzero"`
	Font                  theme.FontChoice        `json:"font"`
	CustomFonts           theme.CustomFontsConfig `json:"custom_fonts,omitzero"`
	PrivacyMask           bool                    `json:"privacy_mask"`
	TermDarkScheme        string                  `json:"term_dark_scheme"`
	TermLightScheme       string                  `json:"term_light_scheme"`
	TermScrollbackMiB     int                     `json:"term_scrollback_mib,omitempty"`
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
	CloseBehavior         string                  `json:"close_behavior,omitempty"` // "ask" | "tray" | "quit"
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

type preferenceWrite struct {
	revision uint64
	prefs    AppPreferences
}
type preferenceReceipt struct {
	revision uint64
	savedAt  time.Time
}

type Controller struct {
	library             desktopLibrary
	libraryWrites       chan desktopLibrary
	libraryDialog       libraryDialog
	tail                *tailViewer
	shortcutEdit        shortcutEditor
	Win                 *mygo.Window
	postUITest          func(func()) // serial frame dispatcher for a windowless UI tester
	systemDark          bool
	reduceTransparency  bool
	sshPrompt           chan struct{}
	conflictPrompt      chan struct{}
	firstLaunch         bool
	recentWrites        sync.WaitGroup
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
	TransfersMu  sync.Mutex
	Transfers    []core.TransferItem
	transferCtrl map[string]context.CancelCauseFunc

	// Interactive Inputs & Command History
	SearchQuery            string
	SettingsOpen           bool
	settingsOpenFromTopBar bool
	SettingsPage           int
	SettingsQuery          string
	BackdropPreview        bool
	settingsUpdate         updateCheckResult
	updaterHooks           *desktopUpdaterHooks
	prefsRevision          uint64
	prefsReceipt           atomic.Pointer[preferenceReceipt]
	prefsWrites            chan preferenceWrite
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
	PendingPaste        *PendingPasteDialog
	PendingCloseGuard   *PendingCloseGuardDialog
	ClosePromptOpen     bool
	ClosePromptRemember bool
	hideWindowTest      func()
	quitAppTest         func()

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
	remoteSearch    *remoteSearchState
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
		DataDir:       dataDir,
		Store:         st,
		Vault:         vault.New(),
		Tunnels:       tunnel.NewManager(),
		KeepAwake:     mewosftp.NewKeepAwakeGuard(),
		Wallpapers:    theme.NewWallpaperManager(dataDir),
		CustomFonts:   theme.NewCustomFontManager(dataDir),
		AuditLog:      audit.NewLogger(filepath.Join(dataDir, audit.FileName)),
		libraryWrites: make(chan desktopLibrary, 1),
		Prefs: AppPreferences{
			AutoReconnect:         true,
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
			CloseBehavior:         CloseBehaviorAsk,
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
		transferCtrl:        make(map[string]context.CancelCauseFunc),
		CommandHistIdx:      -1,
		KeyModal:            KeyModalState{Name: "mewossh-ed25519"},
		KeyGroupView:        allKeyGroups,
		standaloneConns:     make(map[string]*mewossh.DialResult),
		closed:              make(chan struct{}),
		sshPrompt:           make(chan struct{}, 1),
		conflictPrompt:      make(chan struct{}, 1),
		prefsWrites:         make(chan preferenceWrite, 1),
		prefsDone:           make(chan struct{}),
		snapshotWrites:      make(chan core.WorkspaceSnapshot, 1),
		layoutWrites:        make(chan workbenchLayout, 1),
	}

	_, _ = st.GetPreference(ctx, "ui_prefs", &c.Prefs)
	if _, err := st.GetPreference(ctx, "desktop_library", &c.library); err != nil {
		st.Close()
		return nil, err
	}
	c.configureShortcuts()
	desktopEnglish.Store(c.Prefs.Language == "en")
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
	c.firstLaunch = !exists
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
			c.VaultErrorMsg = trUI(vault.SanitizeLogText(err.Error()))
		}
	}
	c.VaultCfg = vMeta

	c.loadMCPSettings(ctx)
	c.syncContext, c.syncCancel = context.WithCancel(context.Background())
	c.LoadSyncState(ctx)
	c.Verifier = mewossh.NewHostKeyVerifier(st, c.promptHostKeyFromWorker)
	c.Verifier.OnPersisted = func(saved core.KnownHostRecord) {
		c.PostUI(func() {
			c.KnownHosts = slices.DeleteFunc(c.KnownHosts, func(old core.KnownHostRecord) bool { return old.HostPort == saved.HostPort })
			c.KnownHosts = slices.Insert(c.KnownHosts, 0, saved)
		})
	}
	c.ReloadAllFromDB(ctx)
	go c.runVaultIdleWatchdog()
	go c.writePreferences()

	return c, nil
}

func (c *Controller) hasBlockingOverlay(detachedTab *SessionTab) bool {
	settingsBlock := c.SettingsOpen && (detachedTab != nil || !c.backdropPreviewActive())
	if c.Splash.Active || settingsBlock || c.IsAuthModalOpen() || c.CmdPaletteOpen ||
		c.HostModalOpen || c.SnippetDrawer.Open || c.MultiImport.Open || c.SyncConflict.Open ||
		c.PendingCloseGuard != nil || c.ClosePromptOpen || c.ImportModalOpen || c.KeyModal.Open ||
		c.TunnelModal.Open || c.ProxyModal.Open || c.FolderModal.Open || c.BackupModal.Open ||
		c.libraryDialog.open || c.tail != nil || c.remoteSearch != nil && c.remoteSearch.open ||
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
		data, err := c.readWorkspaceCatalog(context.Background())
		c.PostUI(func() {
			c.RefreshingHub = false
			if err != nil {
				c.PushToast(ToastError, trUI("刷新失败：")+trUI(vault.SanitizeLogText(err.Error())))
				return
			}
			c.applyWorkspaceCatalog(data)
			c.PushToast(ToastSuccess, trUI("列表已刷新"))
		})
	}()
}

// --- Drag-and-Drop SSH Private Key Validation & Import (Requirement 4) ---

func ValidatePrivateKeyCandidate(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New(trUI("密钥文件为空"))
	}
	if len(trimmed) > 256*1024 {
		return errors.New(trUI("文件体积超过 256 KB，不是有效的 SSH 私钥"))
	}
	if bytes.IndexByte(trimmed[:min(len(trimmed), 4096)], 0) >= 0 {
		return errors.New(trUI("不支持二进制格式，请拖入 OpenSSH、PEM 或 PuTTY .ppk 私钥文件"))
	}
	s := string(trimmed)
	if strings.HasPrefix(s, "ssh-ed25519 ") || strings.HasPrefix(s, "ssh-rsa ") || strings.HasPrefix(s, "ecdsa-sha2-") {
		return errors.New(trUI("检测到公钥文件 (.pub)，请拖入对应的私钥文件"))
	}
	if strings.HasPrefix(s, "PuTTY-User-Key-File-") ||
		strings.Contains(s, "-----BEGIN ") && strings.Contains(s, "PRIVATE KEY-----") {
		return nil
	}
	return errors.New(trUI("不支持的文件格式：仅支持 OpenSSH、PEM 或 PuTTY .ppk 私钥"))
}

func (c *Controller) HandleDroppedKeyFiles(paths []string) {
	if len(paths) == 0 || c.ImportingKeyBusy {
		return
	}
	c.Vault.TouchActivity()
	if c.Vault.IsLocked() {
		c.KeyDropIsError = true
		c.KeyDropStatus = trUI("请先解锁凭据保险箱后再导入密钥")
		c.PushToast(ToastError, c.KeyDropStatus)
		return
	}

	c.ImportingKeyBusy = true
	c.KeyDropIsError = false
	c.KeyDropStatus = trUI("正在导入密钥…")

	filesCopy := append([]string(nil), paths...)
	groupID := c.keyGroupForNewKey()
	go func() {
		var importedNames []string
		var lastErr string
		var addedKeys []core.SSHKeyRecord

		for _, fp := range filesCopy {
			base := filepath.Base(fp)
			st, err := os.Stat(fp)
			if err != nil {
				lastErr = fmt.Sprintf(trUI("读取 %s 失败: %v"), base, err)
				continue
			}
			if st.IsDir() {
				lastErr = fmt.Sprintf(trUI("不支持导入文件夹 (%s)，请拖入私钥文件"), base)
				continue
			}
			if st.Size() == 0 || st.Size() > 256*1024 {
				lastErr = fmt.Sprintf(trUI("%s 体积异常，不是有效的 SSH 私钥"), base)
				continue
			}
			raw, err := os.ReadFile(fp)
			if err != nil {
				lastErr = fmt.Sprintf(trUI("读取 %s 失败: %v"), base, err)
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
						c.addManagedKeys(addedKeys...)
						c.ImportingKeyBusy = false
						c.KeyDropIsError = false
						c.KeyDropStatus = trUI("检测到受口令保护的私钥，请输入解密口令")
						c.KeyModal = KeyModalState{
							Open:             true,
							ModeIdx:          1,
							Name:             keyName,
							GroupID:          groupID,
							PendingFileBytes: rawCopy,
							ErrorMsg:         trUI("请输入私钥口令完成导入"),
						}
					})
					return
				}
				lastErr = fmt.Sprintf(trUI("解析 %s 失败: %v"), base, pErr)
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
				lastErr = fmt.Sprintf(trUI("写入密钥库失败: %v"), kErr)
				continue
			}
			importedNames = append(importedNames, fmt.Sprintf("%s (%s)", saved.Name, saved.Algorithm))
			addedKeys = append(addedKeys, saved)
		}

		c.PostUI(func() {
			c.ImportingKeyBusy = false
			if len(importedNames) > 0 {
				c.addManagedKeys(addedKeys...)
				msg := trUI("已导入密钥：") + strings.Join(importedNames, "、")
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
					c.PushToast(ToastInfo, trUI("保险箱因闲置已自动锁定"))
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
	snap := c.captureWorkspace()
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
	tid := c.PushToast(ToastLoading, trUI("正在恢复会话标签…"))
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
				c.FinishToast(tid, ToastError, trUI("读取会话快照失败：")+trUI(vault.SanitizeLogText(err.Error())))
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
			tab.pendingLayout = saved.Panes
			locals[i] = &restoreLocalTab{tab: tab, opts: c.buildTerminalOptions(tab, nil, "")}
		}
	}
	go func() {
		for i, saved := range snap.Tabs {
			if local := locals[i]; local != nil {
				dir := restoreLocalDirectory(saved.LocalCWD, defaultDir)
				local.err = prepareLocalPanes(local.tab, local.opts, dir, saved.PaneCount)
				applyPaneLayout(local.tab)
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
	resumeSelection := (len(c.Sessions) == 0 && !c.snapshotTouched) || snap.Named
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
	var right *SessionTab
	for i, saved := range snap.Tabs {
		var tab *SessionTab
		if local := locals[i]; local != nil {
			tab = local.tab
			if tab.RootPane == nil {
				skipped++
				continue
			}
			if local.err != nil {
				c.PushToast(ToastError, trUI("恢复本机分屏失败：")+vault.SanitizeLogText(local.err.Error()))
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
				LocalCWD: localDir, RemoteCWD: remoteDir, restorePanes: restoredPaneCount(saved.PaneCount), pendingLayout: saved.Panes,
				InBroadcast: true,
			}
		}

		c.Sessions = append(c.Sessions, tab)
		restored++
		if i+1 == snap.RightTabIdx {
			right = tab
		}
		if i+1 == snap.ActiveTabIdx {
			active = len(c.Sessions)
		}
		c.readSFTPDirectory(tab, tab.LocalCWD, false, false)
		switch {
		case tab.IsLocal:
			c.startSessionMetrics(tab, nil)
		case c.Vault.IsLocked():
			tab.State, tab.ErrorMsg = SessionDisconnected, trUI("请先解锁凭据保险箱")
		default:
			c.startSSHDial(tab, trUI("正在恢复 SSH 连接…"))
		}
	}
	if resumeSelection && restored > 0 {
		c.clearDualSessionSplit()
		if snap.Named && active == 0 {
			active = len(c.Sessions) - restored + 1
		}
		c.SwitchActiveTab(active)
		if right != nil && active > 0 && c.indexedSession() != right {
			c.SplitSessionMode = true
			c.SplitRightSessionID = right.ID
			c.SplitFocusRight = snap.FocusRight
			c.DualSessionSplitPct = clampPanePercent(snap.SplitPercent)
		}
	}
	c.RefreshTrayMenu()
	c.SaveWorkspaceSnapshotAsync()
	switch {
	case skipped > 0:
		c.FinishToast(toast, ToastInfo, fmt.Sprintf(trUI("已恢复 %d 个会话标签，跳过 %d 个"), restored, skipped))
	case restored > 0:
		c.FinishToast(toast, ToastSuccess, fmt.Sprintf(trUI("已恢复 %d 个会话标签"), restored))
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
	c.recentWrites.Wait()
	// Flush in order on the persistence worker before releasing the profile.
	close(c.prefsWrites)
	close(c.snapshotWrites)
	close(c.layoutWrites)
	close(c.libraryWrites)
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
	c.prefsRevision++
	snap := preferenceWrite{c.prefsRevision, c.Prefs}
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
}

func (c *Controller) writePreferences() {
	defer close(c.prefsDone)
	defer func() {
		c.syncWorkers.Wait()
		_ = c.Store.Close()
	}()
	ctx := context.Background()
	prefs, snapshots, layouts := c.prefsWrites, c.snapshotWrites, c.layoutWrites
	library := c.libraryWrites
	report := func(label string, err error) {
		select {
		case <-c.closed:
			return
		default:
			c.PostUI(func() { c.PushToast(ToastError, label+trUI(vault.SanitizeLogText(err.Error()))) })
		}
	}
	for prefs != nil || snapshots != nil || layouts != nil || library != nil {
		select {
		case p, ok := <-prefs:
			if !ok {
				prefs = nil
				continue
			}
			// Only a successful write of the newest revision can confirm a save.
			receipt := &preferenceReceipt{revision: p.revision}
			err := c.Store.SetPreference(ctx, "ui_prefs", p.prefs)
			if err == nil {
				receipt.savedAt = time.Now()
			}
			c.prefsReceipt.Store(receipt)
			if err != nil {
				report(trUI("保存设置失败："), err)
			}
		case snap, ok := <-snapshots:
			if !ok {
				snapshots = nil
			} else if err := c.Store.SaveWorkspaceSnapshot(ctx, snap); err != nil {
				report(trUI("保存会话快照失败："), err)
			}
		case lib, ok := <-library:
			if !ok {
				library = nil
			} else if err := c.Store.SetPreference(ctx, "desktop_library", lib); err != nil {
				report(trUI("保存工作区与路径失败："), err)
			} else if lib.notice != "" {
				c.PostUI(func() { c.PushToast(ToastSuccess, lib.notice) })
			}
		case layout, ok := <-layouts:
			if !ok {
				layouts = nil
			} else if err := c.Store.SetPreference(ctx, "workbench_layout", layout); err != nil {
				report(trUI("保存工作台布局失败："), err)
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
	c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已复制%s（%ds 后自动清除）"), label, sec))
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
	tid := c.PushToast(ToastLoading, trUI("正在启动本机终端…"))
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
				c.FinishToast(tid, ToastError, trUI("启动本机终端失败：")+trUI(vault.SanitizeLogText(err.Error())))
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

// Create a balanced fallback for legacy snapshots without explicit geometry.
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
		c.PushToast(ToastInfo, fmt.Sprintf(trUI("单标签最多支持 %d 个分屏"), maxPanesPerTab))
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
			c.PushToast(ToastError, trUI("开启分屏失败: ")+err.Error())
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
		dial, dir := tab.DialRes, safeSnapshotRemoteDir(tab.RemoteCWD)
		tid := c.PushToast(ToastLoading, trUI("正在打开分屏终端…"))
		opts := c.buildTerminalOptions(tab, nil, "")
		go func() {
			pty2, err := mewossh.OpenPTYSession(dial.Client, 90, 28, dir)
			if err != nil {
				c.PostUI(func() { c.FinishToast(tid, ToastError, trUI("开启分屏失败: ")+err.Error()) })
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
				if tab.DialRes == dial && tab.RootPane != nil && tab.RootPane.LeafCount() < maxPanesPerTab && tab.RootPane.SplitLeaf(targetID, axis, leaf) {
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
		reasons = append(reasons, fmt.Sprintf(trUI("%d 项进行中的传输"), runningXfer))
	}
	if unsaved {
		reasons = append(reasons, fmt.Sprintf(trUI("未保存文件 (%s)"), s.Editor.DisplayName))
	}
	return &PendingCloseGuardDialog{
		Title:        trUI("确认关闭会话 · ") + s.Title,
		Message:      trUI("当前存在 ") + strings.Join(reasons, trUI(" 与 ")) + trUI("，关闭后未完成内容将丢失。"),
		ConfirmLabel: trUI("强制关闭"),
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
	c.Sessions = slices.Delete(c.Sessions, tabIdx-1, tabIdx)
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
	c.PushToast(ToastInfo, trUI("已断开并关闭会话：")+s.Title)
	c.RefreshTrayMenu()
}

func (c *Controller) closeSessionResources(s *SessionTab) {
	if s == nil {
		return
	}
	c.stopReconnect(s)
	if c.tail != nil && c.tail.tab == s {
		c.closeTail()
	}
	if c.libraryDialog.tab == s {
		c.libraryDialog = libraryDialog{}
	}
	if search := c.remoteSearch; search != nil && search.tab == s {
		search.stop()
		c.remoteSearch = nil
	}
	s.dialContext = nil
	if s.CancelDial != nil {
		s.CancelDial()
		s.CancelDial = nil
	}
	s.remoteFilePane.cancelRead()
	s.localFilePane.cancelRead()
	s.remoteFilePane = filePaneState{readSerial: s.remoteFilePane.readSerial}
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
	if s.DialRes != nil {
		_ = s.DialRes.CloseAll()
	}
	if svc := s.SFTPSvc; svc != nil {
		s.SFTPSvc = nil
		go svc.Close()
	}
	s.lastOSC, s.SFTPError = "", ""
	s.RemoteFiles, s.RemoteMenus = nil, nil
}

func (c *Controller) CloneConnection(cn core.Connection) {
	cp := cn
	cp.ID = ""
	cp.Name = cn.Name + trUI(" (副本)")
	cp.LastConnectedAt = 0
	c.saveHostChange(cp, trUI("已复制主机配置："))
}

func (c *Controller) ToggleFavoriteConnection(cn core.Connection) {
	cn.Favorite = !cn.Favorite
	label := trUI("已取消收藏：")
	if cn.Favorite {
		label = trUI("已置顶收藏：")
	}
	c.saveHostChange(cn, label)
}

func (c *Controller) saveHostChange(cn core.Connection, label string) {
	tid := c.PushToast(ToastLoading, trUI("正在保存主机…"))
	go func() {
		saved, err := c.Store.SaveConnection(context.Background(), cn)
		c.PostUI(func() {
			if err != nil {
				c.FinishToast(tid, ToastError, trUI("保存失败：")+trUI(vault.SanitizeLogText(err.Error())))
				return
			}
			c.upsertSavedHost(saved)
			c.FinishToast(tid, ToastSuccess, label+c.displayConnectionName(saved))
		})
	}()
}

func (c *Controller) IsConnectionDialing(connID string) bool {
	return connID != "" && slices.ContainsFunc(c.Sessions, func(tab *SessionTab) bool {
		return !tab.IsLocal && tab.ConnCfg.ID == connID && tab.State == SessionConnecting
	})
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
		c.VaultErrorMsg = trUI("请先解锁凭据保险箱")
		c.PushToast(ToastError, trUI("请先解锁凭据保险箱"))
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
	c.startSSHDial(tab, trUI("正在建立 SSH 连接…"))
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
		c.PushToast(ToastError, trUI("请先解锁凭据保险箱"))
		return
	}
	tab.retries = 0
	c.redial(tab)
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
		ptyDir = safeSnapshotRemoteDir(remoteCWD)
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
		tab.ErrorMsg = trUI("已取消连接")
		c.PushToast(ToastInfo, trUI("已取消连接：")+c.displaySessionName(tab))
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
		message := trUI(vault.SanitizeLogText(err.Error()))
		c.finishFailedSSHDial(tab, ctx, message, trUI("连接失败：")+message)
		return
	}

	if len(chain) > 1 {
		c.PostTabUI(tab, func() {
			if c.isCurrentSSHDial(tab, ctx) && ctx.Err() == nil {
				tab.ConnectProgress = 0.45
				tab.StepText = fmt.Sprintf(trUI("正在通过 %d 级 SSH 跳板…"), len(chain)-1)
			}
		})
	}

	res, err := mewossh.DialChain(ctx, chain, c.Verifier, func(hostLabel, question string, echo bool) (string, error) {
		return c.promptInteractiveAuthFromWorker(ctx, authConnectionID(chain, hostLabel), hostLabel, question, echo)
	})
	clearRouteSecrets(chain)
	if err != nil {
		c.PostTabUI(tab, func() {
			if !c.isCurrentSSHDial(tab, ctx) {
				return
			}
			retry := ctx.Err() == nil && tab.retries > 0 && transientDialError(err)
			c.setSSHDialError(tab, ctx, trUI(vault.SanitizeLogText(err.Error())), trUI("握手失败：")+c.displaySessionName(tab))
			if retry {
				c.scheduleReconnect(tab)
			}
		})
		return
	}

	// Until the UI adopts the transport, cancel also interrupts PTY
	// setup. After adoption the session's close path owns the transport.
	stopCancel := context.AfterFunc(ctx, func() { _ = res.CloseAll() })
	c.PostTabUI(tab, func() {
		if c.isCurrentSSHDial(tab, ctx) && ctx.Err() == nil {
			tab.ConnectProgress = 0.82
			tab.StepText = trUI("认证通过，正在初始化终端…")
		}
	})

	ptyConn, err := mewossh.OpenPTYSession(res.Client, 110, 32, ptyDir)
	if err != nil {
		stopCancel()
		_ = res.CloseAll()
		message := trUI("分配远端 PTY 失败: ") + trUI(vault.SanitizeLogText(err.Error()))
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
		message := trUI("初始化终端失败: ") + trUI(vault.SanitizeLogText(err.Error()))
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

	c.PostTabUI(tab, func() {
		stopped := stopCancel()
		current := c.isCurrentSSHDial(tab, ctx)
		if !stopped || !current || ctx.Err() != nil {
			_ = res.CloseAll()
			closeTreeResources(root)
			if current {
				c.setSSHDialError(tab, ctx, trUI("SSH 连接已断开"), trUI("SSH 连接已断开"))
			}
			return
		}
		// Preferences may have changed in another pane while SSH connected.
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
		applyPaneLayout(tab)
		tab.retries = 0
		tab.RemoteCWD = remoteCWD
		tab.RTTText = fmt.Sprintf("%dms", max(1, res.HandshakeRTT.Milliseconds()))
		tab.State = SessionConnected
		go c.watchSSHSession(tab, res)
		c.startSessionSFTP(tab)
		c.noteConnected(tab.ConnCfg.ID)
		c.RefreshTrayMenu()
		c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已连接 %s (%s)"), c.displaySessionName(tab), tab.RTTText))
		if paneErr != nil {
			c.PushToast(ToastError, trUI("恢复远端分屏失败：")+vault.SanitizeLogText(paneErr.Error()))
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
		if tab.DialRes == res && tab.State == SessionConnected && tab.dialContext != nil {
			retry := tab.dialContext.Err() == nil
			tab.rememberPaneLayout()
			c.closeSessionResources(tab)
			tab.DialRes, tab.RootPane, tab.PTY, tab.Term = nil, nil, nil, nil
			tab.State = SessionDisconnected
			tab.ErrorMsg = trUI("SSH 连接已断开")
			if retry {
				c.scheduleReconnect(tab)
			}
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
		if manual {
			sample.RefreshSlowFields()
		}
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
				tab.history.add(snap, time.Now())
			}
			if manual {
				tab.RefreshingVitals = false
				switch {
				case snap.Unsupported:
					c.PushToast(ToastError, trUI("当前环境未提供性能数据"))
				case err != nil:
					c.PushToast(ToastError, trUI("刷新服务器信息失败"))
				default:
					c.PushToast(ToastSuccess, trUI("已更新服务器信息"))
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
			if (client != nil && !tab.ConnCfg.MonitorEnabled) || c.visibleMetrics.Load() != tab || (!c.CaptureMetrics && win != nil && (!win.IsVisible() || win.IsMinimized())) {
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

// Update just the connected row. Move it within its favorite/sort group,
// preserving the selected host and the row menu identities.
func (c *Controller) noteConnected(id string) {
	if id == "" {
		return
	}
	now := time.Now().UnixMilli()
	c.recentWrites.Add(1)
	go func() {
		defer c.recentWrites.Done()
		if err := c.Store.TouchConnectionAt(context.Background(), id, now); err != nil {
			c.PostUI(func() { c.PushToast(ToastError, trUI("最近连接时间保存失败")) })
		}
	}()
	at := slices.IndexFunc(c.Connections, func(v core.Connection) bool { return v.ID == id })
	if at < 0 {
		return
	}
	cn := c.Connections[at]
	cn.LastConnectedAt, cn.UpdatedAt = now, max(now, cn.UpdatedAt)
	first := at
	for first > 0 {
		prev := c.Connections[first-1]
		if prev.Favorite != cn.Favorite || prev.SortOrder != cn.SortOrder || prev.LastConnectedAt > now || prev.LastConnectedAt == now && prev.UpdatedAt >= cn.UpdatedAt {
			break
		}
		first--
	}
	copy(c.Connections[first+1:at+1], c.Connections[first:at])
	c.Connections[first] = cn
	if len(c.ConnMenus) > at {
		opened := c.ConnMenus[at]
		copy(c.ConnMenus[first+1:at+1], c.ConnMenus[first:at])
		c.ConnMenus[first] = opened
	}
	if c.SelectedConn == at {
		c.SelectedConn = first
	} else if c.SelectedConn >= first && c.SelectedConn < at {
		c.SelectedConn++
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
			return "", errors.New(trUI("用户取消了交互认证输入"))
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
		if tab.SFTPSvc == nil {
			c.startSessionSFTP(tab)
			return
		}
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

func normalizeCloseBehavior(mode string) string {
	switch mode {
	case CloseBehaviorAsk, CloseBehaviorTray, CloseBehaviorQuit:
		return mode
	default:
		return CloseBehaviorAsk
	}
}

func (c *Controller) effectiveCloseBehavior() string {
	return normalizeCloseBehavior(c.Prefs.CloseBehavior)
}

func (c *Controller) SetCloseBehavior(mode string) {
	mode = normalizeCloseBehavior(mode)
	if c.Prefs.CloseBehavior == mode && c.Prefs.MinimizeToTray == (mode != CloseBehaviorQuit) {
		return
	}
	c.Prefs.CloseBehavior = mode
	c.Prefs.MinimizeToTray = mode != CloseBehaviorQuit
	c.SavePrefsAsync()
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

func (c *Controller) OpenFileInEditor(tab *SessionTab, entry mewosftp.FileEntry, isRemote bool) {
	c.OpenFileInEditorAt(tab, entry, isRemote, 0, 0)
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
			if line > 0 && !ed.HasConflict {
				ed.ShowDiff = false
			}
			jumpEditorToLine(ed.EdState, line, col)
			c.showFileEditor(tab)
			return
		}
		if ed.Saving || ed.EditBuf.Modified() {
			c.showFileEditor(tab)
			c.PushToast(ToastInfo, trUI("请先保存或放弃当前文件的更改"))
			return
		}
	}
	tab.EditorLoading = true
	tid := c.PushToast(ToastLoading, trUI("正在读取 ")+c.displayFileLabel(tab, entry.Name))
	svc := tab.SFTPSvc
	go func() {
		var content, eol, permTxt string
		var rSnap mewosftp.RemoteTextSnapshot
		var lSnap mewosftp.LocalTextSnapshot
		var err error
		if isRemote {
			if svc == nil {
				err = errors.New(trUI("SFTP 通道未就绪"))
			} else {
				rSnap, err = svc.LoadRemoteTextFile(entry.FullPath)
				content, eol, permTxt = rSnap.Content, rSnap.LineEnding, fmt.Sprintf("%04o", rSnap.Mode.Perm())
			}
		} else {
			lSnap, err = mewosftp.LoadLocalTextFile(entry.FullPath)
			content, eol, permTxt = lSnap.Content, lSnap.LineEnding, trUI("本机")
		}

		c.PostTabUI(tab, func() {
			tab.EditorLoading = false
			if isRemote && tab.SFTPSvc != svc {
				c.DismissToast(tid)
				return
			}
			if err != nil {
				msg := c.displayFileLabel(tab, trUI(vault.SanitizeLogText(err.Error())))
				if isRemote && (errors.Is(err, mewosftp.ErrBinaryFile) || errors.Is(err, mewosftp.ErrFileTooLarge)) {
					msg = trUI("请下载后打开此文件")
				}
				c.FinishToast(tid, ToastError, trUI("打开失败：")+msg)
				return
			}
			if ed := tab.Editor; ed != nil && (ed.Saving || ed.EditBuf.Modified()) {
				c.FinishToast(tid, ToastInfo, trUI("请先保存或放弃当前文件的更改"))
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
		c.PushToast(ToastInfo, trUI("核对差异后点击「确认覆盖」"))
		return
	}
	ed.Saving, ed.SaveError = true, false
	ed.EdState.ReadOnly = true
	ed.DiffState.Editable, ed.DiffState.HunkActions = false, false
	tid := c.PushToast(ToastLoading, trUI("正在保存 ")+c.displayFileLabel(tab, ed.DisplayName))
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
				err = errors.New(trUI("SFTP 通道未就绪"))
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
				ed.StatusMsg = trUI("文件已被修改，请核对差异")
				c.FinishToast(tid, ToastError, ed.StatusMsg)
			case err != nil:
				ed.SaveError = true
				ed.StatusMsg = trUI("保存失败：") + c.displayFileLabel(tab, trUI(vault.SanitizeLogText(err.Error())))
				c.FinishToast(tid, ToastError, ed.StatusMsg)
			default:
				ed.RemoteSnap, ed.LocalSnap = rSnap, lSnap
				ed.OrigBuf.Reset(newText)
				if ed.EditBuf.Version() == version {
					ed.EditBuf.MarkSaved()
				}
				ed.HasConflict, ed.SaveError = false, false
				ed.StatusMsg = trUI("已保存 ") + time.Now().Format("15:04:05")
				c.FinishToast(tid, ToastSuccess, trUI("已保存 ")+c.displayFileLabel(tab, ed.DisplayName))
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
		c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已广播至 %d 个会话"), sent))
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
