package core

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestImportedSessionToConnection(t *testing.T) {
	got := (ImportedSession{Host: "  web.example  ", Port: 65536}).ToConnection()
	want := Connection{
		Name: "web.example", GroupName: "默认分组", Host: "web.example", Port: 22,
		Username: "root", AuthType: AuthAgent, KeepAliveSec: 15, MonitorEnabled: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("connection defaults = %+v; want %+v", got, want)
	}

	s := ImportedSession{
		Name: "Web", GroupName: "Production", Host: "web.example", Port: 9022, Username: "deploy",
		IdentityFile: "id_ed25519", AuthType: AuthKey, InitialDir: "/srv", KeepAliveSec: 30,
		JumpChain: []string{"jump.example"}, Tags: []string{"prod"}, Notes: "first node",
	}
	got = s.ToConnection()
	want = Connection{
		Name: "Web", GroupName: "Production", Host: "web.example", Port: 9022, Username: "deploy",
		AuthType: AuthKey, InitialDir: "/srv", KeepAliveSec: 30, MonitorEnabled: true,
		JumpChain: []string{"jump.example"}, Tags: []string{"prod"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("connection = %+v; want %+v", got, want)
	}
	got.JumpChain[0], got.Tags[0] = "changed", "changed"
	if s.JumpChain[0] != "jump.example" || s.Tags[0] != "prod" {
		t.Fatal("editing a converted connection changed the import preview")
	}
}

func TestParseFinalShellJSON(t *testing.T) {
	t.Run("single", func(t *testing.T) {
		file := "web_connect_config.json"
		data := []byte(utf8ImportBOM + `{
			"name": "Web server", "host": "192.0.2.10", "port": "2222", "user_name": "ops",
			"parent_name": "Production", "conection_type": 100, "authentication_type": "2",
			"secret_key_path": "C:\\keys\\deploy.pem", "init_path": "/srv/www", "description": "entry point"
		}`)
		got, warnings, err := ParseFinalShellJSON(data, file)
		want := []ImportedSession{{
			Source: ImportSourceFinalShell, SourceFile: file, Name: "Web server", GroupName: "Production",
			Host: "192.0.2.10", Port: 2222, Username: "ops", AuthType: AuthKey,
			IdentityFile: `C:\keys\deploy.pem`, InitialDir: "/srv/www", Notes: "entry point",
		}}
		if err != nil || len(warnings) != 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("sessions = %+v, warnings = %v, err = %v", got, warnings, err)
		}
	})

	t.Run("array with skips", func(t *testing.T) {
		data := []byte(`[
			{"name":"login", "host":"app.example", "port":22, "type":"SSH", "authentication_type":1, "password":"fixture-encrypted-value"},
			{"name":"desktop", "host":"desktop.example", "type":"RDP"},
			{"host":"transfer.example", "type":"ftp"},
			{"host":"numeric-rdp.example", "conection_type":101},
			{"host":"bad.example", "port":"65536"},
			null
		]`)
		got, warnings, err := ParseFinalShellJSON(data, "batch.json")
		if err != nil || len(got) != 1 || got[0].AuthType != AuthPassword || got[0].Port != 22 {
			t.Fatalf("sessions = %+v, err = %v", got, err)
		}
		if len(warnings) != 6 || !strings.Contains(warnings[0], "encrypted password skipped") || !strings.Contains(warnings[0], "MewoSSH Vault") ||
			!strings.Contains(warnings[1], nonSSHImport) || !strings.Contains(warnings[2], nonSSHImport) ||
			!strings.Contains(warnings[3], nonSSHImport) || !strings.Contains(warnings[4], "invalid SSH port") {
			t.Fatalf("unexpected warnings: %v", warnings)
		}
		if strings.Contains(strings.Join(warnings, "\n"), "fixture-encrypted-value") || got[0].ToConnection().CredentialSecretID != "" {
			t.Fatal("encrypted credential surfaced in the import result")
		}
	})

	t.Run("nested wrapper", func(t *testing.T) {
		data := []byte(`{"data":{"connections":[
			{"host":"build.example","username":"ci","folder_name":"Build","private_key":"/keys/ci.pem"},
			{"host":"batch.example","private_key":"-----BEGIN OPENSSH PRIVATE KEY-----\nfixture-key-data"}
		]}}`)
		got, warnings, err := ParseFinalShellJSON(data, "export.json")
		if err != nil || len(got) != 2 || got[0].Name != "build.example" || got[0].Username != "ci" || got[0].GroupName != "Build" || got[0].IdentityFile != "/keys/ci.pem" {
			t.Fatalf("sessions = %+v, err = %v", got, err)
		}
		if got[1].IdentityFile != "" || got[1].AuthType != AuthKey || len(warnings) != 1 || strings.Contains(warnings[0], "fixture-key-data") {
			t.Fatal("inline private key should stay out of the import result and warnings")
		}
	})
}

