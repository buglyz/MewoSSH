package workspace

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

type MultiImportCandidate struct {
	Session  core.ImportedSession
	Selected bool
}

type MultiImportModalState struct {
	Open         bool
	Kind         core.ImportSourceKind
	SourcePath   string
	Candidates   []MultiImportCandidate
	Warnings     []string
	FilesScanned int
	Scanning     bool
	Importing    bool
	ErrorMsg     string

	picking          bool
	batchVersion     uint64
	warningsExpanded bool
}

func (st *MultiImportModalState) busy() bool { return st.picking || st.Scanning || st.Importing }

// MultiImportCallbacks are invoked on the UI thread. The controller starts
// its worker, owns Scanning/Importing and posts results or errors back there.
type MultiImportCallbacks struct {
	Palette         theme.Palette
	PrivacyMask     bool
	OnPickFile      func(kind core.ImportSourceKind)
	OnPickDirectory func(kind core.ImportSourceKind)
	OnScanLocalSSH  func()
	OnConfirmImport func(selected []core.ImportedSession)
	OnClose         func()
}

func (st *MultiImportModalState) ApplyBatchResult(path string, res core.ImportBatchResult) {
	st.SourcePath = path
	st.FilesScanned = res.FilesScanned
	st.Warnings = slices.Clone(res.Warnings)
	st.Candidates = make([]MultiImportCandidate, len(res.Sessions))
	for i, session := range res.Sessions {
		st.Candidates[i] = MultiImportCandidate{Session: session, Selected: true}
	}
	st.Scanning, st.ErrorMsg = false, ""
	st.batchVersion++
	st.warningsExpanded = false
}

func (st *MultiImportModalState) SelectedSessions() []core.ImportedSession {
	var selected []core.ImportedSession
	for _, candidate := range st.Candidates {
		if candidate.Selected {
			selected = append(selected, candidate.Session)
		}
	}
	return selected
}

func (st *MultiImportModalState) SelectAll(selected bool) {
	for i := range st.Candidates {
		st.Candidates[i].Selected = selected
	}
}

// RenderMultiImportModal previews an import batch without reading or writing files.
func RenderMultiImportModal(u *ui.Context, st *MultiImportModalState, cb MultiImportCallbacks) {
	if st == nil || !st.Open {
		return
	}
	p := cb.Palette
	busy := st.busy()
	open := &st.Open
	if busy {
		stayOpen := true
		open = &stayOpen
	}
	renderModalShell(u.Key("multi-import-modal"), p, open, 680, func() {
		if !st.Open {
			return
		}
		ui.Column(u).FillWidth().Children(func() {
			renderAssetDialogHeader(u, p, "multi-import-close", trUI("导入主机"), busy, func() { st.Open = false })
			renderDialogBody(u, "multi-import-body", 48+taskFooterHeight(u), func() {
				ui.Column(u).Padding(14, 16).Gap(10).FillWidth().Children(func() {
					renderMultiImportSource(u, st, cb, busy)
					renderMultiImportStatus(u, st, cb)
					switch {
					case len(st.Candidates) > 0:
						renderMultiImportCandidates(u, st, cb, busy)
					case !busy && st.ErrorMsg == "" && (st.batchVersion > 0 || st.SourcePath != "" || st.FilesScanned > 0):
						ui.Text(u, trUI("未发现可导入主机")).Padding(10, 0).FontSize(12).TextColor(p.TextSecondary)
					}
				})
			})
			renderMultiImportFooter(u, st, cb, busy)
		})
	}, trUI("导入主机"))
	if !st.Open && cb.OnClose != nil {
		cb.OnClose()
	}
}

var multiImportSources = [...]core.ImportSourceKind{
	core.ImportSourceAuto, core.ImportSourceSSHConfig, core.ImportSourceFinalShell, core.ImportSourceXshell, core.ImportSourceTermiusJSON,
	core.ImportSourceMobaXterm, core.ImportSourceSecureCRT, core.ImportSourceTabby, core.ImportSourceWindTerm, core.ImportSourcePuTTYReg,
}

