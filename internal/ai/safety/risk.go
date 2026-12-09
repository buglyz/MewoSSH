package safety

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mewossh/internal/core"
)

type RiskLevel string

const (
	RiskL0ReadOnly    RiskLevel = "L0"
	RiskL1StateChange RiskLevel = "L1"
	RiskL2HighRisk    RiskLevel = "L2"
)

type RiskAssessment struct {
	Level                RiskLevel
	Label                string
	Reason               string
	MatchedRules         []string
	RequireDoubleConfirm bool
}

// ClassifyCommand inspects shell source without executing it. Only recognized
// read-only forms receive L0; an unknown command requires confirmation.
func ClassifyCommand(cmd string) RiskAssessment {
	gate := commandGate{risk: RiskAssessment{Level: RiskL0ReadOnly}}
	gate.inspect(cmd, 0)
	if !gate.sawCommand && gate.risk.Level == RiskL0ReadOnly {
		gate.mark(RiskL1StateChange, "empty-command", "未识别到可执行的诊断命令")
	}
	switch gate.risk.Level {
	case RiskL0ReadOnly:
		gate.risk.Label = "只读诊断"
		gate.risk.Reason = "仅识别到只读诊断操作"
		gate.risk.MatchedRules = []string{"read-only-allowlist"}
	case RiskL1StateChange:
		gate.risk.Label = "变更操作"
	case RiskL2HighRisk:
		gate.risk.Label = "高危命令"
		gate.risk.RequireDoubleConfirm = true
	}
	return gate.risk
}

type commandGate struct {
	risk       RiskAssessment
	sawCommand bool
}

func (g *commandGate) mark(level RiskLevel, rule, reason string) {
	if level > g.risk.Level {
		g.risk.Level, g.risk.Reason = level, reason
	}
	if !slices.Contains(g.risk.MatchedRules, rule) {
		g.risk.MatchedRules = append(g.risk.MatchedRules, rule)
	}
}

func (g *commandGate) high(rule, reason string) {
	g.mark(RiskL2HighRisk, rule, reason)
}

func (g *commandGate) confirm(rule, reason string) {
	g.mark(RiskL1StateChange, rule, reason)
}

const maxShellDepth = 32

type shellWord struct {
	text, raw string
	dynamic   bool
	output    commandFlow
}

type commandFlow struct {
	download bool
	sql      string
}

func (f commandFlow) merge(other commandFlow) commandFlow {
	if f.sql == "" {
		f.sql = other.sql
	}
	f.download = f.download || other.download
	return f
}

type shellScanner struct {
	gate *commandGate
	text string
	pos  int
}

func (g *commandGate) inspect(script string, depth int) commandFlow {
	return (&shellScanner{gate: g, text: script}).scan(depth, 0, commandFlow{})
}

var recursiveFork = regexp.MustCompile(`^(?:(?:function)[ \t]+)?([a-zA-Z_][a-zA-Z_0-9]*|:)\s*\(\s*\)\s*\{\s*([a-zA-Z_][a-zA-Z_0-9]*|:)\s*\|\s*([a-zA-Z_][a-zA-Z_0-9]*|:)\s*&\s*;?\s*\}\s*;?\s*([a-zA-Z_][a-zA-Z_0-9]*|:)`)

func isForkBomb(script string) bool {
	m := recursiveFork.FindStringSubmatch(script)
	return len(m) == 5 && m[1] == m[2] && m[1] == m[3] && m[1] == m[4]
}

