package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/storage"
	"mewossh/internal/vault"
)

var errTransferPaused = errors.New("已暂停")
var errTransferSkipped = errors.New("已跳过同名文件")

type transferRequest struct {
	core.TransferItem
	retry, allowTmp bool
	fallback        bool
	onDone          func(string, bool)
}

func (c *Controller) StartUploadFileToTab(tab *SessionTab, localPath, targetDir string, allowTmpFallback bool, onDone func(string, bool)) {
	c.queueTransfer(tab, transferRequest{TransferItem: core.TransferItem{Direction: "upload", LocalPath: localPath, RemotePath: path.Join(targetDir, filepath.Base(localPath))}, allowTmp: allowTmpFallback, onDone: onDone})
}

func (c *Controller) StartUploadTreeToTab(tab *SessionTab, localRoot, remoteRoot string, onDone func(string)) {
	req := transferRequest{TransferItem: core.TransferItem{Direction: "upload", IsDir: true, LocalPath: localRoot, RemotePath: remoteRoot}}
	if onDone != nil {
		req.onDone = func(dest string, _ bool) { onDone(dest) }
	}
	c.queueTransfer(tab, req)
}

func (c *Controller) DownloadRemoteFileFromTab(tab *SessionTab, entry mewosftp.FileEntry, saveDest string) {
	c.queueTransfer(tab, transferRequest{TransferItem: core.TransferItem{Direction: "download", IsDir: entry.IsDir, LocalPath: saveDest, RemotePath: entry.FullPath, TotalBytes: entry.SizeBytes}})
}

func (c *Controller) StartDownloadTreeFromTab(tab *SessionTab, entry mewosftp.FileEntry, localRoot string) {
	entry.IsDir = true
	c.DownloadRemoteFileFromTab(tab, entry, localRoot)
}

