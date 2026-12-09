package sync

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"mewossh/internal/ai/safety"
	"mewossh/internal/storage"
)

type diffField struct{ key, label string }

// Only display fields with a defined meaning. In particular, public key
// blobs, credential references and decrypted secret payloads stay out.
var entityDiffFields = map[string][]diffField{
	"connection": {
		{"name", "名称"}, {"host", "地址"}, {"port", "端口"}, {"username", "用户名"},
		{"auth_type", "认证方式"}, {"folder_id", "文件夹"}, {"group_name", "分组"},
		{"jump_chain", "跳板链"}, {"tags", "标签"}, {"initial_dir", "初始目录"},
		{"proxy_id", "代理"}, {"allow_mcp", "允许 MCP"}, {"favorite", "收藏"},
		{"keep_alive_sec", "保活间隔"}, {"allow_legacy_crypto", "兼容旧加密算法"},
		{"monitor_enabled", "启用监控"}, {"sort_order", "顺序"},
	},
	"snippet": {
		{"title", "标题"}, {"category", "分类"}, {"template", "命令"}, {"require_confirm", "需确认"},
		{"auto_enter", "自动执行"}, {"favorite", "收藏"}, {"sort_order", "顺序"},
	},
	"port_forward": {
		{"name", "名称"}, {"kind", "类型"}, {"bind_addr", "绑定地址"}, {"bind_port", "绑定端口"},
		{"target_host", "目标地址"}, {"target_port", "目标端口"}, {"auto_start", "自启"},
		{"standalone", "独立转发"},
	},
	"folder":        {{"name", "名称"}, {"parent_id", "父目录"}, {"sort_order", "顺序"}},
	"proxy":         {{"name", "名称"}, {"protocol", "协议"}, {"host", "地址"}, {"port", "端口"}, {"username", "用户名"}},
	"ssh_key":       {{"name", "名称"}, {"fingerprint_sha256", "指纹"}, {"algorithm", "算法"}, {"group_id", "分组"}, {"bits", "位数"}},
	"ssh_key_group": {{"name", "名称"}},
	"known_host":    {{"host_port", "主机端口"}, {"fingerprint_sha256", "指纹"}, {"key_type", "算法"}},
	"secret":        {{"kind", "凭据类型"}},
	"preference": {
		{"term_font_size", "终端字号"}, {"term_min_contrast", "最小对比度"},
		{"term_cursor_style", "终端光标"}, {"term_cursor_blink", "光标闪烁"},
	},
}

// ComputeEntityFieldDiffs compares the display previews returned by
// ListConflicts. It never falls back to printing an entire payload or object.
func ComputeEntityFieldDiffs(entityType, localJSON, remoteJSON string) []SyncDiffField {
	allowed := entityDiffFields[entityType]
	if len(allowed) == 0 {
		return nil
	}
	local, left, ok := parseDiffPreview(entityType, localJSON)
	remote, right, valid := parseDiffPreview(entityType, remoteJSON)
	if !ok || !valid {
		return nil
	}
	var diffs []SyncDiffField
	if local.Deleted != remote.Deleted {
		diffs = append(diffs, SyncDiffField{"state", "状态", diffEntityState(local.Deleted), diffEntityState(remote.Deleted)})
	}
	for _, f := range allowed {
		if entityType == "snippet" && f.key == "favorite" {
			// Older snippet payloads leave an unset favorite out.
			if left != nil && left[f.key] == nil {
				left[f.key] = json.RawMessage("false")
			}
			if right != nil && right[f.key] == nil {
				right[f.key] = json.RawMessage("false")
			}
		}
		l, lraw := diffValue(f.key, left[f.key])
		r, rraw := diffValue(f.key, right[f.key])
		if lraw != rraw {
			diffs = append(diffs, SyncDiffField{f.key, f.label, l, r})
		}
	}
	return diffs
}

func parseDiffPreview(kind, raw string) (storage.SyncEntity, map[string]json.RawMessage, bool) {
	var ent storage.SyncEntity
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &ent) != nil || (ent.EntityType != "" && ent.EntityType != kind) {
		return ent, nil, false
	}
	if ent.Deleted {
		return ent, nil, true
	}
	if json.Unmarshal(ent.Payload, &fields) != nil || fields == nil {
		return ent, nil, false
	}
	if kind == "preference" {
		var values map[string]json.RawMessage
		if json.Unmarshal(fields["value"], &values) != nil {
			return ent, nil, false
		}
		fields = values
	}
	return ent, fields, true
}

func diffEntityState(deleted bool) string {
	if deleted {
		return "已删除"
	}
	return "存在"
}

func diffValue(key string, raw json.RawMessage) (display, compare string) {
	if len(raw) == 0 {
		return "—", ""
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return "—", ""
	}
	canonical, _ := json.Marshal(value)
	compare = string(canonical)
	switch x := value.(type) {
	case string:
		display = x
	case bool:
		display = "否"
		if x {
			display = "是"
		}
	case json.Number:
		display = string(x)
	case []any:
		if key == "jump_chain" || key == "tags" {
			parts := make([]string, 0, len(x))
			for _, part := range x {
				s, ok := part.(string)
				if !ok {
					return "—", ""
				}
				parts = append(parts, s)
			}
			display = strings.Join(parts, "、")
		}
	}
	if display == "" {
		return "—", ""
	}
	switch key {
	case "template":
		display = SyncCommandPreview(display)
	case "auth_type":
		switch display {
		case "password":
			display = "密码"
		case "key":
			display = "密钥"
		case "agent":
			display = "SSH Agent"
		}
	default:
		display, _ = safety.SanitizeContext(safety.StripANSI(display), false)
	}
	return display, compare
}

var credentialCommand = regexp.MustCompile(`(?i)(\bsshpass\b|--(?:password|passphrase|token|api[-_]key)\b|\b(?:mysql|mariadb)\b[^\r\n]*\s-p\S|\b(?:curl|wget)\b[^\r\n]*\s(?:-u|--user)\s)`)

// SyncCommandPreview also protects common credential flags, where a secret
// may be embedded in a command rather than stored as a credential record.
func SyncCommandPreview(command string) string {
	command = safety.StripANSI(command)
	if credentialCommand.MatchString(command) {
		return "已隐藏含凭据的命令"
	}
	text, _ := safety.SanitizeContext(command, false)
	return text
}
