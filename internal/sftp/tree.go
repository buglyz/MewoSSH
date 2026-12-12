package sftp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const maxTreeDepth = 32

type ConflictAction int

const (
	ConflictOverwrite ConflictAction = iota
	ConflictSkip
	ConflictRename
	ConflictResume
	ConflictAbort
)

type ConflictPrompt struct {
	Direction   string
	RelPath     string
	LocalPath   string
	RemotePath  string
	LocalSize   int64
	RemoteSize  int64
	LocalMTime  time.Time
	RemoteMTime time.Time
}

type ConflictResolver func(ctx context.Context, p ConflictPrompt) (action ConflictAction, applyAll bool, err error)

type TreeProgress struct {
	DoneBytes        int64
	TransferredBytes int64 // excludes skipped files and validated resume prefixes
	TotalBytes       int64
	DoneFiles        int
	TotalFiles       int
	CurrentFile      string
	SkippedSymlinks  int
	ResumedAny       bool
}

type scannedNode struct {
	relSlash string
	fullPath string
	isDir    bool
	size     int64
	modTime  time.Time
}

// ShellQuotePOSIX returns a safe single-quoted POSIX shell literal for any remote path.
func ShellQuotePOSIX(p string) string {
	if p == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(p); i++ {
		c := p[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '/' || c == '.' || c == '_' || c == '-') {
			safe = false
			break
		}
	}
	if safe {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func ShellQuoteJoin(paths []string) string {
	quoted := make([]string, 0, len(paths))
	for _, p := range paths {
		quoted = append(quoted, ShellQuotePOSIX(p))
	}
	return strings.Join(quoted, " ")
}

// UploadTree recursively uploads a local directory tree to remoteRoot as one aggregated transfer,
// guarding against circular symlinks and invoking ConflictResolver when destination files exist.
func (s *Service) UploadTree(ctx context.Context, localRoot, remoteRoot string, opts TransferOptions, resolve ConflictResolver, onProgress func(TreeProgress)) (TreeProgress, error) {
	var prog TreeProgress
	err := s.WithTransfer(ctx, func(ctx context.Context, s *Service) error {
		if err := s.client.MkdirAll(remoteRoot); err != nil {
			return err
		}

		var hasAllPolicy bool
		var allPolicy ConflictAction

		return scanLocalTree(ctx, localRoot, &prog.SkippedSymlinks, func(n scannedNode) error {
			var err error

			if err := ctx.Err(); err != nil {
				return err
			}
			dstRemote := path.Join(remoteRoot, n.relSlash)
			if n.isDir {
				if err := s.client.MkdirAll(dstRemote); err != nil {
					return err
				}
				return nil
			}

			prog.TotalBytes += n.size
			prog.TotalFiles++
			prog.CurrentFile = n.relSlash
			fileOpts := opts
			if rst, sErr := s.client.Stat(dstRemote); sErr == nil {
				if rst.IsDir() {
					return fmt.Errorf("目标已是文件夹：%s", n.relSlash)
				}
				act := ConflictOverwrite
				if hasAllPolicy {
					act = allPolicy
				} else if resolve != nil {
					var applyAll bool
					act, applyAll, err = s.ResolveConflict(ctx, resolve, ConflictPrompt{
						Direction:   "upload",
						RelPath:     n.relSlash,
						LocalPath:   n.fullPath,
						RemotePath:  dstRemote,
						LocalSize:   n.size,
						RemoteSize:  rst.Size(),
						LocalMTime:  n.modTime,
						RemoteMTime: rst.ModTime(),
					})
					if err != nil {
						return err
					}
					if applyAll && act != ConflictAbort {
						hasAllPolicy = true
						allPolicy = act
					}
				}

				switch act {
				case ConflictAbort:
					return context.Canceled
				case ConflictSkip:
					prog.DoneFiles++
					prog.DoneBytes += n.size
					if onProgress != nil {
						onProgress(prog)
					}
					return nil
				case ConflictRename:
					fileOpts.Resume = false
					dstRemote, err = s.NextAvailableRemotePath(dstRemote)
					if err != nil {
						return err
					}
				case ConflictOverwrite:
					if resolve != nil {
						fileOpts.Resume = false
					}
				case ConflictResume:
					fileOpts.Resume = true
				}
			} else if !errors.Is(sErr, os.ErrNotExist) {
				return sErr
			}

			baseDone := prog.DoneBytes
			offset := int64(-1)
			resumed, err := s.UploadFileOpts(ctx, n.fullPath, dstRemote, fileOpts, func(done, _ int64) {
				if offset < 0 {
					offset = done
				}
				if onProgress != nil {
					cp := prog
					cp.DoneBytes = baseDone + done
					cp.TransferredBytes += done - offset
					onProgress(cp)
				}
			})
			if resumed {
				prog.ResumedAny = true
			}
			if err != nil {
				return err
			}
			prog.TransferredBytes += n.size - max(offset, 0)
			prog.DoneBytes = baseDone + n.size
			prog.DoneFiles++
			if onProgress != nil {
				onProgress(prog)
			}
			return nil
		})
	})
	return prog, err
}

// DownloadTree recursively downloads a remote directory tree to localRoot as one aggregated transfer,
// guarding against remote symlink loops and supporting ConflictResolver + .mewopart resume.
func (s *Service) DownloadTree(ctx context.Context, remoteRoot, localRoot string, opts TransferOptions, resolve ConflictResolver, onProgress func(TreeProgress)) (TreeProgress, error) {
	var prog TreeProgress
	err := s.WithTransfer(ctx, func(ctx context.Context, s *Service) error {
		if err := os.MkdirAll(localRoot, 0o755); err != nil {
			return err
		}

		var hasAllPolicy bool
		var allPolicy ConflictAction

		return s.scanRemoteTree(ctx, remoteRoot, &prog.SkippedSymlinks, func(n scannedNode) error {
			var err error

			if err := ctx.Err(); err != nil {
				return err
			}
			dstLocal := filepath.Join(localRoot, filepath.FromSlash(n.relSlash))
			if n.isDir {
				if err := os.MkdirAll(dstLocal, 0o755); err != nil {
					return err
				}
				return nil
			}

			prog.TotalBytes += n.size
			prog.TotalFiles++
			prog.CurrentFile = n.relSlash
			fileOpts := opts
			if lst, sErr := os.Stat(dstLocal); sErr == nil {
				if lst.IsDir() {
					return fmt.Errorf("目标已是文件夹：%s", n.relSlash)
				}
				act := ConflictOverwrite
				if hasAllPolicy {
					act = allPolicy
				} else if resolve != nil {
					var applyAll bool
					act, applyAll, err = s.ResolveConflict(ctx, resolve, ConflictPrompt{
						Direction:   "download",
						RelPath:     n.relSlash,
						LocalPath:   dstLocal,
						RemotePath:  n.fullPath,
						LocalSize:   lst.Size(),
						RemoteSize:  n.size,
						LocalMTime:  lst.ModTime(),
						RemoteMTime: n.modTime,
					})
					if err != nil {
						return err
					}
					if applyAll && act != ConflictAbort {
						hasAllPolicy = true
						allPolicy = act
					}
				}

				switch act {
				case ConflictAbort:
					return context.Canceled
				case ConflictSkip:
					prog.DoneFiles++
					prog.DoneBytes += n.size
					if onProgress != nil {
						onProgress(prog)
					}
					return nil
				case ConflictRename:
					fileOpts.Resume = false
					dstLocal, err = NextAvailableLocalPath(dstLocal)
					if err != nil {
						return err
					}
				case ConflictOverwrite:
					if resolve != nil {
						fileOpts.Resume = false
					}
				case ConflictResume:
					fileOpts.Resume = true
				}
			} else if !errors.Is(sErr, os.ErrNotExist) {
				return sErr
			}

			baseDone := prog.DoneBytes
			offset := int64(-1)
			resumed, err := s.DownloadFileOpts(ctx, n.fullPath, dstLocal, fileOpts, func(done, _ int64) {
				if offset < 0 {
					offset = done
				}
				if onProgress != nil {
					cp := prog
					cp.DoneBytes = baseDone + done
					cp.TransferredBytes += done - offset
					onProgress(cp)
				}
			})
			if resumed {
				prog.ResumedAny = true
			}
			if err != nil {
				return err
			}
			prog.TransferredBytes += n.size - max(offset, 0)
			prog.DoneBytes = baseDone + n.size
			prog.DoneFiles++
			if onProgress != nil {
				onProgress(prog)
			}
			return nil
		})
	})
	return prog, err
}

func scanLocalTree(ctx context.Context, root string, skippedLinks *int, visit func(scannedNode) error) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realRoot := absRoot
	if resolved, rErr := filepath.EvalSymlinks(absRoot); rErr == nil {
		realRoot = resolved
	}
	visitedDirs := map[string]bool{strings.ToLower(realRoot): true}

	var walk func(curDir, relPrefix string, depth int) error
	walk = func(curDir, relPrefix string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > maxTreeDepth {
			(*skippedLinks)++
			return nil
		}
		entries, err := os.ReadDir(curDir)
		if err != nil {
			return err
		}
		for _, de := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := de.Name()
			if strings.HasSuffix(name, ".mewopart") {
				continue
			}
			full := filepath.Join(curDir, name)
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			lfi, err := de.Info()
			if err != nil {
				return err
			}

			if (lfi.Mode() & os.ModeSymlink) != 0 {
				targetReal, rErr := filepath.EvalSymlinks(full)
				if rErr != nil {
					(*skippedLinks)++
					continue
				}
				tfi, tErr := os.Stat(targetReal)
				if tErr != nil {
					(*skippedLinks)++
					continue
				}
				if tfi.IsDir() {
					key := strings.ToLower(targetReal)
					if visitedDirs[key] {
						(*skippedLinks)++
						continue
					}
					visitedDirs[key] = true
					if err := visit(scannedNode{relSlash: rel, fullPath: full, isDir: true}); err != nil {
						return err
					}
					if err := walk(targetReal, rel, depth+1); err != nil {
						return err
					}
					delete(visitedDirs, key)
					continue
				}
				if err := visit(scannedNode{relSlash: rel, fullPath: targetReal, isDir: false, size: tfi.Size(), modTime: tfi.ModTime()}); err != nil {
					return err
				}
				continue
			}

			if lfi.IsDir() {
				key := strings.ToLower(full)
				if realSub, rErr := filepath.EvalSymlinks(full); rErr == nil {
					key = strings.ToLower(realSub)
				}
				visitedDirs[key] = true
				if err := visit(scannedNode{relSlash: rel, fullPath: full, isDir: true}); err != nil {
					return err
				}
				if err := walk(full, rel, depth+1); err != nil {
					return err
				}
				delete(visitedDirs, key)
			} else if lfi.Mode().IsRegular() {
				if err := visit(scannedNode{relSlash: rel, fullPath: full, isDir: false, size: lfi.Size(), modTime: lfi.ModTime()}); err != nil {
					return err
				}
			}
		}
		return nil
	}

	return walk(absRoot, "", 0)
}

