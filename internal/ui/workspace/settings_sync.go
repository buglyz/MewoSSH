package workspace

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// SyncBackendChoice identifies the backend selected in settings.
type SyncBackendChoice string

const (
	SyncBackendOff       SyncBackendChoice = "off"
	SyncBackendMewoCloud SyncBackendChoice = "mewocloud"
	SyncBackendS3        SyncBackendChoice = "s3"
	SyncBackendWebDAV    SyncBackendChoice = "webdav"
)

const (
	defaultSyncServerURL = "https://ssh.mewoo.us"
	syncVaultBadge       = "已存入保险箱"
)

// SyncDeviceView describes an authorized device. LastSeen is display text.
type SyncDeviceView struct {
	ID, Name, OS, LastSeen string
	Current                bool
}

// SyncSnapshotView describes an encrypted snapshot. CreatedAt is display text.
type SyncSnapshotView struct {
	ID, Label     string
	ServerRev     int64
	EntityCount   int
	SizeText      string
	CreatedAt     string
	CloudMirrorID string // a local copy of this cloud snapshot, when available
}

// SyncSettingsState holds sync status, inventory and write-only credential drafts.
type SyncSettingsState struct {
	Backend         SyncBackendChoice
	AutoSync        bool
	SyncIntervalSec int

	AuthModal               AuthModalState
	SignedIn                bool
	UserEmail               string
	DeviceName              string
	Devices                 []SyncDeviceView
	Snapshots               []SyncSnapshotView
	LocalSnapshots          []SyncSnapshotView
	LocalSnapshotReady      bool
	SnapshotPage            int
	BusyAuth                bool
	BrowserLoginUnavailable bool

	// Retained for the previous native smoke scene and auto-sync gate.
	AuthModeIdx          int
	GeneratedRecoveryKey string
	EnvelopeInitialized  bool
	SyncUnlocked         bool
	BusyUnlock           bool

	S3Endpoint    string
	S3Region      string
	S3Bucket      string
	S3Prefix      string
	S3AccessKey   string
	S3SecretInput string
	S3HasSecret   bool
	S3PathStyle   bool

	WebDAVURL        string
	WebDAVUser       string
	WebDAVPassInput  string
	WebDAVHasPass    bool
	WebDAVConfigured bool

	Syncing             bool
	CheckingStatus      bool
	ServerRev           int64
	RemoteServerRev     int64
	RemoteUpdatedAtText string
	HasRemoteUpdate     bool
	RemoteStatusKnown   bool
	SnapshotNotice      string
	LastSyncText        string
	LastSyncRecord      LastSyncRecord
	PendingChanges      int
	ConflictCount       int
	StatusText          string // Display-safe feedback; keep credentials out of errors.
	StatusIsError       bool
	Associated          bool // a remote still owns the persisted cursor and key

	secretEdit  uint64
	needsDetach bool
}

// SyncSettingsCallbacks receive intents on the UI thread.
type SyncSettingsCallbacks struct {
	PrivacyMask      bool
	OnChangeBackend  func(SyncBackendChoice)
	OnOpenAuth       func(register bool)
	OnLogout         func()
	OnOpenWebConsole func()
	OnOpenProPlan    func()
	CurrentPlan      string

	// An empty replacement secret/password keeps the vault entry when present.
	OnSaveS3Config     func(endpoint, region, bucket, prefix, accessKey, secretKey string, pathStyle bool)
	OnSaveWebDAVConfig func(endpoint, user, password string)
	OnSyncNow          func()
	OnRestoreSnapshot  func(snapshotID string) // Request restore; confirm before applying it.
	OnRevokeDevice     func(deviceID string)
	OnOpenConflicts    func()
	OnToggleAutoSync   func(bool)
	OnDetach           func()
}

func (st *SyncSettingsState) controlsBusy() bool {
	return st.BusyAuth || st.BusyUnlock || st.Syncing || st.CheckingStatus
}

func (st *SyncSettingsState) secretKey(field string) string {
	return fmt.Sprintf("sync-%s-%d", field, st.secretEdit)
}

func (st *SyncSettingsState) takeSecret(draft *string) string {
	value := *draft
	*draft = ""
	// Recreate the editor on the next frame, including its undo history.
	st.secretEdit++
	return value
}

