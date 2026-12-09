package core

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var snippetVarRegex = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_-]+)(?:=([^}]*))?\s*\}\}`)

type TemplateVar struct {
	Name    string
	Default string
}

// ExtractSnippetVars extracts ordered, deduplicated {{name}} or {{name=default}} variables.
func ExtractSnippetVars(tmpl string) []TemplateVar {
	matches := snippetVarRegex.FindAllStringSubmatch(tmpl, -1)
	seen := make(map[string]bool, len(matches))
	var out []TemplateVar
	for _, m := range matches {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, TemplateVar{
			Name:    name,
			Default: strings.TrimSpace(m[2]),
		})
	}
	return out
}

// RenderSnippet interpolates values into a snippet template, falling back to inline defaults.
func RenderSnippet(tmpl string, values map[string]string) string {
	return snippetVarRegex.ReplaceAllStringFunc(tmpl, func(raw string) string {
		m := snippetVarRegex.FindStringSubmatch(raw)
		if len(m) < 2 {
			return raw
		}
		key := m[1]
		if v, ok := values[key]; ok && strings.TrimSpace(v) != "" {
			return v
		}
		if len(m) >= 3 && m[2] != "" {
			return strings.TrimSpace(m[2])
		}
		return ""
	})
}

var dangerousPatterns = []string{
	"rm -rf /",
	"rm -fr /",
	"mkfs.",
	"dd if=",
	"shutdown",
	"reboot",
	"init 0",
	":(){ :|:& };:",
}

func IsDangerousCommand(cmd string) bool {
	lower := strings.ToLower(strings.TrimSpace(cmd))
	for _, pat := range dangerousPatterns {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// ParseQuickConnect parses strings like:
//   - "root@10.24.0.8"
//   - "ubuntu@192.168.1.10:2222"
//   - "ssh -p 2222 -J hk-bastion ops@10.24.0.18"
func ParseQuickConnect(input string) (Connection, error) {
	return parseQuickConnect(input, "root")
}

func parseQuickConnect(input, defaultUser string) (Connection, error) {
	fields := strings.Fields(strings.TrimSpace(input))
	if len(fields) == 0 {
		return Connection{}, fmt.Errorf("连接串不能为空")
	}
	if fields[0] == "ssh" {
		fields = fields[1:]
	}

	port := 22
	user := ""
	var jumps []string
	target := ""

	for i := 0; i < len(fields); i++ {
		tok := fields[i]
		switch {
		case tok == "-p" || tok == "-P":
			if i+1 == len(fields) {
				return Connection{}, fmt.Errorf("请填写 SSH 端口")
			}
			p, err := quickConnectPort(fields[i+1])
			if err != nil {
				return Connection{}, err
			}
			port = p
			i++
		case strings.HasPrefix(tok, "-p") || strings.HasPrefix(tok, "-P"):
			p, err := quickConnectPort(tok[2:])
			if err != nil {
				return Connection{}, err
			}
			port = p
		case tok == "-l" || tok == "-J":
			if i+1 == len(fields) || strings.HasPrefix(fields[i+1], "-") {
				return Connection{}, fmt.Errorf("%s 缺少参数", tok)
			}
			if tok == "-l" {
				user = fields[i+1]
			} else {
				for _, h := range strings.Split(fields[i+1], ",") {
					if h == "" {
						return Connection{}, fmt.Errorf("跳板地址不能为空")
					}
					jumps = append(jumps, h)
				}
			}
			i++
		case strings.HasPrefix(tok, "-"):
			return Connection{}, fmt.Errorf("快捷连接支持 -p、-l 和 -J 参数")
		default:
			if target != "" {
				return Connection{}, fmt.Errorf("请填写单个目标主机")
			}
			target = tok
		}
	}

	if target == "" {
		return Connection{}, fmt.Errorf("未识别到目标主机地址")
	}

	if at := strings.LastIndex(target, "@"); at >= 0 {
		if at == 0 {
			return Connection{}, fmt.Errorf("SSH 用户名不能为空")
		}
		if user == "" {
			user = target[:at]
		}
		target = target[at+1:]
	}

	host, candidate := target, target
	if strings.HasPrefix(target, "[") && strings.HasSuffix(target, "]") {
		candidate = target[1 : len(target)-1]
	}
	if parsed, err := netip.ParseAddr(candidate); err == nil && parsed.Is6() {
		host = parsed.String()
	} else if h, pStr, err := net.SplitHostPort(target); err == nil {
		host = h
		p, err := quickConnectPort(pStr)
		if err != nil {
			return Connection{}, err
		}
		port = p
	}

	if !isQuickConnectHost(host) {
		return Connection{}, fmt.Errorf("主机地址无效")
	}
	if user == "" {
		user = defaultUser
	}

	return Connection{
		GroupName:      "快速连接",
		Name:           host,
		Host:           host,
		Port:           port,
		Username:       user,
		AuthType:       AuthAgent,
		JumpChain:      jumps,
		KeepAliveSec:   15,
		MonitorEnabled: true,
	}, nil
}

func quickConnectPort(input string) (int, error) {
	p, err := strconv.Atoi(input)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("SSH 端口应为 1–65535")
	}
	return p, nil
}

func isQuickConnectHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if host == "" {
		return false
	}
	for _, ch := range host {
		if !unicode.IsLetter(ch) && !unicode.IsDigit(ch) && ch != '-' && ch != '_' && ch != '.' {
			return false
		}
	}
	return true
}