const termiusImportHint = "Termius 本地数据库已加密。请选择已有的 CSV、JSON 或 SSH 配置文件；没有导出文件时，可把主机写入 ~/.ssh/config 后导入。"

func renderMultiImportSource(u *ui.Context, st *MultiImportModalState, cb MultiImportCallbacks, busy bool) {
	p := cb.Palette
	kind := st.Kind
	if kind == "" {
		kind = core.ImportSourceAuto
	}
	termius := kind == core.ImportSourceTermiusJSON || kind == core.ImportSourceTermiusCSV
	active := kind
	if termius {
		active = core.ImportSourceTermiusJSON
	}
	ui.Column(u).Gap(7).FillWidth().Disabled(busy).Children(func() {
		ui.Row(u).FillWidth().Wrap().Padding(2).Gap(2).Radius(theme.RadiusGroup).
			Background(p.SubSheet).Border(1, p.BorderSubtle).Children(func() {
			for _, source := range multiImportSources {
				label := multiImportSourceBadge(source)
				selected := active == source
				chip := applyPressMicro(u, ui.ButtonBase(u.Key(source)).Label(label).AccessSelected(selected).
					Height(controlSize(u, 28)).MinWidth(controlSize(u, 0)).Padding(0, 7).
					Radius(6).AlignItems(ui.Center).Justify(ui.Center))
				ink := p.TextSecondary
				if selected {
					chip.Background(p.AccentSoft)
					ink = p.Accent
				} else if chip.Hovered() || chip.FocusVisible() {
					chip.Background(p.Hover)
				}
				chip.Children(func() { ui.Text(u, label).FontSize(11.5).TextColor(ink).SingleLine() })
				if chip.Clicked() && !busy {
					st.Kind = source
				}
			}
		})
		if termius {
			ui.Text(u, trUI(termiusImportHint)).FillWidth().FontSize(12).LineHeight(1.35).TextColor(p.TextSecondary)
		}
		ui.Row(u).Gap(6).FillWidth().Wrap().Children(func() {
			if taskAction(u, p, "multi-import-file", trUI("选择文件"), false, false, false, busy || cb.OnPickFile == nil).Clicked() {
				cb.OnPickFile(kind)
			}
			if taskAction(u, p, "multi-import-directory", trUI("选择目录"), false, false, false, busy || cb.OnPickDirectory == nil).Clicked() {
				cb.OnPickDirectory(kind)
			}
			if taskAction(u, p, "multi-import-ssh", trUI("扫描 ~/.ssh/config"), false, false, false, busy || cb.OnScanLocalSSH == nil).Clicked() {
				cb.OnScanLocalSSH()
			}
		})
	})
}

func renderMultiImportStatus(u *ui.Context, st *MultiImportModalState, cb MultiImportCallbacks) {
	p := cb.Palette
	scanned := st.batchVersion > 0 || st.FilesScanned > 0
	if st.SourcePath != "" || st.Scanning || scanned {
		ui.Row(u).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
			if st.SourcePath != "" {
				path := st.SourcePath
				if cb.PrivacyMask {
					path = "•••"
				}
				ui.Icon(u, theme.IconFolder).FontSize(13).TextColor(p.TextSecondary)
				ui.Text(u, path).Font(theme.ContextMono(u)).FontSize(11.5).TextColor(p.TextSecondary).
					Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(path)
			}
			if st.Scanning {
				ui.Spinner(u.Key("multi-import-scanning")).FontSize(12).TextColor(p.Live)
				ui.Text(u, trUI("正在扫描…")).Role(ui.RoleStatus).FontSize(12).TextColor(p.TextSecondary).Shrink(0)
			} else if scanned {
				ui.Text(u, fmt.Sprintf(trUI("已扫描 %d 个文件"), st.FilesScanned)).
					FontSize(11.5).TextColor(p.TextSecondary).Shrink(0)
			}
		})
	}
	if st.ErrorMsg != "" {
		msg := vault.SanitizeLogText(st.ErrorMsg)
		if cb.PrivacyMask {
			// OS/parser errors can contain arbitrary paths and names.
			msg = trUI("导入操作失败，请重试")
		}
		ui.Column(u.Key("multi-import-error")).FillWidth().Padding(8, 10).Radius(8).
			Background(p.VermilionSoft).Transition(theme.TransCollapseVertical()).Children(func() {
			ui.Text(u, msg).Role(ui.RoleAlert).FontSize(12).TextColor(p.Vermilion).
				FillWidth().MaxLines(3).Ellipsis("…").Tooltip(msg)
		})
	}
	if len(st.Warnings) > 0 {
		renderMultiImportWarnings(u, st, cb)
	}
}

