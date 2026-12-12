package workspace

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"

	mewosync "mewossh/internal/sync"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

// SyncConflictViewItem is a display summary; keep decrypted credentials out of
// the summaries and label short hostnames (for example, "主机: bastion") for
// privacy masking. UpdatedAt values are display-ready times in the same zone.
type SyncConflictViewItem struct {
	ID, EntityType, EntityLabel     string
	LocalSummary, RemoteSummary     string
	LocalUpdatedAt, RemoteUpdatedAt string
	RemoteRev                       int64
	Diffs                           []mewosync.SyncDiffField
	labelHost, labelUser            string
	remoteHost, remoteUser          string
}

// SyncConflictModalState holds conflicts and the current resolution request.
type SyncConflictModalState struct {
	Open     bool
	Items    []SyncConflictViewItem
	BusyID   string
	ErrorMsg string
}

// SyncConflictCallbacks report UI intents. OnResolve receives keep_local,
// use_remote, or keep_both. The controller updates Items, BusyID and ErrorMsg.
type SyncConflictCallbacks struct {
	Palette      theme.Palette
	PrivacyMask  bool
	OnResolve    func(conflictID, action string)
	OnResolveAll func(action string)
	OnClose      func()
}

// RenderSyncConflictModal compares local and cloud versions before resolution.
func RenderSyncConflictModal(u *ui.Context, st *SyncConflictModalState, cb SyncConflictCallbacks) {
	if st == nil || !st.Open {
		return
	}
	title := trUI("本地与云端数据差异合并")
	p := cb.Palette
	renderModalShell(u.Key("sync-conflict-modal"), p, &st.Open, 820, func() {
		if !st.Open {
			return
		}
		ui.Column(u).FillWidth().Children(func() {
			ui.Row(u).Height(52).Shrink(0).Padding(0, 16).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
				ui.Icon(u, theme.IconAlert).FontSize(15).TextColor(p.Vermilion)
				ui.Text(u, title).Grow(1).MinWidth(0).FontSize(14.5).FontWeight(600).TextColor(p.TextPrimary)
				if len(st.Items) > 0 {
					aiMCPSettingsPill(u, fmt.Sprintf(trUI("%d 项待合并"), len(st.Items)), p.Vermilion, p.VermilionSoft).Shrink(0)
				}
				if closeButton(u, p, "sync-conflict-close", trUI("关闭同步冲突"), 28).Clicked() {
					st.Open = false
				}
			})
			renderDialogBody(u, "sync-conflict-body", 52, func() {
				ui.Column(u).FillWidth().MinWidth(0).Gap(12).Padding(12, 14).Children(func() {
					if st.ErrorMsg != "" {
						ui.Text(u, syncDisplayText(st.ErrorMsg, cb.PrivacyMask)).FillWidth().MinWidth(0).
							FontSize(12).TextColor(p.Vermilion)
					}
					if len(st.Items) == 0 && st.ErrorMsg == "" {
						ui.Text(u, trUI("暂无待处理的同步冲突")).FontSize(12).TextColor(p.TextSecondary)
					}
					if len(st.Items) > 0 {
						renderSyncMergeStrategies(u, st, cb)
					}
					for _, item := range st.Items {
						renderSyncConflictItem(u, item.ID, item, st.BusyID, cb)
					}
				})
			})
		})
	}, title)
	if !st.Open && cb.OnClose != nil {
		cb.OnClose()
	}
}

func renderSyncMergeStrategies(u *ui.Context, st *SyncConflictModalState, cb SyncConflictCallbacks) {
	p := cb.Palette
	ui.Column(u.Key("sync-merge-strategies")).FillWidth().MinWidth(0).Gap(8).Padding(10, 12).
		Radius(8).Background(p.SubSheet).Children(func() {
		ui.Text(u, trUI("差异检测范围：主机连接、文件夹、SSH 密钥与分组、端口转发、代理、命令片段、已知主机指纹、偏好及快照元数据。")).
			FillWidth().MinWidth(0).FontSize(12).LineHeight(1.4).TextColor(p.TextSecondary)
		ui.Row(u).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			busy := st.BusyID != "" || cb.OnResolveAll == nil
			ui.Text(u, trUI("全部差异")).FontSize(12).TextColor(p.TextSecondary).Shrink(0)
			if taskAction(u, p, "batch-keep-local", trUI("以本地为准"), false, false, false, busy).Clicked() {
				cb.OnResolveAll(string(mewosync.ResolveKeepLocal))
			}
			if taskAction(u, p, "batch-use-remote", trUI("以云端为准"), false, false, false, busy).Clicked() {
				cb.OnResolveAll(string(mewosync.ResolveUseRemote))
			}
			ui.Row(u).Gap(5).Padding(0, 5).Shrink(0).AlignItems(ui.Center).Children(func() {
				ui.Box(u).Size(5, 5).Radius(3).Background(p.Accent)
				ui.Text(u, trUI("逐项合并")).FontSize(12).TextColor(p.Accent)
			})
			if st.BusyID == "all" {
				ui.Spinner(u.Key("sync-merge-all-working")).Label(trUI("正在合并差异")).FontSize(13).TextColor(p.Accent)
			}
		})
	})
}