func TestParseXshellXSH(t *testing.T) {
	content := strings.ReplaceAll(`[SessionInfo]
Description=数据库 🔑
[CONNECTION]
Protocol=SSH
Host=db.example
Port=2201
[CONNECTION:AUTHENTICATION]
UserName=deploy
Method=1
UserKey=C:\keys\db.pem
`, "\n", "\r\n")
	file := `C:\Sessions\生产\主库.xsh`
	for _, tt := range []struct {
		name string
		data []byte
	}{
		{"UTF8", []byte(content)},
		{"UTF8 BOM", []byte(utf8ImportBOM + content)},
		{"UTF16 LE BOM", importTestUTF16(content, binary.LittleEndian, true)},
		{"UTF16 BE BOM", importTestUTF16(content, binary.BigEndian, true)},
		{"UTF16 LE no BOM", importTestUTF16(content, binary.LittleEndian, false)},
		{"UTF16 BE no BOM", importTestUTF16(content, binary.BigEndian, false)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, warnings, err := ParseXshellXSH(tt.data, file)
			want := ImportedSession{
				Source: ImportSourceXshell, SourceFile: file, Name: "主库", GroupName: "生产",
				Host: "db.example", Port: 2201, Username: "deploy", AuthType: AuthKey,
				IdentityFile: `C:\keys\db.pem`, Notes: "数据库 🔑",
			}
			if err != nil || len(warnings) != 0 || !reflect.DeepEqual(got, want) {
				t.Fatalf("session = %+v, warnings = %v, err = %v", got, warnings, err)
			}
		})
	}
	for _, protocol := range []string{"TELNET", "Serial", "RDP"} {
		t.Run(protocol, func(t *testing.T) {
			got, warnings, err := ParseXshellXSH([]byte("[CONNECTION]\nProtocol="+protocol), "skip.xsh")
			if err != nil || got.Host != "" || len(warnings) != 1 || !strings.Contains(warnings[0], nonSSHImport) {
				t.Fatalf("session = %+v, warnings = %v, err = %v", got, warnings, err)
			}
		})
	}
	t.Run("explicit name and password method", func(t *testing.T) {
		data := []byte("[connection]\nName=App\nHost=app.example\nUserName=alice\n[connection:authentication]\nMethod=0\nPassword=fixture-secret\n")
		got, warnings, err := ParseXshellXSH(data, "server.xsh")
		if err != nil || got.Name != "App" || got.AuthType != AuthPassword || got.Username != "alice" || got.ToConnection().Port != 22 {
			t.Fatalf("session = %+v, err = %v", got, err)
		}
		if len(warnings) != 1 || strings.Contains(warnings[0], "fixture-secret") {
			t.Fatal("expected a password warning with no credential content")
		}
	})
}

func TestParseTermiusJSON(t *testing.T) {
	t.Run("group slice and ssh_config", func(t *testing.T) {
		data := []byte(`{
			"groups":[{"id":9007199254740993,"label":"Infrastructure"}],
			"hosts":[{"label":"Bastion","address":"bastion.example","group_id":"9007199254740993","tags":["vpn", "us,east"],
				"ssh_config":{"port":"2200","user":"deploy","identity_file":"/keys/ops","proxy_jump":"one,two","initial_dir":"/srv","keep_alive_sec":45}}]
		}`)
		got, warnings, err := ParseTermiusJSON(data, "termius.json")
		want := []ImportedSession{{
			Source: ImportSourceTermiusJSON, SourceFile: "termius.json", Name: "Bastion", GroupName: "Infrastructure",
			Host: "bastion.example", Port: 2200, Username: "deploy", AuthType: AuthKey,
			IdentityFile: "/keys/ops", Tags: []string{"vpn", "us,east"}, JumpChain: []string{"one", "two"},
			InitialDir: "/srv", KeepAliveSec: 45,
		}}
		if err != nil || len(warnings) != 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("sessions = %+v, warnings = %v, err = %v", got, warnings, err)
		}
	})

	t.Run("group map on nested sessions", func(t *testing.T) {
		data := []byte(`{"data":{
			"groups":{"g1":"Database", "g2":{"name":"Web"}},
			"sessions":[
				{"name":"Primary", "hostname":"db.example", "group_id":"g1", "username":"postgres", "tags":"db; prod", "port":2202},
				{"name":"Service", "host":"api.example", "group_id":"g2", "tags":[{"label":"api"}], "ssh_config":{"proxy_jump":"none"}}
			]}}`)
		got, warnings, err := ParseTermiusJSON(data, "export.json")
		if err != nil || len(warnings) != 0 || len(got) != 2 || got[0].GroupName != "Database" || got[0].Username != "postgres" || got[0].Port != 2202 ||
			got[1].GroupName != "Web" || len(got[1].JumpChain) != 0 || !slices.Equal(got[0].Tags, []string{"db", "prod"}) || !slices.Equal(got[1].Tags, []string{"api"}) {
			t.Fatalf("sessions = %+v, warnings = %v, err = %v", got, warnings, err)
		}
	})
}

