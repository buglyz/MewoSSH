package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui/editor"
)

const clipboardPNGFormat = transfer.Format("image/png")

type PendingPasteDialog struct {
	Tab       *SessionTab
	Term      *terminal.Terminal
	RawText   string
	LineCount int
	Dangerous bool
}

var scrollbackSizes = []int{2, 5, 10, 20}

func (c *Controller) scrollbackMiB() int {
	for _, n := range scrollbackSizes {
		if c.Prefs.TermScrollbackMiB == n {
			return n
		}
	}
	return 10
}

func (c *Controller) buildTerminalOptions(tab *SessionTab, conn io.ReadWriteCloser, localDir string) terminal.Options {
	lightTh, darkTh := c.buildTerminalThemes()

	opts := terminal.Options{
		Scrollback:      c.scrollbackMiB() << 20,
		Conn:            conn,
		Dir:             localDir,
		Font:            c.terminalFont(),
		Theme:           lightTh,
		DarkTheme:       darkTh,
		Cursor:          c.terminalCursorStyle(),
		NoBlink:         !c.Prefs.TermCursorBlink,
		Transparent:     true,
		Padding:         terminal.Padding{X: 18, Y: 14},
		MinimumContrast: c.Prefs.TermMinContrast,
		ClipboardRead:   terminal.ClipboardAsk,
		OnZoom:          c.zoomTerminalFont,
		OnClipboardRequest: func(req terminal.ClipboardRequest) {
			if req.List {
				req.Allow()
				return
			}
			reqCopy := req
			tab.ClipboardReq = &reqCopy
		},
		OnSearch: func(s terminal.SearchStatus) {
			c.TermFindStatus = s
		},
		OpenLink: func(link string) bool {
			return c.handleTerminalOpenLink(tab, link)
		},
		OnDrop: func(paths []string) bool {
			if tab.IsLocal || len(paths) == 0 {
				return false
			}
			c.uploadDroppedOrPastedPaths(tab, tab.PrimaryTerminal(), paths, true)
			return true
		},
		OnPaste: func(d transfer.Data) bool {
			return c.handleTerminalPaste(tab, d)
		},
	}
	return opts
}

func (c *Controller) handleTerminalPaste(tab *SessionTab, d transfer.Data) bool {
	c.Vault.TouchActivity()
	term := tab.PrimaryTerminal()
	if term == nil {
		return false
	}

	// 1. Remote session: intercept pasted files/folders from system file manager
	if !tab.IsLocal {
		if files, err := d.Files(); err == nil && len(files) > 0 {
			c.uploadDroppedOrPastedPaths(tab, term, files, true)
			return true
		}

		// 2. Remote session: intercept clipboard PNG screenshots and stream to remote CWD (/tmp fallback)
		if pngBytes, err := d.Read(clipboardPNGFormat); err == nil && len(pngBytes) > 0 {
			if tab.SFTPSvc == nil {
				c.PushToast(ToastError, trUI("请在 SFTP 连接就绪后重新粘贴"))
				return true
			}
			fileName := fmt.Sprintf("clipboard-%s.png", time.Now().Format("20060102-150405"))
			targetDir := tab.uploadDirectory()
			if targetDir == "" {
				targetDir = "/tmp"
			}
			svc := tab.SFTPSvc
			tid := c.PushToast(ToastLoading, trUI("正在上传截图 ")+fileName)
			go func() {
				release := c.acquireTransferWakeLock()
				defer release()
				remotePath, usedFallback, uErr := svc.UploadBytesWithTmpFallback(context.Background(), pngBytes, targetDir, fileName)
				c.PostUI(func() {
					if tab.SFTPSvc != svc {
						c.DismissToast(tid)
						return
					}
					if uErr != nil {
						c.FinishToast(tid, ToastError, trUI("截图上传失败: ")+uErr.Error())
						return
					}
					escaped := mewosftp.ShellQuotePOSIX(remotePath)
					term.Paste(escaped)
					if usedFallback {
						c.FinishToast(tid, ToastSuccess, trUI("截图已上传到临时目录：")+remotePath)
					} else {
						c.FinishToast(tid, ToastSuccess, trUI("已上传截图 ")+fileName)
						c.NavigateRemoteDir(tab, tab.RemoteCWD)
					}
				})
			}()
			return true
		}
	}

	// 3. Multi-line text paste confirmation guard (MOD-04 / UI-OV-10)
	if c.Prefs.ConfirmMultilinePaste {
		if rawBytes, err := d.Read(transfer.Text); err == nil && len(rawBytes) > 0 {
			txt := string(rawBytes)
			if strings.Contains(txt, "\n") {
				lines := strings.Split(strings.TrimRight(txt, "\r\n"), "\n")
				c.PendingPaste = &PendingPasteDialog{
					Tab:       tab,
					Term:      term,
					RawText:   txt,
					LineCount: max(1, len(lines)),
					Dangerous: core.IsDangerousCommand(txt),
				}
				return true
			}
		}
	}

	return false
}

