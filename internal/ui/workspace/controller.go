package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mewossh/assets"
	"mewossh/internal/core"
	"mewossh/internal/monitor"
	mewosftp "mewossh/internal/sftp"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/storage"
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
	StopBgCh         chan struct{}
}

type PendingHostKeyDialog struct {
	Prompt     mewossh.HostKeyPrompt
	RiskAck    bool
	DecisionCh chan mewossh.HostKeyDecision
}

type PendingAuthDialog struct {
	HostLabel   string
	PromptLabel string
	Echo        bool
	ConnID      string
	InputValue  string
	SaveToVault bool
	ReplyCh     chan authReply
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
	Dark                  bool              `json:"dark"`
	ColorScheme           theme.ColorScheme `json:"color_scheme"`
	Font                  theme.FontChoice  `json:"font"`
	PrivacyMask           bool              `json:"privacy_mask"`
	TermDarkScheme        string            `json:"term_dark_scheme"`
	TermLightScheme       string            `json:"term_light_scheme"`
	TermFontSize          float32           `json:"term_font_size"`
	TermMinContrast       float32           `json:"term_min_contrast"`
	LocalDefaultDir       string            `json:"local_default_dir"`
	UIZoom                float32           `json:"ui_zoom"`
	ClipboardClearSec     int               `json:"clipboard_clear_sec"`
	MinimizeToTray        bool              `json:"minimize_to_tray"`
	ConfirmMultilinePaste bool              `json:"confirm_multiline_paste"`
	RestoreWorkspace      bool              `json:"restore_workspace"`
}

type Controller struct {
	Win         *mygo.Window
	postUITest  func(func()) // serial frame dispatcher for a windowless UI tester
	Tray        *mygo.Tray
	Quitting    bool
	DataDir     string
	Store       *storage.Store
	Vault       *vault.EnvelopeVault
	VaultCfg    vault.Meta
	Verifier    *mewossh.HostKeyVerifier
	Tunnels     *tunnel.Manager
	DetachedMap map[string]*mygo.Window

	// UI Navigation, Motion & Feedback State
	Prefs               AppPreferences
	PrivacyMask         bool
	ShowWing            bool
	ActiveTabIdx        int // 0: 工作台 (Hub), 1..N: Sessions[idx-1]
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
	Folders      []core.Folder
	Connections  []core.Connection
	ConnMenus    []bool
	SelectedConn int
	SSHKeys      []core.SSHKeyRecord
	SSHKeyGroups []core.SSHKeyGroup
	KeyGroupView string
	KeyGroupEdit keyGroupDraft
	KeyGroupMove keyGroupMove
	KeyRefCounts map[string][]string
	SelectedKey  int
	KeysSubTab   int
	KnownHosts   []core.KnownHostRecord
	ForwardRules []core.PortForwardRule
	Proxies      []core.ProxyConfig
	TunnelsSub   int // 0: 转发规则, 1: 出站代理
	Sessions     []*SessionTab

	// Transfers Queue & Active Cancel/Pause Handles
	TransfersMu          sync.Mutex
	Transfers            []core.TransferItem
	transferCtrl         map[string]*transferControl
	transferProgressDraw time.Time // guarded by TransfersMu

	// Interactive Inputs & Command History
	SearchQuery    string
	SettingsOpen   bool
	SettingsPage   int
	SettingsQuery  string
	prefsWrites    chan AppPreferences
	prefsDone      chan struct{}
	CommandInput   string
	CommandHistory []string
	CommandHistIdx int
	ActionBanner   string
	TermFindOpen   bool
	TermFindQuery  string
	TermFindStatus terminal.SearchStatus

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
		DataDir: dataDir,
		Store:   st,
		Vault:   vault.New(),
		Tunnels: tunnel.NewManager(),
		Prefs: AppPreferences{
			Dark:                  true,
			Font:                  theme.FontHarmony,
			TermDarkScheme:        "workspace",
			TermLightScheme:       "workspace",
			TermFontSize:          12.5,
			TermMinContrast:       4.8,
			LocalDefaultDir:       defaultLocalDir,
			UIZoom:                1.0,
			ClipboardClearSec:     30,
			MinimizeToTray:        true,
			ConfirmMultilinePaste: true,
			RestoreWorkspace:      true,
		},
		ShowWing:          true,
		ActiveTabIdx:      0,
		HomeFilter:        "全部主机",
		StageMode:         1,
		DualPaneSFTP:      true,
		RightSplitWidth:   476,
		BottomDockHeight:  248,
		CollapsedFolders:  make(map[string]bool),
		ConnectingTunnels: make(map[string]bool),
		DetachedMap:       make(map[string]*mygo.Window),
		KeyRefCounts:      make(map[string][]string),
		transferCtrl:      make(map[string]*transferControl),
		CommandHistIdx:    -1,
		KeyModal:          KeyModalState{Name: "mewossh-ed25519"},
		KeyGroupView:      allKeyGroups,
		standaloneConns:   make(map[string]*mewossh.DialResult),
		closed:            make(chan struct{}),
		prefsWrites:       make(chan AppPreferences, 1),
		prefsDone:         make(chan struct{}),
	}

	_, _ = st.GetPreference(ctx, "ui_prefs", &c.Prefs)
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
	c.PrivacyMask = c.Prefs.PrivacyMask
	if c.Prefs.TermFontSize < 10 {
		c.Prefs.TermFontSize = 12.5
	}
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

	c.Verifier = mewossh.NewHostKeyVerifier(st, c.promptHostKeyFromWorker)
	c.ReloadAllFromDB(ctx)
	go c.runVaultIdleWatchdog()
	go c.writePreferences()

	return c, nil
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
	if next > c.ActiveTabIdx {
		c.TabSlideDir = 1
	} else {
		c.TabSlideDir = -1
	}
	c.ActiveTabIdx = next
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
	c.KeyDropStatus = "正在校验并导入密钥..."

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