func TestParseTermiusCSV(t *testing.T) {
	data := []byte(utf8ImportBOM + `"lAbEl",Hostname/IP,PORT,User,Groups,Tags,Protocol
"API, East",api.example,2200,deployer,"North America, East","prod, api",SSH
Malformed,only-two-columns
DB,db.example,,postgres,Data,"prod;db",ssh
Local,local.example,23,root,Other,,telnet
`)
	got, warnings, err := ParseTermiusCSV(data, "hosts.csv")
	if err != nil || len(got) != 2 || len(warnings) != 2 || !strings.Contains(warnings[0], "wrong number of fields") || !strings.Contains(warnings[1], nonSSHImport) {
		t.Fatalf("sessions = %+v, warnings = %v, err = %v", got, warnings, err)
	}
	want := ImportedSession{
		Source: ImportSourceTermiusCSV, SourceFile: "hosts.csv", Name: "API, East", GroupName: "North America, East",
		Host: "api.example", Port: 2200, Username: "deployer", AuthType: AuthAgent, Tags: []string{"prod", "api"},
	}
	if !reflect.DeepEqual(got[0], want) || got[1].Name != "DB" || got[1].ToConnection().Port != 22 || !slices.Equal(got[1].Tags, []string{"prod", "db"}) {
		t.Fatalf("unexpected CSV sessions: %+v", got)
	}
}

func TestParseMobaXtermSessions(t *testing.T) {
	fields := []string{"0", "db.example", "2222", "deploy", "", "-1", "-1", "", "", "", "", "0", "0", "0", `_CurrentDrive_:\Keys\db.pem`}
	content := "[Bookmarks]\r\nSubRep=\r\nDirect=#109#0%localhost%22%<default>#MobaFont\r\n" +
		"[Bookmarks_1]\r\nSubRep=Production\\Databases\r\nImgNum=41\r\nBackup DB=#177#" + strings.Join(fields, "%") + "#MobaFont\r\n" +
		"RDP=#91#4%desktop.example%3389%ops\r\nBadPort=#109#0%bad.example%70000%tester\r\n"
	file := writeImportFixture(t, t.TempDir(), "sessions.mxtsessions", content)
	for _, kind := range []ImportSourceKind{ImportSourceAuto, ImportSourceMobaXterm} {
		batch, err := ImportSessionsFromPath(file, kind)
		if err != nil || len(batch.Sessions) != 2 || len(batch.Warnings) != 2 ||
			!strings.Contains(batch.Warnings[0], nonSSHImport) || !strings.Contains(batch.Warnings[1], "invalid SSH port") {
			t.Fatalf("MobaXterm import = %+v, %v", batch, err)
		}
		want := ImportedSession{Source: ImportSourceMobaXterm, SourceFile: file, Name: "Backup DB", GroupName: "Production / Databases",
			Host: "db.example", Port: 2222, Username: "deploy", AuthType: AuthKey, IdentityFile: `C:\Keys\db.pem`}
		if batch.Sessions[0].Username != "" || !reflect.DeepEqual(batch.Sessions[1], want) {
			t.Fatalf("MobaXterm sessions = %+v; want %+v", batch.Sessions, want)
		}
	}
	fullConfig := writeImportFixture(t, t.TempDir(), "MobaXterm.ini", "[Misc]\nFoo=1\n"+content)
	if got, err := ImportSessionsFromPath(fullConfig, ImportSourceAuto); err != nil || len(got.Sessions) != 2 {
		t.Fatalf("full MobaXterm INI = %+v, %v", got, err)
	}
}

