package sftp

import (
	"bytes"
	"context"
	"crypto/rand"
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
	"unicode/utf8"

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
	ErrNotRegular    = errors.New("请选择普通文件")
	ErrStalledStream = errors.New("sftp: 连续 20 秒无字节进展，看门狗已熔断僵死通道")
)

type TextConflictError struct {
	RemotePath    string
	LatestContent string
	LatestModTime time.Time
}

func (e *TextConflictError) Error() string {
	return "文件已被外部修改，请核对差异"
}

type RemoteConflictError = TextConflictError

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

type LocalTextSnapshot struct {
	Path       string
	Content    string
	LineEnding string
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

func (s *Service) MkdirAllRemote(remotePath string) error {
	return s.client.MkdirAll(remotePath)
}

func (s *Service) LstatRemote(remotePath string) (os.FileInfo, error) {
	return s.client.Lstat(remotePath)
}

func (s *Service) RealPathRemote(remotePath string) (string, error) {
	return s.client.RealPath(remotePath)
}

func (s *Service) ReadRemoteDir(ctx context.Context, remotePath string) ([]os.FileInfo, error) {
	return s.client.ReadDirContext(ctx, remotePath)
}

// ReadSmallRemoteText rechecks size and type even when the caller already
// listed the file. It skips symlinks and limits the actual bytes read.
func (s *Service) ReadSmallRemoteText(remotePath string, limit int64) (string, error) {
	info, err := s.client.Lstat(remotePath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", ErrNotRegular
	}
	if info.Size() > limit {
		return "", ErrFileTooLarge
	}
	f, err := s.client.Open(remotePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := readText(f, limit)
	return string(raw), err
}

// WriteRemoteBytes keeps exclusive creation even if the destination appears
// between Lstat and OpenFile. Where supported, replace regular files atomically.
func (s *Service) WriteRemoteBytes(remotePath string, data []byte, overwrite bool) (created bool, err error) {
	info, err := s.client.Lstat(remotePath)
	if errors.Is(err, os.ErrNotExist) {
		f, err := s.client.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			// SFTP v3 may report a generic failure for an exclusive-open conflict.
			if !overwrite {
				if _, statErr := s.client.Lstat(remotePath); statErr == nil {
					return false, os.ErrExist
				}
			}
			return false, err
		}
		err = writeAndClose(f, data)
		return err == nil, err
	}
	if err != nil {
		return false, err
	}
	if !overwrite {
		return false, os.ErrExist
	}
	if !info.Mode().IsRegular() {
		return false, ErrNotRegular
	}
	if _, ok := s.client.HasExtension("posix-rename@openssh.com"); !ok {
		f, err := s.client.OpenFile(remotePath, os.O_WRONLY|os.O_TRUNC)
		if err != nil {
			return false, err
		}
		return false, writeAndClose(f, data)
	}
	tmp := path.Join(path.Dir(remotePath), ".mewossh-write-"+rand.Text())
	f, err := s.client.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return false, err
	}
	defer func() {
		if err != nil {
			_ = s.client.Remove(tmp)
		}
	}()
	if err = writeAndClose(f, data); err != nil {
		return false, err
	}
	if err = s.client.Chmod(tmp, info.Mode().Perm()); err != nil {
		return false, err
	}
	return false, s.client.PosixRename(tmp, remotePath)
}

func writeAndClose(f *pkgsftp.File, data []byte) error {
	_, err := f.Write(data)
	return errors.Join(err, f.Close())
}

func (s *Service) RenameRemote(oldPath, newPath string) error {
	// SFTP v3 RENAME refuses an existing destination; the POSIX extension
	// replaces it and is reserved for already authorized writeback.
	return s.client.Rename(oldPath, newPath)
}

