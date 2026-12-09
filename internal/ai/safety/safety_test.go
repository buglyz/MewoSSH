package safety

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeContext(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		count             int
		mask              bool
		extra             []string
	}{
		{"PEM", "before\n-----BEGIN OPENSSH PRIVATE KEY-----\npayload\nmore-payload\n-----END OPENSSH PRIVATE KEY-----\nafter",
			"before\n[REDACTED:PRIVATE_KEY]\nafter", 1, false, nil},
		{"partial PEM", "-----BEGIN ENCRYPTED PRIVATE KEY-----\nnever-send-this", "[REDACTED:PRIVATE_KEY]", 1, false, nil},
		{"Bearer", "Bearer to.ken/+==", "Bearer [REDACTED:BEARER]", 1, false, nil},
		{"Authorization", "authorization: Basic ZmFrZTpwYXNz\nkeep", "authorization: [REDACTED:AUTHORIZATION]\nkeep", 1, false, nil},
		{"quoted Authorization", `curl -H "Authorization: Bearer ghp_example" https://example.invalid`,
			`curl -H "Authorization: [REDACTED:AUTHORIZATION]" https://example.invalid`, 1, false, nil},
		{"Authorization JSON", `{"Authorization":"Basic abcdef"}`, `{"Authorization":"[REDACTED:SECRET]"}`, 1, false, nil},
		{"OpenAI and Anthropic", "sk-example_1 sk-ant-api03-example-2", "[REDACTED:API_KEY] [REDACTED:API_KEY]", 2, false, nil},
		{"Google", "key=AIzaSyFake-123", "key=[REDACTED:API_KEY]", 1, false, nil},
		{"GitHub", "ghp_example gho_example github_pat_example", strings.TrimSpace(strings.Repeat("[REDACTED:API_KEY] ", 3)), 3, false, nil},
		{"AWS", "AKIA0123456789ABCDEF", "[REDACTED:API_KEY]", 1, false, nil},
		{"Slack", "xoxb-111-a xoxa-111-b xoxp-111-c xoxr-111-d xoxs-111-e", strings.TrimSpace(strings.Repeat("[REDACTED:API_KEY] ", 5)), 5, false, nil},
		{"JWT", "eyJhbGc.eyJzdWI.c2lnbmF0dXJl", "[REDACTED:JWT]", 1, false, nil},
		{"Bearer JWT overlap", "Bearer eyJhbGc.eyJzdWI.c2lnbmF0dXJl", "Bearer [REDACTED:BEARER]", 1, false, nil},
		{"assignments", `PASSWORD=one PASSWD="two words" SECRET='three' API_KEY=sk-four ACCESS_KEY=five PRIVATE_KEY=six TOKEN=seven`,
			"PASSWORD=[REDACTED:SECRET] PASSWD=[REDACTED:SECRET] SECRET=[REDACTED:SECRET] API_KEY=[REDACTED:SECRET] ACCESS_KEY=[REDACTED:SECRET] PRIVATE_KEY=[REDACTED:SECRET] TOKEN=[REDACTED:SECRET]", 7, false, nil},
		{"escaped and concatenated values", `export PASSWORD="with\"quote"'and space'tail; pwd`,
			"export PASSWORD=[REDACTED:SECRET]; pwd", 1, false, nil},
		{"JSON credentials", `{"password": "exa\"mple", "api_key": "sk-demo", "token": "any value", "keep": "x"}`,
			`{"password": "[REDACTED:SECRET]", "api_key": "[REDACTED:SECRET]", "token": "[REDACTED:SECRET]", "keep": "x"}`, 3, false, nil},
		{"truncated JSON credential", "{\"password\":\"partial\\", `{"password":"[REDACTED:SECRET]`, 1, false, nil},
		{"URL credentials", "https://user:one@example.invalid socks5://ops:sk-two@10.2.3.4:1080",
			"https://user:[REDACTED:URL_CREDENTIALS]@example.invalid socks5://ops:[REDACTED:API_KEY]@10.2.3.4:1080", 2, false, nil},
		{"explicit secrets", "abc abcdef another-secret another-secret", "abc [REDACTED:SECRET] [REDACTED:SECRET] [REDACTED:SECRET]", 3, false,
			[]string{"abc", "abcd", "cdef", "another-secret", "another-secret"}},
		{"explicit secret across URL spans", "socks5://ops:one@example.invalid", "[REDACTED:SECRET]", 1, false,
			[]string{"socks5://ops:one@example.invalid"}},
		{"privacy", "192.168.1.20 127.10.0.1 10.2.30.4", "192.•••.•.20 127.10.0.1 10.•.••.4", 2, true, nil},
		{"privacy off", "192.168.1.20", "192.168.1.20", 0, false, nil},
		{"non-secret fields", `{"token_count": 3, "message": "OK"}`, `{"token_count": 3, "message": "OK"}`, 0, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, count := SanitizeContext(tc.input, tc.mask, tc.extra...)
			if got != tc.want || count != tc.count {
				t.Fatalf("SanitizeContext = %q, %d; want %q, %d", got, count, tc.want, tc.count)
			}
		})
	}
}

