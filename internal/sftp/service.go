package sftp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	pkgsftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

const (
	maxEditableBytes = 10 * 1024 * 1024 // 10 MiB safety ceiling
	stallTimeout     = 20 * time.Second
)

var (
	ErrBinaryFile    = errors.New("二进制文件，请用对应的外部应用打开")
	ErrFileTooLarge  = errors.New("文件超过 10 MiB 文本编辑上限")
	ErrStalledStream = errors.New("sftp: 连续 20 秒无字节进展，看门狗已熔断僵死通道")
)

type RemoteConflictError struct {
	RemotePath    string
	LatestContent string
	LatestModTime time.Time
}

func (e *RemoteConflictError) Error() string {
	return fmt.Sprintf("远端文件 %s 已被外部进程修改，请先核对差异", e.RemotePath)
}

type FileEntry struct {
	Name      string
	FullPath  string
	IsParent  bool
	IsDir     bool
	IsCode    bool
	IsExec    bool
	SizeBytes int64
	SizeText  string
	PermText  string
	Octal     int
	ModTime   time.Time
	ModText   string
}

type RemoteTextSnapshot struct {
	RemotePath string
	Content    string
	LineEnding string // "LF" or "CRLF"
	Mode       os.FileMode
	ModTime    time.Time
}

type Service struct {
	client *pkgsftp.Client
}

func NewService(sshClient *gossh.Client) (*Service, error) {
	cli, err := pkgsftp.NewClient(
		sshClient,
		pkgsftp.UseConcurrentReads(true),
		pkgsftp.UseConcurrentWrites(true),
		pkgsftp.MaxPacket(32768),
	)
	if err != nil {
		return nil, err
	}
	return &Service{client: cli}, nil
}

func (s *Service) Close() error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Close()
}

func (s *Service) Getwd() (string, error) {
	return s.client.Getwd()
}

func (s *Service) ListRemoteDir(dir string) ([]FileEntry, error) {
	if dir == "" {
		dir = "."
	}
	infos, err := s.client.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]FileEntry, 0, len(infos)+1)
	if dir != "/" {
		entries = append(entries, FileEntry{
			Name:     "..",
			FullPath: path.Dir(strings.TrimRight(dir, "/")),
			IsParent: true,
			IsDir:    true,
			SizeText: "—",
			PermText: "drwxr-xr-x",
			Octal:    0o755,
			ModText:  "上级",
		})
	}
	for _, fi := range infos {
		entries = append(entries, toFileEntry(path.Join(dir, fi.Name()), fi))
	}
	sortEntries(entries)
	return entries, nil
}

func ListLocalDir(dir string) ([]FileEntry, error) {
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = home
		} else {
			dir = "."
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	dEntries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	var entries []FileEntry
	parent := filepath.Dir(abs)
	if parent != abs {
		entries = append(entries, FileEntry{
			Name:     "..",
			FullPath: parent,
			IsParent: true,
			IsDir:    true,
			SizeText: "—",
			PermText: "local",
			Octal:    0o755,
			ModText:  "上级",
		})
	}
	for _, de := range dEntries {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		fe := toFileEntry(filepath.Join(abs, de.Name()), fi)
		if fi.IsDir() {
			fe.PermText = "dir"
		} else {
			fe.PermText = "file"
		}
		entries = append(entries, fe)
	}
	sortEntries(entries)
	return entries, nil
}

func (s *Service) ChmodRemote(remotePath string, mode os.FileMode) error {
	return s.client.Chmod(remotePath, mode)
}

func (s *Service) StatRemote(remotePath string) (os.FileInfo, error) {
	return s.client.Stat(remotePath)
}

func (s *Service) MkdirRemote(remotePath string) error {
	return s.client.Mkdir(remotePath)
}

func (s *Service) RenameRemote(oldPath, newPath string) error {
	if err := s.client.PosixRename(oldPath, newPath); err == nil {
		return nil
	}
	return s.client.Rename(oldPath, newPath)
}

func (s *Service) CreateEmptyRemoteFile(remotePath string) error {
	f, err := s.client.OpenFile(remotePath, os.O_CREATE|os.O_WRONLY|os.O_EXCL)
	if err != nil {
		return err
	}
	return f.Close()
}

func (s *Service) RemoveRemote(remotePath string) error {
	return s.client.Remove(remotePath)
}

func (s *Service) RemoveRemoteRecursive(remotePath string) error {
	return s.removeRemoteDepth(remotePath, 0)
}