func (st *SyncSettingsState) clearSyncDrafts() {
	st.takeSecret(&st.S3SecretInput)
	st.WebDAVPassInput = ""
}

// RenderSyncSettingsPage builds the cloud, device and snapshot sections.
func RenderSyncSettingsPage(u *ui.Context, p theme.Palette, st *SyncSettingsState, cb SyncSettingsCallbacks) {
	if st != nil {
		renderSyncSettingsSections(u, flatSettingsPalette(p), st, cb, allSettingsSections)
	}
}

func availableSyncSettingsSections(st *SyncSettingsState) settingsSections {
	sections := settingsSections(0b0011) // local backups and cloud provider
	if st.Backend == SyncBackendMewoCloud && st.SignedIn {
		sections |= 0b1100
	} else if len(st.LocalSnapshots) > 0 || (st.Backend == SyncBackendS3 || st.Backend == SyncBackendWebDAV) && st.EnvelopeInitialized {
		sections |= 0b1000
	}
	return sections
}

func renderSyncSettingsSections(u *ui.Context, sp settingsPalette, st *SyncSettingsState, cb SyncSettingsCallbacks, sections settingsSections) {
	sections &= availableSyncSettingsSections(st)
	choices := [...]SyncBackendChoice{SyncBackendOff, SyncBackendMewoCloud, SyncBackendS3, SyncBackendWebDAV}
	active := max(0, slices.Index(choices[:], st.Backend))
	backend := choices[active]
	busy := st.controlsBusy()
	configured := backend == SyncBackendMewoCloud && st.SignedIn ||
		backend == SyncBackendS3 && st.S3HasSecret ||
		backend == SyncBackendWebDAV && st.WebDAVConfigured
	if sections.has(1) {
		renderSettingsSection(u, sp, theme.IconRefresh, trUI("云端同步"), func() {
			label, ink := trUI("未连接"), sp.TextMuted
			switch {
			case st.Syncing:
				label, ink = trUI("正在同步…"), sp.Accent
			case st.ConflictCount > 0:
				label, ink = fmt.Sprintf(trUI("待合并 %d 项差异"), st.ConflictCount), sp.Warning
			case st.HasRemoteUpdate:
				label, ink = fmt.Sprintf(trUI("云端新版本 #%d"), st.RemoteServerRev), sp.Warning
			case st.PendingChanges > 0 && configured:
				label, ink = fmt.Sprintf(trUI("本地有 %d 项变更"), st.PendingChanges), sp.Accent
			case configured && st.RemoteStatusKnown && st.RemoteServerRev == st.ServerRev:
				label, ink = fmt.Sprintf(trUI("版本 #%d · 已是最新"), st.ServerRev), sp.Success
			case st.CheckingStatus:
				label, ink = trUI("正在核对版本…"), sp.Accent
			case configured:
				label = trUI("待核对版本")
			}
			renderSettingsPill(u, sp, label, ink)
		}, func() {
			renderSettingsRow(u, sp, trUI("同步引擎"), "", nil, true, func() {
				var selectBackend func(int)
				if !busy && cb.OnChangeBackend != nil {
					selectBackend = func(i int) {
						if i != active {
							cb.OnChangeBackend(choices[i])
						}
					}
				}
				renderSettingsFlatSegmented(u, sp, "sync-backend", []string{offLabel(), "MewoCloud", "S3 / R2 / OSS", "WebDAV"},
					active, compactWorkspace(u), selectBackend)
			})
			renderLastSyncRecord(u, sp, st.LastSyncRecord)
			switch backend {
			case SyncBackendOff, SyncBackendMewoCloud:
				if backend == SyncBackendMewoCloud || !st.Associated {
					renderSyncCloudAccount(u, sp, st, cb, busy)
				}
			case SyncBackendS3:
				renderSyncS3(u, sp, st, cb, busy)
			case SyncBackendWebDAV:
				renderSyncWebDAV(u, sp, st, cb, busy)
			}
			renderSyncFeedback(u, sp, st, cb.PrivacyMask)
			if st.Associated && cb.OnDetach != nil && (st.needsDetach || backend == SyncBackendOff) {
				renderSettingsRow(u, sp, trUI("同步关联"), "", nil, false, func() {
					if settingsButton(u, sp, "sync-detach", trUI("解除同步关联"), settingsDanger, nil, false, busy).Clicked() {
						cb.OnDetach()
					}
				})
			}
			if backend != SyncBackendOff && (configured || st.ConflictCount > 0) {
				renderSyncActivity(u, sp, st, cb, backend, busy, configured)
			}
			if cb.OnOpenProPlan != nil {
				renderProEntry(u, sp, cb.CurrentPlan, cb.OnOpenProPlan)
			}
		})
	}
	if sections.has(2) {
		renderSyncCloudDevices(u, sp, st, cb, busy)
	}
	if sections.has(3) {
		renderSyncSnapshots(u, sp, st, cb, busy)
	}
}

