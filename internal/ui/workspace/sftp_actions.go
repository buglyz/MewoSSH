package workspace

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type filePaneState struct {
	list         ui.ListState
	selectedPath string
	readSerial   uint64
	loading      bool
	targetDir    string
	readError    string

	// Keep filtering out of the row builder and reuse the index across pointer frames.
	filterSource *mewosftp.FileEntry
	filterLen    int
	filterQuery  string
	showHidden   bool
	visible      []int
}

func (p *filePaneState) visibleFiles(items []mewosftp.FileEntry, query string, showHidden bool) []int {
	if len(items) == 0 {
		p.filterSource, p.filterLen, p.visible = nil, 0, nil
		return nil
	}
	if p.filterSource != &items[0] || p.filterLen != len(items) || p.filterQuery != query || p.showHidden != showHidden {
		p.filterSource, p.filterLen, p.filterQuery, p.showHidden = &items[0], len(items), query, showHidden
		p.visible = p.visible[:0]
		for i, it := range items {
			if it.IsParent || (showHidden || !strings.HasPrefix(it.Name, ".")) && (query == "" || strings.Contains(strings.ToLower(it.Name), query)) {
				p.visible = append(p.visible, i)
			}
		}
	}
	return p.visible
}

func (tab *SessionTab) filePane(remote bool) *filePaneState {
	if remote && !tab.IsLocal {
		return &tab.remoteFilePane
	}
	return &tab.localFilePane
}

func (tab *SessionTab) fileDirectory(remote bool) string {
	if remote && !tab.IsLocal {
		return tab.RemoteCWD
	}
	return tab.LocalCWD
}

func (tab *SessionTab) sftpRefreshing() bool {
	return tab.remoteFilePane.loading || tab.localFilePane.loading
}

func (c *Controller) sftpWindow(tab *SessionTab) *mygo.Window {
	if tab.DetachedWin != nil && !tab.DetachedWin.IsDestroyed() {
		return tab.DetachedWin
	}
	return c.Win
}

func (c *Controller) sftpConflictPrompt(tab *SessionTab) mewosftp.ConflictResolver {
	return func(ctx context.Context, p mewosftp.ConflictPrompt) (mewosftp.ConflictAction, bool, error) {
		return c.resolveSFTPConflict(ctx, tab, p)
	}
}