func (s *Service) removeRemoteDepth(p string, depth int) error {
	if depth > 32 {
		return errors.New("sftp: 删除目录层级超过安全上限 (32 层)")
	}
	fi, err := s.client.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.IsDir() || (fi.Mode()&os.ModeSymlink) != 0 {
		return s.client.Remove(p)
	}
	children, err := s.client.ReadDir(p)
	if err != nil {
		return err
	}
	for _, ch := range children {
		if ch.Name() == "." || ch.Name() == ".." {
			continue
		}
		if err := s.removeRemoteDepth(path.Join(p, ch.Name()), depth+1); err != nil {
			return err
		}
	}
	return s.client.RemoveDirectory(p)
}

type TransferOptions struct {
	Resume           bool
	KeepPartOnCancel bool
}

func IsPermissionDeniedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	var stErr *pkgsftp.StatusError
	if errors.As(err, &stErr) && stErr.Code == 3 { // SSH_FX_PERMISSION_DENIED
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "permission denied") || strings.Contains(msg, "eacces")
}

// UploadBytesWithTmpFallback writes in-memory bytes (such as clipboard PNG screenshots)
// to targetDir/fileName, falling back to /tmp/fileName on remote EACCES.
func (s *Service) UploadBytesWithTmpFallback(ctx context.Context, data []byte, targetDir, fileName string) (actualRemotePath string, usedFallback bool, err error) {
	if targetDir == "" {
		targetDir = "."
	}
	dst := path.Join(targetDir, fileName)
	err = s.uploadReader(ctx, bytes.NewReader(data), int64(len(data)), dst, nil)
	if err == nil {
		return dst, false, nil
	}
	if IsPermissionDeniedError(err) && targetDir != "/tmp" {
		fb := path.Join("/tmp", fileName)
		if fbErr := s.uploadReader(ctx, bytes.NewReader(data), int64(len(data)), fb, nil); fbErr == nil {
			return fb, true, nil
		}
	}
	return "", false, err
}

// UploadFileWithTmpFallback uploads a local file to targetDir, falling back to /tmp/<base> on permission denied.
func (s *Service) UploadFileWithTmpFallback(ctx context.Context, localPath, targetDir string, onProgress func(done, total int64)) (actualRemotePath string, usedFallback bool, err error) {
	base := filepath.Base(localPath)
	dst := path.Join(targetDir, base)
	err = s.UploadFile(ctx, localPath, dst, onProgress)
	if err == nil {
		return dst, false, nil
	}
	if IsPermissionDeniedError(err) && targetDir != "/tmp" {
		fb := path.Join("/tmp", base)
		if fbErr := s.UploadFile(ctx, localPath, fb, onProgress); fbErr == nil {
			return fb, true, nil
		}
	}
	return "", false, err
}

func (s *Service) uploadReader(ctx context.Context, r io.Reader, total int64, remotePath string, onProgress func(done, total int64)) error {
	_ = s.client.MkdirAll(path.Dir(remotePath))
	tmpRemote := remotePath + ".mewopart"
	out, err := s.client.OpenFile(tmpRemote, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	err = copyWithStallWatchdog(ctx, out, r, 0, total, func() { _ = out.Close() }, onProgress)
	_ = out.Close()
	if err != nil {
		_ = s.client.Remove(tmpRemote)
		return err
	}
	_ = s.client.Remove(remotePath)
	return s.RenameRemote(tmpRemote, remotePath)
}

// UploadFile streams a local file to remotePath via a temporary .mewopart file with a 20s stall watchdog.
func (s *Service) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(done, total int64)) error {
	_, err := s.UploadFileOpts(ctx, localPath, remotePath, TransferOptions{}, onProgress)
	return err
}

func (s *Service) UploadFileOpts(ctx context.Context, localPath, remotePath string, opts TransferOptions, onProgress func(done, total int64)) (resumed bool, err error) {
	in, err := os.Open(localPath)
	if err != nil {
		return false, err
	}
	defer in.Close()

	st, err := in.Stat()
	if err != nil {
		return false, err
	}
	total := st.Size()

	_ = s.client.MkdirAll(path.Dir(remotePath))
	tmpRemote := remotePath + ".mewopart"
	var offset int64
	if opts.Resume {
		if pst, sErr := s.client.Stat(tmpRemote); sErr == nil && pst.Size() > 0 && pst.Size() < total {
			if _, seekErr := in.Seek(pst.Size(), io.SeekStart); seekErr == nil {
				offset = pst.Size()
				resumed = true
			}
		}
	}

	flag := os.O_CREATE | os.O_WRONLY
	if resumed {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}
	out, err := s.client.OpenFile(tmpRemote, flag)
	if err != nil {
		return false, err
	}

	err = copyWithStallWatchdog(ctx, out, in, offset, total, func() { _ = out.Close() }, onProgress)
	_ = out.Close()
	if err != nil {
		if !opts.KeepPartOnCancel {
			_ = s.client.Remove(tmpRemote)
		}
		return resumed, err
	}

	_ = s.client.Remove(remotePath)
	return resumed, s.RenameRemote(tmpRemote, remotePath)
}

