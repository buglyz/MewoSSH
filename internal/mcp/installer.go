package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type ClientID string

const (
	ClientClaudeDesktop ClientID = "claude-desktop"
	ClientClaudeCode    ClientID = "claude-code"
	ClientCodex         ClientID = "codex"
	ClientCursor        ClientID = "cursor"
	ClientWindsurf      ClientID = "windsurf"
	ClientAntigravity   ClientID = "antigravity"
	ClientGeminiCLI     ClientID = "gemini-cli"
)

type InstallStatus string

const (
	StatusNotInstalled InstallStatus = "not_installed"
	StatusInstalled    InstallStatus = "installed"
	StatusNeedsUpdate  InstallStatus = "needs_update"
	StatusInvalidFile  InstallStatus = "invalid_file"
)

type ClientInfo struct {
	ID             ClientID      `json:"id"`
	Name           string        `json:"name"`
	Format         string        `json:"format"`
	ConfigPath     string        `json:"config_path"`
	Detected       bool          `json:"detected"`
	ConfigExists   bool          `json:"config_exists"`
	Status         InstallStatus `json:"status"`
	CurrentCommand string        `json:"current_command,omitempty"`
	CurrentArgs    []string      `json:"current_args,omitempty"`
	Error          string        `json:"error,omitempty"`
}

type InstallTarget struct {
	ExecutablePath string
	DataDir        string
	HomeDir        string
	AppDataDir     string
	GOOS           string
}

type InstallResult struct {
	Client     ClientInfo `json:"client"`
	BackupPath string     `json:"backup_path,omitempty"`
	Changed    bool       `json:"changed"`
}

const managedServer = "mewossh"

var supportedClients = [...]ClientID{
	ClientClaudeDesktop, ClientClaudeCode, ClientCodex, ClientCursor, ClientWindsurf, ClientAntigravity, ClientGeminiCLI,
}

func SupportedClients() []ClientID {
	return slices.Clone(supportedClients[:])
}