func (c *Controller) resolveSFTPConflict(ctx context.Context, tab *SessionTab, prompt mewosftp.ConflictPrompt) (mewosftp.ConflictAction, bool, error) {
	switch c.effectiveSFTPConflictPolicy() {
	case "overwrite":
		return mewosftp.ConflictOverwrite, true, nil
	case "skip":
		return mewosftp.ConflictSkip, true, nil
	}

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

// readSFTPDirectory owns one pane's navigation. A slower reply for an old path
// must not restore its list after the user has moved on.
func (c *Controller) readSFTPDirectory(tab *SessionTab, dir string, remote, refresh bool) {
	pane := tab.filePane(remote)
	svc := tab.SFTPSvc
	if remote && svc == nil {
		if refresh {
			c.PushToast(ToastError, "SFTP 通道未就绪")
		}
		return
	}
	if remote && dir == "" {
		dir = "."
	}
	pane.readSerial++
	serial := pane.readSerial
	pane.loading, pane.targetDir = true, dir
	go func() {
		var entries []mewosftp.FileEntry
		var err error
		if remote {
			entries, err = svc.ListRemoteDir(dir)
		} else {
			entries, err = mewosftp.ListLocalDir(dir)
		}
		c.PostTabUI(tab, func() {
			if pane.readSerial != serial {
				return
			}
			pane.loading = false
			if err != nil {
				msg := vault.RedactDisplay(err.Error(), c.PrivacyMask)
				pane.readError = msg
				if remote {
					tab.SFTPError = msg
				}
				c.PushToast(ToastError, "读取目录失败："+msg)
				return
			}
			pane.readError = ""
			if dir != tab.fileDirectory(remote) {
				pane.selectedPath = ""
				pane.list = ui.ListState{}
			}
			if remote {
				tab.SFTPError = ""
				tab.RemoteCWD, tab.RemoteFiles, tab.RemoteMenus = dir, entries, make([]bool, len(entries))
			} else {
				tab.LocalCWD, tab.LocalFiles, tab.LocalMenus = dir, entries, make([]bool, len(entries))
				if tab.IsLocal {
					tab.RemoteCWD, tab.RemoteFiles = dir, entries
				}
			}
			if refresh {
				c.PushToast(ToastSuccess, "目录已刷新")
			}
		})
	}()
}

func (c *Controller) openSFTPEntry(tab *SessionTab, entry mewosftp.FileEntry, remote bool) {
	if entry.IsDir {
		c.readSFTPDirectory(tab, entry.FullPath, remote, false)
		return
	}
	c.OpenFileInEditor(tab, entry, remote)
}

func (c *Controller) showSFTPPrompt(tab *SessionTab, kind string, remote bool, oldPath, name string) {
	dir := tab.fileDirectory(remote)
	if kind == "rename" || kind == "delete" {
		if remote {
			dir = path.Dir(oldPath)
		} else {
			dir = filepath.Dir(oldPath)
		}
	}
	c.SFTPPromptModal = &SFTPPromptState{
		Open: true, Kind: kind, Tab: tab, IsRemote: remote, Dir: dir, OldPath: oldPath, InputName: name,
	}
}

func validateSFTPEntryName(name string, remote bool) error {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") ||
		(!remote && (!filepath.IsLocal(name) || filepath.Base(name) != name)) {
		return errors.New("请输入单个文件或文件夹名称")
	}
	return nil
}

func (c *Controller) submitSFTPPrompt(st *SFTPPromptState) {
	if !st.Open || st.Busy || st.Tab == nil {
		return
	}
	name := st.InputName
	if st.Kind != "delete" {
		if err := validateSFTPEntryName(name, st.IsRemote); err != nil {
			st.Error = err.Error()
			return
		}
	}
	tab, remote, dir, kind, oldPath := st.Tab, st.IsRemote, st.Dir, st.Kind, st.OldPath
	svc := tab.SFTPSvc
	if remote && svc == nil {
		st.Error = "SFTP 通道未就绪"
		return
	}
	st.Error, st.Busy = "", true
	target := filepath.Join(dir, name)
	if remote {
		target = path.Join(dir, name)
	}
	if kind == "rename" && target == oldPath {
		st.Busy, st.Open = false, false
		return
	}
	go func() {
		var err error
		if remote {
			switch kind {
			case "mkdir":
				err = svc.MkdirRemote(target)
			case "touch":
				err = svc.CreateEmptyRemoteFile(target)
			case "rename":
				err = svc.RenameRemote(oldPath, target)
			case "delete":
				err = svc.RemoveRemoteRecursive(oldPath)
			}
		} else {
			switch kind {
			case "mkdir":
				err = os.Mkdir(target, 0o755)
			case "touch":
				var f *os.File
				f, err = os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
				if err == nil {
					err = f.Close()
				}
			case "rename":
				err = os.Rename(oldPath, target)
			}
		}
		c.PostTabUI(tab, func() {
			st.Busy = false
			if err != nil {
				st.Error = vault.RedactDisplay(err.Error(), c.PrivacyMask)
				if !st.Open {
					c.PushToast(ToastError, "操作失败："+st.Error)
				}
				return
			}
			st.Open = false
			subject := "已创建"
			if kind == "rename" {
				subject = "已重命名为"
			} else if kind == "delete" {
				subject = "已删除"
			}
			c.PushToast(ToastSuccess, subject+" "+vault.RedactDisplay(name, c.PrivacyMask))
			pane := tab.filePane(remote)
			if dir == tab.fileDirectory(remote) && (!pane.loading || pane.targetDir == dir) {
				pane.selectedPath = target
				if kind == "delete" {
					pane.selectedPath = ""
				}
				c.readSFTPDirectory(tab, dir, remote, false)
			}
		})
	}()
}