// DownloadFile downloads remotePath to localPath using a .mewopart file, supporting automatic breakpoint resume.
func (s *Service) DownloadFile(ctx context.Context, remotePath, localPath string, onProgress func(done, total int64)) (resumed bool, err error) {
	return s.DownloadFileOpts(ctx, remotePath, localPath, TransferOptions{Resume: true, KeepPartOnCancel: true}, onProgress)
}

func (s *Service) DownloadFileOpts(ctx context.Context, remotePath, localPath string, opts TransferOptions, onProgress func(done, total int64)) (resumed bool, err error) {
	rst, err := s.client.Stat(remotePath)
	if err != nil {
		return false, err
	}
	total := rst.Size()

	in, err := s.client.Open(remotePath)
	if err != nil {
		return false, err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return false, err
	}

	partPath := localPath + ".mewopart"
	var offset int64
	if opts.Resume {
		if pst, err := os.Stat(partPath); err == nil && pst.Size() > 0 && pst.Size() < total {
			offset = pst.Size()
			if _, err := in.Seek(offset, io.SeekStart); err == nil {
				resumed = true
			} else {
				offset = 0
			}
		}
	}

	flag := os.O_CREATE | os.O_WRONLY
	if resumed {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}
	out, err := os.OpenFile(partPath, flag, 0o644)
	if err != nil {
		return false, err
	}

	err = copyWithStallWatchdog(ctx, out, in, offset, total, func() { _ = in.Close() }, onProgress)
	_ = out.Close()
	if err != nil {
		if !opts.KeepPartOnCancel {
			_ = os.Remove(partPath)
		}
		return resumed, err
	}

	_ = os.Remove(localPath)
	if err := os.Rename(partPath, localPath); err != nil {
		return resumed, err
	}
	return resumed, nil
}

// LoadRemoteTextFile safely loads a UTF-8/ASCII config or script file for mygo/ui/editor.
func (s *Service) LoadRemoteTextFile(remotePath string) (RemoteTextSnapshot, error) {
	st, err := s.client.Stat(remotePath)
	if err != nil {
		return RemoteTextSnapshot{}, err
	}
	if st.Size() > maxEditableBytes {
		return RemoteTextSnapshot{}, ErrFileTooLarge
	}

	f, err := s.client.Open(remotePath)
	if err != nil {
		return RemoteTextSnapshot{}, err
	}
	defer f.Close()

	raw, err := readEditableText(f)
	if err != nil {
		return RemoteTextSnapshot{}, err
	}

	eol := "LF"
	if bytes.Contains(raw, []byte("\r\n")) {
		eol = "CRLF"
	}

	return RemoteTextSnapshot{
		RemotePath: remotePath,
		Content:    string(raw),
		LineEnding: eol,
		Mode:       st.Mode().Perm(),
		ModTime:    st.ModTime(),
	}, nil
}

// LoadLocalTextFile shares the workspace editor's text and size checks with SFTP.
func LoadLocalTextFile(localPath string) ([]byte, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if info.Size() > maxEditableBytes {
		return nil, ErrFileTooLarge
	}
	return readEditableText(f)
}

func readEditableText(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxEditableBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxEditableBytes {
		return nil, ErrFileTooLarge
	}
	if bytes.IndexByte(raw[:min(len(raw), 8192)], 0) >= 0 {
		return nil, ErrBinaryFile
	}
	return raw, nil
}