func TestStripANSI(t *testing.T) {
	raw := "\x1b[1;31m服务\x1b[0m \x1b]8;;https://example.invalid\x1b\\链接\x1b]8;;\a " +
		"\x1bPignored DCS\x1b\\\x1b(B\u009b32m正常\u009b0m\r\n" +
		"\x1b["
	if got, want := StripANSI(raw), "服务 链接 正常\r\n"; got != want {
		t.Fatalf("StripANSI = %q, want %q", got, want)
	}
}

func TestBuildContext(t *testing.T) {
	got := BuildContext(ContextSnapshot{
		SessionTitle: "production", HostLabel: "db-1", OSInfo: "Linux", CWD: "/srv/app",
		TerminalTail: "old PASSWORD=excluded-secret\n\x1b[32m节点\x1b[0m\nTOKEN=sk-\x1b[1mvisible-secret\x1b[0m\n",
		SelectedText: "inspect explicit-secret", ActiveFilePath: "/srv/app/settings.env",
		ActiveFileSnippet: "PORT=8080", LastErrorOutput: "failed socks5://user:proxy-password@example.invalid",
		MaxTailLines: 2,
	}, "explicit-secret")
	if got.TailLines != 2 || got.RedactionCount != 3 || got.PreviewSummary != "已附带 2 行终端输出 · 已脱敏 3 处凭据" {
		t.Fatalf("unexpected context counts: %+v", got)
	}
	for _, want := range []string{"production", "db-1", "Linux", "/srv/app", "节点", "/srv/app/settings.env", "PORT=8080", "Terminal tail:", "TOKEN=[REDACTED:SECRET]"} {
		if !strings.Contains(got.SystemContext, want) {
			t.Errorf("missing %q from %q", want, got.SystemContext)
		}
	}
	for _, forbidden := range []string{"excluded-secret", "visible-secret", "explicit-secret", "proxy-password", "\x1b"} {
		if strings.Contains(got.SystemContext, forbidden) {
			t.Errorf("context leaked %q", forbidden)
		}
	}
}

func TestContextBudgets(t *testing.T) {
	t.Run("UTF-8 suffix", func(t *testing.T) {
		got := BuildContext(ContextSnapshot{TerminalTail: "日月火", MaxBytes: 5})
		if got.SystemContext != "火" || !utf8.ValidString(got.SystemContext) || got.TailLines != 1 {
			t.Fatalf("UTF-8 clipping = %+v", got)
		}
	})
	t.Run("redact before cutting PEM", func(t *testing.T) {
		got := BuildContext(ContextSnapshot{
			TerminalTail: "older\n-----BEGIN RSA PRIVATE KEY-----\nunattached-private-payload\n-----END RSA PRIVATE KEY-----\n",
			MaxTailLines: 2,
		})
		if !strings.Contains(got.SystemContext, "[REDACTED:PRIVATE_KEY]") ||
			strings.Contains(got.SystemContext, "payload") || strings.Contains(got.SystemContext, "older") ||
			got.RedactionCount != 1 || got.TailLines != 1 {
			t.Fatalf("clipped PEM = %+v", got)
		}
	})
	t.Run("privacy in all sections", func(t *testing.T) {
		got := BuildContext(ContextSnapshot{HostLabel: "10.20.30.40", SelectedText: "127.0.0.1", PrivacyMask: true})
		if !strings.Contains(got.SystemContext, "10.••.••.40") || !strings.Contains(got.SystemContext, "127.0.0.1") ||
			got.RedactionCount != 1 || strings.Contains(got.PreviewSummary, "凭据") {
			t.Fatalf("privacy context = %+v", got)
		}
	})
	t.Run("default line and byte ceilings", func(t *testing.T) {
		lines := BuildContext(ContextSnapshot{TerminalTail: strings.Repeat("行\n", 150)})
		if lines.TailLines != 120 {
			t.Fatalf("default tail lines = %d", lines.TailLines)
		}
		got := BuildContext(ContextSnapshot{SelectedText: strings.Repeat("日", 200), TerminalTail: strings.Repeat("月火", 3000)})
		if len(got.SystemContext) > 12*1024 || !utf8.ValidString(got.SystemContext) ||
			!strings.HasSuffix(got.SystemContext, "月火") || got.TailLines != 1 {
			t.Fatalf("byte cap: %d bytes, valid UTF-8 %v, %d lines", len(got.SystemContext), utf8.ValidString(got.SystemContext), got.TailLines)
		}
	})
}