func (c *Controller) SaveWorkspaceSnapshotSync() {
	snap := core.WorkspaceSnapshot{
		ActiveTabIdx:  c.ActiveTabIdx,
		ShowWing:      c.ShowWing,
		StageMode:     c.StageMode,
		SftpRightSide: c.SftpRightSide,
	}
	for _, s := range c.Sessions {
		panes := 1
		if s.RootPane != nil {
			panes = max(1, s.RootPane.LeafCount())
		}
		snap.Tabs = append(snap.Tabs, core.SnapshotTab{
			IsLocal:      s.IsLocal,
			ConnectionID: s.ConnCfg.ID,
			LocalCWD:     s.LocalCWD,
			RemoteCWD:    s.RemoteCWD,
			PaneCount:    panes,
		})
	}
	_ = c.Store.SaveWorkspaceSnapshot(context.Background(), snap)
}

func (c *Controller) RestoreLastWorkspace() bool {
	if !c.Prefs.RestoreWorkspace {
		return false
	}
	snap, ok, err := c.Store.LoadWorkspaceSnapshot(context.Background())
	if err != nil || !ok || len(snap.Tabs) == 0 {
		return false
	}
	c.ShowWing = snap.ShowWing
	c.StageMode = snap.StageMode
	c.SftpRightSide = snap.SftpRightSide
	restored := 0
	for _, st := range snap.Tabs {
		if st.IsLocal {
			c.OpenLocalShellTabInDir(st.LocalCWD)
			restored++
			continue
		}
		if st.ConnectionID != "" && !c.Vault.IsLocked() {
			for _, cn := range c.Connections {
				if cn.ID == st.ConnectionID {
					if st.RemoteCWD != "" {
						cn.InitialDir = st.RemoteCWD
					}
					c.ConnectSSH(cn)
					restored++
					break
				}
			}
		}
	}
	if snap.ActiveTabIdx >= 0 && snap.ActiveTabIdx <= len(c.Sessions) {
		c.ActiveTabIdx = snap.ActiveTabIdx
	}
	return restored > 0
}

func (c *Controller) Close() {
	select {
	case <-c.closed:
		return
	default:
		close(c.closed)
	}
	close(c.prefsWrites)
	<-c.prefsDone
	c.SaveWorkspaceSnapshotSync()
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
	_ = c.Store.Close()
}