// scan keeps pipeline state separate across statement boundaries. Recursive
// scans handle parentheses and substitutions with their own quoting state.
func (p *shellScanner) scan(depth int, terminator byte, stdin commandFlow) commandFlow {
	if depth >= maxShellDepth {
		p.gate.high("nested-shell-depth", "嵌套命令过深，需人工核对")
		p.pos = len(p.text)
		return commandFlow{}
	}
	var words []shellWord
	var upstream, group, redirected, output commandFlow
	awaitingStage := false
	flush := func(piped bool) {
		stage := group.merge(p.gate.segment(words, stdin.merge(upstream).merge(redirected), depth))
		output = output.merge(stage)
		if piped {
			upstream = upstream.merge(stage)
		} else {
			upstream = commandFlow{}
		}
		group, redirected, words = commandFlow{}, commandFlow{}, words[:0]
		awaitingStage = piped
	}
	for p.pos < len(p.text) {
		c := p.text[p.pos]
		if len(words) == 0 && (c == '{' || c == '}') &&
			(p.pos+1 == len(p.text) || shellBoundary(p.text[p.pos+1])) {
			p.pos++
			if c == '{' {
				awaitingStage = false
				group = group.merge(p.scan(depth+1, '}', stdin.merge(upstream)))
				continue
			}
			flush(false)
			if terminator == '}' {
				return output
			}
			p.gate.confirm("shell-syntax", "命令包含未配对的花括号")
			continue
		}
		switch c {
		case ' ', '\t', '\r':
			p.pos++
		case '#':
			for p.pos < len(p.text) && p.text[p.pos] != '\n' {
				p.pos++
			}
		case ';':
			flush(false)
			p.pos++
		case '\n':
			if !awaitingStage {
				flush(false)
			}
			p.pos++
		case '|':
			p.pos++
			logicalOr := p.take('|')
			if !logicalOr {
				p.take('&')
			}
			flush(!logicalOr)
		case '&':
			if strings.HasPrefix(p.text[p.pos:], "&>") {
				awaitingStage = false
				redirected = redirected.merge(p.redirect(depth))
			} else {
				flush(false)
				p.pos++
				p.take('&')
			}
		case '<', '>':
			awaitingStage = false
			redirected = redirected.merge(p.redirect(depth))
		case '(':
			if len(words) > 0 {
				flush(false)
			}
			p.pos++
			awaitingStage = false
			group = group.merge(p.scan(depth+1, ')', stdin.merge(upstream)))
		case ')':
			flush(false)
			p.pos++
			if terminator == ')' {
				return output
			}
			p.gate.confirm("shell-syntax", "命令包含未配对的括号")
		default:
			if len(words) == 0 && isForkBomb(p.text[p.pos:]) {
				p.gate.high("fork-bomb", "递归创建进程可能耗尽系统资源")
			}
			word := p.word(depth)
			if word.raw == "\\\n" || word.raw == "\\\r\n" {
				continue
			}
			awaitingStage = false
			// A numeric I/O descriptor touches the operator, unlike an
			// ordinary numeric argument followed by whitespace.
			if p.pos < len(p.text) && strings.ContainsRune("<>", rune(p.text[p.pos])) && allDigits(word.raw) {
				continue
			}
			words = append(words, word)
		}
	}
	flush(false)
	if terminator != 0 {
		p.gate.confirm("shell-syntax", "命令包含未闭合的子 shell")
	}
	return output
}