func (s *Service) replaceRemote(oldPath, newPath string) error {
	if _, ok := s.client.HasExtension("posix-rename@openssh.com"); ok {
		return s.client.PosixRename(oldPath, newPath)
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
		if ch.Name() == "" || strings.ContainsAny(ch.Name(), "/\x00") {
			return errors.New("远端目录包含无效的子路径")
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
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = s.client.Remove(tmpRemote)
		return err
	}
	return s.replaceRemote(tmpRemote, remotePath)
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
	if !st.Mode().IsRegular() {
		return false, ErrNotRegular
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
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		if !opts.KeepPartOnCancel {
			_ = s.client.Remove(tmpRemote)
		}
		return resumed, err
	}

	return resumed, s.replaceRemote(tmpRemote, remotePath)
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
	if !rst.Mode().IsRegular() {
		return false, ErrNotRegular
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
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		if !opts.KeepPartOnCancel {
			_ = os.Remove(partPath)
		}
		return resumed, err
	}

	if err := os.Rename(partPath, localPath); err != nil {
		return resumed, err
	}
	return resumed, nil
}

// LoadRemoteTextFile safely loads a UTF-8/ASCII config or script file for mygo/ui/editor.
func (s *Service) LoadRemoteTextFile(remotePath string) (RemoteTextSnapshot, error) {
	st, err := s.client.Lstat(remotePath)
	if err == nil && st.Mode()&os.ModeSymlink != 0 {
		if remotePath, err = s.client.RealPath(remotePath); err == nil {
			st, err = s.client.Stat(remotePath)
		}
	}
	if err != nil {
		return RemoteTextSnapshot{}, err
	}
	if err = checkEditableFile(st); err != nil {
		return RemoteTextSnapshot{}, err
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
	return RemoteTextSnapshot{RemotePath: remotePath, Content: string(raw), LineEnding: textLineEnding(raw),
		Mode: st.Mode().Perm(), ModTime: st.ModTime()}, nil
}

// LoadLocalTextFile resolves symlinks so atomic writeback updates the file rather than replacing the link.
func LoadLocalTextFile(localPath string) (LocalTextSnapshot, error) {
	realPath, err := filepath.EvalSymlinks(localPath)
	if err != nil {
		return LocalTextSnapshot{}, err
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return LocalTextSnapshot{}, err
	}
	if err = checkEditableFile(info); err != nil {
		return LocalTextSnapshot{}, err
	}
	f, err := os.Open(realPath)
	if err != nil {
		return LocalTextSnapshot{}, err
	}
	defer f.Close()
	raw, err := readEditableText(f)
	if err != nil {
		return LocalTextSnapshot{}, err
	}
	return LocalTextSnapshot{Path: realPath, Content: string(raw), LineEnding: textLineEnding(raw)}, nil
}

func checkEditableFile(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return ErrNotRegular
	}
	if info.Size() > maxEditableBytes {
		return ErrFileTooLarge
	}
	return nil
}

func readEditableText(r io.Reader) ([]byte, error) {
	return readText(r, maxEditableBytes)
}

func readText(r io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, ErrFileTooLarge
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, ErrBinaryFile
	}
	return raw, nil
}

func textLineEnding(raw []byte) string {
	if bytes.Contains(raw, []byte("\r\n")) {
		return "CRLF"
	}
	return "LF"
}

func textPayload(content, eol string) string {
	if eol == "CRLF" {
		content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\n", "\r\n")
	}
	return content
}

// SaveRemoteTextFile checks contents even when the SFTP timestamp has not changed.
// A server without safe replacement support leaves the original file intact.
func (s *Service) SaveRemoteTextFile(snap RemoteTextSnapshot, newContent string, forceOverwrite bool) (RemoteTextSnapshot, error) {
	payload := textPayload(newContent, snap.LineEnding)
	if len(payload) > maxEditableBytes {
		return snap, ErrFileTooLarge
	}
	tmp := path.Join(path.Dir(snap.RemotePath), ".mewossh-edit-"+rand.Text())
	f, err := s.client.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return snap, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = s.client.Remove(tmp)
		}
	}()
	_, writeErr := f.Write([]byte(payload))
	closeErr := f.Close()
	if writeErr != nil {
		return snap, writeErr
	}
	if closeErr != nil {
		return snap, closeErr
	}
	latest, err := s.LoadRemoteTextFile(snap.RemotePath)
	if err != nil {
		return snap, err
	}
	if latest.RemotePath != snap.RemotePath {
		return snap, errors.New("目标已变为符号链接，请重新打开后编辑")
	}
	if latest.Content != snap.Content && !forceOverwrite {
		return snap, &TextConflictError{RemotePath: snap.RemotePath, LatestContent: latest.Content, LatestModTime: latest.ModTime}
	}
	if err := s.client.Chmod(tmp, latest.Mode); err != nil {
		return snap, err
	}
	if err := s.replaceRemote(tmp, snap.RemotePath); err != nil {
		return snap, err
	}
	committed = true
	snap.Content, snap.Mode = payload, latest.Mode
	if st, err := s.client.Stat(snap.RemotePath); err == nil {
		snap.ModTime = st.ModTime()
	}
	return snap, nil
}

func SaveLocalTextFile(snap LocalTextSnapshot, newContent string) (LocalTextSnapshot, error) {
	payload := textPayload(newContent, snap.LineEnding)
	if len(payload) > maxEditableBytes {
		return snap, ErrFileTooLarge
	}
	f, err := os.CreateTemp(filepath.Dir(snap.Path), ".mewossh-edit-*")
	if err != nil {
		return snap, err
	}
	defer os.Remove(f.Name())
	_, writeErr := io.WriteString(f, payload)
	closeErr := f.Close()
	if writeErr != nil {
		return snap, writeErr
	}
	if closeErr != nil {
		return snap, closeErr
	}
	latest, err := LoadLocalTextFile(snap.Path)
	if err != nil {
		return snap, err
	}
	if latest.Path != snap.Path {
		return snap, errors.New("目标已变为符号链接，请重新打开后编辑")
	}
	if latest.Content != snap.Content {
		return snap, &TextConflictError{LatestContent: latest.Content}
	}
	info, err := os.Stat(snap.Path)
	if err != nil {
		return snap, err
	}
	if err := os.Chmod(f.Name(), info.Mode().Perm()); err != nil {
		return snap, err
	}
	if err := os.Rename(f.Name(), snap.Path); err != nil {
		return snap, err
	}
	snap.Content = payload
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
				if done != total {
					return errors.New("传输期间源文件大小发生变化")
				}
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

	sizeText := "—"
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