func (s *Service) scanRemoteTree(ctx context.Context, root string, skippedLinks *int, visit func(scannedNode) error) error {
	realRoot := root
	if rp, rErr := s.client.RealPath(root); rErr == nil && rp != "" {
		realRoot = rp
	}
	visitedDirs := map[string]bool{realRoot: true}

	var walk func(curDir, relPrefix string, depth int) error
	walk = func(curDir, relPrefix string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > maxTreeDepth {
			(*skippedLinks)++
			return nil
		}
		entries, err := s.client.ReadDirContext(ctx, curDir)
		if err != nil {
			return err
		}
		for _, fi := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := fi.Name()
			if name == "." || name == ".." || strings.HasSuffix(name, ".mewopart") {
				continue
			}
			if !LocalEntryName(name) {
				return fmt.Errorf("远端名称不适用于本机文件系统：%q", name)
			}
			full := path.Join(curDir, name)
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}

			if (fi.Mode() & os.ModeSymlink) != 0 {
				targetReal, rErr := s.client.RealPath(full)
				if rErr != nil {
					(*skippedLinks)++
					continue
				}
				tfi, tErr := s.client.Stat(targetReal)
				if tErr != nil {
					(*skippedLinks)++
					continue
				}
				if tfi.IsDir() {
					if visitedDirs[targetReal] {
						(*skippedLinks)++
						continue
					}
					visitedDirs[targetReal] = true
					if err := visit(scannedNode{relSlash: rel, fullPath: targetReal, isDir: true}); err != nil {
						return err
					}
					if err := walk(targetReal, rel, depth+1); err != nil {
						return err
					}
					delete(visitedDirs, targetReal)
					continue
				}
				if err := visit(scannedNode{relSlash: rel, fullPath: targetReal, isDir: false, size: tfi.Size(), modTime: tfi.ModTime()}); err != nil {
					return err
				}
				continue
			}

			if fi.IsDir() {
				realSub := full
				if rp, rErr := s.client.RealPath(full); rErr == nil && rp != "" {
					realSub = rp
				}
				visitedDirs[realSub] = true
				if err := visit(scannedNode{relSlash: rel, fullPath: full, isDir: true}); err != nil {
					return err
				}
				if err := walk(full, rel, depth+1); err != nil {
					return err
				}
				delete(visitedDirs, realSub)
			} else {
				if err := visit(scannedNode{relSlash: rel, fullPath: full, isDir: false, size: fi.Size(), modTime: fi.ModTime()}); err != nil {
					return err
				}
			}
		}
		return nil
	}

	return walk(root, "", 0)
}

// LocalEntryName requires one local name even when the SFTP peer supplies it.
func LocalEntryName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00") &&
		filepath.IsLocal(name) && filepath.Base(name) == name
}

func (s *Service) NextAvailableRemotePath(p string) (string, error) {
	dir := path.Dir(p)
	base := path.Base(p)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for n := 1; n < 1000; n++ {
		cand := path.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, ext))
		if _, err := s.client.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%s 无可用的副本名称", p)
}

func NextAvailableLocalPath(p string) (string, error) {
	dir := filepath.Dir(p)
	base := filepath.Base(p)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for n := 1; n < 1000; n++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, ext))
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%s 无可用的副本名称", p)
}