func renderLastSyncRecord(u *ui.Context, sp settingsPalette, last LastSyncRecord) {
	if last.AtMS <= 0 {
		return
	}
	backend := map[SyncBackendChoice]string{
		SyncBackendMewoCloud: "MewoCloud", SyncBackendS3: "S3 / R2 / OSS", SyncBackendWebDAV: "WebDAV",
	}[SyncBackendChoice(last.Backend)]
	outcome, ink := trUI("已同步"), sp.Success
	switch last.Outcome {
	case "conflict":
		outcome, ink = trUI("待合并"), sp.Warning
	case "error":
		outcome, ink = trUI("同步失败"), sp.Danger
	}
	at := time.UnixMilli(last.AtMS).Local().Format("2006-01-02 15:04:05")
	// Rebuild the display summary in the current language after a locale change.
	desc := fmt.Sprintf("%s   %s   #%d\n%s", backend, at, last.ServerRev, last.summary())
	renderSettingsRow(u, sp, trUI("最近同步记录"), desc, func() {
		renderSettingsPill(u, sp, outcome, ink).FontSize(12)
		renderSettingsPill(u, sp, trUI("永久保留"), sp.TextMuted).FontSize(12)
	}, false, nil)
}

func renderSyncCloudAccount(u *ui.Context, sp settingsPalette, st *SyncSettingsState, cb SyncSettingsCallbacks, busy bool) {
	var badge func()
	if st.SignedIn {
		account := trUI("已登录")
		if st.UserEmail != "" {
			account = syncDisplayText(st.UserEmail, false)
			if cb.PrivacyMask {
				account = syncMaskedAccount(st.UserEmail)
			}
		}
		badge = func() { renderSettingsPill(u, sp, account, sp.Accent).Tooltip(account) }
	}
	renderSettingsRow(u, sp, trUI("MewoCloud 账号"), "", badge, false, func() {
		ui.Row(u).Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			if !st.SignedIn {
				disabled := busy || cb.OnOpenAuth == nil
				if settingsButton(u, sp, "sync-login", trUI("登录账号"), settingsPrimary, nil, false, disabled).Clicked() {
					cb.OnOpenAuth(false)
				}
				if settingsButton(u, sp, "sync-register", trUI("注册账号"), settingsGhost, nil, false, disabled).Clicked() {
					cb.OnOpenAuth(true)
				}
				return
			}
			if settingsButton(u, sp, "sync-console", trUI("打开网页控制台"), settingsGhost, nil, false,
				busy || cb.OnOpenWebConsole == nil).Clicked() {
				cb.OnOpenWebConsole()
			}
			if settingsButton(u, sp, "sync-logout", trUI("退出登录"), settingsDanger, nil, st.BusyAuth,
				busy || cb.OnLogout == nil).Clicked() {
				cb.OnLogout()
			}
		})
	})
}