func DetectClients(target InstallTarget) []ClientInfo {
	out := make([]ClientInfo, 0, len(supportedClients))
	for _, id := range supportedClients {
		info, _ := InspectClient(id, target)
		out = append(out, info)
	}
	rank := func(info ClientInfo) int {
		switch {
		case info.Status == StatusInstalled || info.Status == StatusNeedsUpdate:
			return 0
		case info.Detected:
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(out, func(a, b ClientInfo) int { return rank(a) - rank(b) })
	return out
}

func clientLocation(id ClientID, target InstallTarget) (ClientInfo, error) {
	info := ClientInfo{ID: id, Format: "json", Status: StatusNotInstalled}
	if !slices.Contains(supportedClients[:], id) {
		return info, fmt.Errorf("未知的 MCP 客户端：%s", id)
	}
	goos := target.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	home := target.HomeDir
	var homeErr error
	if home == "" {
		home, homeErr = os.UserHomeDir()
	}
	dir, base, command := "", "", ""
	switch id {
	case ClientClaudeDesktop:
		info.Name, base = "Claude Desktop", "claude_desktop_config.json"
		switch goos {
		case "windows":
			appData := target.AppDataDir
			if appData == "" {
				appData = os.Getenv("APPDATA")
			}
			if appData == "" && home != "" {
				appData = filepath.Join(home, "AppData", "Roaming")
			}
			if appData == "" {
				return info, errors.New("找不到 Claude Desktop 的 AppData 目录")
			}
			dir, homeErr = filepath.Join(appData, "Claude"), nil
		case "darwin":
			dir = filepath.Join(home, "Library", "Application Support", "Claude")
		default:
			dir = filepath.Join(home, ".config", "Claude")
		}
	case ClientClaudeCode:
		info.Name, base, dir, command = "Claude Code", ".claude.json", home, "claude"
	case ClientCodex:
		info.Name, info.Format, base, dir, command = "Codex CLI", "toml", "config.toml", filepath.Join(home, ".codex"), "codex"
	case ClientCursor:
		info.Name, base, dir = "Cursor", "mcp.json", filepath.Join(home, ".cursor")
	case ClientWindsurf:
		info.Name, base, dir = "Windsurf", "mcp_config.json", filepath.Join(home, ".codeium", "windsurf")
	case ClientAntigravity:
		info.Name, base, dir = "Antigravity", "mcp_config.json", filepath.Join(home, ".gemini", "antigravity")
	case ClientGeminiCLI:
		info.Name, base, dir, command = "Gemini CLI", "settings.json", filepath.Join(home, ".gemini"), "gemini"
	}
	if homeErr != nil {
		return info, fmt.Errorf("读取用户目录: %w", homeErr)
	}
	info.ConfigPath = filepath.Join(dir, base)
	if id == ClientClaudeCode {
		dir = filepath.Join(home, ".claude")
	}
	// Antigravity and Gemini CLI share .gemini. The parent alone is not
	// evidence of the CLI; detect its settings file or executable.
	if id != ClientGeminiCLI {
		st, err := os.Stat(dir)
		info.Detected = err == nil && st.IsDir()
	}
	if !info.Detected && command != "" && target.HomeDir == "" {
		_, err := exec.LookPath(command)
		info.Detected = err == nil
	}
	return info, nil
}

type clientConfig struct {
	info     ClientInfo
	path     string // Real path for a config that is symlinked into a dotfiles directory.
	original []byte
	mode     os.FileMode
	json     *jsonClientConfig
	toml     *codexConfig
}

func inspectConfig(id ClientID, target InstallTarget) (c clientConfig, err error) {
	c.info, err = clientLocation(id, target)
	if err != nil {
		c.info.Error = err.Error()
		return c, err
	}
	defer func() {
		if err != nil {
			c.info.Status, c.info.Error = StatusInvalidFile, err.Error()
		}
	}()
	c.path, c.mode = c.info.ConfigPath, 0o600
	st, err := os.Lstat(c.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		err = nil
	case err != nil:
		return c, err
	default:
		c.info.ConfigExists, c.info.Detected = true, true
		if st.Mode()&os.ModeSymlink != 0 {
			c.path, err = filepath.EvalSymlinks(c.path)
			if err != nil {
				return c, err
			}
			st, err = os.Stat(c.path)
			if err != nil {
				return c, err
			}
		}
		if !st.Mode().IsRegular() {
			return c, errors.New("客户端配置路径不是普通文件")
		}
		c.mode = st.Mode().Perm()
		c.original, err = os.ReadFile(c.path)
		if err != nil {
			return c, err
		}
	}

	var present, stdio bool
	if c.info.Format == "toml" {
		c.toml, err = parseCodexConfig(string(c.original))
		if err != nil {
			return c, fmt.Errorf("Codex TOML 配置：%w", err)
		}
		present, stdio = len(c.toml.managed) > 0, c.toml.fields["url"].end == 0
		c.info.CurrentCommand, c.info.CurrentArgs = c.toml.command(), c.toml.args()
	} else {
		c.json, err = parseJSONClient(c.original, c.info.ConfigExists)
		if err != nil {
			return c, err
		}
		present = c.json.entry != nil
		c.info.CurrentCommand, c.info.CurrentArgs, stdio = c.json.command()
	}
	if present {
		c.info.Status = StatusNeedsUpdate
		if stdio && c.info.CurrentCommand != "" && c.info.CurrentCommand == target.ExecutablePath &&
			slices.Equal(c.info.CurrentArgs, launchArgs(target.DataDir)) {
			c.info.Status = StatusInstalled
		}
	}
	return c, nil
}

func InspectClient(id ClientID, target InstallTarget) (ClientInfo, error) {
	config, err := inspectConfig(id, target)
	return config.info, err
}

func InstallClient(id ClientID, target InstallTarget) (InstallResult, error) {
	c, err := inspectConfig(id, target)
	result := InstallResult{Client: c.info}
	if err != nil || c.info.Status == StatusInstalled {
		return result, err
	}
	if strings.TrimSpace(target.ExecutablePath) == "" || !validInstallArg(target.ExecutablePath) || !validInstallArg(target.DataDir) {
		return result, errors.New("请提供有效的 MewoSSH 可执行文件及资料目录")
	}
	args := launchArgs(target.DataDir)
	var next []byte
	if c.toml != nil {
		next = []byte(c.toml.install(target.ExecutablePath, args))
	} else {
		next, err = c.json.install(target.ExecutablePath, args)
		if err != nil {
			return result, err
		}
	}
	if err := c.commit(next, &result); err != nil {
		return result, err
	}
	result.Client.ConfigExists, result.Client.Detected, result.Client.Status = true, true, StatusInstalled
	result.Client.CurrentCommand, result.Client.CurrentArgs = target.ExecutablePath, args
	return result, nil
}

func UninstallClient(id ClientID, target InstallTarget) (InstallResult, error) {
	c, err := inspectConfig(id, target)
	result := InstallResult{Client: c.info}
	if err != nil || c.info.Status == StatusNotInstalled {
		return result, err
	}
	var next []byte
	if c.toml != nil {
		next = []byte(c.toml.uninstall())
	} else {
		next, err = c.json.uninstall()
		if err != nil {
			return result, err
		}
	}
	if err := c.commit(next, &result); err != nil {
		return result, err
	}
	result.Client.Status = StatusNotInstalled
	result.Client.CurrentCommand, result.Client.CurrentArgs = "", nil
	return result, nil
}

func validInstallArg(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func launchArgs(dataDir string) []string {
	if dataDir == "" {
		return []string{"mcp", "serve"}
	}
	return []string{"mcp", "serve", "--data-dir", dataDir}
}

func (c clientConfig) commit(next []byte, result *InstallResult) error {
	if bytes.Equal(next, c.original) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	// Another agent or editor may have saved the configuration during inspection.
	current, err := os.ReadFile(c.path)
	if c.info.ConfigExists {
		if err != nil {
			return err
		}
		if !bytes.Equal(current, c.original) {
			return errors.New("配置已被其他程序更新，请重试")
		}
		backup := c.info.ConfigPath + ".mewossh.bak"
		if err := writeConfigAtomically(backup, c.original, 0o600); err != nil {
			return fmt.Errorf("备份客户端配置: %w", err)
		}
		result.BackupPath = backup
	} else if err == nil {
		return errors.New("配置已被其他程序创建，请重试")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeConfigAtomically(c.path, next, c.mode); err != nil {
		return fmt.Errorf("保存客户端配置: %w", err)
	}
	result.Changed = true
	return nil
}

func writeConfigAtomically(path string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".mewossh-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Chmod(mode)
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func FormatClientSnippet(id ClientID, exePath, dataDir string) string {
	args := launchArgs(dataDir)
	if id == ClientCodex {
		return codexBlock(exePath, args, "\n")
	}
	if !slices.Contains(supportedClients[:], id) {
		return ""
	}
	type launch struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	raw, _ := json.MarshalIndent(map[string]map[string]launch{"mcpServers": {managedServer: {exePath, args}}}, "", "  ")
	return string(raw) + "\n"
}

// LoopbackURL accepts HTTP(S) endpoints on this machine without credentials.
func LoopbackURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
		switch strings.ToLower(u.Hostname()) {
		case "localhost", "127.0.0.1", "::1":
			if port := u.Port(); port == "" && !strings.HasSuffix(u.Host, ":") {
				return u, nil
			} else if n, err := strconv.ParseUint(port, 10, 16); err == nil && n > 0 {
				return u, nil
			}
		}
	}
	return nil, errors.New("请输入本机 HTTP(S) 地址，例如 http://127.0.0.1:11434")
}

type jsonObject = map[string]json.RawMessage

type jsonClientConfig struct {
	root    jsonObject
	servers jsonObject
	entry   jsonObject
}

func parseJSONClient(raw []byte, exists bool) (*jsonClientConfig, error) {
	c := &jsonClientConfig{root: jsonObject{}, servers: jsonObject{}}
	if !exists {
		return c, nil
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &c.root) != nil || c.root == nil {
		return nil, errors.New("客户端配置须为有效的 UTF-8 JSON 对象")
	}
	if servers, ok := c.root["mcpServers"]; ok {
		if json.Unmarshal(servers, &c.servers) != nil || c.servers == nil {
			return nil, errors.New("客户端配置的 mcpServers 须为 JSON 对象")
		}
	}
	if entry, ok := c.servers[managedServer]; ok {
		if json.Unmarshal(entry, &c.entry) != nil || c.entry == nil {
			return nil, errors.New("客户端配置的 mcpServers.mewossh 须为 JSON 对象")
		}
	}
	return c, nil
}

func (c *jsonClientConfig) command() (command string, args []string, stdio bool) {
	_ = json.Unmarshal(c.entry["command"], &command)
	if json.Unmarshal(c.entry["args"], &args) != nil {
		args = nil
	}
	transport := ""
	_ = json.Unmarshal(c.entry["type"], &transport)
	stdio = c.entry["url"] == nil && c.entry["serverUrl"] == nil && c.entry["httpUrl"] == nil &&
		(transport == "" || transport == "stdio")
	return command, args, stdio
}

func (c *jsonClientConfig) install(exe string, args []string) ([]byte, error) {
	if c.entry == nil {
		c.entry = jsonObject{}
	}
	c.entry["command"], _ = json.Marshal(exe)
	c.entry["args"], _ = json.Marshal(args)
	// Replace alternative transports only on the managed entry.
	delete(c.entry, "url")
	delete(c.entry, "serverUrl")
	delete(c.entry, "httpUrl")
	if c.entry["type"] != nil {
		c.entry["type"] = json.RawMessage(`"stdio"`)
	}
	entry, err := json.Marshal(c.entry)
	if err != nil {
		return nil, err
	}
	c.servers[managedServer] = entry
	return c.encode()
}

func (c *jsonClientConfig) uninstall() ([]byte, error) {
	delete(c.servers, managedServer)
	return c.encode()
}

func (c *jsonClientConfig) encode() ([]byte, error) {
	servers, err := json.Marshal(c.servers)
	if err != nil {
		return nil, err
	}
	c.root["mcpServers"] = servers
	raw, err := json.MarshalIndent(c.root, "", "  ")
	return append(raw, '\n'), err
}

// Codex configuration is edited by source ranges, not reserialized. This keeps
// unrelated bytes intact and recognizes table-looking text inside TOML strings,
// inline tables, arrays, and comments.
type tomlSpan struct{ start, end int }

func (s tomlSpan) text(source string) string { return source[s.start:s.end] }

type tomlStatement struct {
	tomlSpan
	tokens   []tomlSpan
	comments []tomlSpan
}

type tomlField struct {
	tomlStatement
	values []tomlSpan
}

type codexConfig struct {
	source  string
	eol     string
	header  tomlSpan
	managed []tomlStatement
	fields  map[string]tomlField
}

func parseCodexConfig(source string) (*codexConfig, error) {
	if !utf8.ValidString(source) {
		return nil, errors.New("文件含有无效的 UTF-8")
	}
	c := &codexConfig{source: source, eol: "\n", fields: make(map[string]tomlField)}
	if strings.Contains(source, "\r\n") {
		c.eol = "\r\n"
	}
	var table []string
	owned := false
	err := scanTOML(source, func(st tomlStatement) error {
		tokens := st.tokens
		if tokens[0].text(source) == "[" {
			array := len(tokens) >= 4 && tokens[1].text(source) == "["
			width := 1
			if array {
				width = 2
			}
			var ok bool
			if len(tokens) <= 2*width || st.tokens[len(tokens)-1].text(source) != "]" ||
				array && st.tokens[len(tokens)-2].text(source) != "]" {
				return errors.New("表头格式无效")
			}
			table, ok = tomlKey(source, tokens[width:len(tokens)-width])
			if !ok {
				return errors.New("表名无效")
			}
			owned = len(table) >= 2 && table[0] == "mcp_servers" && table[1] == managedServer
			if array && len(table) == 1 && table[0] == "mcp_servers" {
				return errors.New("mcp_servers 须为普通表")
			}
			if !owned {
				return nil
			}
			if len(table) == 2 {
				if array || c.header.end != 0 {
					return errors.New("mcp_servers.mewossh 须为单个普通表")
				}
				c.header = st.tomlSpan
			}
			c.managed = append(c.managed, st)
			return nil
		}
		eq := slices.IndexFunc(tokens, func(t tomlSpan) bool { return t.text(source) == "=" })
		if eq <= 0 || eq == len(tokens)-1 {
			return errors.New("键值对格式无效")
		}
		key, ok := tomlKey(source, tokens[:eq])
		if !ok {
			return errors.New("键名无效")
		}
		if len(table) == 0 && key[0] == "mcp_servers" && (len(key) == 1 || key[1] == managedServer) ||
			len(table) == 1 && table[0] == "mcp_servers" && key[0] == managedServer {
			return errors.New("请使用 [mcp_servers.mewossh] 表配置 MewoSSH")
		}
		if owned {
			c.managed = append(c.managed, st)
			if len(table) == 2 && len(key) == 1 {
				switch key[0] {
				case "command", "args", "url":
					if _, exists := c.fields[key[0]]; exists {
						return errors.New("MewoSSH 表包含重复字段")
					}
					c.fields[key[0]] = tomlField{st, tokens[eq+1:]}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (c *codexConfig) command() string {
	values := c.fields["command"].values
	if len(values) == 1 {
		command, _ := tomlString(values[0].text(c.source))
		return command
	}
	return ""
}

func (c *codexConfig) args() []string {
	values := c.fields["args"].values
	if len(values) < 2 || values[0].text(c.source) != "[" || values[len(values)-1].text(c.source) != "]" {
		return nil
	}
	var args []string
	for i, token := range values[1 : len(values)-1] {
		value := token.text(c.source)
		if i%2 == 1 {
			if value != "," {
				return nil
			}
		} else {
			arg, ok := tomlString(value)
			if !ok {
				return nil
			}
			args = append(args, arg)
		}
	}
	return args
}

type tomlEdit struct {
	tomlSpan
	text string
}

func (c *codexConfig) install(exe string, args []string) string {
	if c.header.end == 0 {
		prefix := c.source
		if prefix != "" && !strings.HasSuffix(prefix, "\n") {
			prefix += c.eol
		}
		return prefix + codexBlock(exe, args, c.eol)
	}
	var edits []tomlEdit
	var missing strings.Builder
	for _, field := range []struct {
		key   string
		value string
		same  bool
	}{
		{"command", tomlQuote(exe), c.command() == exe},
		{"args", tomlArray(args), slices.Equal(c.args(), args)},
	} {
		if field.same {
			continue
		}
		f, ok := c.fields[field.key]
		if !ok {
			missing.WriteString(field.key + " = " + field.value + c.eol)
			continue
		}
		span := tomlSpan{f.values[0].start, f.values[len(f.values)-1].end}
		value := field.value
		comments := c.commentText(f.comments, span)
		if comments != "" {
			if field.key == "args" {
				value = "[" + c.eol + comments + value[1:]
			} else {
				// A malformed multiline command value can still contain comments.
				edits = append(edits, tomlEdit{tomlSpan{f.start, f.start}, comments})
			}
		}
		edits = append(edits, tomlEdit{span, value})
	}
	if missing.Len() > 0 {
		text := missing.String()
		if c.source[c.header.end-1] != '\n' {
			text = c.eol + text
		}
		edits = append(edits, tomlEdit{tomlSpan{c.header.end, c.header.end}, text})
	}
	if stale, ok := c.fields["url"]; ok {
		edits = append(edits, tomlEdit{stale.tomlSpan, c.commentText(stale.comments, stale.tomlSpan)})
	}
	return c.apply(edits)
}

func (c *codexConfig) uninstall() string {
	edits := make([]tomlEdit, 0, len(c.managed))
	for _, st := range c.managed {
		edits = append(edits, tomlEdit{st.tomlSpan, c.commentText(st.comments, st.tomlSpan)})
	}
	return c.apply(edits)
}

func (c *codexConfig) commentText(comments []tomlSpan, within tomlSpan) string {
	var out strings.Builder
	for _, comment := range comments {
		if comment.start >= within.start && comment.end <= within.end {
			out.WriteString(comment.text(c.source))
			out.WriteString(c.eol)
		}
	}
	return out.String()
}

func (c *codexConfig) apply(edits []tomlEdit) string {
	slices.SortStableFunc(edits, func(a, b tomlEdit) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	var out strings.Builder
	start := 0
	for _, edit := range edits {
		out.WriteString(c.source[start:edit.start])
		out.WriteString(edit.text)
		start = edit.end
	}
	out.WriteString(c.source[start:])
	return out.String()
}

func codexBlock(exe string, args []string, eol string) string {
	return "[mcp_servers.mewossh]" + eol + "command = " + tomlQuote(exe) + eol + "args = " + tomlArray(args) + eol
}

func tomlArray(args []string) string {
	values := make([]string, len(args))
	for i, arg := range args {
		values[i] = tomlQuote(arg)
	}
	return "[" + strings.Join(values, ", ") + "]"
}

func tomlQuote(value string) string {
	quoted, _ := json.Marshal(value)
	// JSON escapes are also TOML basic string escapes; TOML additionally
	// disallows a raw DEL character.
	return strings.ReplaceAll(string(quoted), "\x7f", `\u007f`)
}

// scanTOML finds statements without interpreting values that belong to other
// tables. Brackets and multiline strings keep interior lines in one statement.
func scanTOML(source string, visit func(tomlStatement) error) error {
	var st tomlStatement
	var closeBrackets []byte
	flush := func(end int) error {
		st.end = end
		if len(st.tokens) > 0 {
			if err := visit(st); err != nil {
				return fmt.Errorf("第 %d 行: %w", 1+strings.Count(source[:st.start], "\n"), err)
			}
		}
		st = tomlStatement{tomlSpan: tomlSpan{start: end}}
		return nil
	}
	for i := 0; i < len(source); {
		start := i
		i++
		switch ch := source[start]; ch {
		case ' ', '\t', '\r':
			continue
		case '\n':
			if len(closeBrackets) == 0 {
				if err := flush(i); err != nil {
					return err
				}
			}
			continue
		case '#':
			for i < len(source) && source[i] != '\n' && source[i] != '\r' {
				i++
			}
			if len(st.tokens) != 0 {
				st.comments = append(st.comments, tomlSpan{start, i})
			}
			continue
		case '"', '\'':
			end, ok := tomlQuotedEnd(source, start)
			if !ok {
				return errors.New("字符串引号未闭合")
			}
			i = end
		case '[':
			closeBrackets = append(closeBrackets, ']')
		case '{':
			closeBrackets = append(closeBrackets, '}')
		case ']', '}':
			n := len(closeBrackets)
			if n == 0 || closeBrackets[n-1] != ch {
				return errors.New("括号不匹配")
			}
			closeBrackets = closeBrackets[:n-1]
		case '.', ',', '=':
			// Single-character delimiters.
		default:
			for i < len(source) && !strings.ContainsRune(" \t\r\n#[]{}.,=\"'", rune(source[i])) {
				i++
			}
		}
		st.tokens = append(st.tokens, tomlSpan{start, i})
	}
	if len(closeBrackets) != 0 {
		return errors.New("括号未闭合")
	}
	return flush(len(source))
}

func tomlQuotedEnd(source string, start int) (int, bool) {
	quote := source[start]
	triple := start+2 < len(source) && source[start+1] == quote && source[start+2] == quote
	if !triple {
		for i := start + 1; i < len(source); i++ {
			switch {
			case source[i] == quote:
				return i + 1, true
			case source[i] == '\r' || source[i] == '\n':
				return 0, false
			case quote == '"' && source[i] == '\\':
				i++
				if i < len(source) && (source[i] == '\r' || source[i] == '\n') {
					return 0, false
				}
			}
		}
		return 0, false
	}
	for i := start + 3; i < len(source); i++ {
		if quote == '"' && source[i] == '\\' {
			i++
			continue
		}
		if source[i] != quote {
			continue
		}
		end := i + 1
		for end < len(source) && source[end] == quote {
			end++
		}
		if end-i >= 3 {
			return end, end-i <= 5
		}
		i = end - 1
	}
	return 0, false
}

func tomlKey(source string, tokens []tomlSpan) ([]string, bool) {
	if len(tokens)%2 == 0 {
		return nil, false
	}
	keys := make([]string, 0, len(tokens)/2+1)
	for i, token := range tokens {
		word := token.text(source)
		if i%2 == 1 {
			if word != "." {
				return nil, false
			}
			continue
		}
		if word[0] == '"' || word[0] == '\'' {
			var ok bool
			word, ok = tomlString(word)
			if !ok {
				return nil, false
			}
		} else {
			for _, ch := range word {
				if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-') {
					return nil, false
				}
			}
		}
		keys = append(keys, word)
	}
	return keys, true
}

func tomlString(value string) (string, bool) {
	if len(value) < 2 || value[0] != '"' && value[0] != '\'' {
		return "", false
	}
	quote := value[0]
	multiline := len(value) >= 6 && value[1] == quote && value[2] == quote
	width := 1
	if multiline {
		width = 3
	}
	raw := value[width : len(value)-width]
	if multiline {
		raw = strings.TrimPrefix(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	}
	if quote == '\'' {
		return raw, true
	}
	var out strings.Builder
	for {
		i := strings.IndexByte(raw, '\\')
		if i < 0 {
			out.WriteString(raw)
			return out.String(), true
		}
		out.WriteString(raw[:i])
		raw = raw[i:]
		if multiline {
			if next := strings.TrimLeft(raw[1:], " \t"); strings.HasPrefix(next, "\n") {
				raw = strings.TrimLeft(next, " \t\n")
				continue
			}
		}
		if len(raw) < 2 || !strings.ContainsRune(`btnfr"\uU`, rune(raw[1])) {
			return "", false
		}
		r, _, next, err := strconv.UnquoteChar(raw, '"')
		if err != nil {
			return "", false
		}
		out.WriteRune(r)
		raw = next
	}
}