func renderMultiImportWarnings(u *ui.Context, st *MultiImportModalState, cb MultiImportCallbacks) {
	p := cb.Palette
	label := fmt.Sprintf(trUI("%d 条导入提示"), len(st.Warnings))
	ui.Column(u).FillWidth().Radius(8).Background(p.SubSheet).Children(func() {
		disclosure := applyPressMicro(u, ui.ButtonBase(u.Key("multi-import-warnings")).Role(ui.RoleDisclosure).
			Label(label).Expanded(st.warningsExpanded).Height(controlSize(u, 33)).
			Padding(0, 10).Radius(8).Gap(7).FillWidth().AlignItems(ui.Center))
		if disclosure.Hovered() {
			disclosure.Background(p.Hover)
		}
		disclosure.Children(func() {
			ui.Icon(u, theme.IconAlert).FontSize(13).TextColor(p.TextSecondary)
			ui.Text(u, label).FontSize(12).TextColor(p.TextSecondary).Grow(1)
			chevron := "▸"
			if st.warningsExpanded {
				chevron = "▾"
			}
			ui.Text(u, chevron).FontSize(12).TextColor(p.TextMuted)
		})
		if disclosure.Clicked() {
			st.warningsExpanded = !st.warningsExpanded
		}
		if !st.warningsExpanded {
			return
		}
		warnings := st.Warnings
		if cb.PrivacyMask {
			warnings = maskedImportWarnings(warnings)
		}
		ui.List(u.Key("multi-import-warning-details"), nil, len(warnings)).
			FillWidth().Height(min(108, float32(len(warnings))*33)).Rows(func(row ui.ListRow) {
			ui.Text(row.Context, vault.SanitizeLogText(warnings[row.Index])).FillWidth().Padding(3, 10, 5, 10).
				FontSize(11.5).TextColor(p.TextSecondary)
		})
	})
}

// Keep useful warning reasons without rendering source paths or record text.
func maskedImportWarnings(warnings []string) []string {
	var nonSSH, credentials, other int
	for _, warning := range warnings {
		switch {
		case strings.Contains(warning, "non-SSH session"):
			nonSSH++
		case strings.Contains(warning, "password skipped"), strings.Contains(warning, "private key skipped"):
			credentials++
		default:
			other++
		}
	}
	var summary []string
	if nonSSH > 0 {
		summary = append(summary, fmt.Sprintf(trUI("已跳过 %d 条非 SSH 会话"), nonSSH))
	}
	if credentials > 0 {
		summary = append(summary, fmt.Sprintf(trUI("已跳过 %d 条凭据，可在保险箱中重新录入"), credentials))
	}
	if other > 0 {
		summary = append(summary, fmt.Sprintf(trUI("其他来源提示 %d 条"), other))
	}
	return summary
}