func renderSyncS3(u *ui.Context, sp settingsPalette, st *SyncSettingsState, cb SyncSettingsCallbacks, busy bool) {
	key, title := "sync-s3-path-style", trUI("路径式寻址")
	renderSettingsStackedRow(u, sp, trUI("S3 兼容存储"), "", false, func() {
		ui.Column(u.Key("sync-s3")).FillWidth().Gap(12).Disabled(busy).DimDisabled(false).Children(func() {
			endpoint, bucket := strings.TrimSpace(st.S3Endpoint), strings.TrimSpace(st.S3Bucket)
			validEndpoint := endpoint == "" || validAIBaseURL(endpoint)
			renderSyncPair(u, func() {
				input := renderFlatSyncField(u, sp, "sync-s3-endpoint", trUI("S3 端点"), "", &st.S3Endpoint, true, cb.PrivacyMask, false)
				if !validEndpoint {
					renderSyncURLError(u, sp, input)
				}
			}, func() {
				renderFlatSyncField(u, sp, "sync-s3-bucket", trUI("存储桶"), "", &st.S3Bucket, true, cb.PrivacyMask, false)
			})
			renderSyncPair(u, func() {
				renderFlatSyncField(u, sp, "sync-s3-region", trUI("区域"), "", &st.S3Region, true,
					syncDisplayText(st.S3Region, cb.PrivacyMask) != st.S3Region, false)
			}, func() {
				renderFlatSyncField(u, sp, "sync-s3-prefix", trUI("对象前缀（可选）"), "", &st.S3Prefix, true, cb.PrivacyMask, false)
			})
			renderSyncPair(u, func() {
				renderFlatSyncField(u, sp, "sync-s3-access-key", "Access Key ID", "", &st.S3AccessKey, true, cb.PrivacyMask, false)
			}, func() {
				renderFlatSyncField(u, sp, st.secretKey("s3-secret"), "Secret Access Key", "", &st.S3SecretInput, true, true, st.S3HasSecret)
			})
			if renderSettingsSwitchRow(u, sp, key, title, "", nil, st.S3PathStyle, true, busy).
				Row().AlignItems(ui.Center).Padding(0).Clicked() {
				st.S3PathStyle = !st.S3PathStyle
			}
			if settingsButton(u, sp, "sync-save-s3", trUI("保存 S3 配置"), settingsPrimary, nil, false,
				!validEndpoint || bucket == "" || busy || cb.OnSaveS3Config == nil).AlignSelf(ui.End).Clicked() {
				cb.OnSaveS3Config(endpoint, strings.TrimSpace(st.S3Region), bucket, strings.TrimSpace(st.S3Prefix),
					strings.TrimSpace(st.S3AccessKey), st.takeSecret(&st.S3SecretInput), st.S3PathStyle)
			}
		})
	})
}

func renderSyncWebDAV(u *ui.Context, sp settingsPalette, st *SyncSettingsState, cb SyncSettingsCallbacks, busy bool) {
	renderSettingsStackedRow(u, sp, trUI("WebDAV 存储"), "", false, func() {
		ui.Column(u.Key("sync-webdav")).FillWidth().Gap(12).Disabled(busy).DimDisabled(false).Children(func() {
			endpoint := strings.TrimSpace(st.WebDAVURL)
			validEndpoint := validAIBaseURL(endpoint)
			input := renderFlatSyncField(u, sp, "sync-webdav-url", trUI("WebDAV 地址"), "", &st.WebDAVURL, true, cb.PrivacyMask, false)
			if endpoint != "" && !validEndpoint {
				renderSyncURLError(u, sp, input)
			}
			renderSyncPair(u, func() {
				renderFlatSyncField(u, sp, "sync-webdav-user", trUI("用户名"), "", &st.WebDAVUser, false, cb.PrivacyMask, false)
			}, func() {
				renderFlatSyncField(u, sp, st.secretKey("webdav-password"), trUI("WebDAV 密码"), "", &st.WebDAVPassInput, true, true, st.WebDAVHasPass)
			})
			if settingsButton(u, sp, "sync-save-webdav", trUI("保存 WebDAV 配置"), settingsPrimary, nil, false,
				!validEndpoint || busy || cb.OnSaveWebDAVConfig == nil).AlignSelf(ui.End).Clicked() {
				cb.OnSaveWebDAVConfig(endpoint, strings.TrimSpace(st.WebDAVUser), st.takeSecret(&st.WebDAVPassInput))
			}
		})
	})
}