func TestParseSecureCRTINI(t *testing.T) {
	const config = `S:"Protocol Name"=SSH2
S:"Hostname"=db.example
D:"[SSH2] Port"=00000016
S:"Username"=deploy
S:"Identity Filename V2"=C:\Keys\db.pem
`
	file := `C:\VanDyke\Config\Sessions\Production\Databases\Primary DB.ini`
	data := importTestUTF16(config, binary.LittleEndian, true)
	got, warnings, err := ParseSecureCRTINI(data, file)
	want := ImportedSession{Source: ImportSourceSecureCRT, SourceFile: file, Name: "Primary DB", GroupName: "Production / Databases",
		Host: "db.example", Port: 22, Username: "deploy", AuthType: AuthKey, IdentityFile: `C:\Keys\db.pem`}
	if err != nil || len(warnings) != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("SecureCRT session = %+v, warnings = %v, error = %v", got, warnings, err)
	}

	root := t.TempDir()
	writeImportFixture(t, root, "Production/Databases/DB.ini", strings.Replace(config, "00000016", "000008ae", 1))
	writeImportFixture(t, root, "Production/Databases/Default.ini", config)
	writeImportFixture(t, root, "Production/Database/DB.ini", strings.Replace(config, "00000016", "000008ae", 1))
	writeImportFixture(t, root, "Legacy/phone.ini", strings.Replace(config, "SSH2", "Telnet", 1))
	batch, err := ImportSessionsFromPath(root, ImportSourceAuto)
	if err != nil || len(batch.Sessions) != 2 || len(batch.Warnings) != 1 || !strings.Contains(batch.Warnings[0], nonSSHImport) ||
		batch.Sessions[0].Port != 2222 || batch.Sessions[0].GroupName != "Production / Database" ||
		batch.Sessions[1].Port != 2222 || batch.Sessions[1].GroupName != "Production / Databases" {
		t.Fatalf("SecureCRT directory = %+v, %v", batch, err)
	}
	if _, _, err := ParseSecureCRTINI([]byte(strings.Replace(config, "00000016", "00010000", 1)), "bad.ini"); err == nil {
		t.Fatal("out-of-range DWORD port accepted")
	}
}

func TestParseTabbyConfig(t *testing.T) {
	const yaml = `---
terminal:
  colorScheme: default
profiles:
- id: ssh:custom:jump
  type: ssh
  name: Bastion
  options: {host: jump.example, port: 2200, user: ops}
- name: 'App # East'
  type: ssh
  group: group-dev
  options:
    host: '2001:db8::10'
    port: 2222
    user: "deploy"
    privateKeys:
    - 'C:\Keys\app #east.pem'
    jumpHost: ssh:custom:jump
    password: "never-copy-this-password"
    cwd: /srv/app
    scripts:
    - script: |
        echo unrelated Tabby script
- name: Local Shell
  type: local
  options: {}
profileGroups:
  - id: root
    name: Environments
  - id: group-dev
    name: "Development" # display label
    parentId: root
`
	yamlPath := writeImportFixture(t, t.TempDir(), "config.yaml", yaml)
	batch, err := ImportSessionsFromPath(yamlPath, ImportSourceAuto)
	if err != nil || len(batch.Sessions) != 2 || len(batch.Warnings) != 2 ||
		!strings.Contains(batch.Warnings[0], "saved password skipped") || !strings.Contains(batch.Warnings[1], nonSSHImport) ||
		strings.Contains(strings.Join(batch.Warnings, "\n"), "never-copy-this-password") {
		t.Fatalf("Tabby YAML = %+v, %v", batch, err)
	}
	want := ImportedSession{Source: ImportSourceTabby, SourceFile: yamlPath, Name: "App # East", GroupName: "Environments / Development",
		Host: "2001:db8::10", Port: 2222, Username: "deploy", AuthType: AuthKey, IdentityFile: `C:\Keys\app #east.pem`,
		JumpChain: []string{"ops@jump.example:2200"}, InitialDir: "/srv/app"}
	if !reflect.DeepEqual(batch.Sessions[1], want) {
		t.Fatalf("Tabby YAML session = %+v, want %+v", batch.Sessions[1], want)
	}

	jsonPath := writeImportFixture(t, t.TempDir(), "export.json", `{"groups":{"g":"Test"},"profiles":[
		{"name":"Web","type":"ssh","group":"g","options":{"host":"web.example","port":22,"user":"me","privateKeys":["/home/me/id_ed25519"],"jumpHost":"user@gw.example:9022"}},
		{"name":"Ignored","type":"telnet","options":{"host":"ignored.example"}}]}`)
	batch, err = ImportSessionsFromPath(jsonPath, ImportSourceAuto)
	if err != nil || len(batch.Sessions) != 1 || len(batch.Warnings) != 1 || batch.Sessions[0].Source != ImportSourceTabby ||
		batch.Sessions[0].GroupName != "Test" || batch.Sessions[0].IdentityFile != "/home/me/id_ed25519" ||
		!slices.Equal(batch.Sessions[0].JumpChain, []string{"user@gw.example:9022"}) {
		t.Fatalf("Tabby JSON = %+v, %v", batch, err)
	}
	for _, invalid := range []string{"profiles: {}\n", "profiles:\n  - options: {host: [unterminated}\n", "profiles:\n  - name: *alias\n"} {
		if _, _, err := ParseTabbyConfig([]byte(invalid), "invalid.yaml"); err == nil {
			t.Errorf("unsupported Tabby YAML accepted: %q", invalid)
		}
	}
}