func renderMultiImportCandidates(u *ui.Context, st *MultiImportModalState, cb MultiImportCallbacks, busy bool) {
	p := cb.Palette
	const rowHeight float32 = 52
	ui.List(u.Key(st.batchVersion), nil, len(st.Candidates)).
		FillWidth().Height(min(322, float32(len(st.Candidates))*(rowHeight+4))).Rows(func(item ui.ListRow) {
		candidate := &st.Candidates[item.Index]
		name, group, endpoint := multiImportDisplay(candidate.Session, cb.PrivacyMask)
		row := applyPressMicro(u, ui.ButtonBase(u.Key("multi-import-candidate")).Role(ui.RoleCheckBox).
			Label(name).Checked(candidate.Selected).Disabled(busy).Height(rowHeight).MarginBottom(4).
			FillWidth().Padding(0, 10).Gap(8).Radius(8).AlignItems(ui.Center))
		switch {
		case row.Pressed(), row.Hovered():
			row.Background(p.Hover)
		case candidate.Selected:
			row.Background(p.RowSelect)
		default:
			row.Background(p.SubSheet)
		}
		row.Children(func() {
			renderCheckSquare(u, p, candidate.Selected, p.Live)
			ui.Column(u).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(u).Gap(6).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(u, name).Grow(1).MinWidth(0).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary).
						SingleLine().Ellipsis("…").Tooltip(name)
					renderTaskBadge(u, multiImportSourceBadge(candidate.Session.Source), p.Dock, p.TextSecondary)
				})
				ui.Row(u).Gap(6).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(u, endpoint).Grow(1).MinWidth(0).Font(theme.ContextMono(u)).
						FontSize(11.5).TextColor(p.TextSecondary).SingleLine().TruncateMiddle().Tooltip(endpoint)
					renderTaskBadge(u, group, p.Dock, p.TextSecondary)
				})
			})
		})
		if row.Clicked() && !busy {
			candidate.Selected = !candidate.Selected
		}
	})
}

func multiImportSourceBadge(kind core.ImportSourceKind) string {
	switch kind {
	case core.ImportSourceAuto:
		return trUI("自动识别")
	case core.ImportSourceSSHConfig:
		return "SSH Config"
	case core.ImportSourceFinalShell:
		return "FinalShell"
	case core.ImportSourceXshell:
		return "Xshell"
	case core.ImportSourceTermiusJSON, core.ImportSourceTermiusCSV:
		return "Termius"
	case core.ImportSourceMobaXterm:
		return "MobaXterm"
	case core.ImportSourceSecureCRT:
		return "SecureCRT"
	case core.ImportSourceTabby:
		return "Tabby"
	case core.ImportSourceWindTerm:
		return "WindTerm"
	case core.ImportSourcePuTTYReg:
		return "PuTTY"
	default:
		return "SSH"
	}
}

func multiImportDisplay(s core.ImportedSession, mask bool) (name, group, endpoint string) {
	conn := s.ToConnection()
	name, group = conn.Name, conn.GroupName
	user, host := conn.Username, strings.Trim(conn.Host, "[]")
	if mask {
		name = redactEndpointLabel(name, user, host)
		group = redactEndpointLabel(group, user, host)
		user = "•••"
		// RedactDisplay partially masks business IPv4s. Hide DNS, IPv6
		// and loopback addresses here as well, before building the endpoint.
		if addr, err := netip.ParseAddr(host); err != nil || !addr.Is4() || addr.IsLoopback() {
			host = "•••"
		}
	}
	endpoint = vault.RedactDisplay(user+"@"+net.JoinHostPort(host, strconv.Itoa(conn.Port)), mask)
	return
}

func renderMultiImportFooter(u *ui.Context, st *MultiImportModalState, cb MultiImportCallbacks, busy bool) {
	p := cb.Palette
	renderTaskFooter(u, p, func() {
		count := 0
		for _, candidate := range st.Candidates {
			if candidate.Selected {
				count++
			}
		}
		all := count > 0 && count == len(st.Candidates)
		label := trUI("全选")
		if all {
			label = trUI("清空选择")
		}
		if taskAction(u, p, "multi-import-select-all", label, false, false, false, busy || len(st.Candidates) == 0).Clicked() {
			st.SelectAll(!all)
		}
		ui.Text(u, fmt.Sprintf(trUI("已选 %d 台"), count)).FontSize(12).TextColor(p.TextSecondary).Grow(1).MinWidth(0).SingleLine()
		if taskAction(u, p, "multi-import-cancel", trUI("取消"), false, false, false, busy).Clicked() {
			st.Open = false
			return
		}
		blocked := count == 0 || busy || cb.OnConfirmImport == nil
		if taskAction(u, p, "multi-import-confirm", trUI("导入所选主机"), true, false, st.Importing, blocked).Clicked() && !blocked && !st.Importing {
			cb.OnConfirmImport(st.SelectedSessions())
		}
	})
}