// Account dialogs also use these fields, retaining their focus and validation API.
func renderSyncField(u *ui.Context, p theme.Palette, key, label, placeholder string, value *string, mono, masked, saved bool) ui.Element {
	return renderFlatSyncField(u, flatSettingsPalette(p), key, label, placeholder, value, mono, masked, saved)
}

func renderFlatSyncField(u *ui.Context, sp settingsPalette, key, label, placeholder string, value *string, mono, masked, saved bool) ui.Element {
	var input ui.Element
	ui.Column(u).FillWidth().MinWidth(0).Gap(6).Children(func() {
		ui.Row(u).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(u, label).FontSize(12).FontWeight(500).TextColor(sp.TextSecondary)
			if saved {
				renderSettingsPill(u, sp, trUI(syncVaultBadge), sp.Success)
				placeholder = trUI("留空保留已保存凭据")
			}
		})
		input = ui.TextInputBase(u.Key(key), value).Label(label).Placeholder(placeholder).PlaceholderColor(sp.TextMuted).
			FillWidth().MinWidth(0).Height(34).Padding(0, 10).Radius(7).CaretWidth(slimTextCaretWidth).
			FontSize(13).TextColor(sp.TextPrimary).Background(sp.SidebarBg).Border(1, sp.BorderDefault)
		if input.Focused() {
			input.Border(1, sp.Accent)
		}
		if mono {
			input.Font(settingsMono(u)).FontSize(12.5)
		}
		if masked {
			input.Password()
		}
	})
	return input
}

func renderSyncPair(u *ui.Context, first, second func()) {
	if compactWorkspace(u) {
		ui.Column(u).FillWidth().Gap(10).Children(func() { first(); second() })
		return
	}
	ui.Row(u).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
		ui.Column(u).Grow(1).Basis(0).MinWidth(0).Children(first)
		ui.Column(u).Grow(1).Basis(0).MinWidth(0).Children(second)
	})
}

func renderSyncURLError(u *ui.Context, sp settingsPalette, input ui.Element) {
	msg := ui.Text(u, trUI("请输入 HTTP(S) 地址和路径")).FontSize(12).TextColor(sp.Danger)
	input.Border(1, sp.Danger).Invalid(true).ErrorMessage(msg)
}

// Keep the endpoint check shared with the sync controller so typed URLs
// and submitted URLs accept the same credential-free HTTP(S) addresses.
func validAIBaseURL(value string) bool {
	base, err := url.Parse(value)
	return err == nil && (base.Scheme == "http" || base.Scheme == "https") && base.Hostname() != "" &&
		base.User == nil && base.RawQuery == "" && !base.ForceQuery && base.Fragment == ""
}

func renderSyncActivity(u *ui.Context, sp settingsPalette, st *SyncSettingsState, cb SyncSettingsCallbacks, backend SyncBackendChoice, busy, configured bool) {
	remote, at := "—", st.RemoteUpdatedAtText
	if st.RemoteStatusKnown {
		remote = fmt.Sprintf("#%d", st.RemoteServerRev)
	}
	if at == "" {
		at = "—"
	}
	desc := fmt.Sprintf(trUI("本地版本 #%d · 云端版本 %s · 更新时间 %s"), st.ServerRev, remote, at)
	renderSettingsRow(u, sp, trUI("版本与同步状态"), desc, nil, false, func() {
		title := trUI("立即同步")
		style := settingsPrimary
		if st.Syncing {
			title = trUI("正在同步…")
		} else if st.ConflictCount > 0 && cb.OnOpenConflicts != nil {
			style = settingsNeutral
		}
		if settingsButton(u, sp, "sync-now", title, style, nil, st.Syncing,
			busy || !configured || cb.OnSyncNow == nil).Clicked() {
			cb.OnSyncNow()
		}
	})
	if st.SnapshotNotice != "" && st.LastSyncRecord.AtMS == 0 {
		renderSettingsStackedRow(u, sp, "", "", false, func() {
			ui.Text(u, st.SnapshotNotice).FillWidth().MinWidth(0).Padding(7, 10).Radius(6).
				Background(sp.SidebarBg).FontSize(12).TextColor(sp.TextSecondary)
		})
	}
	if st.ConflictCount > 0 {
		renderSettingsStackedRow(u, sp, "", "", false, func() {
			ui.Row(u).FillWidth().Wrap().Padding(8, 10).Gap(8).AlignItems(ui.Center).Radius(7).
				Background(sp.Warning.Alpha(0.10)).Border(1, sp.Warning.Alpha(0.28)).Children(func() {
				ui.Icon(u, theme.IconAlert).FontSize(15).TextColor(sp.Warning).Shrink(0)
				ui.Text(u, trUI("核对本地与云端差异")).Grow(1).MinWidth(0).
					FontSize(12).FontWeight(500).TextColor(sp.TextPrimary)
				if settingsButton(u, sp, "sync-open-conflicts", trUI("处理冲突"), settingsPrimary, nil, false,
					cb.OnOpenConflicts == nil).Height(28).Clicked() {
					cb.OnOpenConflicts()
				}
			})
		})
	}
	autoDesc := ""
	if backend != SyncBackendMewoCloud && st.AutoSync && st.SyncIntervalSec > 0 {
		autoDesc = fmt.Sprintf(trUI("每 %d 秒同步一次"), st.SyncIntervalSec)
	}
	if renderSettingsSwitchRow(u, sp, "sync-auto", trUI("自动同步"), autoDesc, nil, st.AutoSync, false,
		busy || !configured || cb.OnToggleAutoSync == nil).Clicked() {
		cb.OnToggleAutoSync(!st.AutoSync)
	}
}