// SaveRemoteTextFile checks remote mtime for concurrent conflicts before atomic writeback + permission restore.
func (s *Service) SaveRemoteTextFile(snap RemoteTextSnapshot, newContent string, forceOverwrite bool) (RemoteTextSnapshot, error) {
	if !forceOverwrite {
		if curStat, err := s.client.Stat(snap.RemotePath); err == nil {
			if !snap.ModTime.IsZero() && !curStat.ModTime().Equal(snap.ModTime) {
				latest, lErr := s.LoadRemoteTextFile(snap.RemotePath)
				if lErr == nil && latest.Content != snap.Content {
					return snap, &RemoteConflictError{
						RemotePath:    snap.RemotePath,
						LatestContent: latest.Content,
						LatestModTime: curStat.ModTime(),
					}
				}
			}
		}
	}

	// Preserve CRLF if original file used CRLF and editor normalized lines
	payload := newContent
	if snap.LineEnding == "CRLF" && !strings.Contains(payload, "\r\n") {
		payload = strings.ReplaceAll(payload, "\n", "\r\n")
	}

	tmpPath := snap.RemotePath + ".mewotmp"
	f, err := s.client.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return snap, err
	}
	_, wErr := f.Write([]byte(payload))
	cErr := f.Close()
	if wErr != nil {
		_ = s.client.Remove(tmpPath)
		return snap, wErr
	}
	if cErr != nil {
		_ = s.client.Remove(tmpPath)
		return snap, cErr
	}

	if snap.Mode != 0 {
		_ = s.client.Chmod(tmpPath, snap.Mode)
	}
	if err := s.client.PosixRename(tmpPath, snap.RemotePath); err != nil {
		_ = s.client.Remove(snap.RemotePath)
		if rErr := s.client.Rename(tmpPath, snap.RemotePath); rErr != nil {
			return snap, rErr
		}
	}

	updatedStat, err := s.client.Stat(snap.RemotePath)
	if err == nil {
		snap.ModTime = updatedStat.ModTime()
	}
	snap.Content = newContent
	return snap, nil
}

func copyWithStallWatchdog(ctx context.Context, dst io.Writer, src io.Reader, initialOffset, total int64, abortIO func(), onProgress func(done, total int64)) error {
	var lastBeat atomic.Int64
	lastBeat.Store(time.Now().UnixNano())
	var stalled atomic.Bool

	doneCh := make(chan struct{})
	defer close(doneCh)

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-ctx.Done():
				abortIO()
				return
			case <-ticker.C:
				elapsed := time.Duration(time.Now().UnixNano() - lastBeat.Load())
				if elapsed > stallTimeout {
					stalled.Store(true)
					abortIO()
					return
				}
			}
		}
	}()

	buf := make([]byte, 64*1024)
	done := initialOffset
	if onProgress != nil {
		onProgress(done, total)
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		nr, rErr := src.Read(buf)
		if nr > 0 {
			lastBeat.Store(time.Now().UnixNano())
			nw, wErr := dst.Write(buf[:nr])
			done += int64(nw)
			lastBeat.Store(time.Now().UnixNano())
			if onProgress != nil {
				onProgress(done, total)
			}
			if wErr != nil {
				if stalled.Load() {
					return ErrStalledStream
				}
				return wErr
			}
			if nw != nr {
				return io.ErrShortWrite
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				return nil
			}
			if stalled.Load() {
				return ErrStalledStream
			}
			return rErr
		}
	}
}

func toFileEntry(fullPath string, fi os.FileInfo) FileEntry {
	name := fi.Name()
	isDir := fi.IsDir()
	mode := fi.Mode()
	oct := int(mode.Perm())
	ext := strings.ToLower(filepath.Ext(name))
	isCode := !isDir && (ext == ".conf" || ext == ".yml" || ext == ".yaml" || ext == ".json" || ext == ".toml" || ext == ".env" || ext == ".sh" || ext == ".go" || ext == ".py" || ext == ".js" || ext == ".ts" || ext == ".md" || ext == ".ini" || ext == ".service" || ext == ".log" || ext == ".txt")
	isExec := !isDir && (oct&0o111) != 0

	sizeText := "4.0 KiB"
	if !isDir {
		sizeText = FormatIECBytes(fi.Size())
	}

	modText := fi.ModTime().Format("15:04")
	if time.Since(fi.ModTime()) > 24*time.Hour {
		modText = fi.ModTime().Format("01-02")
	}

	return FileEntry{
		Name:      name,
		FullPath:  fullPath,
		IsDir:     isDir,
		IsCode:    isCode,
		IsExec:    isExec,
		SizeBytes: fi.Size(),
		SizeText:  sizeText,
		PermText:  mode.String(),
		Octal:     oct,
		ModTime:   fi.ModTime(),
		ModText:   modText,
	}
}

func sortEntries(entries []FileEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsParent != entries[j].IsParent {
			return entries[i].IsParent
		}
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

func FormatIECBytes(b int64) string {
	const (
		KiB = 1024
		MiB = 1024 * KiB
		GiB = 1024 * MiB
	)
	switch {
	case b >= GiB:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(GiB))
	case b >= MiB:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(MiB))
	case b >= KiB:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(KiB))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
