package sftp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"

	pkgsftp "github.com/pkg/sftp"
)

var transferBuffers = sync.Pool{New: func() any { return new([512 * 1024]byte) }}
var busyDestinations sync.Map
var errBusy = errors.New("该目标已有传输任务")
var errSourceChanged = errors.New("传输期间源文件发生变化")

// Legacy .mewopart files have no identity metadata. Compare the full prefix
// against the actual open source, including when size and mtime coincide.
func matchingPrefix(ctx context.Context, a, b io.ReaderAt, n int64) (bool, error) {
	x := transferBuffers.Get().(*[512 * 1024]byte)
	y := transferBuffers.Get().(*[512 * 1024]byte)
	defer transferBuffers.Put(x)
	defer transferBuffers.Put(y)
	for off := int64(0); off < n; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		count := min(n-off, int64(len(x)))
		if _, err := a.ReadAt(x[:count], off); err != nil {
			return false, err
		}
		if _, err := b.ReadAt(y[:count], off); err != nil {
			return false, err
		}
		if !bytes.Equal(x[:count], y[:count]) {
			return false, nil
		}
		off += count
	}
	return true, nil
}

func (s *Service) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(done, total int64)) error {
	_, err := s.UploadFileOpts(ctx, localPath, remotePath, TransferOptions{}, onProgress)
	return err
}

func (s *Service) UploadFileOpts(ctx context.Context, localPath, remotePath string, opts TransferOptions, onProgress func(done, total int64)) (resumed bool, err error) {
	err = s.WithTransfer(ctx, func(ctx context.Context, job *Service) error {
		in, err := os.Open(localPath)
		if err != nil {
			return err
		}
		defer in.Close()
		st, err := in.Stat()
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return ErrNotRegular
		}
		resumed, err = job.put(ctx, in, st.Size(), remotePath, opts, onProgress, func() error {
			now, err := in.Stat()
			if err != nil {
				return err
			}
			if now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
				return errSourceChanged
			}
			return nil
		})
		return err
	})
	return resumed, err
}

func (s *Service) uploadReader(ctx context.Context, r *bytes.Reader, total int64, remotePath string, onProgress func(done, total int64)) error {
	return s.WithTransfer(ctx, func(ctx context.Context, job *Service) error {
		_, err := job.put(ctx, r, total, remotePath, TransferOptions{}, onProgress, nil)
		return err
	})
}

type transferSource interface {
	io.ReadSeeker
	io.ReaderAt
}