func (c *Controller) ReloadAllFromDB(ctx context.Context) {
	flds, _ := c.Store.ListFolders(ctx)
	conns, _ := c.Store.ListConnections(ctx)
	keys, _ := c.Store.ListSSHKeys(ctx)
	keyGroups, _ := c.Store.ListSSHKeyGroups(ctx)
	khs, _ := c.Store.ListKnownHosts(ctx)
	fwds, _ := c.Store.ListPortForwards(ctx)
	prxs, _ := c.Store.ListProxies(ctx)

	refs := make(map[string][]string, len(keys))
	for _, conn := range conns {
		if conn.KeyID != "" {
			refs[conn.KeyID] = append(refs[conn.KeyID], conn.Name)
		}
	}

	c.Folders = flds
	c.Connections = conns
	c.ConnMenus = make([]bool, len(conns))
	c.SSHKeys = keys
	c.SSHKeyGroups = keyGroups
	c.KeyRefCounts = refs
	c.KnownHosts = khs
	c.ForwardRules = fwds
	c.Proxies = prxs
	c.RefreshTrayMenu()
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
}

func (c *Controller) writePreferences() {
	defer close(c.prefsDone)
	for snap := range c.prefsWrites {
		if err := c.Store.SetPreference(context.Background(), "ui_prefs", snap); err != nil {
			c.PostUI(func() { c.PushToast(ToastError, "保存设置失败："+vault.SanitizeLogText(err.Error())) })
		}
	}
}

func (c *Controller) BackgroundColor() string {
	bg := theme.WorkspacePalette(c.Prefs.Dark, c.Prefs.ColorScheme).Chassis
	return fmt.Sprintf("#%02x%02x%02x", bg.R, bg.G, bg.B)
}

func (c *Controller) SetAppearance(dark, privacy bool) {
	c.Prefs.Dark = dark
	c.Prefs.PrivacyMask = privacy
	c.PrivacyMask = privacy
	c.updateWindowAppearance()
	c.RefreshTrayMenu()
	for _, tab := range c.Sessions {
		if dw := tab.DetachedWin; dw != nil && !dw.IsDestroyed() {
			dw.SetTitle("MewoSSH · " + c.displaySessionName(tab))
		}
	}
	c.SavePrefsAsync()
}