func renderSyncFeedback(u *ui.Context, sp settingsPalette, st *SyncSettingsState, privacy bool) {
	if st.StatusText == "" {
		return
	}
	text := st.StatusText
	for _, secret := range []string{st.AuthModal.Password, st.AuthModal.ConfirmPassword, st.S3SecretInput, st.WebDAVPassInput} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	ink := sp.Success
	if st.StatusIsError {
		ink = sp.Danger
	}
	renderSettingsStackedRow(u, sp, "", "", false, func() {
		ui.Text(u, syncDisplayText(text, privacy)).FillWidth().MinWidth(0).FontSize(12).TextColor(ink)
	})
}

var (
	settingsComputerIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><rect x="2" y="3" width="20" height="14" rx="2"/><path d="M12 17v4m-4 0h8"/></svg>`))
	settingsGlobeIcon    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8"><circle cx="12" cy="12" r="10"/><ellipse cx="12" cy="12" rx="4" ry="10"/><path d="M2 12h20"/></svg>`))
)

func renderSyncCloudDevices(u *ui.Context, sp settingsPalette, st *SyncSettingsState, cb SyncSettingsCallbacks, busy bool) {
	renderSettingsSection(u, sp, theme.IconServer, trUI("授权设备"), nil, func() {
		if len(st.Devices) == 0 {
			renderSyncEmpty(u, sp, trUI("暂无设备记录"))
		}
		for i, device := range st.Devices {
			name := device.Name
			if name == "" && device.Current {
				name = st.DeviceName
			}
			if name == "" {
				name = trUI("未命名设备")
			}
			icon := settingsComputerIcon
			if strings.EqualFold(device.OS, "web") {
				icon = settingsGlobeIcon
			}
			renderSyncInventoryRow(u, sp, fmt.Sprintf("device-%d:%s", i, device.ID), name,
				[]string{device.OS, device.LastSeen}, icon, i == 0, cb.PrivacyMask, func() {
					if device.Current {
						renderSettingsPill(u, sp, trUI("当前设备"), sp.Accent).Shrink(0)
					} else if settingsButton(u, sp, "revoke", trUI("撤销授权"), settingsDanger, nil, false,
						busy || device.ID == "" || cb.OnRevokeDevice == nil).Height(28).Clicked() {
						cb.OnRevokeDevice(device.ID)
					}
				})
		}
	})
}

const syncSnapshotsPageSize = 5