// Capture the channel and paths on the UI thread. Only running jobs own a
// control; history and retries use the session ID rather than retaining tabs.
func (c *Controller) queueTransfer(tab *SessionTab, req transferRequest) {
	if tab == nil || tab.IsLocal || tab.SFTPSvc == nil {
		return
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	req.SessionID, req.HostName = tab.ID, tab.Title
	req.Status, req.ErrorMsg, req.Paused = core.TransferQueued, "", false
	req.DoneBytes, req.SpeedBps, req.DoneFiles, req.Resumed = 0, 0, 0, false
	if !req.IsDir {
		req.TotalFiles = 1
	} else {
		req.TotalBytes, req.TotalFiles, req.CurrentFile = 0, 0, ""
	}
	c.TransfersMu.Lock()
	if req.retry {
		i := c.transferIndexLocked(req.ID)
		if i < 0 || c.transferCtrl[req.ID] != nil || (c.Transfers[i].Status != core.TransferPaused && c.Transfers[i].Status != core.TransferFailed) {
			c.TransfersMu.Unlock()
			cancel(nil)
			return
		}
		c.Transfers[i] = req.TransferItem
	} else {
		req.ID = storage.NewID("xf")
		c.Transfers = slices.Insert(c.Transfers, 0, req.TransferItem)
	}
	c.transferCtrl[req.ID] = cancel
	c.TransfersMu.Unlock()
	c.ShowTransfers = true
	go func(svc *mewosftp.Service) {
		defer cancel(nil)
		err := svc.WithTransfer(ctx, func(worker context.Context, job *mewosftp.Service) error {
			release := c.acquireTransferWakeLock()
			defer release()
			req.Status = core.TransferRunning
			c.publishTransfer(req.TransferItem)
			return c.executeTransfer(worker, job, tab, &req)
		})
		req.SpeedBps = 0
		switch {
		case err == nil:
			req.Status = core.TransferDone
			req.DoneBytes, req.DoneFiles = req.TotalBytes, req.TotalFiles
			req.CurrentFile = ""
		case errors.Is(context.Cause(ctx), errTransferPaused):
			req.Status, req.Paused, req.ErrorMsg = core.TransferPaused, true, errTransferPaused.Error()
		case errors.Is(err, errTransferSkipped):
			req.Status, req.ErrorMsg = core.TransferCanceled, err.Error()
		case errors.Is(err, context.Canceled):
			req.Status, req.ErrorMsg = core.TransferCanceled, trUI("已取消")
		default:
			req.Status, req.ErrorMsg = core.TransferFailed, vault.SanitizeLogText(err.Error())
		}
		c.publishTransfer(req.TransferItem)
		c.PostTabUI(tab, func() {
			if tab.SFTPSvc != svc {
				return
			}
			op := trUI("上传")
			if req.Direction == "download" {
				op = trUI("下载")
			}
			if req.IsDir {
				op = trUI("文件夹") + op
			}
			if req.Status == core.TransferFailed {
				c.PushToast(ToastError, op+trUI("失败：")+vault.RedactDisplay(req.ErrorMsg, c.PrivacyMask))
			} else if req.Status == core.TransferDone {
				c.PushToast(ToastSuccess, op+trUI("完成：")+vault.RedactDisplay(filepath.Base(req.LocalPath), c.PrivacyMask))
				if req.Direction == "upload" {
					c.readSFTPDirectory(tab, tab.RemoteCWD, true, false)
					if req.onDone != nil {
						req.onDone(req.RemotePath, req.fallback)
					}
				} else {
					c.readSFTPDirectory(tab, tab.LocalCWD, false, false)
				}
			}
		})
	}(tab.SFTPSvc)
}

func (c *Controller) transferIndexLocked(id string) int {
	return slices.IndexFunc(c.Transfers, func(x core.TransferItem) bool { return x.ID == id })
}

func (c *Controller) publishTransfer(item core.TransferItem) {
	c.TransfersMu.Lock()
	if i := c.transferIndexLocked(item.ID); i >= 0 {
		c.Transfers[i] = item
	}
	if item.Status != core.TransferRunning {
		delete(c.transferCtrl, item.ID)
	}
	c.TransfersMu.Unlock()
	c.PostUI(func() {})
}

func (c *Controller) PauseTransfer(id string) {
	c.TransfersMu.Lock()
	defer c.TransfersMu.Unlock()
	if cancel := c.transferCtrl[id]; cancel != nil {
		cancel(errTransferPaused)
	}
}

func (c *Controller) CancelTransfer(id string) {
	c.TransfersMu.Lock()
	defer c.TransfersMu.Unlock()
	if cancel := c.transferCtrl[id]; cancel != nil {
		cancel(context.Canceled)
		return
	}
	if i := c.transferIndexLocked(id); i >= 0 && c.Transfers[i].Status == core.TransferPaused {
		x := &c.Transfers[i]
		x.Status, x.Paused, x.ErrorMsg = core.TransferCanceled, false, trUI("已取消")
	}
}

func (c *Controller) ResumeOrRetryTransfer(id string) {
	c.TransfersMu.Lock()
	i := c.transferIndexLocked(id)
	if i < 0 {
		c.TransfersMu.Unlock()
		return
	}
	item := c.Transfers[i]
	c.TransfersMu.Unlock()
	for _, tab := range c.Sessions {
		if tab.ID == item.SessionID && tab.SFTPSvc != nil && tab.State == SessionConnected {
			c.queueTransfer(tab, transferRequest{TransferItem: item, retry: true})
			return
		}
	}
	c.PushToast(ToastError, trUI("请先恢复原会话的 SFTP 连接"))
}

func (c *Controller) executeTransfer(ctx context.Context, job *mewosftp.Service, tab *SessionTab, r *transferRequest) error {
	var start, lastPost time.Time
	report := func(transferred int64) {
		now := time.Now()
		if start.IsZero() {
			start = now
		}
		if now.Sub(lastPost) < 160*time.Millisecond {
			return
		}
		lastPost = now
		r.SpeedBps = int64(float64(transferred) / max(now.Sub(start).Seconds(), 0.05))
		c.publishTransfer(r.TransferItem)
	}
	upload := r.Direction == "upload"
	opts := mewosftp.TransferOptions{Resume: r.retry || r.IsDir, KeepPartOnCancel: true}
	resolve := c.sftpConflictPrompt(tab)
	if r.IsDir {
		progress := func(p mewosftp.TreeProgress) {
			r.DoneBytes, r.TotalBytes, r.DoneFiles, r.TotalFiles = p.DoneBytes, p.TotalBytes, p.DoneFiles, p.TotalFiles
			r.CurrentFile, r.Resumed = p.CurrentFile, p.ResumedAny
			report(p.TransferredBytes)
		}
		var p mewosftp.TreeProgress
		var err error
		if upload {
			p, err = job.UploadTree(ctx, r.LocalPath, r.RemotePath, opts, resolve, progress)
		} else {
			p, err = job.DownloadTree(ctx, r.RemotePath, r.LocalPath, opts, resolve, progress)
		}
		if err == nil {
			progress(p)
		}
		if p.SkippedSymlinks > 0 {
			r.ErrorMsg = fmt.Sprintf(trUI("跳过 %d 个链接"), p.SkippedSymlinks)
		}
		return err
	}

	// Refresh both sides on retry: an old size or timestamp is not a version.
	local, localErr := os.Stat(r.LocalPath)
	remote, remoteErr := job.StatRemote(r.RemotePath)
	source, sourceErr, dest, destErr := remote, remoteErr, local, localErr
	if upload {
		source, sourceErr, dest, destErr = local, localErr, remote, remoteErr
	}
	if sourceErr != nil {
		return sourceErr
	}
	if !source.Mode().IsRegular() {
		return mewosftp.ErrNotRegular
	}
	r.TotalBytes = source.Size()
	if destErr == nil {
		if dest.IsDir() {
			return errors.New(trUI("目标已是文件夹"))
		}
		act, _, err := job.ResolveConflict(ctx, resolve, mewosftp.ConflictPrompt{
			Direction: r.Direction, RelPath: path.Base(r.RemotePath), LocalPath: r.LocalPath, RemotePath: r.RemotePath,
			LocalSize: local.Size(), RemoteSize: remote.Size(), LocalMTime: local.ModTime(), RemoteMTime: remote.ModTime(),
		})
		if err != nil {
			return err
		}
		if act == mewosftp.ConflictSkip || act == mewosftp.ConflictAbort {
			return errTransferSkipped
		}
		opts.Resume = act == mewosftp.ConflictResume
		if act == mewosftp.ConflictRename {
			if upload {
				next, err := job.NextAvailableRemotePath(r.RemotePath)
				if err != nil {
					return err
				}
				r.RemotePath = next
			} else {
				next, err := mewosftp.NextAvailableLocalPath(r.LocalPath)
				if err != nil {
					return err
				}
				r.LocalPath = next
			}
		}
	} else if !errors.Is(destErr, os.ErrNotExist) && !(upload && r.allowTmp && mewosftp.IsPermissionDeniedError(destErr)) {
		return destErr
	}
	var offset int64
	progress := func(done, total int64) {
		if start.IsZero() {
			offset = done
		}
		r.DoneBytes, r.TotalBytes, r.Resumed = done, total, offset > 0
		report(done - offset)
	}
	var err error
	if !upload {
		r.Resumed, err = job.DownloadFileOpts(ctx, r.RemotePath, r.LocalPath, opts, progress)
		return err
	}
	r.Resumed, err = job.UploadFileOpts(ctx, r.LocalPath, r.RemotePath, opts, progress)
	if err != nil && r.allowTmp && mewosftp.IsPermissionDeniedError(err) && path.Dir(r.RemotePath) != "/tmp" {
		tmp := path.Join("/tmp", filepath.Base(r.LocalPath))
		start, lastPost = time.Time{}, time.Time{}
		opts.Resume = false
		r.Resumed, err = job.UploadFileOpts(ctx, r.LocalPath, tmp, opts, progress)
		if err == nil {
			r.RemotePath, r.fallback = tmp, true
		}
	}
	return err
}