func (p *shellScanner) take(c byte) bool {
	if p.pos < len(p.text) && p.text[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

func allDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

func (p *shellScanner) redirect(depth int) commandFlow {
	op := p.text[p.pos : p.pos+1]
	for _, form := range []string{"&>>", "&>", ">>", ">|", ">&", "<>", "<<-", "<<<", "<<", "<&"} {
		if strings.HasPrefix(p.text[p.pos:], form) {
			op = form
			break
		}
	}
	p.pos += len(op)
	p.gate.confirm("shell-redirection", "命令使用了 shell 重定向")
	for p.pos < len(p.text) && strings.ContainsRune(" \t", rune(p.text[p.pos])) {
		p.pos++
	}
	if p.take('(') {
		return p.scan(depth+1, ')', commandFlow{})
	}
	if p.pos < len(p.text) && !shellBoundary(p.text[p.pos]) {
		target := p.word(depth)
		if strings.Contains(op, ">") && protectedWrite(target.text) {
			p.gate.high("protected-write", "重定向会写入磁盘设备或关键系统路径")
		}
		return target.output
	}
	return commandFlow{}
}

func shellBoundary(c byte) bool {
	return strings.ContainsRune(" \t\r\n;|&()<>", rune(c))
}

func (p *shellScanner) word(depth int) shellWord {
	start := p.pos
	var value strings.Builder
	var result shellWord
	var quote byte
	for p.pos < len(p.text) {
		c := p.text[p.pos]
		if quote == 0 && shellBoundary(c) {
			break
		}
		p.pos++
		if quote == '\'' {
			if c == quote {
				quote = 0
			} else {
				value.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"':
			if quote == c {
				quote = 0
			} else {
				quote = c
			}
		case '\'':
			if quote == 0 {
				quote = c
			} else {
				value.WriteByte(c)
			}
		case '\\':
			if p.take('\n') {
				continue
			}
			if strings.HasPrefix(p.text[p.pos:], "\r\n") {
				p.pos += 2
				continue
			}
			if p.pos < len(p.text) && (quote == 0 || strings.ContainsRune("$`\"\\", rune(p.text[p.pos]))) {
				value.WriteByte(p.text[p.pos])
				p.pos++
			} else {
				value.WriteByte('\\')
				if p.pos == len(p.text) {
					p.gate.confirm("shell-syntax", "命令包含未完成的转义")
				}
			}
		case '$':
			if p.take('(') {
				result.dynamic = true
				result.output = result.output.merge(p.scan(depth+1, ')', commandFlow{}))
				value.WriteString("$()")
			} else if quote == 0 && p.take('\'') {
				value.WriteString(p.ansiQuoted())
			} else {
				result.dynamic = true
				value.WriteByte('$')
			}
		case '`':
			result.dynamic = true
			result.output = result.output.merge(p.backticks(depth + 1))
			value.WriteString("``")
		default:
			if quote == 0 && strings.ContainsRune("*?[{", rune(c)) {
				result.dynamic = true
			}
			value.WriteByte(c)
		}
	}
	if quote != 0 {
		p.gate.confirm("shell-syntax", "命令包含未闭合的引号")
	}
	result.text, result.raw = value.String(), p.text[start:p.pos]
	return result
}

func (p *shellScanner) ansiQuoted() string {
	var out strings.Builder
	for p.pos < len(p.text) {
		if p.take('\'') {
			return out.String()
		}
		r, multibyte, tail, err := strconv.UnquoteChar(p.text[p.pos:], '\'')
		if err != nil {
			out.WriteByte(p.text[p.pos])
			p.pos++
			continue
		}
		if multibyte {
			out.WriteRune(r)
		} else {
			out.WriteByte(byte(r))
		}
		p.pos = len(p.text) - len(tail)
	}
	p.gate.confirm("shell-syntax", "命令包含未闭合的引号")
	return out.String()
}

func (p *shellScanner) backticks(depth int) commandFlow {
	var body strings.Builder
	for p.pos < len(p.text) {
		if p.take('`') {
			return p.gate.inspect(body.String(), depth)
		}
		c := p.text[p.pos]
		p.pos++
		if c == '\\' && p.pos < len(p.text) && strings.ContainsRune("\\$`", rune(p.text[p.pos])) {
			c = p.text[p.pos]
			p.pos++
		}
		body.WriteByte(c)
	}
	p.gate.confirm("shell-syntax", "命令包含未闭合的反引号")
	return p.gate.inspect(body.String(), depth)
}

var assignment = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*=`)

func executable(w shellWord) string {
	return strings.ToLower(path.Base(w.text))
}

func (g *commandGate) segment(words []shellWord, stdin commandFlow, depth int) commandFlow {
	if len(words) == 0 {
		return commandFlow{}
	}
	if depth >= maxShellDepth {
		g.high("nested-shell-depth", "嵌套命令过深，需人工核对")
		return commandFlow{}
	}
	g.sawCommand = true
	words = g.unwrap(words)
	if len(words) == 0 {
		g.confirm("no-read-only-command", "该操作需要确认")
		return commandFlow{}
	}
	name, argv := executable(words[0]), words[1:]
	args := wordTexts(argv)
	var flow commandFlow
	if name == "curl" || name == "wget" {
		flow.download = true
	}
	if name == "echo" || name == "printf" {
		flow.sql = sqlRisk(strings.Join(args, " "))
	}
	if isShell(name) || isPython(name) {
		if stdin.download {
			g.high("download-to-interpreter", "下载内容会直接交由解释器执行")
		}
		for _, arg := range argv {
			if arg.output.download {
				g.high("download-to-interpreter", "下载内容会直接交由解释器执行")
			}
		}
	}
	if isShell(name) {
		if script, ok := shellScriptArg(argv); ok {
			if script.dynamic {
				g.high("dynamic-shell-script", "解释器将执行展开后生成的命令")
			} else {
				flow = flow.merge(g.inspect(script.text, depth+1))
			}
		}
	}
	if name == "eval" {
		g.high("eval", "eval 会将参数重新解释为命令")
		g.inspect(strings.Join(args, " "), depth+1)
	}
	if core.IsDangerousCommand(name) {
		g.high("core-dangerous-command", "命中现有命令片段的高危规则")
	}
	g.destructive(name, argv, args, stdin, depth)
	dir := path.Dir(words[0].text)
	standardPath := !strings.ContainsRune(words[0].text, '/') ||
		slices.Contains([]string{"/bin", "/sbin", "/usr/bin", "/usr/sbin"}, dir)
	if words[0].dynamic || !standardPath || !readOnly(name, argv, args) {
		g.confirm("needs-confirmation", "该命令需要确认后执行")
	}
	return flow
}

var wrapperValueOptions = map[string][]string{
	"exec":    {"-a"},
	"time":    {"-f", "-o", "--format", "--output"},
	"nice":    {"-n", "--adjustment"},
	"nohup":   nil,
	"setsid":  nil,
	"stdbuf":  {"-i", "-o", "-e", "--input", "--output", "--error"},
	"timeout": {"-k", "-s", "--signal", "--kill-after"},
	"xargs":   {"-a", "-n", "-s", "-I", "-L", "-P", "-d", "-E", "--max-args", "--max-chars", "--max-lines", "--max-procs", "--replace", "--delimiter", "--arg-file"},
	"busybox": nil,
	"toybox":  nil,
}

func (g *commandGate) unwrap(words []shellWord) []shellWord {
	for len(words) > 0 && !words[0].dynamic {
		head, args := words[0], words[1:]
		if assignment.MatchString(head.text) {
			g.confirm("environment-assignment", "命令设置了环境变量")
			words = args
			continue
		}
		wrapper := executable(head)
		switch wrapper {
		case "sudo", "doas":
			words = afterOptions(args, []string{"-u", "-g", "-h", "-p", "-C", "-R", "-D", "-T", "--user", "--group", "--host", "--prompt", "--close-from", "--chroot", "--chdir", "--command-timeout"})
		case "env":
			g.confirm("environment-access", "环境变量可能包含凭据")
			words = afterOptions(args, []string{"-u", "-C", "-S", "--unset", "--chdir", "--split-string"})
		case "command":
			if optionPresent(wordTexts(args), "vV") {
				return words
			}
			words = afterOptions(args, nil)
		case "!", "{", "}", "if", "then", "elif", "else", "while", "until", "do":
			g.confirm("shell-control", "命令包含 shell 控制结构")
			words = args
		default:
			valueOptions, ok := wrapperValueOptions[wrapper]
			if !ok {
				return words
			}
			g.confirm("command-wrapper", "该命令会通过包装程序启动其他命令")
			words = afterOptions(args, valueOptions)
			if wrapper == "timeout" && len(words) > 0 {
				words = words[1:]
			}
		}
	}
	return words
}

// afterOptions strips wrapper/global options, including attached short values
// and long equals forms. Subcommand operands remain in the original order.
func afterOptions(words []shellWord, valueOptions []string) []shellWord {
	for len(words) > 0 {
		option := words[0].text
		if option == "--" {
			return words[1:]
		}
		if !strings.HasPrefix(option, "-") || option == "-" {
			break
		}
		words = words[1:]
		takesNext := slices.Contains(valueOptions, option)
		if !takesNext && !strings.HasPrefix(option, "--") && len(option) > 2 {
			for i := 1; i < len(option); i++ {
				if slices.Contains(valueOptions, "-"+option[i:i+1]) {
					takesNext = i == len(option)-1
					break
				}
			}
		}
		if takesNext && len(words) > 0 {
			words = words[1:]
		}
	}
	return words
}

func wordTexts(words []shellWord) []string {
	result := make([]string, len(words))
	for i, word := range words {
		result[i] = word.text
	}
	return result
}

func optionPresent(args []string, short string, long ...string) bool {
	return matchOption(args, short, false, long)
}

// Some tools accept abbreviated long options. Consider possible matches
// when screening for side effects, but require exact options to grant L0.
func riskyOption(args []string, short string, long ...string) bool {
	return matchOption(args, short, true, long)
}

func matchOption(args []string, short string, prefixes bool, long []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--") {
			opt, _, _ := strings.Cut(arg, "=")
			for _, candidate := range long {
				if opt == candidate || (prefixes && strings.HasPrefix(candidate, opt)) {
					return true
				}
			}
		} else if strings.HasPrefix(arg, "-") && strings.ContainsAny(arg[1:], short) {
			return true
		}
	}
	return false
}

func isShell(name string) bool {
	switch name {
	case "sh", "bash", "dash", "zsh", "ksh", "ash", "fish":
		return true
	}
	return false
}

func isPython(name string) bool {
	suffix, ok := strings.CutPrefix(name, "python")
	return ok && (suffix == "" || (suffix[0] >= '0' && suffix[0] <= '9'))
}

func shellScriptArg(args []shellWord) (shellWord, bool) {
	runScript := false
	i := 0
	for ; i < len(args); i++ {
		option := args[i].text
		if option == "--" {
			i++
			break
		}
		if args[i].dynamic || option == "-" || option == "+" ||
			(!strings.HasPrefix(option, "-") && !strings.HasPrefix(option, "+")) {
			break
		}
		switch option {
		case "-O", "+O", "-o", "+o", "--rcfile", "--init-file":
			i++
		default:
			if option[0] == '-' && !strings.HasPrefix(option, "--") && strings.ContainsRune(option[1:], 'c') {
				runScript = true
			}
		}
	}
	if runScript && i < len(args) {
		return args[i], true
	}
	return shellWord{}, false
}

func protectedWrite(target string) bool {
	target = path.Clean(target)
	switch target {
	case "/etc/passwd", "/etc/shadow", "/etc/sudoers", "/boot":
		return true
	}
	for _, prefix := range []string{"/dev/sd", "/dev/nvme", "/boot/", "/etc/sudoers.d/"} {
		if strings.HasPrefix(target, prefix) {
			return true
		}
	}
	return false
}

func criticalRoot(arg string) bool {
	arg = strings.TrimRight(arg, "/")
	if arg == "" {
		return true
	}
	arg = path.Clean(arg)
	switch strings.TrimSuffix(strings.TrimSuffix(arg, "/**"), "/*") {
	case "", "/", "/etc", "/var", "/usr", "/home", "~", "$HOME", "${HOME}":
		return true
	}
	return protectedWrite(arg)
}

var systemctlValueOptions = []string{"-H", "-M", "-t", "--host", "--machine", "--type", "--state", "--property", "--root", "--lines", "-n", "--signal", "-s", "--job-mode"}

func (g *commandGate) destructive(name string, argv []shellWord, args []string, stdin commandFlow, depth int) {
	switch {
	case strings.HasPrefix(name, "mkfs"), name == "wipefs", name == "fdisk", name == "parted",
		name == "sfdisk", name == "shred":
		g.high("disk-operation", "命令可能破坏磁盘、分区或文件内容")
	case name == "shutdown", name == "reboot", name == "poweroff", name == "halt":
		g.high("host-power", "命令会中断远程主机运行")
	}
	switch name {
	case "rm":
		if riskyOption(args, "rR", "--recursive") && riskyOption(args, "f", "--force") {
			g.high("recursive-force-remove", "命令会递归强制删除文件")
		}
		for _, target := range args {
			if target != "" && criticalRoot(target) {
				g.high("critical-root-remove", "命令以关键系统路径为删除目标")
			}
		}
	case "dd":
		for _, arg := range args {
			if strings.HasPrefix(strings.ToLower(arg), "if=") || (strings.HasPrefix(arg, "of=") && protectedWrite(arg[3:])) {
				g.high("raw-disk-copy", "dd 可覆盖设备或文件内容")
			}
		}
	case "init", "telinit":
		if len(args) > 0 && (args[0] == "0" || args[0] == "6") {
			g.high("host-power", "命令会关闭或重启远程主机")
		}
	case "chmod":
		for i, mode := range args {
			if mode == "777" || mode == "0777" {
				if riskyOption(args, "R", "--recursive") || slices.Contains(args[i+1:], "/") {
					g.high("world-writable-tree", "命令会开放关键路径或整棵目录的权限")
				}
				break
			}
		}
	case "chown":
		if riskyOption(args, "R", "--recursive") {
			g.high("recursive-owner-change", "命令会递归更改文件归属")
		}
	case "iptables", "ip6tables":
		if riskyOption(args, "FX", "--flush", "--delete-chain") {
			g.high("firewall-flush", "命令会清空防火墙规则或删除规则链")
		}
	case "nft":
		if slices.Contains(args, "flush") {
			g.high("firewall-flush", "命令会清空防火墙规则")
		}
	case "ufw":
		if slices.Contains(args, "disable") || slices.Contains(args, "reset") {
			g.high("firewall-disable", "命令会停用或重置防火墙")
		}
	case "systemctl":
		sub := wordTexts(afterOptions(argv, systemctlValueOptions))
		if len(sub) > 1 && slices.Contains([]string{"stop", "disable", "mask"}, sub[0]) {
			for _, unit := range sub[1:] {
				unit, _, _ = strings.Cut(strings.ToLower(unit), ".")
				unit, _, _ = strings.Cut(unit, "@")
				if slices.Contains([]string{"ssh", "sshd", "networking", "networkmanager"}, unit) {
					g.high("remote-access-service", "命令可能中断 SSH 或主机网络")
				}
			}
		}
	case "killall":
		g.high("killall", "命令会按进程名批量终止进程")
	case "kill", "pkill":
		for i, arg := range args {
			signal := strings.TrimPrefix(strings.ToUpper(arg), "-")
			signal = strings.TrimPrefix(signal, "-SIGNAL=")
			if (arg == "-s" || arg == "--signal") && i+1 < len(args) {
				signal = strings.ToUpper(args[i+1])
			}
			if (signal == "9" || signal == "KILL" || signal == "SIGKILL") &&
				(strings.HasPrefix(arg, "-") && (name == "pkill" || slices.Contains(args[i+1:], "1"))) {
				g.high("forced-process-kill", "命令会强制终止系统进程或一组进程")
			}
		}
	case "tee":
		for _, arg := range args {
			if protectedWrite(arg) {
				g.high("protected-write", "tee 会写入磁盘设备或关键系统路径")
			}
		}
	case "find":
		for i := 0; i+1 < len(argv); i++ {
			if slices.Contains([]string{"-exec", "-execdir", "-ok", "-okdir"}, argv[i].text) {
				end := i + 1
				for end < len(argv) && argv[end].text != ";" && argv[end].text != "+" {
					end++
				}
				g.segment(argv[i+1:end], commandFlow{}, depth+1)
				i = end
			}
		}
	case "drop", "truncate", "delete", "with":
		raw := make([]string, len(argv))
		for i := range argv {
			raw[i] = argv[i].raw
		}
		g.markSQL(sqlRisk(name + " " + strings.Join(raw, " ")))
	case "mysql", "mariadb", "psql", "sqlite3", "sqlcmd":
		g.markSQL(stdin.sql)
		for _, arg := range args {
			for _, opt := range []string{"--command=", "--execute=", "-c", "-e", "-Q"} {
				if strings.HasPrefix(arg, opt) {
					arg = strings.TrimPrefix(arg[len(opt):], "=")
					break
				}
			}
			g.markSQL(sqlRisk(arg))
		}
	}
}

func (g *commandGate) markSQL(rule string) {
	if rule != "" {
		g.high(rule, "SQL 会删除对象或清空整表数据")
	}
}

// Skip string literals and comments before looking for a top-level WHERE.
var sqlTokens = regexp.MustCompile(`(?s:/\*.*?(?:\*/|\z))|--[^\r\n]*|#[^\r\n]*|'(?:''|\\[\s\S]|[^'\\])*(?:'|\z)|"(?:""|\\[\s\S]|[^"\\])*(?:"|\z)|` + "`[^`]*`" + `|[\pL\pN_$]+|[();]`)

func sqlRisk(text string) string {
	depth := 0
	prev := ""
	deleting, where := false, false
	for _, token := range sqlTokens.FindAllString(text, -1) {
		switch token {
		case "(":
			depth++
		case ")":
			depth = max(depth-1, 0)
		case ";":
			if depth == 0 {
				if deleting && !where {
					return "sql-unbounded-delete"
				}
				prev, deleting, where = "", false, false
			}
		default:
			if depth > 0 || strings.ContainsRune("'\"`#-/", rune(token[0])) {
				continue
			}
			word := strings.ToLower(token)
			if (prev == "drop" && slices.Contains([]string{"database", "table", "schema"}, word)) ||
				(prev == "truncate" && word == "table") {
				return "sql-destructive-ddl"
			}
			if prev == "delete" && word == "from" {
				deleting, where = true, false
			} else if deleting && word == "where" {
				where = true
			}
			prev = word
		}
	}
	if deleting && !where {
		return "sql-unbounded-delete"
	}
	return ""
}

func readOnly(name string, argv []shellWord, args []string) bool {
	switch name {
	case "ls", "ll", "la", "dir", "pwd", "whoami", "id", "uname", "uptime", "free",
		"vmstat", "iostat", "mpstat", "df", "du", "ps", "pgrep", "netstat", "lsof",
		"dig", "nslookup", "host", "cat", "head", "tail", "wc", "cut", "tr", "grep",
		"egrep", "fgrep", "stat", "file", "which", "whereis", "readlink", "last",
		"who", "w", "lsblk", "lscpu", "lsmem":
		return true
	case "env", "printenv":
		return false
	}
	// For option-sensitive tools an expanded argument may be executable
	// code, a mutating subcommand, or an output option.
	for _, arg := range argv {
		if arg.dynamic {
			return false
		}
	}
	switch name {
	case "find":
		for _, arg := range args {
			switch arg {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls":
				return false
			}
		}
		return true
	case "hostname":
		for _, arg := range args {
			if !slices.Contains([]string{"-s", "-f", "-d", "-i", "-I", "-a", "-y", "-A", "--short", "--fqdn", "--domain", "--ip-address", "--all-ip-addresses"}, arg) {
				return false
			}
		}
		return true
	case "date":
		return readOnlyDate(args)
	case "top":
		return optionPresent(args, "b") && optionPresent(args, "n")
	case "ping":
		return optionPresent(args, "c") && !optionPresent(args, "f")
	case "ss":
		return !riskyOption(args, "K", "--kill")
	case "ip":
		sub := wordTexts(afterOptions(argv, []string{"-n", "-netns"}))
		if len(sub) == 0 {
			return false
		}
		for _, option := range args[:len(args)-len(sub)] {
			if slices.Contains([]string{"-b", "-ba", "-bat", "-batc", "-batch", "--batch"}, option) {
				return false
			}
		}
		switch sub[0] {
		case "addr", "address", "route", "link":
			return len(sub) == 1 || slices.Contains([]string{"show", "list", "ls"}, sub[1]) || (sub[0] == "route" && sub[1] == "get")
		}
	case "ifconfig":
		return len(args) <= 1 || (len(args) == 2 && args[0] == "-a")
	case "sort":
		return !riskyOption(args, "o", "--output")
	case "uniq":
		operands := afterOptions(argv, []string{"-f", "-s", "-w", "--skip-fields", "--skip-chars", "--check-chars"})
		// Options may occur after the input; ambiguous forms need review.
		return len(operands) <= 1
	case "rg":
		return !riskyOption(args, "", "--pre", "--pre-glob")
	case "awk", "gawk", "mawk", "nawk":
		return readOnlyAwk(args)
	case "sed":
		return readOnlySed(args)
	case "journalctl":
		return !riskyOption(args, "", "--vacuum-size", "--vacuum-time", "--vacuum-files", "--rotate", "--flush",
			"--relinquish-var", "--smart-relinquish-var", "--sync", "--setup-keys", "--cursor-file")
	case "dmesg":
		return !riskyOption(args, "cCDEn", "--clear", "--read-clear", "--console-off", "--console-on", "--console-level")
	case "systemctl":
		return subcommandIn(afterOptions(argv, systemctlValueOptions), "status", "is-active", "is-enabled", "list-units")
	case "docker", "podman":
		sub := afterOptions(argv, []string{"-H", "-c", "--host", "--context", "--config", "--connection", "--url"})
		return subcommandIn(sub, "ps", "images", "logs", "stats", "inspect") ||
			(name == "docker" && subcommandIn(sub, "info", "version"))
	case "nginx":
		return slices.Contains(args, "-t") && !optionPresent(args, "s")
	case "caddy":
		return subcommandIn(argv, "validate")
	case "git":
		return readOnlyGit(argv)
	case "kubectl":
		return subcommandIn(afterOptions(argv, []string{"-n", "--namespace", "--context", "--kubeconfig", "--as", "--as-group", "--server", "--request-timeout"}), "get", "describe", "logs")
	}
	return false
}

func subcommandIn(words []shellWord, allowed ...string) bool {
	return len(words) > 0 && slices.Contains(allowed, words[0].text)
}

func readOnlyDate(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		opt, _, withValue := strings.Cut(arg, "=")
		switch opt {
		case "-u", "--utc", "--universal", "-I", "--iso-8601", "-R", "--rfc-email", "--rfc-3339":
		case "-d", "-r", "-f", "--date", "--reference", "--file":
			if !withValue {
				i++
			}
		default:
			if !strings.HasPrefix(arg, "+") {
				return false
			}
		}
	}
	return true
}

var (
	awkString = regexp.MustCompile(`"(?:[^"\\]|\\[\s\S])*"`)
	awkEffect = regexp.MustCompile(`\bsystem\s*\(|@(?:include|load)\b|\b(?:print|printf)\b[^;}\n]*(?:>|\|[^|])|\|\s*getline\b`)
	sedAddr   = `(?:[0-9]+|\$|/(?:[^/\\]|\\.)*/)`
	sedPrint  = regexp.MustCompile(`^[ \t]*(?:` + sedAddr + `(?:[ \t]*,[ \t]*` + sedAddr + `)?)?[ \t]*!?[ \t]*p[ \t]*$`)
	sedSub    = regexp.MustCompile(`^[ \t]*s/(?:[^/\\]|\\.)*/(?:[^/\\]|\\.)*/[0-9gipImM]*[ \t]*$`)
)

func readOnlyAwk(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-F" || arg == "-v" || arg == "--field-separator" || arg == "--assign":
			i++ // configuration value, not a program
			continue
		case strings.HasPrefix(arg, "-F") || strings.HasPrefix(arg, "-v") ||
			strings.HasPrefix(arg, "--field-separator=") || strings.HasPrefix(arg, "--assign="):
			continue
		case arg == "-e" || arg == "--source":
			i++
			if i == len(args) {
				return false
			}
			arg = args[i]
		case strings.HasPrefix(arg, "-e"):
			arg = strings.TrimPrefix(arg, "-e")
		case strings.HasPrefix(arg, "--source="):
			arg = strings.TrimPrefix(arg, "--source=")
		case slices.Contains([]string{"--", "--posix", "--traditional", "--sandbox", "--lint", "--version", "--help"}, arg):
			continue
		case strings.HasPrefix(arg, "-") && arg != "-":
			return false
		}
		program := strings.ReplaceAll(strings.ReplaceAll(arg, "\\\r\n", ""), "\\\n", "")
		if awkEffect.MatchString(awkString.ReplaceAllString(program, `""`)) {
			return false
		}
	}
	return true
}