func TestParseWindTermSessions(t *testing.T) {
	content := `[
		{"session.protocol":"SSH","session.label":"Primary","session.group":"Production/Databases",
		 "session.target":"ops@[2001:db8::10]:2022","session.port":2222,
		 "session.jumpServer":"relay@bastion.example:2200","session.privateKey":"D:\\Keys\\db.pem"},
		{"session.protocol":"ssh","session.target":"build.example","session.port":"2202",
		 "session.jumpServer":{"host":"relay.example","port":2222,"user":"ops"}},
		{"session.protocol":"telnet","session.target":"telnet.example"},
		{"session.protocol":"SSH","session.target":"ssh://ops:never-show@example.test:22"}
	]`
	file := writeImportFixture(t, t.TempDir(), "user.sessions", content)
	for _, kind := range []ImportSourceKind{ImportSourceAuto, ImportSourceWindTerm} {
		batch, err := ImportSessionsFromPath(file, kind)
		if err != nil || len(batch.Sessions) != 2 || len(batch.Warnings) != 2 ||
			!strings.Contains(batch.Warnings[0], nonSSHImport) || strings.Contains(strings.Join(batch.Warnings, "\n"), "never-show") {
			t.Fatalf("WindTerm import = %+v, %v", batch, err)
		}
		want := ImportedSession{Source: ImportSourceWindTerm, SourceFile: file, Name: "Primary", GroupName: "Production / Databases",
			Host: "2001:db8::10", Port: 2222, Username: "ops", AuthType: AuthKey, IdentityFile: `D:\Keys\db.pem`,
			JumpChain: []string{"relay@bastion.example:2200"}}
		if !reflect.DeepEqual(batch.Sessions[0], want) || batch.Sessions[1].Port != 2202 ||
			!slices.Equal(batch.Sessions[1].JumpChain, []string{"ops@relay.example:2222"}) {
			t.Fatalf("WindTerm sessions = %+v", batch.Sessions)
		}
	}
}

func TestTermiusNestedGroupsAndChain(t *testing.T) {
	data := []byte(`{
		"groups":[{"id":"org","label":"Org","children":[{"id":"team","name":"Team"}]},
			{"id":42,"label":"DB","parent_id":"team"},{"id":"loop1","label":"Cycle","parent_id":"loop2"},{"id":"loop2","label":"Other","parent_id":"loop1"}],
		"hosts":[
			{"id":9007199254740993,"label":"Bastion","address":"bastion.example","ssh_config":{"port":2222,"username":"jump"}},
			{"label":"Database","group_id":42,"hostname":"db.example","ssh_config":{"port":"2200","username":"deploy","tags":[{"name":"prod"}],
				"chain":[9007199254740993,{"host":"relay.example","port":2223,"user":"ops"}]}},
			{"name":"Cycle Host","group_id":"loop1","address":"cycle.example","ssh_config":{"jump_host":"ssh://ops@edge.example:2224"}},
			{"name":"Disabled Chain","hostname":"cut.example","proxy_jump":"none","ssh_config":{"jump_host":"should-not-be-used"}},
			{"hostname":"excluded.example","ssh_config":{"protocol":"RDP"}}
		]
	}`)
	sessions, warnings, err := ParseTermiusJSON(data, "termius.json")
	if err != nil || len(sessions) != 4 || len(warnings) != 1 || !strings.Contains(warnings[0], nonSSHImport) {
		t.Fatalf("Termius sessions = %+v, warnings = %v, error = %v", sessions, warnings, err)
	}
	db := sessions[1]
	if db.GroupName != "Org / Team / DB" || db.Host != "db.example" || db.Port != 2200 || db.Username != "deploy" ||
		!slices.Equal(db.Tags, []string{"prod"}) || !slices.Equal(db.JumpChain, []string{"jump@bastion.example:2222", "ops@relay.example:2223"}) {
		t.Fatalf("Termius nested database = %+v", db)
	}
	if sessions[2].GroupName != "Cycle" || !slices.Equal(sessions[2].JumpChain, []string{"ops@edge.example:2224"}) || len(sessions[3].JumpChain) != 0 {
		t.Fatalf("Termius unusual chain = %+v", sessions[2:])
	}
}