func renderSyncConflictItem(u *ui.Context, key string, item SyncConflictViewItem, busyID string, cb SyncConflictCallbacks) {
	p := cb.Palette
	ui.Column(u.Key(key)).FillWidth().MinWidth(0).Padding(10).Gap(8).Radius(8).
		Border(1, p.BorderSubtle).Children(func() {
		ui.Row(u).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			aiMCPSettingsPill(u, syncEntityLabel(item.EntityType), p.Accent, p.AccentSoft).Shrink(0)
			name := item.EntityLabel
			if cb.PrivacyMask {
				name = redactEndpointLabel(name, item.labelUser, item.labelHost)
			}
			name = syncDisplayText(name, cb.PrivacyMask)
			ui.Text(u, name).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(name).
				FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
		})
		renderSyncPair(u, func() {
			renderSyncConflictVersion(u, cb, trUI("本地版本"), item.LocalSummary, item.LocalUpdatedAt, 0)
		}, func() {
			renderSyncConflictVersion(u, cb, trUI("云端版本"), item.RemoteSummary, item.RemoteUpdatedAt, item.RemoteRev)
		})
		if len(item.Diffs) > 0 {
			renderSyncFieldDiffs(u, item, cb)
		}
		ui.Row(u).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			disabled := busyID != "" || item.ID == "" || cb.OnResolve == nil
			for _, action := range [...]struct{ id, label string }{
				{"keep_local", trUI("保留本地")}, {"use_remote", trUI("采用云端")}, {"keep_both", trUI("保留两份")},
			} {
				unique := action.id == "keep_both" && (item.EntityType == "known_host" || item.EntityType == "preference")
				b := taskAction(u, p, action.id, action.label, false, false, false, disabled || unique)
				if unique {
					b.Tooltip(trUI("此记录仅使用一份，请选择本地或云端"))
				}
				if b.Clicked() {
					cb.OnResolve(item.ID, action.id)
				}
			}
			if busyID != "" && busyID == item.ID {
				ui.Spinner(u.Key("resolving")).Label(trUI("正在处理冲突")).FontSize(12).TextColor(p.Accent)
				ui.Text(u, trUI("正在处理冲突…")).FontSize(12).TextColor(p.TextSecondary)
			}
		})
	})
}

func renderSyncFieldDiffs(u *ui.Context, item SyncConflictViewItem, cb SyncConflictCallbacks) {
	p := cb.Palette
	labelWidth := float32(108)
	if compactWorkspace(u) {
		labelWidth = 76
	}
	cell := func(text string, first, heading bool) {
		shortened := compactSyncPreview(text)
		node := ui.Text(u, shortened).MinWidth(0).FontSize(12).LineHeight(1.3)
		if first {
			node.Width(labelWidth).Shrink(0)
		} else {
			node.Grow(1).Basis(0)
		}
		if heading || first {
			node.FontWeight(500).TextColor(p.TextSecondary)
		} else {
			node.TextColor(p.TextPrimary)
			// Keep long commands scannable in a row; the tooltip carries
			// the full display-safe value.
			if shortened != text {
				node.Tooltip(text)
			}
		}
	}
	ui.Column(u.Key("field-diffs")).FillWidth().MinWidth(0).Radius(7).Clip().Background(p.SubSheet).Children(func() {
		ui.Row(u).FillWidth().Gap(8).Padding(6, 10).Background(p.Hover).Children(func() {
			cell(trUI("字段"), true, true)
			cell(trUI("本地值"), false, true)
			cell(trUI("云端值"), false, true)
		})
		for _, diff := range item.Diffs {
			ui.Row(u.Key(diff.Field)).FillWidth().MinWidth(0).Gap(8).Padding(6, 10).AlignItems(ui.Start).
				BorderWidth(1, 0, 0, 0).BorderColor(p.BorderSubtle).Children(func() {
				cell(diff.Label, true, false)
				cell(syncFieldDiffValue(diff.Field, diff.LocalValue, item, cb.PrivacyMask), false, false)
				cell(syncFieldDiffValue(diff.Field, diff.RemoteValue, item, cb.PrivacyMask), false, false)
			})
		}
	})
}

func compactSyncPreview(value string) string {
	if runes := []rune(value); len(runes) > 240 {
		return string(runes[:240]) + "…"
	}
	return value
}

func syncFieldDiffValue(field, value string, item SyncConflictViewItem, privacy bool) string {
	if privacy && value != "—" {
		switch field {
		case "username":
			return "•••"
		case "host", "host_port", "bind_addr", "target_host":
			if host, port, err := net.SplitHostPort(value); err == nil {
				return syncMaskedHost(host) + ":" + port
			}
			return syncMaskedHost(value)
		case "jump_chain":
			parts := strings.Split(value, "、")
			for i, endpoint := range parts {
				endpoint = syncDisplayText(endpoint, true)
				if !strings.Contains(endpoint, "••") {
					endpoint = "•••"
				}
				parts[i] = endpoint
			}
			return strings.Join(parts, "、")
		default:
			value = redactEndpointLabel(value, item.labelUser, item.labelHost)
			value = redactEndpointLabel(value, item.remoteUser, item.remoteHost)
		}
	}
	return syncDisplayText(value, privacy)
}

