// Package filesearch implements bounded, read-only SFTP searches for the
// desktop and the CLI/MCP entry points. No remote shell is needed.
package filesearch

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"mewossh/internal/ai/safety"
	"mewossh/internal/sftp"
)

const MaxText = 256 << 10
const maxSnippet = 256

type Match struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	Line    int    `json:"line,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

type Result struct {
	Root      string  `json:"root"`
	Matches   []Match `json:"matches"`
	Skipped   int     `json:"-"`
	Truncated bool    `json:"truncated"`
}

type Options struct {
	NamePattern, ContentQuery string
	MaxDepth, MaxResults      int
	CaseSensitive, AllLines   bool
	SkipInaccessible          bool
}

// View filters values before matching as well as before returning them.
// CLI credentials are available only after opening the connection.
type View struct {
	Name func(string) string
	Text func(string) string
}

type Plan struct {
	pattern, query            string
	depth, limit              int
	glob, allLines, sensitive bool
	skipInaccessible          bool
}

func New(o Options) (Plan, error) {
	if o.MaxDepth < 0 || o.MaxResults < 0 {
		return Plan{}, errors.New("搜索深度和结果上限须为非负整数")
	}
	if o.MaxDepth == 0 {
		o.MaxDepth = 4
	}
	if o.MaxResults == 0 {
		o.MaxResults = 100
	}
	p := Plan{
		sensitive: o.CaseSensitive, depth: min(o.MaxDepth, 8), limit: min(o.MaxResults, 500),
		allLines: o.AllLines, skipInaccessible: o.SkipInaccessible,
	}
	p.pattern, p.query = p.fold(o.NamePattern), p.fold(o.ContentQuery)
	p.glob = strings.ContainsAny(p.pattern, "*?[\\")
	if p.glob {
		if _, err := path.Match(p.pattern, ""); err != nil {
			return Plan{}, errors.New("文件名通配模式无效")
		}
	}
	return p, nil
}

func (p Plan) fold(s string) string {
	if p.sensitive {
		return s
	}
	return strings.ToLower(s)
}

func (p Plan) matches(name string) bool {
	if p.pattern == "" {
		return true
	}
	name = p.fold(name)
	if p.glob {
		ok, _ := path.Match(p.pattern, name)
		return ok
	}
	return strings.Contains(name, p.pattern)
}

func (p Plan) Run(ctx context.Context, ftp *sftp.Service, root string, view View) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if root == "" || strings.IndexByte(root, 0) >= 0 {
		return Result{}, errors.New("请提供有效的远端路径")
	}
	root = path.Clean(root)
	info, err := ftp.LstatRemote(root)
	if err != nil {
		return Result{}, err
	}
	if view.Name == nil {
		view.Name = func(v string) string { return v }
	}
	result := Result{Root: view.Name(root), Matches: []Match{}}
	full := false
	emit := func(m Match) bool {
		if len(result.Matches) == p.limit {
			result.Truncated, full = true, true
			return false
		}
		result.Matches = append(result.Matches, m)
		return true
	}
	var visit func(string, os.FileInfo, int) error
	visit = func(remote string, info os.FileInfo, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := view.Name(info.Name())
		if (depth > 0 || !info.IsDir()) && p.matches(name) {
			m := Match{Path: view.Name(remote), Name: name, IsDir: info.IsDir(), Size: info.Size()}
			switch {
			case p.query == "":
				if !emit(m) {
					return nil
				}
			case info.Mode().IsRegular() && info.Size() <= MaxText:
				text, err := ftp.ReadSmallRemoteText(remote, MaxText)
				switch {
				case err == nil:
					if view.Text != nil {
						text = view.Text(text)
					}
					p.matchText(text, m, emit)
				case errors.Is(err, sftp.ErrNotRegular), errors.Is(err, sftp.ErrBinaryFile), errors.Is(err, sftp.ErrFileTooLarge), errors.Is(err, os.ErrNotExist):
					result.Skipped++
				default:
					return err
				}
			case !info.IsDir():
				result.Skipped++
			}
		}
		if !info.IsDir() {
			return nil
		}
		if depth == p.depth {
			result.Truncated = true
			return nil
		}
		children, err := ftp.ReadRemoteDir(ctx, remote)
		if err != nil {
			return err
		}
		slices.SortFunc(children, func(a, b os.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
		for _, child := range children {
			name := child.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
				continue
			}
			err := visit(path.Join(remote, name), child, depth+1)
			if p.skipInaccessible && (errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist)) {
				result.Skipped++
				continue
			}
			if err != nil || full {
				return err
			}
		}
		return nil
	}
	err = visit(root, info, 0)
	return result, err
}

// First hit per file for CLI/MCP; one result per matching line on desktop.
// Iterate original and folded lines together: Unicode folding can change byte lengths.
func (p Plan) matchText(text string, m Match, emit func(Match) bool) {
	folded := p.fold(text)
	index := strings.Index(folded, p.query)
	if index < 0 {
		return
	}
	offset := 0
	for line := range strings.Lines(text) {
		m.Line++
		end := strings.IndexByte(folded[offset:], '\n')
		if end < 0 {
			end = len(folded)
		} else {
			end += offset + 1
		}
		if index < end {
			col := utf8.RuneCountInString(folded[offset:index])
			m.Snippet = snippet(strings.TrimRight(line, "\r\n"), col)
			if !emit(m) || !p.allLines {
				return
			}
			i := strings.Index(folded[end:], p.query)
			if i < 0 {
				return
			}
			index = end + i
		}
		offset = end
	}
}

func snippet(line string, column int) string {
	clean, _ := safety.SanitizeContext(line, false)
	if len(clean) <= maxSnippet {
		return strings.Clone(clean)
	}
	if skip := column - maxSnippet/8; skip > 0 {
		for offset := range clean {
			if skip == 0 {
				clean = clean[offset:]
				break
			}
			skip--
		}
	}
	n := min(len(clean), maxSnippet)
	for n < len(clean) && !utf8.RuneStart(clean[n]) {
		n--
	}
	return strings.Clone(clean[:n])
}
