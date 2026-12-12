package workspace

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/vault"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type filePaneState struct {
	list         ui.ListState
	selectedPath string
	readSerial   uint64
	needsListing bool
	cancel       context.CancelFunc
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

	if c.conflictPrompt != nil {
		select {
		case c.conflictPrompt <- struct{}{}:
			defer func() { <-c.conflictPrompt }()
		case <-ctx.Done():
			return mewosftp.ConflictAbort, false, ctx.Err()
		case <-c.closed:
			return mewosftp.ConflictAbort, false, context.Canceled
		}
	}
	ch := make(chan conflictReply, 1)
	c.PostTabUI(tab, func() {
		if ctx.Err() != nil {
			return
		}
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

func (p *filePaneState) cancelRead() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.readSerial++
	p.loading = false
}

func (c *Controller) startSessionSFTP(tab *SessionTab) {
	if tab.IsLocal || tab.State != SessionConnected || tab.DialRes == nil || tab.dialContext == nil || tab.SFTPSvc != nil || tab.remoteFilePane.loading {
		return
	}
	dial, res, dir := tab.dialContext, tab.DialRes, tab.RemoteCWD
	pane := &tab.remoteFilePane
	pane.cancelRead()
	serial := pane.readSerial
	pane.loading, pane.readError, tab.SFTPError = true, "", ""
	go func() {
		ctx, cancel := context.WithCancel(dial)
		timer := time.AfterFunc(20*time.Second, cancel)
		svc, err := mewosftp.NewSessionService(ctx, res.Client)
		if err == nil && dir == "" {
			dir, err = svc.Getwd()
			if err != nil || dir == "" {
				dir = "/"
				err = nil
			}
		}
		if !timer.Stop() || ctx.Err() != nil {
			err = errors.New(trUI("SFTP 通道连接超时"))
		}
		if err != nil {
			cancel()
			if svc != nil {
				_ = svc.Close()
			}
		}
		c.PostTabUI(tab, func() {
			if !c.isCurrentSSHDial(tab, dial) || dial.Err() != nil || tab.State != SessionConnected || serial != pane.readSerial {
				cancel()
				if svc != nil {
					go svc.Close()
				}
				return
			}
			pane.loading = false
			if err != nil {
				tab.SFTPError = vault.RedactDisplay(vault.SanitizeLogText(err.Error()), c.PrivacyMask)
				pane.readError = tab.SFTPError
				return
			}
			tab.SFTPSvc, tab.RemoteCWD = svc, dir
			if osc := tab.pendingTerminalDir(); osc != "" {
				dir = osc
				tab.lastOSC = osc
			}
			if c.StageMode == 1 && (tab.DetachedWin != nil || c.FocusedSession() == tab) {
				c.readSFTPDirectory(tab, dir, true, false)
			} else {
				pane.needsListing = true
				tab.RemoteCWD = dir
			}
			c.SaveWorkspaceSnapshotAsync()
		})
	}()
}

// Read OSC 7 only while rendering the file pane or resolving a paste.
// Manual SFTP navigation wins until the terminal actually changes directory.
func (tab *SessionTab) pendingTerminalDir() string {
	if tab.IsLocal || tab.PathEditMode {
		return ""
	}
	if term := tab.PrimaryTerminal(); term != nil {
		if dir := strings.TrimSpace(term.Dir()); strings.HasPrefix(dir, "/") && dir != tab.lastOSC {
			return dir
		}
	}
	return ""
}

func (tab *SessionTab) uploadDirectory() string {
	if dir := tab.pendingTerminalDir(); dir != "" {
		return dir
	}
	return tab.RemoteCWD
}

func (c *Controller) followTerminalDirectory(tab *SessionTab) {
	if tab.IsLocal || tab.SFTPSvc == nil || tab.State != SessionConnected {
		return
	}
	pane := &tab.remoteFilePane
	if dir := tab.pendingTerminalDir(); dir != "" {
		tab.lastOSC = dir
		if pane.needsListing || dir != tab.RemoteCWD || pane.loading && pane.targetDir != dir {
			c.readSFTPDirectory(tab, dir, true, false)
		}
	} else if pane.needsListing {
		c.readSFTPDirectory(tab, tab.RemoteCWD, true, false)
	}
}

// readSFTPDirectory owns one pane's navigation. A slower reply for an old path
// must not restore its list after the user has moved on.
func (c *Controller) readSFTPDirectory(tab *SessionTab, dir string, remote, refresh bool) {
	pane := tab.filePane(remote)
	svc := tab.SFTPSvc
	if remote && svc == nil {
		if refresh {
			c.PushToast(ToastError, trUI("SFTP 通道未就绪"))
		}
		return
	}
	if remote && dir == "" {
		dir = "."
	}
	pane.cancelRead()
	ctx, cancel := context.WithCancel(context.Background())
	pane.cancel = cancel
	serial := pane.readSerial
	pane.loading, pane.targetDir, pane.needsListing = true, dir, false
	go func() {
		defer cancel()
		var entries []mewosftp.FileEntry
		var err error
		if remote {
			entries, err = svc.ListRemoteDirContext(ctx, dir)
		} else {
			entries, err = mewosftp.ListLocalDir(dir)
		}
		c.PostTabUI(tab, func() {
			if pane.readSerial != serial || remote && tab.SFTPSvc != svc {
				return
			}
			pane.loading = false
			if err != nil {
				msg := vault.RedactDisplay(err.Error(), c.PrivacyMask)
				pane.readError = msg
				if remote {
					tab.SFTPError = msg
				}
				c.PushToast(ToastError, trUI("读取目录失败：")+msg)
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
				c.recordVisit(tab, dir)
			} else {
				tab.LocalCWD, tab.LocalFiles, tab.LocalMenus = dir, entries, make([]bool, len(entries))
				if tab.IsLocal {
					tab.RemoteCWD, tab.RemoteFiles = dir, entries
				}
			}
			if refresh {
				c.PushToast(ToastSuccess, trUI("目录已刷新"))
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
		return errors.New(trUI("请输入单个文件或文件夹名称"))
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
		st.Error = trUI("SFTP 通道未就绪")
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
					c.PushToast(ToastError, trUI("操作失败：")+st.Error)
				}
				return
			}
			st.Open = false
			subject := trUI("已创建")
			if kind == "rename" {
				subject = trUI("已重命名为")
			} else if kind == "delete" {
				subject = trUI("已删除")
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
