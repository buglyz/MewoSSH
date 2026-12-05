package workspace

import (
	"path"
	"path/filepath"
	"strings"

	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func sftpToolButton(u *ui.Context, p theme.Palette, key, label string, icon *ui.SVG, text, active, disabled bool) ui.Element {
	return sizedSFTPButton(u, p, key, label, icon, 28, text, active, disabled)
}

func sizedSFTPButton(u *ui.Context, p theme.Palette, key, label string, icon *ui.SVG, size float32, text, active, disabled bool) ui.Element {
	btn := applyPressMicro(ui.ButtonBase(u.Key(key)).MinWidth(size).Height(size).Padding(0, 6).
		Gap(5).Radius(6).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label).Disabled(disabled).Selected(active))
	col := p.TextSecondary
	switch {
	case disabled:
		col = p.TextMuted
	case btn.Pressed():
		btn.Background(p.RowSelect)
		col = p.TextPrimary
	case active:
		btn.Background(p.AccentSoft)
		col = p.Accent
		if btn.Hovered() {
			col = p.TextPrimary
		}
	case btn.Hovered() || btn.Focused():
		btn.Background(p.Hover)
		col = p.TextPrimary
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(u, icon).Size(16, 16).FontSize(16).TextColor(col)
		} else {
			ui.Spinner(u).Size(16, 16).FontSize(14).TextColor(p.Accent)
		}
		if text {
			ui.Text(u, label).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
		}
	})
	return btn
}

func (c *Controller) renderSFTPToolbar(u *ui.Context, p theme.Palette, tab *SessionTab, rightSide bool) {
	key := "sftp-" + tab.ID + "-"
	compact := compactWorkspace(u) && !rightSide
	isRemote := !tab.IsLocal && !(compact && tab.sftpLocalSide)
	size := float32(28)
	if compact {
		size = 42
	}
	button := func(id, label string, icon *ui.SVG, showText, active, disabled bool) ui.Element {
		return sizedSFTPButton(u, p, key+id, label, icon, size, showText, active, disabled)
	}
	unavailable := isRemote && tab.SFTPSvc == nil
	dir := tab.fileDirectory(isRemote)
	parent := path.Dir(dir)
	if !isRemote {
		parent = filepath.Dir(dir)
	}
	ui.Column(u).FillWidth().Padding(7, 9, 5, 9).Gap(4).Background(p.Island).
		BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).Children(func() {
		if compact && !tab.IsLocal {
			ui.Row(u).FillWidth().Height(size).Gap(6).AlignItems(ui.Center).Children(func() {
				if button("remote-pane", "远端", theme.IconServer, true, isRemote, false).Clicked() && !isRemote {
					tab.sftpLocalSide, tab.PathEditMode = false, false
				}
				if button("local-pane", "本机", theme.IconFolder, true, !isRemote, false).Clicked() && isRemote {
					tab.sftpLocalSide, tab.PathEditMode = true, false
				}
			})
		}
		openPath := func(target string) {
			if strings.TrimSpace(target) == "" {
				return
			}
			if isRemote && !path.IsAbs(target) {
				target = path.Join(dir, target)
			}
			if !isRemote && !filepath.IsAbs(target) {
				target = filepath.Join(dir, target)
			}
			tab.PathEditMode = false
			c.readSFTPDirectory(tab, target, isRemote, false)
		}
		ui.Row(u).FillWidth().Height(size).Gap(6).AlignItems(ui.Center).Children(func() {
			up := button("up", "上级目录", theme.IconFolderUp, false, false, unavailable || dir == parent)
			if up.Clicked() {
				c.readSFTPDirectory(tab, parent, isRemote, false)
			}
			if tab.PathEditMode {
				ui.Row(u).Grow(1).MinWidth(0).Height(size).Padding(0, 8).Radius(6).Background(p.SubSheet).
					Border(1, p.BorderStrong).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(u.Key(key+"path-input"), &tab.PathEditInput).
						Font(theme.ContextMono(u)).FontSize(11.5).Grow(1).MinWidth(0).AutoFocus().
						OnTextKey(func(k ui.TextKey) bool {
							switch k.Key {
							case ui.KeyEnter:
								openPath(k.Text())
								return true
							case ui.KeyEscape:
								tab.PathEditMode = false
								return true
							}
							return false
						})
				})
				if button("apply-path", "打开目录", theme.IconCheck, false, false, strings.TrimSpace(tab.PathEditInput) == "").Clicked() {
					openPath(tab.PathEditInput)
				}
				if closeButton(u, p, key+"cancel-path", "取消输入路径", size).Clicked() {
					tab.PathEditMode = false
				}
			} else {
				display := vault.RedactDisplay(dir, c.PrivacyMask)
				placeholder := "本机路径"
				if isRemote {
					placeholder = "远端路径"
				}
				if display == "" {
					display = placeholder
				}
				btn := applyPressMicro(ui.ButtonBase(u.Key(key+"path")).Grow(1).MinWidth(0).Height(size).
					Padding(0, 8).Gap(6).Radius(6).AlignItems(ui.Center).Clip().
					Background(p.SubSheet).Border(1, p.BorderSubtle).
					Label("编辑路径").Tooltip(display).Disabled(unavailable))
				if btn.Pressed() {
					btn.Background(p.RowSelect).Border(1, p.BorderStrong)
				} else if btn.Hovered() {
					btn.Background(p.Hover).Border(1, p.BorderStrong)
				}
				btn.Children(func() {
					col := p.TextPrimary
					if unavailable {
						col = p.TextMuted
					}
					ui.Icon(u, theme.IconFolder).Size(15, 15).FontSize(15).TextColor(col)
					ui.Text(u, display).Grow(1).MinWidth(0).Font(theme.ContextMono(u)).FontSize(11.5).
						TextColor(col).SingleLine().TruncateMiddle()
				})
				if btn.Clicked() {
					tab.PathEditInput, tab.PathEditMode = dir, true
				}
			}
			if !tab.PathEditMode {
				ui.Row(u).Width(104).Height(size).Padding(0, 7).Gap(5).Radius(6).Background(p.SubSheet).
					Border(1, p.BorderSubtle).AlignItems(ui.Center).Children(func() {
					ui.Icon(u, theme.IconSearch).Size(14, 14).FontSize(14).TextColor(p.TextSecondary)
					ui.TextInputBase(u.Key(key+"filter"), &tab.SFTPFilter).FontSize(11.5).Grow(1).MinWidth(0).
						Label("筛选文件").Placeholder("筛选文件").PlaceholderColor(p.TextMuted)
				})
			}
		})
		ui.Row(u).FillWidth().Height(size).Gap(3).AlignItems(ui.Center).Children(func() {
			working := unavailable || tab.filePane(isRemote).loading
			if button("mkdir", "新建文件夹", theme.IconFolderPlus, true, false, working).Clicked() {
				c.showSFTPPrompt(tab, "mkdir", isRemote, "", "")
			}
			if button("new", "新建文件", theme.IconPlus, false, false, working).Clicked() {
				c.showSFTPPrompt(tab, "touch", isRemote, "", "")
			}
			if isRemote {
				sftpToolDivider(u, p)
				if button("upload", "上传文件", theme.IconUpload, !rightSide && !compact, false, working).Clicked() {
					c.chooseSFTPUpload(tab, dir, false)
				}
				if button("upload-dir", "上传目录", theme.IconFolderUp, !rightSide && !compact, false, working).Clicked() {
					c.chooseSFTPUpload(tab, dir, true)
				}
			}
			ui.Spacer(u)
			eyes, hiddenLabel := theme.IconEyeOff, "显示隐藏文件"
			if tab.ShowHiddenFiles {
				eyes, hiddenLabel = theme.IconEye, "隐藏点文件"
			}
			if button("hidden", hiddenLabel, eyes, false, tab.ShowHiddenFiles, false).Clicked() {
				tab.ShowHiddenFiles = !tab.ShowHiddenFiles
			}
			refreshIcon, refreshLabel := theme.IconRefresh, "刷新目录"
			if tab.sftpRefreshing() {
				refreshIcon, refreshLabel = nil, "正在刷新目录"
			}
			if button("refresh", refreshLabel, refreshIcon, false, false, tab.sftpRefreshing()).Clicked() {
				c.RefreshSFTPTab(tab)
			}
			if compact {
				return
			}
			canChangeDock := rightSide || c.canDockFilesRight(u, tab)
			if isRemote || canChangeDock {
				sftpToolDivider(u, p)
			}
			if isRemote && button("dual", "双栏", theme.IconGrid, !rightSide, c.DualPaneSFTP && !rightSide, false).Clicked() {
				if rightSide {
					c.SftpRightSide = false
					c.DualPaneSFTP = true
				} else {
					c.DualPaneSFTP = !c.DualPaneSFTP
				}
			}
			if canChangeDock {
				layoutIcon, layoutLabel := theme.IconSplitRight, "停靠到右侧"
				if rightSide {
					layoutIcon, layoutLabel = theme.IconDockBottom, "停靠到底部"
				}
				if button("dock", layoutLabel, layoutIcon, false, false, false).Clicked() {
					c.SftpRightSide = !c.SftpRightSide
				}
			}
		})
	})
}

