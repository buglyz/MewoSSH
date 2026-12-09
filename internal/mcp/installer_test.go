package mcp_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mewossh/internal/mcp"
)

func scratchTarget(t *testing.T, goos string) mcp.InstallTarget {
	t.Helper()
	return mcp.InstallTarget{
		HomeDir: t.TempDir(), AppDataDir: t.TempDir(), GOOS: goos,
		ExecutablePath: `L:\MewoSSH\bin\mewossh.exe`,
	}
}

func clientInfo(t *testing.T, id mcp.ClientID, target mcp.InstallTarget, want mcp.InstallStatus) mcp.ClientInfo {
	t.Helper()
	info, err := mcp.InspectClient(id, target)
	if err != nil || info.Status != want {
		t.Fatalf("inspect %s: %+v (%v), want %s", id, info, err, want)
	}
	return info
}

func writeClientFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readClientFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInstallClientJSONMergeUpdateAndUninstall(t *testing.T) {
	target := scratchTarget(t, "windows")
	target.DataDir = `L:\MewoSSH\local data`
	id := mcp.ClientCursor
	path := clientInfo(t, id, target, mcp.StatusNotInstalled).ConfigPath
	original := `{"counter":9007199254740993,"editor":{"theme":"local"},"mcpServers":{"other":{"command":"elsewhere","args":["--keep-me"],"env":{"FLAG":"on"}}}}` + "\n"
	writeClientFixture(t, path, original)
	installed, err := mcp.InstallClient(id, target)
	if err != nil || !installed.Changed || installed.Client.Status != mcp.StatusInstalled || installed.BackupPath != path+".mewossh.bak" {
		t.Fatalf("install: %+v (%v)", installed, err)
	}
	if got := readClientFixture(t, installed.BackupPath); got != original {
		t.Fatalf("backup changed: %q", got)
	}
	current := clientInfo(t, id, target, mcp.StatusInstalled)
	if !current.Detected || !current.ConfigExists || current.CurrentCommand != target.ExecutablePath ||
		!slices.Equal(current.CurrentArgs, []string{"mcp", "serve", "--data-dir", target.DataDir}) {
		t.Fatalf("installed entry: %+v", current)
	}
	merged := readClientFixture(t, path)
	for _, retained := range []string{`9007199254740993`, `"theme": "local"`, `"other":`, `"--keep-me"`, `"FLAG": "on"`} {
		if !strings.Contains(merged, retained) {
			t.Errorf("configuration lost %s: %s", retained, merged)
		}
	}
	repeated, err := mcp.InstallClient(id, target)
	if err != nil || repeated.Changed || repeated.BackupPath != "" || readClientFixture(t, path) != merged ||
		readClientFixture(t, installed.BackupPath) != original {
		t.Fatalf("repeat install changed the file or backup: %+v (%v)", repeated, err)
	}

	oldCommand := target.ExecutablePath
	target.ExecutablePath = `L:\New MewoSSH\mewossh.exe`
	if info := clientInfo(t, id, target, mcp.StatusNeedsUpdate); info.CurrentCommand != oldCommand {
		t.Fatalf("stale command not reported: %+v", info)
	}
	updated, err := mcp.InstallClient(id, target)
	if err != nil || !updated.Changed || readClientFixture(t, updated.BackupPath) != merged {
		t.Fatalf("update: %+v (%v)", updated, err)
	}
	clientInfo(t, id, target, mcp.StatusInstalled)
	beforeUninstall := readClientFixture(t, path)
	removed, err := mcp.UninstallClient(id, target)
	if err != nil || !removed.Changed || removed.Client.Status != mcp.StatusNotInstalled ||
		readClientFixture(t, removed.BackupPath) != beforeUninstall {
		t.Fatalf("uninstall: %+v (%v)", removed, err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(readClientFixture(t, path))); err != nil || compact.String() !=
		`{"counter":9007199254740993,"editor":{"theme":"local"},"mcpServers":{"other":{"command":"elsewhere","args":["--keep-me"],"env":{"FLAG":"on"}}}}` &&
		compact.String() != `{"counter":9007199254740993,"editor":{"theme":"local"},"mcpServers":{"other":{"args":["--keep-me"],"command":"elsewhere","env":{"FLAG":"on"}}}}` {
		t.Fatalf("uninstall changed unrelated data: %s (%v)", &compact, err)
	}
	if again, err := mcp.UninstallClient(id, target); err != nil || again.Changed || again.BackupPath != "" {
		t.Fatalf("uninstall absent entry: %+v (%v)", again, err)
	}
}

func TestInstallerJSONNewProfilesAndTransportUpdate(t *testing.T) {
	target := scratchTarget(t, "linux")
	for _, id := range mcp.SupportedClients() {
		if id == mcp.ClientCodex {
			continue
		}
		t.Run(string(id), func(t *testing.T) {
			result, err := mcp.InstallClient(id, target)
			if err != nil || !result.Changed || result.BackupPath != "" {
				t.Fatalf("new install: %+v (%v)", result, err)
			}
			info := clientInfo(t, id, target, mcp.StatusInstalled)
			if !slices.Equal(info.CurrentArgs, []string{"mcp", "serve"}) {
				t.Fatalf("default arguments: %v", info.CurrentArgs)
			}
			var snippet struct {
				Servers map[string]struct {
					Command string
					Args    []string
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal([]byte(mcp.FormatClientSnippet(id, target.ExecutablePath, "")), &snippet); err != nil ||
				snippet.Servers["mewossh"].Command != target.ExecutablePath ||
				!slices.Equal(info.CurrentArgs, snippet.Servers["mewossh"].Args) {
				t.Fatalf("manual snippet diverged from installed entry: %+v (%v)", snippet, err)
			}
		})
	}
	id := mcp.ClientClaudeCode
	path := clientInfo(t, id, target, mcp.StatusInstalled).ConfigPath
	writeClientFixture(t, path, `{"mcpServers":{"mewossh":{"type":"sse","url":"http://localhost:9000","env":{"EXISTING":"keep"}}}}`)
	clientInfo(t, id, target, mcp.StatusNeedsUpdate)
	if _, err := mcp.InstallClient(id, target); err != nil {
		t.Fatal(err)
	}
	saved := readClientFixture(t, path)
	if strings.Contains(saved, "localhost:9000") || !strings.Contains(saved, `"type": "stdio"`) || !strings.Contains(saved, `"EXISTING": "keep"`) {
		t.Fatalf("migrating the managed entry changed the wrong fields: %s", saved)
	}
	clientInfo(t, id, target, mcp.StatusInstalled)
}

func TestInstallerPreservesInvalidFiles(t *testing.T) {
	for _, test := range []struct {
		id   mcp.ClientID
		body string
	}{
		{mcp.ClientCursor, "{"},
		{mcp.ClientClaudeCode, "[]"},
		{mcp.ClientGeminiCLI, "null"},
		{mcp.ClientAntigravity, `{"mcpServers": []}`},
		{mcp.ClientCodex, "[mcp_servers.mewossh]\nargs = [\n"},
		{mcp.ClientCodex, `mcp_servers = { mewossh = { command = "dont-touch" } }`},
	} {
		t.Run(string(test.id)+":"+test.body, func(t *testing.T) {
			target := scratchTarget(t, "windows")
			path := clientInfo(t, test.id, target, mcp.StatusNotInstalled).ConfigPath
			writeClientFixture(t, path, test.body)
			info, err := mcp.InspectClient(test.id, target)
			if err == nil || info.Status != mcp.StatusInvalidFile || info.Error == "" || !info.Detected {
				t.Fatalf("invalid file not reported: %+v (%v)", info, err)
			}
			for _, change := range []func(mcp.ClientID, mcp.InstallTarget) (mcp.InstallResult, error){mcp.InstallClient, mcp.UninstallClient} {
				if result, err := change(test.id, target); err == nil || result.Changed || result.BackupPath != "" ||
					result.Client.Status != mcp.StatusInvalidFile || readClientFixture(t, path) != test.body {
					t.Fatalf("invalid file modified: %+v (%v)", result, err)
				}
			}
			if _, err := os.Stat(path + ".mewossh.bak"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected backup: %v", err)
			}
		})
	}
}

func TestInstallerBackupFailureKeepsOriginal(t *testing.T) {
	target := scratchTarget(t, "windows")
	id := mcp.ClientCursor
	path := clientInfo(t, id, target, mcp.StatusNotInstalled).ConfigPath
	original := `{"theme":"local"}`
	writeClientFixture(t, path, original)
	if err := os.Mkdir(path+".mewossh.bak", 0o700); err != nil {
		t.Fatal(err)
	}
	if result, err := mcp.InstallClient(id, target); err == nil || result.Changed || readClientFixture(t, path) != original {
		t.Fatalf("install with unavailable backup: %+v (%v)", result, err)
	}
}

func TestInstallCodexPreservesTOML(t *testing.T) {
	target := scratchTarget(t, "windows")
	target.DataDir = `L:\MewoSSH\data with spaces`
	id := mcp.ClientCodex
	path := clientInfo(t, id, target, mcp.StatusNotInstalled).ConfigPath
	original := strings.ReplaceAll(`# User config stays byte-for-byte
model  = 'example'
notes  = """
Treat this text as content:
[mcp_servers.mewossh]
command = "not a table"
"""
numbers = [1, # inline
  2, 3]

[mcp_servers.other]  # another server
command = 'C:\Elsewhere\start.exe'
args = ["one", "two"]
# next section
[mcp_servers.mewossh_backup]
command = "keep"

[projects.'C:\Local Work']
trust_level = "trusted"
`, "\n", "\r\n")
	writeClientFixture(t, path, original)
	installed, err := mcp.InstallClient(id, target)
	if err != nil || !installed.Changed || installed.BackupPath != path+".mewossh.bak" ||
		readClientFixture(t, installed.BackupPath) != original {
		t.Fatalf("Codex install: %+v (%v)", installed, err)
	}
	onDisk := readClientFixture(t, path)
	wantCommand := `command = "L:\\MewoSSH\\bin\\mewossh.exe"`
	if !strings.HasPrefix(onDisk, original) || !strings.Contains(onDisk[len(original):], wantCommand+"\r\n") {
		t.Fatalf("lost formatting or Windows escaping: %s", onDisk)
	}
	got := clientInfo(t, id, target, mcp.StatusInstalled)
	if got.CurrentCommand != target.ExecutablePath || !slices.Equal(got.CurrentArgs, []string{"mcp", "serve", "--data-dir", target.DataDir}) {
		t.Fatalf("Codex installed args: %+v", got)
	}
	repeat, err := mcp.InstallClient(id, target)
	if err != nil || repeat.Changed || repeat.BackupPath != "" || readClientFixture(t, path) != onDisk {
		t.Fatalf("Codex repeat: %+v (%v)", repeat, err)
	}
	target.ExecutablePath = `L:\new location\mewossh.exe`
	clientInfo(t, id, target, mcp.StatusNeedsUpdate)
	if updated, err := mcp.InstallClient(id, target); err != nil || !updated.Changed || readClientFixture(t, updated.BackupPath) != onDisk {
		t.Fatalf("Codex update: %+v (%v)", updated, err)
	}
	clientInfo(t, id, target, mcp.StatusInstalled)
	removed, err := mcp.UninstallClient(id, target)
	if err != nil || !removed.Changed || readClientFixture(t, path) != original {
		t.Fatalf("Codex uninstall did not restore original bytes: %+v (%v)", removed, err)
	}
}

func TestInstallCodexLiteralArgsAndUninstallSubtables(t *testing.T) {
	target := scratchTarget(t, "windows")
	target.DataDir = `L:\MewoSSH\agent data`
	id := mcp.ClientCodex
	path := clientInfo(t, id, target, mcp.StatusNotInstalled).ConfigPath
	original := `# top-level
[mcp_servers . 'mewossh']   # managed comment
command = 'L:\MewoSSH\bin\mewossh.exe' # literal Windows path
args = [
  "mcp", 'serve',
  # profile argument
  "--data-dir",
  'L:\MewoSSH\agent data', # data directory
]
startup_timeout_sec = 22
[mcp_servers.mewossh.env]
LOCAL_VAR = "keep during update"
# keep this adjacent comment
[mcp_servers.other]  # unrelated
command = 'safe'
[[mcp_servers.mewossh.extra]]
key = "remove during uninstall"
[mcp_servers.mewossh_other]
command = "keep"
`
	writeClientFixture(t, path, original)
	clientInfo(t, id, target, mcp.StatusInstalled)
	target.DataDir = ""
	clientInfo(t, id, target, mcp.StatusNeedsUpdate)
	if result, err := mcp.InstallClient(id, target); err != nil || !result.Changed {
		t.Fatalf("Codex literal update: %+v (%v)", result, err)
	}
	clientInfo(t, id, target, mcp.StatusInstalled)
	updated := readClientFixture(t, path)
	for _, line := range []string{`command = 'L:\MewoSSH\bin\mewossh.exe' # literal Windows path`,
		"# profile argument", "# data directory", "startup_timeout_sec = 22", "[mcp_servers.mewossh.env]"} {
		if !strings.Contains(updated, line) {
			t.Errorf("Codex update lost %q:\n%s", line, updated)
		}
	}
	if result, err := mcp.UninstallClient(id, target); err != nil || !result.Changed {
		t.Fatalf("Codex literal uninstall: %+v (%v)", result, err)
	}
	clientInfo(t, id, target, mcp.StatusNotInstalled)
	remaining := readClientFixture(t, path)
	for _, lost := range []string{"'mewossh']", "LOCAL_VAR", "startup_timeout_sec", "[mcp_servers.mewossh.env]", "[[mcp_servers.mewossh.extra]]"} {
		if strings.Contains(remaining, lost) {
			t.Errorf("managed TOML remained: %q\n%s", lost, remaining)
		}
	}
	for _, retained := range []string{"# top-level", "# managed comment", "# keep this adjacent comment\n[mcp_servers.other]  # unrelated",
		"[mcp_servers.mewossh_other]\ncommand = \"keep\""} {
		if !strings.Contains(remaining, retained) {
			t.Errorf("unrelated TOML lost: %q\n%s", retained, remaining)
		}
	}
	writeClientFixture(t, path, mcp.FormatClientSnippet(id, target.ExecutablePath, target.DataDir))
	clientInfo(t, id, target, mcp.StatusInstalled)
}

func TestInstallerPathsAndDetection(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			target := scratchTarget(t, goos)
			home := target.HomeDir
			desktop := filepath.Join(home, ".config", "Claude", "claude_desktop_config.json")
			switch goos {
			case "windows":
				desktop = filepath.Join(target.AppDataDir, "Claude", "claude_desktop_config.json")
			case "darwin":
				desktop = filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
			}
			want := []string{
				desktop, filepath.Join(home, ".claude.json"), filepath.Join(home, ".codex", "config.toml"), filepath.Join(home, ".cursor", "mcp.json"),
				filepath.Join(home, ".codeium", "windsurf", "mcp_config.json"),
				filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"), filepath.Join(home, ".gemini", "settings.json"),
			}
			canonical := mcp.SupportedClients()
			infos := mcp.DetectClients(target)
			if len(infos) != 7 || len(canonical) != 7 {
				t.Fatalf("clients: %+v", infos)
			}
			for i, info := range infos {
				format := "json"
				if info.ID == mcp.ClientCodex {
					format = "toml"
				}
				if info.ID != canonical[i] || info.ConfigPath != want[i] || info.Format != format ||
					info.Detected || info.ConfigExists || info.Status != mcp.StatusNotInstalled {
					t.Errorf("client %d: %+v, want %q", i, info, want[i])
				}
			}
			if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := mcp.InstallClient(mcp.ClientWindsurf, target); err != nil {
				t.Fatal(err)
			}
			if _, err := mcp.InstallClient(mcp.ClientGeminiCLI, target); err != nil {
				t.Fatal(err)
			}
			infos = mcp.DetectClients(target)
			if infos[0].ID != mcp.ClientWindsurf || infos[1].ID != mcp.ClientGeminiCLI ||
				infos[2].ID != mcp.ClientClaudeCode || !infos[2].Detected || infos[2].ConfigExists ||
				infos[3].ID != mcp.ClientClaudeDesktop {
				t.Fatalf("client ordering: %+v", infos)
			}
		})
	}
}

func TestLoopbackURL(t *testing.T) {
	for _, input := range []string{"http://localhost:11434", "https://127.0.0.1/api", " http://[::1]:8080/sse ", "https://LOCALHOST"} {
		if _, err := mcp.LoopbackURL(input); err != nil {
			t.Errorf("loopback %q: %v", input, err)
		}
	}
	for _, input := range []string{"localhost:11434", "file://localhost", "http://localhost.example.com", "http://127.0.0.2",
		"http://192.0.2.1", "http://localhost@192.0.2.1", "http://user:pass@localhost", "http://localhost:65536",
		"http://localhost:", "http://localhost:0", "http://localhost?secret=1", "https://[::2]"} {
		if got, err := mcp.LoopbackURL(input); got != nil || err == nil {
			t.Errorf("accepted %q: %v (%v)", input, got, err)
		}
	}
}