func (s *Service) put(ctx context.Context, in transferSource, total int64, dest string, opts TransferOptions, progress func(int64, int64), check func() error) (bool, error) {
	key := "remote:" + path.Clean(dest)
	if s.ssh != nil {
		key = s.ssh.RemoteAddr().String() + ":" + s.ssh.User() + ":" + key
	}
	if _, loaded := busyDestinations.LoadOrStore(key, true); loaded {
		return false, errBusy
	}
	defer busyDestinations.Delete(key)
	_ = s.client.MkdirAll(path.Dir(dest))
	tmp := dest + ".mewopart"
	var offset int64
	st, err := s.client.Lstat(tmp)
	if err == nil {
		if !st.Mode().IsRegular() {
			return false, ErrNotRegular
		}
		if opts.Resume && st.Size() > 0 && st.Size() < total {
			part, err := s.client.Open(tmp)
			if err != nil {
				return false, err
			}
			match, err := matchingPrefix(ctx, in, part, st.Size())
			closeErr := part.Close()
			if err != nil {
				return false, err
			}
			if closeErr != nil {
				return false, closeErr
			}
			if match {
				offset = st.Size()
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	flags := os.O_WRONLY
	if offset == 0 {
		flags |= os.O_CREATE | os.O_TRUNC
	}
	out, err := s.client.OpenFile(tmp, flags)
	if err != nil {
		return false, err
	}
	if offset > 0 {
		// SFTP writes are positional. Some servers ignore SSH_FXF_APPEND.
		if _, err = in.Seek(offset, io.SeekStart); err == nil {
			_, err = out.Seek(offset, io.SeekStart)
		}
	}
	if err == nil {
		err = copyWithStallWatchdog(ctx, out, in, offset, total, func() { _ = s.client.Close() }, progress)
	}
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil && check != nil {
		err = check()
	}
	if err == nil {
		var end os.FileInfo
		end, err = s.client.Lstat(tmp)
		if err == nil && (!end.Mode().IsRegular() || end.Size() != total) {
			err = errors.New("上传临时文件长度或类型异常")
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if !opts.KeepPartOnCancel && ctx.Err() == nil {
			_ = s.client.Remove(tmp)
		}
		return offset > 0, err
	}
	return offset > 0, s.replaceRemote(tmp, dest)
}

func (s *Service) DownloadFile(ctx context.Context, remotePath, localPath string, onProgress func(done, total int64)) (bool, error) {
	return s.DownloadFileOpts(ctx, remotePath, localPath, TransferOptions{Resume: true, KeepPartOnCancel: true}, onProgress)
}

func (s *Service) DownloadFileOpts(ctx context.Context, remotePath, localPath string, opts TransferOptions, progress func(int64, int64)) (resumed bool, err error) {
	err = s.WithTransfer(ctx, func(ctx context.Context, job *Service) error {
		var e error
		resumed, e = job.get(ctx, remotePath, localPath, opts, progress)
		return e
	})
	return resumed, err
}

func (s *Service) get(ctx context.Context, remotePath, dest string, opts TransferOptions, progress func(int64, int64)) (bool, error) {
	key, err := filepath.Abs(dest)
	if err != nil {
		return false, err
	}
	if _, loaded := busyDestinations.LoadOrStore(key, true); loaded {
		return false, errBusy
	}
	defer busyDestinations.Delete(key)
	st, err := s.client.Stat(remotePath)
	if err != nil {
		return false, err
	}
	if !st.Mode().IsRegular() {
		return false, ErrNotRegular
	}
	total := st.Size()
	in, err := s.client.Open(remotePath)
	if err != nil {
		return false, err
	}
	defer in.Close()
	if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return false, err
	}
	tmp := dest + ".mewopart"
	var offset int64
	pst, err := os.Lstat(tmp)
	if err == nil {
		if !pst.Mode().IsRegular() {
			return false, ErrNotRegular
		}
		if opts.Resume && pst.Size() > 0 && pst.Size() < total {
			part, err := os.Open(tmp)
			if err != nil {
				return false, err
			}
			match, err := matchingPrefix(ctx, in, part, pst.Size())
			part.Close()
			if err != nil {
				return false, err
			}
			if match {
				offset = pst.Size()
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	flags := os.O_WRONLY
	if offset > 0 {
		if _, err = in.Seek(offset, io.SeekStart); err != nil {
			return false, err
		}
		flags |= os.O_APPEND
	} else {
		flags |= os.O_CREATE | os.O_TRUNC
	}
	out, err := os.OpenFile(tmp, flags, 0644)
	if err != nil {
		return false, err
	}
	err = copyWithStallWatchdog(ctx, out, in, offset, total, func() { _ = s.client.Close() }, progress)
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		var now os.FileInfo
		now, err = s.client.Stat(remotePath)
		if err == nil && (now.Size() != total || !now.ModTime().Equal(st.ModTime())) {
			err = errSourceChanged
		}
	}
	if err == nil {
		var end os.FileInfo
		end, err = os.Lstat(tmp)
		if err == nil && (!end.Mode().IsRegular() || end.Size() != total) {
			err = errors.New("下载临时文件长度或类型异常")
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if !opts.KeepPartOnCancel {
			_ = os.Remove(tmp)
		}
		return offset > 0, err
	}
	return offset > 0, os.Rename(tmp, dest)
}

// The channel watchdog covers the whole operation. WriteTo pipelines SFTP
// reads, while this side alone owns the destination and progress callback.
func copyWithStallWatchdog(ctx context.Context, dst io.Writer, src io.Reader, offset, total int64, abortIO func(), progress func(int64, int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if remote, ok := src.(*pkgsftp.File); ok && total-offset > 32768 {
		r, w := io.Pipe()
		defer r.Close()
		go func() { _, err := remote.WriteTo(w); _ = w.CloseWithError(err) }()
		stop := context.AfterFunc(ctx, func() { _ = r.CloseWithError(ctx.Err()); abortIO() })
		defer stop()
		src = r
	}
	done := offset
	if progress != nil {
		progress(done, total)
	}
	buf := transferBuffers.Get().(*[512 * 1024]byte)
	defer transferBuffers.Put(buf)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := src.Read(buf[:])
		if err := ctx.Err(); err != nil {
			return err
		}
		if n > 0 {
			if int64(n) > total-done {
				return errSourceChanged
			}
			written, err := dst.Write(buf[:n])
			if err != nil {
				return err
			}
			if written != n {
				return io.ErrShortWrite
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return readErr
			}
			if done != total {
				return errSourceChanged
			}
			return ctx.Err()
		}
	}
}