func (c *Controller) uploadDroppedOrPastedPaths(tab *SessionTab, term *terminal.Terminal, localPaths []string, insertIntoTerm bool) {
	if tab == nil || tab.IsLocal || len(localPaths) == 0 {
		return
	}
	if tab.SFTPSvc == nil {
		c.PushToast(ToastError, trUI("请在 SFTP 连接就绪后重新上传"))
		return
	}
	svc := tab.SFTPSvc
	targetDir := tab.uploadDirectory()
	if targetDir == "" {
		targetDir = "/tmp"
	}

	localPaths = append([]string(nil), localPaths...)
	go func() {
		type entry struct {
			path string
			dir  bool
		}
		entries := make([]entry, 0, len(localPaths))
		for _, localPath := range localPaths {
			if fi, err := os.Stat(localPath); err == nil {
				entries = append(entries, entry{localPath, fi.IsDir()})
			}
		}
		c.PostTabUI(tab, func() {
			if c.sessionTabIndex(tab) <= 0 || tab.SFTPSvc != svc {
				return
			}
			for _, e := range entries {
				pastePath := func(donePath string) {
					if insertIntoTerm && term != nil {
						term.Paste(mewosftp.ShellQuotePOSIX(donePath) + " ")
					}
				}
				if e.dir {
					remoteRoot := path.Join(targetDir, filepath.Base(e.path))
					c.StartUploadTreeToTab(tab, e.path, remoteRoot, pastePath)
					continue
				}
				c.StartUploadFileToTab(tab, e.path, targetDir, true, func(donePath string, fallback bool) {
					pastePath(donePath)
					if fallback {
						c.ActionBanner = trUI("当前目录无写权限，文件已自动上传至 ") + donePath
					}
				})
			}
		})
	}()
}

// handleTerminalOpenLink intercepts Ctrl+Click on remote/local file paths printed in terminal output
// (including optional :line:col suffix) and opens them directly in the built-in editor.
func (c *Controller) handleTerminalOpenLink(tab *SessionTab, rawLink string) bool {
	if tab == nil || rawLink == "" {
		return false
	}
	lower := strings.ToLower(rawLink)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return false // Let system browser handle web URLs
	}

	filePath, line, col := splitFileLineCol(rawLink)
	if filePath == "" {
		return false
	}

	if tab.IsLocal {
		target := filePath
		if !filepath.IsAbs(target) {
			target = filepath.Join(tab.LocalCWD, target)
		}
		st, err := os.Stat(target)
		if err != nil || st.IsDir() {
			return false
		}
		c.OpenFileInEditorAt(tab, mewosftp.FileEntry{
			Name:      filepath.Base(target),
			FullPath:  target,
			SizeBytes: st.Size(),
		}, false, line, col)
		return true
	}

	if tab.SFTPSvc == nil {
		return false
	}
	svc, base := tab.SFTPSvc, tab.uploadDirectory()
	go func() {
		target := filePath
		if strings.HasPrefix(target, "~/") {
			wd, err := svc.Getwd()
			if err != nil {
				return
			}
			target = path.Join(wd, target[2:])
		} else if !strings.HasPrefix(target, "/") {
			target = path.Join("/", base, target)
		}
		st, err := svc.StatRemote(target)
		if err != nil || st.IsDir() {
			return
		}
		c.PostTabUI(tab, func() {
			if tab.SFTPSvc != svc {
				return
			}
			c.OpenFileInEditorAt(tab, mewosftp.FileEntry{Name: path.Base(target), FullPath: target, SizeBytes: st.Size()}, true, line, col)
		})
	}()
	return true
}

func splitFileLineCol(raw string) (filePath string, line, col int) {
	s := strings.TrimSpace(raw)
	line, col = 1, 1
	// Keep Windows drive letter C:\ intact while stripping trailing :line or :line:col
	parts := strings.Split(s, ":")
	if len(parts) >= 3 {
		if l, err1 := strconv.Atoi(parts[len(parts)-2]); err1 == nil {
			if c, err2 := strconv.Atoi(parts[len(parts)-1]); err2 == nil {
				return strings.Join(parts[:len(parts)-2], ":"), max(1, l), max(1, c)
			}
		}
	}
	if len(parts) >= 2 {
		if l, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
			prefix := strings.Join(parts[:len(parts)-1], ":")
			if prefix != "" && len(prefix) > 1 {
				return prefix, max(1, l), 1
			}
		}
	}
	return s, 1, 1
}

func jumpEditorToLine(st *editor.State, line, col int) {
	if st == nil || line <= 0 && col <= 1 {
		return
	}
	pos := editor.Pos{Line: max(0, line-1), Col: max(0, col-1)}
	st.GoTo(pos)
	st.ScrollTo(max(0, line-1))
}