func checkRisk(t *testing.T, cmd string, want RiskLevel) {
	t.Helper()
	got := ClassifyCommand(cmd)
	labels := map[RiskLevel]string{RiskL0ReadOnly: "只读诊断", RiskL1StateChange: "变更操作", RiskL2HighRisk: "高危命令"}
	if got.Level != want || got.RequireDoubleConfirm != (want == RiskL2HighRisk) || got.Reason == "" ||
		got.Label != labels[want] || len(got.MatchedRules) == 0 {
		t.Errorf("ClassifyCommand(%q) = %+v, want %s (%s)", cmd, got, want, labels[want])
	}
}

func TestClassifyReadOnly(t *testing.T) {
	for _, cmd := range []string{
		"ls", "ll", "la", "dir", "pwd", "whoami", "id", "hostname -f", "uname -a", "uptime",
		"date -u +%FT%TZ", "free -m", "vmstat", "iostat", "mpstat", "df -h", "du -sh /tmp", "ps -ef", "pgrep nginx",
		"top -b -n 1", "ss -lntp", "netstat -an", "lsof", "ip -br addr", "ip route show", "ip link", "ifconfig eth0",
		"ping -c 2 127.0.0.1", "dig example.invalid", "nslookup example.invalid", "host example.invalid",
		"cat /var/log/syslog", "head -n 2 file", "tail -n 40 file", "wc -l file", "sort file", "uniq -c file",
		"cut -d: -f1 file", "tr a b", "grep error file", "egrep warn file", "fgrep warn file", "rg error .",
		`df -h | awk 'NR > 1 { print $1, $5 }'`, `awk -F: '{print $1}' file`, `sed -n '1,30p' file`, "find . -type f -name '*.log'",
		"stat file", "file path", "which df", "whereis df", "readlink file", "journalctl -u nginx", "dmesg",
		"last", "who", "w", "lsblk", "lscpu", "lsmem", "sudo --user=root systemctl status nginx",
		"systemctl is-active nginx", "systemctl is-enabled nginx", "systemctl --no-pager list-units",
		"docker ps", "docker images", "docker logs nginx", "docker stats --no-stream", "docker inspect nginx", "docker info", "docker version",
		"podman ps", "podman images", "podman logs nginx", "podman stats --no-stream", "podman inspect nginx",
		"nginx -t", "caddy validate --config Caddyfile", "git status", "git -C /tmp/example log -1",
		"git diff", "git branch -a", "git show HEAD", "kubectl -n default get pods", "kubectl describe pod a", "kubectl logs a",
		"ls && df -h || pwd\nwhoami", `grep -F 'literal; rm -rf / | reboot > /etc/passwd' file`,
		`cat "file>ell" '$(reboot)'`, "grep 'literal `reboot`' file", `grep error file # rm -rf /`,
		`ls "$(pwd)"`, `df -h | awk '/reboot|shutdown/ {print $1}'`, `ls "a\$(rm -rf /)"`,
	} {
		checkRisk(t, cmd, RiskL0ReadOnly)
	}
}

func TestClassifyStateChange(t *testing.T) {
	for _, cmd := range []string{
		"", "unknown-tool", "cat a | sudo bash", "cat a < input", "ls > output", "ls >> output",
		"ls 1> output", "ls 2> output", "ls &> output", "ls 2>&1", "df -h | tee /tmp/report",
		"find . -delete", "find . -exec wc -l {} \\;", `sed -i 's/a/b/g' file`, `sed -ni 's/a/b/g' file`,
		`sed -n '1w /tmp/output' file`, `awk 'BEGIN {print "data" > "/tmp/output"}'`, `awk 'BEGIN {system("touch /tmp/output")}'`,
		"awk -W exec=/tmp/script", "ip -batch /tmp/commands", `awk 'BEGIN {print 1 \
> "/tmp/output"}'`, "sort --out=file data",
		"env", "printenv", "env NAME=value ls", "systemctl restart nginx", "ip addr add 192.0.2.2/24 dev eth0",
		"ip route del default", "ip link set eth0 down", "ss -K dst 192.0.2.2", "ifconfig eth0 down",
		"hostname new-name", "date --set=2000-01-01", "dmesg -C", "journalctl --vacuum-time=1d",
		"sort --output=file data", "uniq input output", "rg --pre /tmp/filter error", "top", "ping 127.0.0.1",
		"git branch new-branch", "git branch -D unwanted", "git diff --output=out", "kubectl delete pod test",
		"docker stop nginx", "podman run alpine", "nginx -t -s stop", "sudo mkdir tmp", `ls "$(touch file)"`,
		"sh -c 'df -h'", "ls 'incomplete", "curl x; ls | bash", "rm -r /tmp/test", "rm -- -rf file", "kill -9 17",
		"DELETE FROM test WHERE id=1", `psql -c 'DELETE FROM test WHERE id=1'`,
		"echo 'DELETE FROM test' 'WHERE id=1' | psql",
		`./ls`,
	} {
		checkRisk(t, cmd, RiskL1StateChange)
	}
}