func readOnlySed(args []string) bool {
	if !optionPresent(args, "n", "--quiet", "--silent") || riskyOption(args, "if", "--in-place", "--file") {
		return false
	}
	sawScript := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case slices.Contains([]string{"-n", "-E", "-r", "-u", "-s", "--quiet", "--silent", "--regexp-extended", "--posix", "--unbuffered", "--"}, arg):
			continue
		case arg == "-e" || arg == "--expression":
			i++
			if i == len(args) {
				return false
			}
			arg = args[i]
		case strings.HasPrefix(arg, "--expression="):
			arg = strings.TrimPrefix(arg, "--expression=")
		case strings.HasPrefix(arg, "-e"):
			arg = strings.TrimPrefix(arg, "-e")
		case strings.HasPrefix(arg, "-"):
			return false
		case sawScript:
			continue
		}
		if !sedPrint.MatchString(arg) && !sedSub.MatchString(arg) {
			return false
		}
		sawScript = true
	}
	return true
}

func readOnlyGit(argv []shellWord) bool {
	for len(argv) > 0 {
		switch argv[0].text {
		case "-C", "--git-dir", "--work-tree":
			if len(argv) < 2 {
				return false
			}
			argv = argv[2:]
		case "--no-pager", "-P", "--literal-pathspecs":
			argv = argv[1:]
		default:
			goto subcommand
		}
	}
subcommand:
	if len(argv) == 0 {
		return false
	}
	args := wordTexts(argv[1:])
	switch argv[0].text {
	case "status", "log", "diff", "show":
		return !riskyOption(args, "", "--output", "--ext-diff", "--textconv")
	case "branch":
		if riskyOption(args, "dDmMcCf", "--delete", "--move", "--copy", "--force", "--set-upstream-to",
			"--unset-upstream", "--edit-description", "--create-reflog", "--track") {
			return false
		}
		if len(args) == 0 || optionPresent(args, "ar", "--list", "--all", "--remotes", "--show-current",
			"--contains", "--no-contains", "--merged", "--no-merged", "--points-at") {
			return true
		}
		return slices.Equal(args, []string{"-v"}) || slices.Equal(args, []string{"-vv"})
	}
	return false
}
