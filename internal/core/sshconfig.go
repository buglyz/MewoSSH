package core

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type SSHConfigHost struct {
	Alias        string
	HostName     string
	User         string
	Port         int
	IdentityFile string
	ProxyJump    []string
	SourceFile   string
}

// ParseSSHConfigFile parses an OpenSSH ~/.ssh/config file with Include support.
func ParseSSHConfigFile(path string) ([]SSHConfigHost, error) {
	visited := make(map[string]bool)
	return parseSSHConfigRecursive(path, visited)
}

func parseSSHConfigRecursive(path string, visited map[string]bool) ([]SSHConfigHost, error) {
	abs, err := filepath.Abs(expandHome(path))
	if err != nil {
		return nil, err
	}
	if visited[abs] {
		return nil, nil
	}
	visited[abs] = true

	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Dir(abs)
	return parseSSHConfigContent(string(data), abs, baseDir, visited)
}

// ParseSSHConfigText parses OpenSSH config text directly (deterministic for unit tests).
func ParseSSHConfigText(content string) []SSHConfigHost {
	hosts, _ := parseSSHConfigContent(content, "memory", "", map[string]bool{})
	return hosts
}

func parseSSHConfigContent(content, source, baseDir string, visited map[string]bool) ([]SSHConfigHost, error) {
	type rawBlock struct {
		patterns []string
		props    map[string]string
	}

	var blocks []rawBlock
	curr := rawBlock{
		patterns: []string{"*"},
		props:    make(map[string]string),
	}
	var included []SSHConfigHost

	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.Index(line, " #"); idx > 0 {
			line = strings.TrimSpace(line[:idx])
		}

		key, val := splitDirective(line)
		if key == "" || val == "" {
			continue
		}
		lkey := strings.ToLower(key)

		if lkey == "include" && baseDir != "" {
			incPat := expandHome(val)
			if !filepath.IsAbs(incPat) {
				incPat = filepath.Join(baseDir, incPat)
			}
			matches, _ := filepath.Glob(incPat)
			for _, m := range matches {
				sub, err := parseSSHConfigRecursive(m, visited)
				if err == nil {
					included = append(included, sub...)
				}
			}
			continue
		}

		if lkey == "host" {
			if len(curr.props) > 0 {
				blocks = append(blocks, curr)
			}
			curr = rawBlock{
				patterns: strings.Fields(val),
				props:    make(map[string]string),
			}
			continue
		}

		// In OpenSSH config, the first occurrence of a directive wins.
		if _, exists := curr.props[lkey]; !exists {
			curr.props[lkey] = val
		}
	}
	if len(curr.props) > 0 {
		blocks = append(blocks, curr)
	}

	// Collect global defaults from Host * blocks
	defaults := make(map[string]string)
	for _, b := range blocks {
		if len(b.patterns) == 1 && b.patterns[0] == "*" {
			for k, v := range b.props {
				if _, exists := defaults[k]; !exists {
					defaults[k] = v
				}
			}
		}
	}

	var result []SSHConfigHost
	result = append(result, included...)

	seenAlias := make(map[string]bool)
	for _, b := range blocks {
		for _, pat := range b.patterns {
			if strings.ContainsAny(pat, "*?!") {
				continue
			}
			if seenAlias[pat] {
				continue
			}
			seenAlias[pat] = true

			get := func(k string) string {
				if v, ok := b.props[k]; ok {
					return v
				}
				return defaults[k]
			}

			hostName := get("hostname")
			if hostName == "" {
				hostName = pat
			}
			user := get("user")
			if user == "" {
				user = "root"
			}
			port := 22
			if pStr := get("port"); pStr != "" {
				if p, err := strconv.Atoi(pStr); err == nil && p > 0 && p <= 65535 {
					port = p
				}
			}
			idFile := expandHome(strings.Trim(get("identityfile"), `"`))
			var jumps []string
			if pj := get("proxyjump"); pj != "" && strings.ToLower(pj) != "none" {
				for _, h := range strings.Split(pj, ",") {
					if h = strings.TrimSpace(h); h != "" {
						jumps = append(jumps, h)
					}
				}
			}

			result = append(result, SSHConfigHost{
				Alias:        pat,
				HostName:     hostName,
				User:         user,
				Port:         port,
				IdentityFile: idFile,
				ProxyJump:    jumps,
				SourceFile:   source,
			})
		}
	}

	return result, nil
}

func splitDirective(line string) (string, string) {
	line = strings.TrimSpace(line)
	eqIdx := strings.IndexByte(line, '=')
	spIdx := strings.IndexAny(line, " \t")
	if eqIdx > 0 && (spIdx < 0 || eqIdx < spIdx) {
		return strings.TrimSpace(line[:eqIdx]), strings.TrimSpace(line[eqIdx+1:])
	}
	if spIdx > 0 {
		return strings.TrimSpace(line[:spIdx]), strings.TrimSpace(line[spIdx+1:])
	}
	return "", ""
}

func expandHome(p string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