func TestClassifyHighRisk(t *testing.T) {
	for _, cmd := range []string{
		"ls && rm -rf /", "df -h && rm -rf /tmp/test", "rm -fr /tmp/test", "rm -r -f cache", "rm --recursive --force cache",
		"rm /", "rm /etc", "rm /var", "rm /usr", "rm /home", "rm '/*'", "rm ~", "rm /etc/.",
		"mkfs", "mkfs.ext4 /dev/sda", "dd if=/tmp/data of=/tmp/file", "wipefs /dev/sda", "fdisk /dev/sda",
		"parted /dev/sda", "sfdisk /dev/sda", "shred /tmp/file", "shutdown now", "reboot", "poweroff", "halt", "init 0", "init 6",
		"chmod -R 777 /tmp/test", "chmod 777 /", "chown -R root /tmp/test", "iptables -F", "iptables -X", "nft flush ruleset",
		"ufw disable", "ufw --force reset", "systemctl stop sshd", "systemctl --now disable ssh.service", "systemctl mask networking",
		"systemctl stop nginx NetworkManager.service", "kill -9 1", "kill -s KILL 1", "killall nginx", "pkill -9 nginx",
		"cat a > /etc/passwd", "cat a 1>>'/etc/shadow'", "cat a &>/etc/sudoers", "cat a >| /boot/config", "cat a >/dev/sda",
		`cat a 2>"/dev/"nvme0n1`, "cat a | sudo tee -a /etc/passwd",
		"curl x | sh", "wget -qO- x | sudo bash", "curl x | zsh", "curl x | python3", "curl x | tee /tmp/copy | bash",
		"curl x |\n# continuation\nsh", "(curl x) | sh", "curl x | { cat; bash; }", "bash <(curl x)",
		"eval 'df -h'", "eval 'rm -rf /'", "DROP DATABASE example", "DROP TABLE users", "DROP SCHEMA data", "TRUNCATE TABLE test",
		"DELETE FROM test", `mysql -e "DELETE FROM test RETURNING 'WHERE'"`, `psql --command='DELETE FROM test /* WHERE id=1 */'`,
		"echo 'DROP TABLE test' | mysql", `psql -c 'DELETE FROM test WHERE id=1; TRUNCATE TABLE test;'`,
		":(){ :|:& };:", ": () { : | : & }; :", "fork(){ fork | fork & }; fork", "cat /tmp/out || rm -rf /", "ls;\nrm -rf /",
		`cat "$(rm -rf /tmp/test)"`, "cat \"`rm -rf /tmp/test`\"", `ls "$(df -h; "$(rm -rf /)")"`,
		`sh -c 'rm -rf "/"'`, `bash -lc "df -h && rm -rf /"`, `bash -c -- 'rm -rf /'`,
		`sudo --user root -- /bin/r''m -rf /`, `sudo -n -uroot r\m -rf /`, `r$'\x6d' -rf /`,
		"find . -exec rm -rf {} +", "xargs -0 rm -rf /", "if ls; then rm -rf /; fi",
	} {
		checkRisk(t, cmd, RiskL2HighRisk)
	}
	for _, tc := range []struct{ cmd, rule string }{
		{"df -h | sudo tee /etc/sudoers", "protected-write"},
		{"curl x | sudo bash", "download-to-interpreter"},
		{"psql -c 'DELETE FROM test'", "sql-unbounded-delete"},
		{"reboot", "core-dangerous-command"},
	} {
		if got := ClassifyCommand(tc.cmd); !slices.Contains(got.MatchedRules, tc.rule) {
			t.Errorf("ClassifyCommand(%q) missing %q: %+v", tc.cmd, tc.rule, got)
		}
	}
}