func renderSyncSnapshots(u *ui.Context, sp settingsPalette, st *SyncSettingsState, cb SyncSettingsCallbacks, busy bool) {
	local := st.LocalSnapshots
	if st.RemoteStatusKnown && len(st.Snapshots) > 0 && len(local) > 0 {
		local = slices.DeleteFunc(slices.Clone(local), func(backup SyncSnapshotView) bool {
			return backup.CloudMirrorID != "" && slices.ContainsFunc(st.Snapshots,
				func(cloud SyncSnapshotView) bool { return cloud.ID == backup.CloudMirrorID })
		})
	}
	type snapshotEntry struct {
		item  SyncSnapshotView
		local bool
		ready bool
	}
	entries := make([]snapshotEntry, 0, len(local)+len(st.Snapshots))
	for _, snapshot := range local {
		entries = append(entries, snapshotEntry{item: snapshot, local: true, ready: st.LocalSnapshotReady})
	}
	for _, snapshot := range st.Snapshots {
		entries = append(entries, snapshotEntry{item: snapshot, local: false, ready: st.SyncUnlocked})
	}
	start, end, page, totalPages := paginateRange(len(entries), syncSnapshotsPageSize, &st.SnapshotPage)
	renderSettingsSection(u, sp, theme.IconArchive, trUI("历史快照"), func() {
		if st.Backend != SyncBackendOff {
			renderSettingsPill(u, sp, trUI("自动同步快照（30 天）"), sp.TextMuted)
		}
	}, func() {
		if len(entries) == 0 {
			renderSyncEmpty(u, sp, trUI("暂无快照"))
			return
		}
		for i, entry := range entries[start:end] {
			snapshot := entry.item
			label := snapshot.Label
			if label == "" {
				label = trUI("未命名快照")
			}
			var fields []string
			if entry.local {
				fields = append(fields, trUI("仅本机"))
			}
			if snapshot.ServerRev > 0 {
				fields = append(fields, fmt.Sprintf(trUI("版本 %d"), snapshot.ServerRev))
			}
			fields = append(fields, fmt.Sprintf(trUI("%d 项"), snapshot.EntityCount), snapshot.SizeText, snapshot.CreatedAt)
			renderSyncInventoryRow(u, sp, fmt.Sprintf("snapshot-%t-%d:%s", entry.local, start+i, snapshot.ID),
				label, fields, nil, i == 0, cb.PrivacyMask, func() {
					if settingsButton(u, sp, "restore", trUI("回滚"), settingsGhost, nil, false,
						!entry.ready || busy || snapshot.ID == "" || cb.OnRestoreSnapshot == nil).Height(28).Clicked() {
						cb.OnRestoreSnapshot(snapshot.ID)
					}
				})
		}
		renderSettingsPaginationBar(u, sp, "sync-snapshots-pager", len(entries), page, totalPages, func(next int) {
			st.SnapshotPage = next
		})
	})
}

func renderSyncInventoryRow(u *ui.Context, sp settingsPalette, key, title string, fields []string, icon *ui.SVG, first, privacy bool, action func()) {
	row := ui.Row(u.Key(key)).FillWidth().MinWidth(0).Gap(12).AlignItems(ui.Center).Padding(11, 16)
	settingsRowRule(row, sp, first)
	applyCardPressMicro(u, row, row.Pressed(), sp.Accent)
	row.Children(func() {
		if icon != nil {
			ui.Box(u).Size(32, 32).Shrink(0).Radius(7).Center().Background(sp.SidebarBg).Border(1, sp.BorderDefault).
				Children(func() { ui.Icon(u, icon).FontSize(16).TextColor(sp.TextSecondary) })
		}
		ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
			label := syncDisplayText(title, privacy)
			ui.Text(u, label).FontSize(13).FontWeight(500).TextColor(sp.TextPrimary).
				FillWidth().MinWidth(0).SingleLine().Ellipsis("…").Tooltip(label)
			meta := make([]string, 0, len(fields))
			for _, field := range fields {
				if field != "" {
					meta = append(meta, syncDisplayText(field, privacy))
				}
			}
			if len(meta) > 0 {
				ui.Text(u, strings.Join(meta, " · ")).FillWidth().MinWidth(0).Font(settingsMono(u)).
					FontSize(11.5).TextColor(sp.TextSecondary)
			}
		})
		action()
	})
}

func renderSyncEmpty(u *ui.Context, sp settingsPalette, label string) {
	ui.Text(u, label).FillWidth().Padding(24, 16).TextAlign(ui.Center).FontSize(12.5).TextColor(sp.TextMuted)
}