func TestTermiusDesktopCSV(t *testing.T) {
	data := []byte(`Groups,Label,Tags,Hostname/IP,Protocol,Port,Username,Proxy Jump,Private Key Path
Production/Databases,Primary,"prod;db",ops@[2001:db8::1]:2224,SSH,,,"jump.example,root@relay.example:2200",/keys/ops
Test,Skipped,,127.0.0.1,Telnet,23,,, 
`)
	got, warnings, err := ParseTermiusCSV(data, "desktop.csv")
	want := ImportedSession{Source: ImportSourceTermiusCSV, SourceFile: "desktop.csv", Name: "Primary", GroupName: "Production / Databases",
		Host: "2001:db8::1", Port: 2224, Username: "ops", AuthType: AuthKey, IdentityFile: "/keys/ops",
		JumpChain: []string{"jump.example", "root@relay.example:2200"}, Tags: []string{"prod", "db"}}
	if err != nil || len(got) != 1 || len(warnings) != 1 || !strings.Contains(warnings[0], nonSSHImport) || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("Termius Desktop CSV = %+v, %v, %v", got, warnings, err)
	}
}

func TestParseQuickHostPaste(t *testing.T) {
	for _, tc := range []struct {
		raw, host, user string
		port            int
	}{
		{"ssh://deploy@prod.example:2222", "prod.example", "deploy", 2222},
		{"  ssh -p 2222 deploy@prod.example  ", "prod.example", "deploy", 2222},
		{"ssh -l ops -p2222 prod.example", "prod.example", "ops", 2222},
		{"deploy@prod.example:2222", "prod.example", "deploy", 2222},
		{"[::1]:2222", "::1", "", 2222},
		{"ssh://ops@[::1]", "::1", "ops", 22},
		{"ssh ssh://ops@prod.example", "prod.example", "ops", 22},
		{"prod.example", "prod.example", "", 22},
		{"2001:db8::2", "2001:db8::2", "", 22},
	} {
		h, u, p, ok := ParseQuickHostPaste(tc.raw)
		if !ok || h != tc.host || u != tc.user || p != tc.port {
			t.Errorf("ParseQuickHostPaste(%q) = %q, %q, %d, %t", tc.raw, h, u, p, ok)
		}
	}
	for _, raw := range []string{
		"", "ssh", "ssh -p", "@example.test", "alice@bob@prod.example", "ssh -p 0 prod.example",
		"[::1]:65536", "https://example.test", "ssh://ops:secret@example.test", "ssh://example.test/path",
		"ssh://example.test?port=2", "ssh://example.test:", "ssh ops@host uptime", "ssh -oX=y ssh://ops@host",
	} {
		if h, u, p, ok := ParseQuickHostPaste(raw); ok || h != "" || u != "" || p != 0 {
			t.Errorf("invalid quick paste accepted: %q => %q, %q, %d, %t", raw, h, u, p, ok)
		}
	}
}

const importTestPuTTYRegistry = `Windows Registry Editor Version 5.00

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Default%20Settings]
"HostName"="default.example"
"Protocol"="ssh"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Backup%20+%20DB]
"HostName"="backup.example"
"Protocol"="ssh"
"PortNumber"=dword:00000016
"UserName"="backup"
"PublicKeyFile"="C:\\Keys\\vault.ppk"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Switch]
"HostName"="switch.example"
"Protocol"="telnet"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Serial]
"Protocol"="serial"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Raw]
"HostName"="raw.example"
"Protocol"="raw"

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Other]
"HostName"="unrelated.example"
`

func TestParsePuTTYReg(t *testing.T) {
	for _, tt := range []struct {
		name string
		data []byte
	}{
		{"UTF16 LE BOM", importTestUTF16(strings.ReplaceAll(importTestPuTTYRegistry, "\n", "\r\n"), binary.LittleEndian, true)},
		{"UTF8", []byte(importTestPuTTYRegistry)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, warnings, err := ParsePuTTYReg(tt.data, "sessions.reg")
			want := []ImportedSession{{
				Source: ImportSourcePuTTYReg, SourceFile: "sessions.reg", Name: "Backup + DB", Host: "backup.example",
				Port: 22, Username: "backup", AuthType: AuthKey, IdentityFile: `C:\Keys\vault.ppk`,
			}}
			if err != nil || !reflect.DeepEqual(got, want) || len(warnings) != 3 {
				t.Fatalf("sessions = %+v, warnings = %v, err = %v", got, warnings, err)
			}
			for _, warn := range warnings {
				if !strings.Contains(warn, nonSSHImport) {
					t.Errorf("unexpected warning: %s", warn)
				}
			}
		})
	}
}