func renderSyncConflictVersion(u *ui.Context, cb SyncConflictCallbacks, title, summary, updatedAt string, revision int64) {
	p := cb.Palette
	compact := compactWorkspace(u)
	panel := ui.Column(u).FillWidth().MinWidth(0).Gap(4).Padding(8, 10).Radius(7).Background(p.SubSheet)
	if !compact {
		panel.Grow(1)
	}
	panel.Children(func() {
		ui.Text(u, title).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
		preview := syncDisplayText(summary, cb.PrivacyMask)
		if preview == "" {
			preview = trUI("暂无预览")
		}
		shortened := compactSyncPreview(preview)
		text := ui.Text(u, shortened).FillWidth().Shrink(0).MinWidth(0).
			Font(theme.ContextMono(u)).FontSize(12).TextColor(p.TextPrimary)
		if shortened != preview {
			text.Tooltip(preview)
		}
		metadata := syncDisplayText(updatedAt, cb.PrivacyMask)
		if revision > 0 {
			if metadata != "" {
				metadata += " · "
			}
			metadata += fmt.Sprintf(trUI("版本 %d"), revision)
		}
		if metadata != "" {
			if !compact {
				ui.Box(u).Grow(1)
			}
			ui.Text(u, metadata).FillWidth().MinWidth(0).Font(theme.ContextMono(u)).
				FontSize(11.5).TextColor(p.TextSecondary)
		}
	})
}

func syncEntityLabel(kind string) string {
	switch kind {
	case "connection", "host":
		return trUI("主机")
	case "ssh_key", "key":
		return trUI("密钥")
	case "ssh_key_group", "key_group":
		return trUI("密钥分组")
	case "port_forward", "forward":
		return trUI("端口转发")
	case "snippet":
		return trUI("命令片段")
	case "folder":
		return trUI("文件夹")
	case "known_host":
		return trUI("已知主机")
	case "secret":
		return trUI("凭据")
	case "proxy":
		return trUI("代理")
	case "preference", "preferences":
		return trUI("偏好设置")
	default:
		return trUI("记录")
	}
}

var (
	syncPreviewURL  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>，；）]+`)
	syncPreviewMail = regexp.MustCompile(`[\pL\pN._%+\-]+@(?:[\pL\pN._-]+|\[[^\]\s]+\])`)
	syncPreviewDNS  = regexp.MustCompile(`(?i)\b(?:[a-z0-9_-]+\.)+[a-z][a-z0-9_-]*\b`)
	syncPreviewIP4  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	syncPreviewHost = regexp.MustCompile(`(?i)((?:\b(?:host(?:name)?|target_host|bind_addr|ip)\b|主机(?:名|地址)?|监听地址)['"]?\s*[:=：]\s*['"]?)([\pL\pN._:\[\]%-]+)(//)?`)
)

func syncMaskedHost(host string) string {
	if masked := vault.RedactDisplay(host, true); masked != host {
		return masked
	}
	return displayConnectionEndpoint(host, 0, true)
}

func syncMaskedAccount(value string) string {
	user, host, ok := strings.Cut(strings.TrimSpace(value), "@")
	if !ok || user == "" || host == "" {
		return "•••"
	}
	user = strings.TrimSpace(user)
	return vault.RedactDisplay(user+"@", true, user) + syncMaskedHost(host)
}

// syncDisplayText adds hostname and login masking to the shared display
// redaction; it never changes a field draft or an identifier sent to a callback.
func syncDisplayText(text string, privacy bool) string {
	if privacy {
		text = syncPreviewURL.ReplaceAllStringFunc(text, func(value string) string {
			endpoint, err := url.Parse(value)
			if err != nil || endpoint.Hostname() == "" {
				return "•••"
			}
			masked := endpoint.Scheme + "://" + syncMaskedHost(endpoint.Hostname())
			if port := endpoint.Port(); port != "" {
				masked += ":" + port
			}
			return masked
		})
		text = syncPreviewMail.ReplaceAllStringFunc(text, syncMaskedAccount)
		text = syncPreviewHost.ReplaceAllStringFunc(text, func(value string) string {
			parts := syncPreviewHost.FindStringSubmatch(value)
			if parts[3] == "//" { // URL authority was masked above.
				return value
			}
			if host, port, err := net.SplitHostPort(parts[2]); err == nil {
				return parts[1] + syncMaskedHost(host) + ":" + port
			}
			return parts[1] + syncMaskedHost(parts[2])
		})
		text = syncPreviewDNS.ReplaceAllString(text, "•••")
		text = syncPreviewIP4.ReplaceAllStringFunc(text, syncMaskedHost)
	}
	return vault.RedactDisplay(aiDisplayText(text, privacy), privacy)
}