func (c *Controller) renderSFTPPullHandle(u *ui.Context, p theme.Palette, tab *SessionTab) {
	drag := ui.Row(u.Key("sftp-pull-"+tab.ID)).FillWidth().Height(6).Draggable(&tab.SFTPPullOffset, ui.DraggableOptions{})
	if dy := drag.DragOffset().Y; dy > 8 {
		bg := p.AccentSoft
		if dy >= 28 {
			bg = p.Accent
		}
		drag.Background(bg)
	}
	if _, dy, ended := drag.DragEnded(); ended {
		tab.SFTPPullOffset = ui.Point{}
		if dy >= 28 {
			c.RefreshSFTPTab(tab)
		}
	}
}

func sftpToolDivider(u *ui.Context, p theme.Palette) {
	ui.Box(u).Size(1, 15).Margin(0, 4).Background(p.BorderStrong)
}

func (c *Controller) chooseSFTPUpload(tab *SessionTab, dir string, directory bool) {
	win := c.sftpWindow(tab)
	go func() {
		title := "选择上传文件"
		if directory {
			title = "选择上传文件夹"
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: title, Multiple: !directory, Directory: directory,
		})
		if err != nil {
			return
		}
		for _, localPath := range paths {
			if directory {
				c.StartUploadTreeToTab(tab, localPath, path.Join(dir, filepath.Base(localPath)), nil)
			} else {
				c.StartUploadFileToTab(tab, localPath, dir, false, nil)
			}
		}
	}()
}