func TestImportSessionsFromPathMixedDirectory(t *testing.T) {
	root := t.TempDir()
	first := writeImportFixture(t, root, "a_connect_config.json", `{"name":"Shared", "host":"SHARED.example"}`)
	writeImportFixture(t, root, "broken.json", `{"password":"fixture-malformed-secret",`)
	config := writeImportFixture(t, root, "config", "Host an-ssh-host\n  HostName openssh.example\n  IdentityFile /keys/ssh\n  User deploy\n  ProxyJump jump1,jump2\n")
	writeImportFixture(t, root, "fixtures/export.json", `{"hosts":[{"label":"T", "address":"termius.example"}]}`)
	writeImportFixture(t, root, "fixtures/proxy.xsh", "[CONNECTION]\nHost=ssh.example\nProtocol=SSH\n")
	writeImportFixture(t, root, "hosts.csv", `Label,Host,Port,Username
 shared ,shared.example,22,root
Different name,shared.example,22,root
Shared,shared.example,2222,root
Shared,shared.example,22,ops
Shared,another.example,22,root
`)
	writeImportFixture(t, root, "putty.reg", importTestPuTTYRegistry)
	oversized := writeOversizedImportFixture(t, root)

	got, err := ImportSessionsFromPath(root, ImportSourceAuto)
	if err != nil || got.FilesScanned != 8 || len(got.Sessions) != 9 || len(got.Warnings) != 5 {
		t.Fatalf("batch = %+v, err = %v", got, err)
	}
	var sources []ImportSourceKind
	for _, s := range got.Sessions {
		sources = append(sources, s.Source)
	}
	want := []ImportSourceKind{
		ImportSourceFinalShell, ImportSourceSSHConfig, ImportSourceTermiusJSON, ImportSourceXshell,
		ImportSourceTermiusCSV, ImportSourceTermiusCSV, ImportSourceTermiusCSV, ImportSourceTermiusCSV, ImportSourcePuTTYReg,
	}
	if !slices.Equal(sources, want) || got.Sessions[0].SourceFile != first {
		t.Fatalf("unexpected import order or deduplication: %+v", got.Sessions)
	}
	if s := got.Sessions[1]; s.SourceFile != config || s.GroupName != "SSH Config" || s.Username != "deploy" || s.AuthType != AuthKey || !slices.Equal(s.JumpChain, []string{"jump1", "jump2"}) {
		t.Fatalf("unexpected SSH config session: %+v", s)
	}
	warnings := strings.Join(got.Warnings, "\n")
	if !strings.Contains(warnings, "broken.json") || !strings.Contains(warnings, "invalid") || !strings.Contains(warnings, oversized) ||
		!strings.Contains(warnings, "16 MiB") || strings.Contains(warnings, "fixture-malformed-secret") {
		t.Fatalf("unexpected warnings: %s", warnings)
	}
}

