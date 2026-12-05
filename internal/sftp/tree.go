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
	DoneBytes       int64
	TotalBytes      int64
	DoneFiles       int
	TotalFiles      int
	CurrentFile     string
	SkippedSymlinks int
	ResumedAny      bool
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
	nodes, totalBytes, totalFiles, skippedLinks, err := scanLocalTree(localRoot)
	if err != nil {
		return TreeProgress{}, err
	}
	prog := TreeProgress{
		TotalBytes:      totalBytes,
		TotalFiles:      totalFiles,
		SkippedSymlinks: skippedLinks,
	}
	if onProgress != nil {
		onProgress(prog)
	}

	if err := s.client.MkdirAll(remoteRoot); err != nil {
		return prog, err
	}

	var hasAllPolicy bool
	var allPolicy ConflictAction

	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return prog, err
		}
		dstRemote := path.Join(remoteRoot, n.relSlash)
		if n.isDir {
			if err := s.client.MkdirAll(dstRemote); err != nil {
				return prog, err
			}
			continue
		}

		prog.CurrentFile = n.relSlash
		fileOpts := opts
		if rst, sErr := s.client.Stat(dstRemote); sErr == nil && !rst.IsDir() {
			act := ConflictOverwrite
			if hasAllPolicy {
				act = allPolicy
			} else if resolve != nil {
				var applyAll bool
				act, applyAll, err = resolve(ctx, ConflictPrompt{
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
					return prog, err
				}
				if applyAll && act != ConflictAbort {
					hasAllPolicy = true
					allPolicy = act
				}
			}

			switch act {
			case ConflictAbort:
				return prog, context.Canceled
			case ConflictSkip:
				prog.DoneFiles++
				prog.DoneBytes += n.size
				if onProgress != nil {
					onProgress(prog)
				}
				continue
			case ConflictRename:
				dstRemote, err = s.NextAvailableRemotePath(dstRemote)
				if err != nil {
					return prog, err
				}
			case ConflictResume:
				fileOpts.Resume = true
			}
		}

		baseDone := prog.DoneBytes
		resumed, err := s.UploadFileOpts(ctx, n.fullPath, dstRemote, fileOpts, func(done, _ int64) {
			if onProgress != nil {
				cp := prog
				cp.DoneBytes = baseDone + done
				onProgress(cp)
			}
		})
		if resumed {
			prog.ResumedAny = true
		}
		if err != nil {
			return prog, err
		}
		prog.DoneBytes = baseDone + n.size
		prog.DoneFiles++
		if onProgress != nil {
			onProgress(prog)
		}
	}
	return prog, nil
}

// DownloadTree recursively downloads a remote directory tree to localRoot as one aggregated transfer,
// guarding against remote symlink loops and supporting ConflictResolver + .mewopart resume.
func (s *Service) DownloadTree(ctx context.Context, remoteRoot, localRoot string, opts TransferOptions, resolve ConflictResolver, onProgress func(TreeProgress)) (TreeProgress, error) {
	nodes, totalBytes, totalFiles, skippedLinks, err := s.scanRemoteTree(remoteRoot)
	if err != nil {
		return TreeProgress{}, err
	}
	prog := TreeProgress{
		TotalBytes:      totalBytes,
		TotalFiles:      totalFiles,
		SkippedSymlinks: skippedLinks,
	}
	if onProgress != nil {
		onProgress(prog)
	}

	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		return prog, err
	}

	var hasAllPolicy bool
	var allPolicy ConflictAction

	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return prog, err
		}
		dstLocal := filepath.Join(localRoot, filepath.FromSlash(n.relSlash))
		if n.isDir {
			if err := os.MkdirAll(dstLocal, 0o755); err != nil {
				return prog, err
			}
			continue
		}

		prog.CurrentFile = n.relSlash
		fileOpts := opts
		if lst, sErr := os.Stat(dstLocal); sErr == nil && !lst.IsDir() {
			act := ConflictOverwrite
			if hasAllPolicy {
				act = allPolicy
			} else if resolve != nil {
				var applyAll bool
				act, applyAll, err = resolve(ctx, ConflictPrompt{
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
					return prog, err
				}
				if applyAll && act != ConflictAbort {
					hasAllPolicy = true
					allPolicy = act
				}
			}

			switch act {
			case ConflictAbort:
				return prog, context.Canceled
			case ConflictSkip:
				prog.DoneFiles++
				prog.DoneBytes += n.size
				if onProgress != nil {
					onProgress(prog)
				}
				continue
			case ConflictRename:
				dstLocal, err = NextAvailableLocalPath(dstLocal)
				if err != nil {
					return prog, err
				}
			case ConflictResume:
				fileOpts.Resume = true
			}
		}

		baseDone := prog.DoneBytes
		resumed, err := s.DownloadFileOpts(ctx, n.fullPath, dstLocal, fileOpts, func(done, _ int64) {
			if onProgress != nil {
				cp := prog
				cp.DoneBytes = baseDone + done
				onProgress(cp)
			}
		})
		if resumed {
			prog.ResumedAny = true
		}
		if err != nil {
			return prog, err
		}
		prog.DoneBytes = baseDone + n.size
		prog.DoneFiles++
		if onProgress != nil {
			onProgress(prog)
		}
	}
	return prog, nil
}

