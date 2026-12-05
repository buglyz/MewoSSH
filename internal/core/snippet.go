package core

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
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
		case (tok == "-p" || tok == "-P") && i+1 < len(fields):
			if p, err := strconv.Atoi(fields[i+1]); err == nil && p > 0 && p <= 65535 {
				port = p
			}
			i++
		case strings.HasPrefix(tok, "-p") && len(tok) > 2:
			if p, err := strconv.Atoi(tok[2:]); err == nil && p > 0 && p <= 65535 {
				port = p
			}
		case tok == "-l" && i+1 < len(fields):
			user = fields[i+1]
			i++
		case tok == "-J" && i+1 < len(fields):
			for _, h := range strings.Split(fields[i+1], ",") {
				if h = strings.TrimSpace(h); h != "" {
					jumps = append(jumps, h)
				}
			}
			i++
		case strings.HasPrefix(tok, "-"):
			// skip unsupported flags cleanly
		default:
			target = tok
		}
	}

	if target == "" {
		return Connection{}, fmt.Errorf("未识别到目标主机地址")
	}

	if at := strings.LastIndex(target, "@"); at >= 0 {
		if user == "" {
			user = target[:at]
		}
		target = target[at+1:]
	}

	host := target
	if h, pStr, err := net.SplitHostPort(target); err == nil {
		host = h
		if p, err := strconv.Atoi(pStr); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	} else {
		host = strings.Trim(host, "[]")
	}

	if host == "" {
		return Connection{}, fmt.Errorf("主机地址无效")
	}
	if user == "" {
		user = "root"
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