func TestImportSessionsFromPathSingleFile(t *testing.T) {
	root := t.TempDir()
	t.Run("content signatures", func(t *testing.T) {
		for _, tt := range []struct {
			kind ImportSourceKind
			data string
		}{
			{ImportSourceFinalShell, `[{"host":"app.example","user_name":"ops"}]`},
			{ImportSourceTermiusJSON, `{"sessions":[{"address":"app.example"}]}`},
			{ImportSourceTermiusCSV, "Address,Name\napp.example,App\n"},
			{ImportSourceXshell, "[CONNECTION]\nHost=app.example\n"},
			{ImportSourcePuTTYReg, importTestPuTTYRegistry},
			{ImportSourceSSHConfig, "Host app\nHostName app.example\n"},
		} {
			t.Run(string(tt.kind), func(t *testing.T) {
				p := writeImportFixture(t, t.TempDir(), "export.txt", tt.data)
				got, err := ImportSessionsFromPath(p, ImportSourceAuto)
				if err != nil || got.FilesScanned != 1 || len(got.Sessions) != 1 || got.Sessions[0].Source != tt.kind {
					t.Fatalf("batch = %+v, err = %v", got, err)
				}
			})
		}
	})
	t.Run("explicit source", func(t *testing.T) {
		p := writeImportFixture(t, root, "export.txt", `[{"name":"App","host":"app.example"}]`)
		got, err := ImportSessionsFromPath(p, ImportSourceTermiusJSON)
		if err != nil || got.FilesScanned != 1 || len(got.Sessions) != 1 || got.Sessions[0].Source != ImportSourceTermiusJSON {
			t.Fatalf("batch = %+v, err = %v", got, err)
		}
	})
	t.Run("invalid paths and files", func(t *testing.T) {
		badJSON := writeImportFixture(t, root, "bad.json", `{"hosts":[{"address":"app.example"}]} {}`)
		badCSV := writeImportFixture(t, root, "bad.csv", "Name,Port\nApp,22\n")
		badReg := writeImportFixture(t, root, "bad.reg", "Windows Registry Editor Version 5.00\n[HKEY_CURRENT_USER\\Software]\n")
		badXSH := writeImportFixture(t, root, "bad.xsh", "\xff\xfe[")
		unknown := writeImportFixture(t, root, "unrecognized.txt", "Not a session export.")
		oversized := writeOversizedImportFixture(t, root)
		for _, tt := range []struct {
			path string
			kind ImportSourceKind
			want string
		}{
			{badJSON, ImportSourceAuto, "unexpected data"},
			{badCSV, ImportSourceAuto, "column"},
			{badReg, ImportSourceAuto, "registry key"},
			{badXSH, ImportSourceAuto, "truncated UTF-16"},
			{unknown, ImportSourceAuto, "unrecognized"},
			{oversized, ImportSourceAuto, "16 MiB"},
			{filepath.Join(root, "missing.csv"), ImportSourceAuto, "missing.csv"},
			{"", ImportSourceAuto, "missing session import path"},
			{badJSON, "unexpected", "unknown session import source"},
		} {
			got, err := ImportSessionsFromPath(tt.path, tt.kind)
			if err == nil || len(got.Sessions) != 0 || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("import %q returned batch = %+v, err = %v; want error containing %q", tt.path, got, err, tt.want)
			}
		}
	})
}

func TestImportSessionsFromPathLimits(t *testing.T) {
	t.Run("directory depth", func(t *testing.T) {
		root := t.TempDir()
		atLimit := strings.Repeat("nested/", maxImportDepth)
		writeImportFixture(t, root, atLimit+"accept.csv", "Host\naccept.example\n")
		writeImportFixture(t, root, atLimit+"extra/skip.csv", "Host\nskip.example\n")
		got, err := ImportSessionsFromPath(root, ImportSourceAuto)
		if err != nil || got.FilesScanned != 1 || len(got.Sessions) != 1 || got.Sessions[0].Host != "accept.example" || len(got.Warnings) != 1 {
			t.Fatalf("batch = %+v, err = %v", got, err)
		}
	})
	t.Run("file count", func(t *testing.T) {
		root := t.TempDir()
		for i := 0; i < maxImportFiles; i++ {
			writeImportFixture(t, root, fmt.Sprintf("%04d.csv", i), "Host\n")
		}
		writeImportFixture(t, root, "extra.csv", "Host\nskip.example\n")
		got, err := ImportSessionsFromPath(root, ImportSourceAuto)
		if err != nil || got.FilesScanned != maxImportFiles || len(got.Sessions) != 0 || len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "2000 file scan limit") {
			t.Fatalf("batch = %+v, err = %v", got, err)
		}
	})
	t.Run("OpenSSH Include", func(t *testing.T) {
		included := writeImportFixture(t, t.TempDir(), "included", "Host included\nHostName included.example\n")
		p := writeImportFixture(t, t.TempDir(), "config", "Include "+filepath.ToSlash(included)+"\nHost local\nHostName local.example\n")
		got, err := ImportSessionsFromPath(p, ImportSourceSSHConfig)
		if err != nil || got.FilesScanned != 1 || len(got.Sessions) != 1 || got.Sessions[0].Name != "local" || len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "Include skipped") {
			t.Fatalf("batch = %+v, err = %v", got, err)
		}
	})
}

func importTestUTF16(s string, order binary.ByteOrder, bom bool) []byte {
	if bom {
		s = "\ufeff" + s
	}
	units := utf16.Encode([]rune(s))
	data := make([]byte, len(units)*2)
	for i, unit := range units {
		order.PutUint16(data[2*i:], unit)
	}
	return data
}

func writeImportFixture(t *testing.T, root, name, contents string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeOversizedImportFixture(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "oversized.xsh")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(maxImportFileBytes + 1)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("creating oversized fixture: truncate = %v, close = %v", err, closeErr)
	}
	return p
}