func scanLocalTree(root string) (nodes []scannedNode, totalBytes int64, totalFiles, skippedLinks int, err error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	realRoot := absRoot
	if resolved, rErr := filepath.EvalSymlinks(absRoot); rErr == nil {
		realRoot = resolved
	}
	visitedDirs := map[string]bool{strings.ToLower(realRoot): true}

	var walk func(curDir, relPrefix string, depth int) error
	walk = func(curDir, relPrefix string, depth int) error {
		if depth > maxTreeDepth {
			skippedLinks++
			return nil
		}
		entries, err := os.ReadDir(curDir)
		if err != nil {
			return err
		}
		for _, de := range entries {
			name := de.Name()
			if strings.HasSuffix(name, ".mewopart") {
				continue
			}
			full := filepath.Join(curDir, name)
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			lfi, err := os.Lstat(full)
			if err != nil {
				continue
			}

			if (lfi.Mode() & os.ModeSymlink) != 0 {
				targetReal, rErr := filepath.EvalSymlinks(full)
				if rErr != nil {
					skippedLinks++
					continue
				}
				tfi, tErr := os.Stat(targetReal)
				if tErr != nil {
					skippedLinks++
					continue
				}
				if tfi.IsDir() {
					key := strings.ToLower(targetReal)
					if visitedDirs[key] {
						skippedLinks++
						continue
					}
					visitedDirs[key] = true
					nodes = append(nodes, scannedNode{relSlash: rel, fullPath: full, isDir: true})
					if err := walk(targetReal, rel, depth+1); err != nil {
						return err
					}
					delete(visitedDirs, key)
					continue
				}
				nodes = append(nodes, scannedNode{relSlash: rel, fullPath: targetReal, isDir: false, size: tfi.Size(), modTime: tfi.ModTime()})
				totalBytes += tfi.Size()
				totalFiles++
				continue
			}

			if lfi.IsDir() {
				key := strings.ToLower(full)
				if realSub, rErr := filepath.EvalSymlinks(full); rErr == nil {
					key = strings.ToLower(realSub)
				}
				visitedDirs[key] = true
				nodes = append(nodes, scannedNode{relSlash: rel, fullPath: full, isDir: true})
				if err := walk(full, rel, depth+1); err != nil {
					return err
				}
				delete(visitedDirs, key)
			} else if lfi.Mode().IsRegular() {
				nodes = append(nodes, scannedNode{relSlash: rel, fullPath: full, isDir: false, size: lfi.Size(), modTime: lfi.ModTime()})
				totalBytes += lfi.Size()
				totalFiles++
			}
		}
		return nil
	}

	if err := walk(absRoot, "", 0); err != nil {
		return nil, 0, 0, 0, err
	}
	return nodes, totalBytes, totalFiles, skippedLinks, nil
}

func (s *Service) scanRemoteTree(root string) (nodes []scannedNode, totalBytes int64, totalFiles, skippedLinks int, err error) {
	realRoot := root
	if rp, rErr := s.client.RealPath(root); rErr == nil && rp != "" {
		realRoot = rp
	}
	visitedDirs := map[string]bool{realRoot: true}

	var walk func(curDir, relPrefix string, depth int) error
	walk = func(curDir, relPrefix string, depth int) error {
		if depth > maxTreeDepth {
			skippedLinks++
			return nil
		}
		entries, err := s.client.ReadDir(curDir)
		if err != nil {
			return err
		}
		for _, fi := range entries {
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
					skippedLinks++
					continue
				}
				tfi, tErr := s.client.Stat(targetReal)
				if tErr != nil {
					skippedLinks++
					continue
				}
				if tfi.IsDir() {
					if visitedDirs[targetReal] {
						skippedLinks++
						continue
					}
					visitedDirs[targetReal] = true
					nodes = append(nodes, scannedNode{relSlash: rel, fullPath: targetReal, isDir: true})
					if err := walk(targetReal, rel, depth+1); err != nil {
						return err
					}
					delete(visitedDirs, targetReal)
					continue
				}
				nodes = append(nodes, scannedNode{relSlash: rel, fullPath: targetReal, isDir: false, size: tfi.Size(), modTime: tfi.ModTime()})
				totalBytes += tfi.Size()
				totalFiles++
				continue
			}

			if fi.IsDir() {
				realSub := full
				if rp, rErr := s.client.RealPath(full); rErr == nil && rp != "" {
					realSub = rp
				}
				visitedDirs[realSub] = true
				nodes = append(nodes, scannedNode{relSlash: rel, fullPath: full, isDir: true})
				if err := walk(full, rel, depth+1); err != nil {
					return err
				}
				delete(visitedDirs, realSub)
			} else {
				nodes = append(nodes, scannedNode{relSlash: rel, fullPath: full, isDir: false, size: fi.Size(), modTime: fi.ModTime()})
				totalBytes += fi.Size()
				totalFiles++
			}
		}
		return nil
	}

	if err := walk(root, "", 0); err != nil {
		return nil, 0, 0, 0, err
	}
	return nodes, totalBytes, totalFiles, skippedLinks, nil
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