func (c *Controller) updateWindowAppearance() {
	bg := c.BackgroundColor()
	if c.Win != nil {
		_ = c.Win.SetBackgroundColor(bg)
	}
	for _, dw := range c.DetachedMap {
		if dw != nil && !dw.IsDestroyed() {
			_ = dw.SetBackgroundColor(bg)
			dw.Update(func() {})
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
	build := func(name, defaultName string, dark bool) *terminal.Theme {
		p := theme.WorkspacePalette(dark, c.Prefs.ColorScheme)
		var th *terminal.Theme
		if name != "workspace" {
			th, _ = terminal.GhosttyTheme(name)
		}
		follow := th == nil
		if follow {
			th, _ = terminal.GhosttyTheme(defaultName)
			if th == nil {
				th = terminal.LightTheme()
				if dark {
					th = terminal.DarkTheme()
				}
			}
		}
		cp := *th
		if follow {
			cp.Background, cp.Foreground = p.Island, p.TextPrimary
			cp.Cursor = p.Accent
		} else {
			cp.Cursor = cp.Foreground
		}
		cp.CursorText = cp.Background
		return &cp
	}
	return build(c.Prefs.TermLightScheme, "Catppuccin Latte", false),
		build(c.Prefs.TermDarkScheme, "Catppuccin Mocha", true)
}

func (c *Controller) terminalFont() terminal.Font {
	return terminal.Font{Family: c.Prefs.Font.CodeFamily(), Size: c.Prefs.TermFontSize, CellWidth: 0.58, LineHeight: 1.35, Features: []string{"tnum"}}
}

func (c *Controller) editorFont() ui.Font {
	return ui.Font{Family: c.Prefs.Font.CodeFamily(), Size: c.Prefs.TermFontSize, LineHeight: 1.45}
}

func (c *Controller) ApplyTerminalPreferences() {
	lightTh, darkTh := c.buildTerminalThemes()
	f := c.terminalFont()
	for _, s := range c.Sessions {
		for _, lf := range s.RootPane.AllLeaves() {
			if lf.Term == nil {
				continue
			}
			lf.Term.SetTheme(lightTh, darkTh)
			lf.Term.SetFont(f)
			lf.Term.SetMinimumContrast(c.Prefs.TermMinContrast)
		}
		if ed := s.Editor; ed != nil {
			font := c.editorFont()
			if ed.EdState != nil {
				ed.EdState.Font = font
			}
			if ed.DiffState != nil {
				ed.DiffState.Font = font
			}
		}
	}
	c.updateWindowAppearance()
	c.SavePrefsAsync()
}

func (c *Controller) ActiveSession() *SessionTab {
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
	localDir := dir
	if localDir == "" {
		localDir = c.Prefs.LocalDefaultDir
	}
	if localDir == "" {
		localDir, _ = os.UserHomeDir()
	}
	if st, err := os.Stat(localDir); err != nil || !st.IsDir() {
		localDir, _ = os.UserHomeDir()
	}

	tab := &SessionTab{
		ID:          storage.NewID("local"),
		Title:       "本机终端",
		IsLocal:     true,
		State:       SessionConnected,
		RTTText:     "local",
		InBroadcast: false,
		LocalCWD:    localDir,
		RemoteCWD:   localDir,
		StopBgCh:    make(chan struct{}),
	}

	paneID := storage.NewID("pane")
	t, err := terminal.New(c.buildTerminalOptions(tab, nil, localDir))
	if err != nil {
		c.PushToast(ToastError, "启动本机终端失败: "+err.Error())
		return
	}
	tab.Term = t
	tab.RootPane = NewLeafPane(paneID, t, nil)
	tab.ActivePaneID = paneID

	c.Sessions = append(c.Sessions, tab)
	c.SwitchActiveTab(len(c.Sessions))
	c.StageMode = 1
	c.RefreshTrayMenu()
	c.readSFTPDirectory(tab, localDir, false, false)
	c.startSessionMetrics(tab, nil)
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
		}
		return
	}

	if tab.DialRes != nil && tab.DialRes.Client != nil {
		targetID := activeLeaf.ID
		tid := c.PushToast(ToastLoading, "正在分配分屏终端...")
		go func() {
			pty2, err := mewossh.OpenPTYSession(tab.DialRes.Client, 90, 28, tab.RemoteCWD)
			if err != nil {
				c.PostUI(func() { c.FinishToast(tid, ToastError, "开启分屏失败: "+err.Error()) })
				return
			}
			t2, err := terminal.New(c.buildTerminalOptions(tab, pty2, ""))
			if err != nil {
				_ = pty2.Close()
				c.PostUI(func() { c.DismissToast(tid) })
				return
			}
			c.PostUI(func() {
				c.DismissToast(tid)
				leaf := NewLeafPane(newPaneID, t2, pty2)
				if tab.RootPane != nil && tab.RootPane.SplitLeaf(targetID, axis, leaf) {
					tab.ActivePaneID = newPaneID
					tab.ZoomedPaneID = ""
					tab.Term = t2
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
	unsaved := s.Editor != nil && s.Editor.EditBuf != nil && s.Editor.EditBuf.Modified()
	runningXfer := c.HasRunningTransfersForSession(s.ID)
	if !unsaved && runningXfer == 0 {
		c.CloseTabForce(tabIdx)
		return
	}

	var reasons []string
	if runningXfer > 0 {
		reasons = append(reasons, fmt.Sprintf("%d 项进行中的传输", runningXfer))
	}
	if unsaved {
		reasons = append(reasons, fmt.Sprintf("未保存文件 (%s)", s.Editor.DisplayName))
	}
	tabID := s.ID
	c.PendingCloseGuard = &PendingCloseGuardDialog{
		Title:        "确认关闭会话 · " + s.Title,
		Message:      "当前存在 " + strings.Join(reasons, " 与 ") + "，关闭后未完成内容将丢失。",
		ConfirmLabel: "强制关闭",
		OnConfirm: func() {
			for i, item := range c.Sessions {
				if item.ID == tabID {
					c.CloseTabForce(i + 1)
					break
				}
			}
		},
	}
}

func (c *Controller) CloseTabForce(tabIdx int) {
	if tabIdx <= 0 || tabIdx > len(c.Sessions) {
		return
	}
	s := c.Sessions[tabIdx-1]
	if dw, ok := c.DetachedMap[s.ID]; ok {
		delete(c.DetachedMap, s.ID)
		if dw != nil && !dw.IsDestroyed() {
			dw.Destroy()
		}
	}
	c.closeSessionResources(s)
	c.Sessions = append(c.Sessions[:tabIdx-1], c.Sessions[tabIdx:]...)
	if c.ActiveTabIdx >= len(c.Sessions)+1 {
		c.ActiveTabIdx = len(c.Sessions)
	}
	c.PushToast(ToastInfo, "已断开并关闭会话："+s.Title)
	c.RefreshTrayMenu()
}

func (c *Controller) closeSessionResources(s *SessionTab) {
	if s == nil {
		return
	}
	if s.CancelDial != nil {
		s.CancelDial()
	}
	select {
	case <-s.StopBgCh:
	default:
		close(s.StopBgCh)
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
		c.PushToast(ToastSuccess, "已克隆主机："+saved.Name)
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
	c.Vault.TouchActivity()
	if c.Vault.IsLocked() {
		c.SwitchActiveTab(0)
		c.SwitchHubSection(1)
		c.VaultErrorMsg = "请先解锁凭据保险箱"
		c.PushToast(ToastError, "请先解锁凭据保险箱")
		return
	}

	if conn.ID != "" {
		for i, existing := range c.Sessions {
			if !existing.IsLocal && existing.ConnCfg.ID == conn.ID && (existing.State == SessionConnected || existing.State == SessionConnecting) {
				if dw := existing.DetachedWin; dw != nil && !dw.IsDestroyed() {
					dw.Show()
					dw.Focus()
					return
				}
				c.SwitchActiveTab(i + 1)
				return
			}
		}
	}

	dialCtx, cancel := context.WithCancel(context.Background())
	localDir := c.Prefs.LocalDefaultDir
	if localDir == "" {
		localDir, _ = os.UserHomeDir()
	}

	tab := &SessionTab{
		ID:              storage.NewID("sess"),
		Title:           conn.Name,
		IsLocal:         false,
		ConnCfg:         conn,
		State:           SessionConnecting,
		ConnectProgress: 0.25,
		StepText:        fmt.Sprintf("正在连接 %s:%d ...", conn.Host, max(conn.Port, 22)),
		CancelDial:      cancel,
		LocalCWD:        localDir,
		RemoteCWD:       conn.InitialDir,
		InBroadcast:     true,
		StopBgCh:        make(chan struct{}),
	}

	c.Sessions = append(c.Sessions, tab)
	c.SwitchActiveTab(len(c.Sessions))
	c.RefreshTrayMenu()
	c.readSFTPDirectory(tab, localDir, false, false)

	go c.runSSHSessionWorker(dialCtx, tab)
}

func (c *Controller) ReconnectSessionInPlace(tab *SessionTab) {
	if tab == nil || tab.IsLocal {
		return
	}
	c.closeSessionResources(tab)
	dialCtx, cancel := context.WithCancel(context.Background())
	tab.CancelDial = cancel
	tab.StopBgCh = make(chan struct{})
	tab.State = SessionConnecting
	tab.ConnectProgress = 0.25
	tab.ErrorMsg = ""
	tab.StepText = fmt.Sprintf("正在重连 %s:%d ...", tab.ConnCfg.Host, max(tab.ConnCfg.Port, 22))
	go c.runSSHSessionWorker(dialCtx, tab)
}

func (c *Controller) runSSHSessionWorker(ctx context.Context, tab *SessionTab) {
	chain, err := c.resolveHopChain(ctx, tab.ConnCfg)
	if err != nil {
		c.PostUI(func() {
			tab.State = SessionDisconnected
			tab.ErrorMsg = err.Error()
			c.PushToast(ToastError, "连接失败："+err.Error())
		})
		return
	}

	if len(chain) > 1 {
		c.PostUI(func() {
			tab.ConnectProgress = 0.45
			tab.StepText = fmt.Sprintf("正在穿透 %d 级跳板 (%s → %s)...", len(chain)-1, chain[0].Conn.Name, tab.ConnCfg.Name)
		})
	}

	res, err := mewossh.DialChain(ctx, chain, c.Verifier, func(hostLabel, question string, echo bool) (string, error) {
		return c.promptInteractiveAuthFromWorker(ctx, tab.ConnCfg.ID, hostLabel, question, echo)
	})
	if err != nil {
		c.PostUI(func() {
			tab.State = SessionDisconnected
			tab.ErrorMsg = vault.SanitizeLogText(err.Error())
			if !errors.Is(err, context.Canceled) {
				c.PushToast(ToastError, "握手失败："+tab.Title)
			} else {
				c.PushToast(ToastInfo, "已取消连接："+tab.Title)
			}
		})
		return
	}

	c.PostUI(func() {
		tab.ConnectProgress = 0.82
		tab.StepText = "认证通过，正在初始化终端与 SFTP 通道..."
	})

	ptyConn, err := mewossh.OpenPTYSession(res.Client, 110, 32, tab.ConnCfg.InitialDir)
	if err != nil {
		_ = res.CloseAll()
		c.PostUI(func() {
			tab.State = SessionDisconnected
			tab.ErrorMsg = "分配远端 PTY 失败: " + err.Error()
			c.PushToast(ToastError, tab.ErrorMsg)
		})
		return
	}

	paneID := storage.NewID("pane")
	termInst, err := terminal.New(c.buildTerminalOptions(tab, ptyConn, ""))
	if err != nil {
		_ = ptyConn.Close()
		_ = res.CloseAll()
		c.PostUI(func() {
			tab.State = SessionDisconnected
			tab.ErrorMsg = "初始化终端失败: " + err.Error()
		})
		return
	}

	sftpSvc, sftpErr := mewosftp.NewService(res.Client)
	remoteCWD := tab.RemoteCWD
	if remoteCWD == "" {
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

	if tab.ConnCfg.ID != "" {
		_ = c.Store.TouchConnectionConnected(context.Background(), tab.ConnCfg.ID)
	}

	go func() {
		_ = res.Client.Wait()
		c.Tunnels.StopClient(res.Client)
		c.PostUI(func() {
			if tab.DialRes == res && tab.State == SessionConnected {
				tab.State = SessionDisconnected
				tab.ErrorMsg = "SSH 连接已断开"
			}
			c.RefreshTrayMenu()
		})
	}()
	c.PostUI(func() {
		tab.ConnectProgress = 1.0
		tab.DialRes = res
		tab.PTY = ptyConn
		tab.Term = termInst
		tab.RootPane = NewLeafPane(paneID, termInst, ptyConn)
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
		c.ReloadAllFromDB(context.Background())
		c.PushToast(ToastSuccess, fmt.Sprintf("已连接 %s (%s)", tab.Title, tab.RTTText))
		c.startSessionMetrics(tab, res.Client)
		for _, rule := range c.ForwardRules {
			if rule.ConnectionID == tab.ConnCfg.ID && rule.AutoStart {
				c.startTunnelRule(rule)
			}
		}
	})

	go c.runSessionOSCSyncLoop(tab)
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

func (c *Controller) runSessionOSCSyncLoop(tab *SessionTab) {
	oscTicker := time.NewTicker(450 * time.Millisecond)
	defer oscTicker.Stop()

	lastOSC := ""
	for {
		select {
		case <-c.closed:
			return
		case <-tab.StopBgCh:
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

func (c *Controller) resolveHopChain(ctx context.Context, target core.Connection) ([]mewossh.ResolvedHop, error) {
	return c.resolveHopChainFrom(ctx, target, c.Connections, c.SSHKeys, c.Proxies)
}

func (c *Controller) resolveHopChainFrom(ctx context.Context, target core.Connection, connections []core.Connection, keys []core.SSHKeyRecord, proxies []core.ProxyConfig) ([]mewossh.ResolvedHop, error) {
	var hops []core.Connection
	visited := make(map[string]bool)

	var expand func(conn core.Connection) error
	expand = func(conn core.Connection) error {
		key := conn.ID
		if key == "" {
			key = conn.Name + "@" + conn.Host
		}
		if visited[key] {
			return errors.New("检测到循环 ProxyJump 跳板配置")
		}
		visited[key] = true

		for _, jRef := range conn.JumpChain {
			jRef = strings.TrimSpace(jRef)
			if jRef == "" {
				continue
			}
			var found *core.Connection
			for i := range connections {
				cand := &connections[i]
				if cand.ID == jRef || strings.EqualFold(cand.Name, jRef) || cand.Host == jRef {
					found = cand
					break
				}
			}
			if found != nil {
				if err := expand(*found); err != nil {
					return err
				}
			} else if qc, err := core.ParseQuickConnect(jRef); err == nil {
				hops = append(hops, qc)
			}
		}
		hops = append(hops, conn)
		return nil
	}

	if err := expand(target); err != nil {
		return nil, err
	}

	resolved := make([]mewossh.ResolvedHop, 0, len(hops))
	for _, h := range hops {
		rh := mewossh.ResolvedHop{Conn: h}
		if h.CredentialSecretID != "" {
			if pw, err := c.Store.GetSecret(ctx, c.Vault, h.CredentialSecretID, core.SecretPassword); err == nil {
				rh.Password = string(pw)
			}
		}
		if h.KeyID != "" {
			for _, k := range keys {
				if k.ID == h.KeyID {
					if pemBytes, err := c.Store.GetSecret(ctx, c.Vault, k.PrivateKeySecretID, core.SecretPrivateKey); err == nil {
						rh.PrivateKey = pemBytes
					}
					if k.PassphraseSecretID != "" {
						if pp, err := c.Store.GetSecret(ctx, c.Vault, k.PassphraseSecretID, core.SecretKeyPassphrase); err == nil {
							rh.Passphrase = pp
						}
					}
					break
				}
			}
		}
		if h.TOTPSecretID != "" {
			if seed, err := c.Store.GetSecret(ctx, c.Vault, h.TOTPSecretID, core.SecretTOTPSeed); err == nil {
				rh.TOTPSeed = string(seed)
			}
		}
		if h.ProxyID != "" {
			for i := range proxies {
				if proxies[i].ID == h.ProxyID {
					prx := proxies[i]
					rh.Proxy = &prx
					if prx.PasswordSecretID != "" {
						if pp, err := c.Store.GetSecret(ctx, c.Vault, prx.PasswordSecretID, core.SecretProxyPassword); err == nil {
							rh.ProxyPass = string(pp)
						}
					}
					break
				}
			}
		}
		resolved = append(resolved, rh)
	}
	return resolved, nil
}

func (c *Controller) promptHostKeyFromWorker(ctx context.Context, prompt mewossh.HostKeyPrompt) (mewossh.HostKeyDecision, error) {
	ch := make(chan mewossh.HostKeyDecision, 1)
	c.PostUI(func() {
		c.PendingHostKey = &PendingHostKeyDialog{
			Prompt:     prompt,
			DecisionCh: ch,
		}
	})
	select {
	case <-ctx.Done():
		c.PostUI(func() { c.PendingHostKey = nil })
		return mewossh.HostKeyReject, ctx.Err()
	case dec := <-ch:
		return dec, nil
	}
}

func (c *Controller) promptInteractiveAuthFromWorker(ctx context.Context, connID, hostLabel, question string, echo bool) (string, error) {
	ch := make(chan authReply, 1)
	c.PostUI(func() {
		c.PendingAuth = &PendingAuthDialog{
			HostLabel:   hostLabel,
			PromptLabel: question,
			Echo:        echo,
			ConnID:      connID,
			SaveToVault: connID != "",
			ReplyCh:     ch,
		}
	})
	select {
	case <-ctx.Done():
		c.PostUI(func() { c.PendingAuth = nil })
		return "", ctx.Err()
	case rep := <-ch:
		if !rep.ok {
			return "", errors.New("用户取消了交互认证输入")
		}
		return rep.value, nil
	}
}

func (c *Controller) promptConflictFromWorker(ctx context.Context, tab *SessionTab, prompt mewosftp.ConflictPrompt) (mewosftp.ConflictAction, bool, error) {
	ch := make(chan conflictReply, 1)
	c.PostTabUI(tab, func() {
		c.PendingConflict = &PendingConflictDialog{
			Tab:     tab,
			Prompt:  prompt,
			ReplyCh: ch,
		}
	})
	select {
	case <-ctx.Done():
		c.PostTabUI(tab, func() {
			if c.PendingConflict != nil && c.PendingConflict.ReplyCh == ch {
				c.PendingConflict = nil
			}
		})
		return mewosftp.ConflictAbort, false, ctx.Err()
	case rep := <-ch:
		return rep.action, rep.applyAll, nil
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

func (c *Controller) StartUploadFileToTab(tab *SessionTab, localPath, targetDir string, allowTmpFallback bool, onDone func(remotePath string, usedFallback bool)) {
	if tab == nil || tab.IsLocal || tab.SFTPSvc == nil {
		return
	}
	remotePath := path.Join(targetDir, filepath.Base(localPath))
	xferID := storage.NewID("xf")
	var total int64
	var localMod time.Time
	if st, err := os.Stat(localPath); err == nil {
		total = st.Size()
		localMod = st.ModTime()
	}

	ctx, ctrl := c.registerTransferItem(tab, core.TransferItem{
		ID:         xferID,
		SessionID:  tab.ID,
		HostName:   tab.Title,
		Direction:  "upload",
		LocalPath:  localPath,
		RemotePath: remotePath,
		TotalBytes: total,
		TotalFiles: 1,
		Status:     core.TransferRunning,
	})

	go c.execSingleUpload(ctx, ctrl, tab, xferID, localPath, remotePath, total, localMod, false, allowTmpFallback, onDone)
}

func (c *Controller) execSingleUpload(ctx context.Context, ctrl *transferControl, tab *SessionTab, xferID, localPath, remotePath string, total int64, localMod time.Time, forceResume, allowTmpFallback bool, onDone func(string, bool)) {
	resume := forceResume
	if rst, err := tab.SFTPSvc.StatRemote(remotePath); err == nil {
		if rst.IsDir() {
			c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, "目标已是文件夹", false)
			return
		}
		act, _, cErr := c.promptConflictFromWorker(ctx, tab, mewosftp.ConflictPrompt{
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
	resume := forceResume
	if lst, err := os.Stat(saveDest); err == nil {
		if lst.IsDir() {
			c.updateTransferFull(xferID, 0, total, 0, 1, 0, "", core.TransferFailed, "目标已是文件夹", false)
			return
		}
		act, _, cErr := c.promptConflictFromWorker(ctx, tab, mewosftp.ConflictPrompt{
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
				prog, err := tab.SFTPSvc.UploadTree(ctx, target.LocalPath, target.RemotePath, mewosftp.TransferOptions{Resume: true, KeepPartOnCancel: true}, c.sftpConflictPrompt(tab), func(tp mewosftp.TreeProgress) {
					c.updateTransferFull(id, tp.DoneBytes, tp.TotalBytes, tp.DoneFiles, tp.TotalFiles, 0, tp.CurrentFile, core.TransferRunning, "", true)
				})
				if c.finishRetriedTree(id, newCtrl, prog, err) {
					c.NavigateRemoteDir(tab, tab.RemoteCWD)
				}
			}()
		} else {
			go func() {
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
	c.Vault.TouchActivity()
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return
	}
	if len(c.CommandHistory) == 0 || c.CommandHistory[len(c.CommandHistory)-1] != cmd {
		c.CommandHistory = append(c.CommandHistory, cmd)
		if len(c.CommandHistory) > 100 {
			c.CommandHistory = c.CommandHistory[len(c.CommandHistory)-100:]
		}
	}
	c.CommandHistIdx = -1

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
	if cur := c.ActiveSession(); cur != nil && cur.State == SessionConnected {
		if t := cur.PrimaryTerminal(); t != nil {
			t.Send(payload)
		}
	}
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
