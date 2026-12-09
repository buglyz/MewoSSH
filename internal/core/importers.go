package core

import (
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// ImportSourceKind identifies the client format of an SSH session export.
type ImportSourceKind string

const (
	ImportSourceAuto        ImportSourceKind = "auto"
	ImportSourceSSHConfig   ImportSourceKind = "ssh_config"
	ImportSourceFinalShell  ImportSourceKind = "finalshell"
	ImportSourceXshell      ImportSourceKind = "xshell"
	ImportSourceTermiusJSON ImportSourceKind = "termius_json"
	ImportSourceTermiusCSV  ImportSourceKind = "termius_csv"
	ImportSourcePuTTYReg    ImportSourceKind = "putty_reg"
	ImportSourceMobaXterm   ImportSourceKind = "mobaxterm"
	ImportSourceSecureCRT   ImportSourceKind = "securecrt"
	ImportSourceTabby       ImportSourceKind = "tabby"
	ImportSourceWindTerm    ImportSourceKind = "windterm"
)

// ImportedSession holds session metadata for preview before saving a connection.
type ImportedSession struct {
	Source       ImportSourceKind
	SourceFile   string
	Name         string
	GroupName    string
	Host         string
	Port         int
	Username     string
	AuthType     AuthMethod
	IdentityFile string
	JumpChain    []string
	Tags         []string
	InitialDir   string
	KeepAliveSec int
	Notes        string
}

// ToConnection applies MewoSSH defaults. The caller resolves IdentityFile to a
// Vault key ID separately; Notes remain available on the imported session.
func (s ImportedSession) ToConnection() Connection {
	port, keepAlive := s.Port, s.KeepAliveSec
	if port < 1 || port > 65535 {
		port = 22
	}
	if keepAlive <= 0 {
		keepAlive = 15
	}
	auth := s.AuthType
	switch auth {
	case AuthKey, AuthPassword, AuthAgent:
	default:
		auth = importAuth("", s.IdentityFile, false)
	}
	host := strings.TrimSpace(s.Host)
	return Connection{
		Name:           firstImportValue(s.Name, host),
		GroupName:      firstImportValue(s.GroupName, "默认分组"),
		Host:           host,
		Port:           port,
		Username:       firstImportValue(s.Username, "root"),
		AuthType:       auth,
		JumpChain:      slices.Clone(s.JumpChain),
		Tags:           slices.Clone(s.Tags),
		InitialDir:     s.InitialDir,
		KeepAliveSec:   keepAlive,
		MonitorEnabled: true,
	}
}

// ImportBatchResult reports sessions and non-fatal skips. FilesScanned counts
// regular files considered, including oversized and unrecognized files.
type ImportBatchResult struct {
	Sessions     []ImportedSession
	Warnings     []string
	FilesScanned int
}

const (
	maxImportDepth     = 8
	maxImportFiles     = 2000
	maxImportFileBytes = 16 << 20
	utf8ImportBOM      = "\ufeff"
	nonSSHImport       = "skipped non-SSH session"
	skippedPassword    = "encrypted password skipped; re-enter it in MewoSSH Vault or unlock the Vault to use an existing credential"
)

// ParseFinalShellJSON reads a connection object or a batch of FinalShell sessions.
func ParseFinalShellJSON(data []byte, sourceFile string) ([]ImportedSession, []string, error) {
	return parseImportJSON(data, sourceFile, ImportSourceFinalShell)
}

// ParseTermiusJSON reads Termius hosts, including group references and SSH settings.
func ParseTermiusJSON(data []byte, sourceFile string) ([]ImportedSession, []string, error) {
	return parseImportJSON(data, sourceFile, ImportSourceTermiusJSON)
}

type importObject map[string]any

func importObjectValue(value any) importObject {
	o, _ := value.(map[string]any)
	return o
}

func importString(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	}
	return ""
}

func (o importObject) text(keys ...string) string {
	for _, key := range keys {
		if value := importString(o[key]); value != "" {
			return value
		}
	}
	return ""
}

func (o importObject) has(keys ...string) bool {
	for _, key := range keys {
		if _, ok := o[key]; ok {
			return true
		}
	}
	return false
}

type importJSONBatch struct {
	rows   []any
	groups map[string]importGroup
	hint   ImportSourceKind
}

func decodeImportJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte(utf8ImportBOM))))
	dec.UseNumber() // Group IDs may exceed the exact integer range of float64.
	var doc any
	if err := dec.Decode(&doc); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return nil, fmt.Errorf("invalid JSON at byte %d", syntax.Offset)
		}
		return nil, errors.New("invalid or incomplete JSON document")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after JSON document")
	}

	return doc, nil
}

func readImportJSON(data []byte) (importJSONBatch, error) {
	doc, err := decodeImportJSON(data)
	if err != nil {
		return importJSONBatch{}, err
	}
	batch := importJSONBatch{groups: make(map[string]importGroup)}
	for {
		if rows, ok := doc.([]any); ok {
			batch.rows = rows
			return batch, nil
		}
		o := importObjectValue(doc)
		if o == nil {
			return importJSONBatch{}, errors.New("expected a JSON session object or array")
		}
		for _, key := range []string{"groups", "profileGroups"} {
			if groups, ok := o[key]; ok {
				if batch.hint == "" {
					batch.hint = ImportSourceTermiusJSON
				}
				addImportGroups(batch.groups, groups, "", 0)
			}
		}
		var wrapper string
		for _, key := range []string{"profiles", "hosts", "sessions", "connections", "configs", "data", "items", "list"} {
			if o.has(key) {
				wrapper = key
				break
			}
		}
		if wrapper == "" {
			if !o.has("host", "address", "hostname", "ssh_config", "name", "label", "type", "conection_type", "session.protocol", "session.target") {
				return importJSONBatch{}, errors.New("JSON contains no session records")
			}
			batch.rows = []any{doc}
			return batch, nil
		}
		switch wrapper {
		case "profiles":
			batch.hint = ImportSourceTabby
		case "connections", "configs":
			batch.hint = ImportSourceFinalShell
		default:
			if batch.hint == "" {
				batch.hint = ImportSourceTermiusJSON
			}
		}
		doc = o[wrapper]
	}
}

type importGroup struct{ label, parent string }

const maxImportGroupDepth = 32

func addImportGroups(groups map[string]importGroup, data any, parent string, depth int) {
	if depth >= maxImportGroupDepth {
		return
	}
	add := func(id string, value any) {
		o := importObjectValue(value)
		id = firstImportValue(o.text("id", "group_id"), id)
		if label := firstImportValue(importString(value), o.text("label", "name")); id != "" && label != "" {
			group := importGroup{label: label, parent: firstImportValue(
				o.text("parent_id", "parent_group_id", "parentId", "parent_group"), importObjectValue(o["parent_group"]).text("id"), parent)}
			groups[id] = group
			addImportGroups(groups, o["children"], id, depth+1)
			addImportGroups(groups, o["groups"], id, depth+1)
		}
	}
	switch values := data.(type) {
	case map[string]any:
		for id, value := range values {
			add(id, value)
		}
	case []any:
		for _, value := range values {
			add("", value)
		}
	}
}

func importGroupPath(groups map[string]importGroup, id string) string {
	var labels []string
	seen := make(map[string]bool)
	for id != "" && len(labels) < maxImportGroupDepth {
		group, ok := groups[id]
		if !ok {
			break
		}
		if seen[id] {
			return labels[0] // A cyclic parent link leaves the host's own group usable.
		}
		seen[id] = true
		labels = append(labels, group.label)
		id = group.parent
	}
	slices.Reverse(labels)
	return strings.Join(labels, " / ")
}

func importRecordGroup(o importObject, groups map[string]importGroup) string {
	embedded := importObjectValue(o["group"])
	parent := importObjectValue(o["parent_group"])
	id := firstImportValue(o.text("group_id", "groupId", "group", "parent_group_id", "parent_group"),
		embedded.text("id", "group_id"), parent.text("id", "group_id"))
	return firstImportValue(importGroupPath(groups, id), importFolderPath(firstImportValue(
		o.text("group_label", "group_name", "group"), embedded.text("label", "name"), parent.text("label", "name"))))
}

func detectImportJSON(batch importJSONBatch, sourceFile string) ImportSourceKind {
	name := strings.ToLower(filepath.Base(sourceFile))
	if strings.HasSuffix(name, "_connect_config.json") {
		return ImportSourceFinalShell
	}
	if batch.hint == ImportSourceTabby || strings.Contains(name, "tabby") {
		return ImportSourceTabby
	}
	if name == "user.sessions" || strings.Contains(name, "windterm") {
		return ImportSourceWindTerm
	}
	for _, row := range batch.rows {
		o := importObjectValue(row)
		switch {
		case o.has("session.protocol", "session.target"):
			return ImportSourceWindTerm
		case o.has("options") && o.has("type"):
			return ImportSourceTabby
		case o.has("user_name", "authentication_type", "conection_type", "secret_key_path", "parent_name", "folder_name"):
			return ImportSourceFinalShell
		case o.has("label", "address", "hostname", "ssh_config", "group_id", "parent_group", "parent_group_id"):
			return ImportSourceTermiusJSON
		}
	}
	switch {
	case strings.Contains(name, "finalshell"):
		return ImportSourceFinalShell
	case strings.Contains(name, "termius"):
		return ImportSourceTermiusJSON
	}
	if batch.hint != "" {
		return batch.hint
	}
	return ImportSourceFinalShell
}

type jsonImportRecord struct {
	ImportedSession
	protocol, method string
	port             any
	hasPassword      bool
	invalidEndpoint  bool
}

func finalShellImportRecord(o importObject) jsonImportRecord {
	// FinalShell also writes the misspelled conection_type (100 for SSH).
	protocol := o.text("conection_type", "connection_type", "protocol", "type")
	if protocol == "100" {
		protocol = "ssh"
	}
	method := o.text("authentication_type")
	switch method {
	case "1":
		method = "password"
	case "2":
		method = "key"
	}
	return jsonImportRecord{
		protocol:    protocol,
		method:      method,
		port:        o["port"],
		hasPassword: hasImportedSecret(o["password"]),
		ImportedSession: ImportedSession{
			Name:         o.text("name"),
			Host:         o.text("host"),
			Username:     o.text("user_name", "username"),
			GroupName:    o.text("parent_name", "folder_name"),
			IdentityFile: o.text("secret_key_path", "private_key"),
			InitialDir:   o.text("init_path"),
			Notes:        o.text("description"),
		},
	}
}

func termiusImportRecord(o importObject, groups map[string]importGroup, refs map[string]string) jsonImportRecord {
	ssh := importObjectValue(o["ssh_config"])
	field := func(keys ...string) string { return firstImportValue(o.text(keys...), ssh.text(keys...)) }
	protocol := field("protocol")
	if protocol == "" {
		switch typ := strings.ToLower(o.text("type")); typ {
		case "ssh", "ssh1", "ssh2", "rdp", "telnet", "ftp", "sftp", "serial", "vnc":
			protocol = typ
		}
	}
	port := o["port"]
	if port == nil || port == "" || importString(port) == "0" {
		port = ssh["port"]
		if importString(port) == "0" {
			port = nil
		}
	}
	jumps := firstImportJumps(refs, o, ssh)
	tags := importStringList(o["tags"])
	if len(tags) == 0 {
		tags = importStringList(ssh["tags"])
	}
	keepAlive, _ := strconv.Atoi(field("keep_alive_sec", "server_alive_interval"))
	return jsonImportRecord{
		protocol:    protocol,
		method:      field("auth_type", "authentication_method"),
		port:        port,
		hasPassword: hasImportedSecret(o["password"]) || hasImportedSecret(ssh["password"]),
		ImportedSession: ImportedSession{
			Name:         field("label", "name"),
			Host:         field("address", "host", "hostname"),
			Username:     field("username", "user"),
			GroupName:    importRecordGroup(o, groups),
			IdentityFile: field("identity_file", "key_path", "identityfile"),
			JumpChain:    jumps,
			Tags:         tags,
			InitialDir:   field("initial_dir", "init_path"),
			KeepAliveSec: keepAlive,
			Notes:        field("notes", "description"),
		},
	}
}

func parseImportJSON(data []byte, sourceFile string, kind ImportSourceKind) ([]ImportedSession, []string, error) {
	batch, err := readImportJSON(data)
	if err != nil {
		return nil, nil, err
	}
	if kind == ImportSourceAuto {
		kind = detectImportJSON(batch, sourceFile)
	}
	return parseImportJSONRows(batch, sourceFile, kind)
}

func parseImportJSONRows(batch importJSONBatch, sourceFile string, kind ImportSourceKind) ([]ImportedSession, []string, error) {
	var refs map[string]string
	if kind == ImportSourceTermiusJSON || kind == ImportSourceTabby {
		refs = importHostRefs(batch.rows, kind)
	}
	var sessions []ImportedSession
	var warnings []string
	for i, row := range batch.rows {
		warn := func(message string) {
			warnings = append(warnings, fmt.Sprintf("%s: session %d: %s", sourceFile, i+1, message))
		}
		o := importObjectValue(row)
		if o == nil {
			warn("skipped invalid session record")
			continue
		}
		var record jsonImportRecord
		switch kind {
		case ImportSourceFinalShell:
			record = finalShellImportRecord(o)
		case ImportSourceTabby:
			record = tabbyImportRecord(o, batch.groups, refs)
		case ImportSourceWindTerm:
			record = windTermImportRecord(o)
		default:
			record = termiusImportRecord(o, batch.groups, refs)
		}
		if !isImportSSH(record.protocol) {
			warn(nonSSHImport)
			continue
		}
		s := record.ImportedSession
		if record.invalidEndpoint {
			warn("skipped session with an invalid SSH target")
			continue
		}
		if s.Host == "" {
			warn("skipped session with no host")
			continue
		}
		port, err := parseJSONImportPort(record.port)
		if err != nil {
			warn(err.Error())
			continue
		}
		if kind == ImportSourceTermiusJSON || kind == ImportSourceTabby {
			// Some exports put the user or an explicit port in the address itself.
			h, u, p, ok := ParseQuickHostPaste(s.Host)
			if !ok {
				warn("skipped session with an invalid SSH target")
				continue
			}
			if strings.ContainsAny(s.Host, "@:[]") {
				s.Host, s.Username = h, firstImportValue(s.Username, u)
				if port == 0 {
					port = p
				}
			}
		}
		s.Port = port
		s.Source, s.SourceFile = kind, sourceFile
		s.Name = firstImportValue(s.Name, s.Host)
		s.AuthType = importAuth(record.method, s.IdentityFile, record.hasPassword)
		if isInlineImportKey(s.IdentityFile) {
			s.IdentityFile = ""
			warn("inline private key skipped; import it into MewoSSH Vault separately")
		}
		if record.hasPassword {
			if kind == ImportSourceFinalShell {
				warn(skippedPassword)
			} else {
				warn("saved password skipped; re-enter it in MewoSSH Vault")
			}
		}
		sessions = append(sessions, s)
	}
	return sessions, warnings, nil
}

func isInlineImportKey(identity string) bool {
	return strings.ContainsAny(identity, "\r\n\x00") || strings.HasPrefix(identity, "-----BEGIN ") || strings.HasPrefix(identity, "PuTTY-User-Key-File-")
}

// ParseQuickHostPaste extracts a target from an SSH URI, SSH command, or address.
// An omitted username stays empty so the caller can retain its form default.
func ParseQuickHostPaste(raw string) (host, user string, port int, ok bool) {
	raw = strings.TrimSpace(raw)
	if strings.ContainsAny(raw, "\r\n\x00") {
		return "", "", 0, false
	}
	fields := strings.Fields(raw)
	if len(fields) == 2 && fields[0] == "ssh" && strings.HasPrefix(strings.ToLower(fields[1]), "ssh://") {
		raw, fields = fields[1], fields[1:]
	}
	if len(fields) == 1 && strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Scheme, "ssh") || u.Host == "" || u.Opaque != "" ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || strings.HasSuffix(u.Host, ":") ||
			(!strings.HasPrefix(u.Host, "[") && strings.Count(u.Host, ":") > 1) {
			return "", "", 0, false
		}
		host, port = u.Hostname(), 22
		if u.User != nil {
			user = u.User.Username()
			if _, hasPassword := u.User.Password(); hasPassword || user == "" {
				return "", "", 0, false
			}
		}
		if rawPort := u.Port(); rawPort != "" {
			if port, err = quickConnectPort(rawPort); err != nil {
				return "", "", 0, false
			}
		}
	} else {
		if len(fields) == 0 || (len(fields) > 1 && fields[0] != "ssh") {
			return "", "", 0, false
		}
		target, err := parseQuickConnect(raw, "")
		if err != nil {
			return "", "", 0, false
		}
		host, user, port = target.Host, target.Username, target.Port
	}
	if !isQuickConnectHost(host) || strings.IndexFunc(user, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("@:/?#;|<>\"'", r)
	}) >= 0 {
		return "", "", 0, false
	}
	return host, user, port, true
}

func joinImportEndpoint(host, user string, port int) string {
	if port != 0 && port != 22 {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	if user != "" {
		host = user + "@" + host
	}
	return host
}

func parseJSONImportPort(value any) (int, error) {
	switch value.(type) {
	case nil, string, json.Number:
		return parseImportPort(importString(value), 10)
	default:
		return 0, errInvalidImportPort
	}
}

func hasImportedSecret(value any) bool {
	if s, ok := value.(string); ok {
		return strings.TrimSpace(s) != ""
	}
	return value != nil
}

// ParseXshellXSH reads an Xshell INI session. An unsupported protocol returns
// a zero session and a warning, without a parse error.
func ParseXshellXSH(data []byte, sourceFile string) (ImportedSession, []string, error) {
	text, err := decodeImportText(data)
	if err != nil {
		return ImportedSession{}, nil, err
	}
	return parseXshellText(text, sourceFile)
}

func parseXshellText(text, sourceFile string) (ImportedSession, []string, error) {
	var connection, authentication, info map[string]string
	visitImportSections(text, func(section string, fields map[string]string) {
		switch strings.ToLower(section) {
		case "connection":
			connection = fields
		case "connection:authentication":
			authentication = fields
		case "sessioninfo":
			info = fields
		}
	})
	if connection == nil {
		return ImportedSession{}, nil, errors.New("missing Xshell [CONNECTION] section")
	}
	if !isImportSSH(connection["protocol"]) {
		return ImportedSession{}, []string{sourceFile + ": " + nonSSHImport}, nil
	}
	host := connection["host"]
	if host == "" {
		return ImportedSession{}, nil, errors.New("missing Xshell host")
	}
	port, err := parseImportPort(connection["port"], 10)
	if err != nil {
		return ImportedSession{}, nil, err
	}
	portablePath := strings.ReplaceAll(sourceFile, `\`, "/")
	name, group := path.Base(portablePath), path.Base(path.Dir(portablePath))
	if name == "." || name == "/" {
		name = ""
	}
	if group == "." || group == "/" || strings.HasSuffix(group, ":") {
		group = ""
	}
	method := authentication["method"]
	if method == "0" {
		method = "password"
	} else if method == "1" {
		method = "key"
	}
	identity := authentication["userkey"]
	hasPassword := authentication["password"] != ""
	var warnings []string
	if hasPassword {
		warnings = append(warnings, sourceFile+": "+skippedPassword)
	}
	return ImportedSession{
		Source:       ImportSourceXshell,
		SourceFile:   sourceFile,
		Name:         firstImportValue(connection["name"], info["name"], strings.TrimSuffix(name, path.Ext(name)), host),
		GroupName:    group,
		Host:         host,
		Port:         port,
		Username:     firstImportValue(authentication["username"], connection["username"]),
		AuthType:     importAuth(method, identity, hasPassword),
		IdentityFile: identity,
		Notes:        firstImportValue(info["description"], connection["description"]),
	}, warnings, nil
}

var termiusCSVHostColumns = []string{"hostname/ip", "host", "address", "hostname", "host name", "ip address"}

// ParseTermiusCSV reads Termius host rows using case-insensitive column names.
func ParseTermiusCSV(data []byte, sourceFile string) ([]ImportedSession, []string, error) {
	text, err := decodeImportText(data)
	if err != nil {
		return nil, nil, err
	}
	r := csv.NewReader(strings.NewReader(text))
	header, err := r.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("invalid Termius CSV header: %w", err)
	}
	columns := importCSVColumns(header)
	if !slices.ContainsFunc(termiusCSVHostColumns, func(key string) bool { _, ok := columns[key]; return ok }) {
		return nil, nil, errors.New("Termius CSV requires a Hostname/IP, Host, or Address column")
	}
	var sessions []ImportedSession
	var warnings []string
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: skipped CSV record: %v", sourceFile, err))
			continue
		}
		warn := func(message string) {
			line, _ := r.FieldPos(0)
			warnings = append(warnings, fmt.Sprintf("%s: CSV line %d: %s", sourceFile, line, message))
		}
		get := func(keys ...string) string {
			for _, key := range keys {
				if i, ok := columns[key]; ok {
					if value := strings.TrimSpace(row[i]); value != "" {
						return value
					}
				}
			}
			return ""
		}
		if !isImportSSH(get("protocol", "type")) {
			warn(nonSSHImport)
			continue
		}
		host := get(termiusCSVHostColumns...)
		if host == "" {
			warn("skipped session with no host")
			continue
		}
		port, err := parseImportPort(get("port", "ssh port"), 10)
		if err != nil {
			warn(err.Error())
			continue
		}
		hasPassword := get("password") != ""
		if hasPassword {
			warn("saved password skipped; re-enter it in MewoSSH Vault")
		}
		username := get("username", "user name", "user", "ssh username")
		h, u, p, ok := ParseQuickHostPaste(host)
		if !ok {
			warn("skipped session with an invalid SSH target")
			continue
		}
		if strings.ContainsAny(host, "@:[]") {
			host, username = h, firstImportValue(username, u)
			if port == 0 {
				port = p
			}
		}
		identity := get("identity file", "private key path", "key path")
		auth := importAuth(get("auth type", "authentication method"), identity, hasPassword)
		if isInlineImportKey(identity) {
			identity = ""
			warn("inline private key skipped; import it into MewoSSH Vault separately")
		}
		sessions = append(sessions, ImportedSession{
			Source:       ImportSourceTermiusCSV,
			SourceFile:   sourceFile,
			Name:         firstImportValue(get("label", "name"), host),
			GroupName:    importFolderPath(get("groups", "group", "group path")),
			Host:         host,
			Port:         port,
			Username:     username,
			AuthType:     auth,
			IdentityFile: identity,
			JumpChain:    importJumpList(get("chain", "jump chain", "jump host", "proxy jump", "proxyjump"), nil),
			Tags:         splitImportList(get("tags")),
			InitialDir:   get("initial dir", "initial directory"),
			Notes:        get("notes", "description"),
		})
	}
	return sessions, warnings, nil
}

func importCSVColumns(header []string) map[string]int {
	columns := make(map[string]int, len(header))
	for i, column := range header {
		key := importCSVColumn(column)
		if _, exists := columns[key]; !exists {
			columns[key] = i
		}
	}
	return columns
}

func importCSVColumn(column string) string {
	column = strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(column, "_", " ")), " "))
	return strings.ReplaceAll(column, " / ", "/")
}

const puttySessionSection = `hkey_current_user\software\simontatham\putty\sessions`

var puttyRegistryEscapes = strings.NewReplacer(`\\`, `\`, `\"`, `"`)

// ParsePuTTYReg reads sessions exported from PuTTY's Windows registry key.
func ParsePuTTYReg(data []byte, sourceFile string) ([]ImportedSession, []string, error) {
	text, err := decodeImportText(data)
	if err != nil {
		return nil, nil, err
	}
	return parsePuTTYText(text, sourceFile)
}

func parsePuTTYText(text, sourceFile string) ([]ImportedSession, []string, error) {
	var sessions []ImportedSession
	var warnings []string
	found, sessionNumber := false, 0
	visitImportSections(text, func(section string, fields map[string]string) {
		lower := strings.ToLower(section)
		if lower == puttySessionSection {
			found = true
		}
		if !strings.HasPrefix(lower, puttySessionSection+`\`) {
			return
		}
		found = true
		sessionNumber++
		warn := func(message string) {
			warnings = append(warnings, fmt.Sprintf("%s: PuTTY session %d: %s", sourceFile, sessionNumber, message))
		}
		encodedName := section[len(puttySessionSection)+1:]
		name, err := url.PathUnescape(encodedName)
		if err != nil || name == "" || strings.Contains(encodedName, `\`) {
			warn("skipped invalid PuTTY session name")
			return
		}
		if strings.EqualFold(name, "Default Settings") {
			return
		}
		get := func(key string) string {
			v := fields[`"`+key+`"`]
			if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
				return strings.TrimSpace(puttyRegistryEscapes.Replace(v[1 : len(v)-1]))
			}
			return ""
		}
		if !isImportSSH(get("protocol")) {
			warn(nonSSHImport)
			return
		}
		host := get("hostname")
		if host == "" {
			warn("skipped session with no host")
			return
		}
		var port int
		if raw := fields[`"portnumber"`]; raw != "" {
			value, ok := strings.CutPrefix(strings.ToLower(raw), "dword:")
			if !ok || value == "" {
				warn("skipped invalid PuTTY PortNumber DWORD")
				return
			}
			port, err = parseImportPort(value, 16)
			if err != nil {
				warn(err.Error())
				return
			}
		}
		identity := get("publickeyfile")
		sessions = append(sessions, ImportedSession{
			Source:       ImportSourcePuTTYReg,
			SourceFile:   sourceFile,
			Name:         name,
			Host:         host,
			Port:         port,
			Username:     get("username"),
			AuthType:     importAuth("", identity, false),
			IdentityFile: identity,
		})
	})
	if !found {
		return nil, nil, errors.New("missing PuTTY Sessions registry key")
	}
	return sessions, warnings, nil
}

// ImportSessionsFromPath reads one file or scans a directory in lexical order.
// Directory depth counts subdirectories below the root. In a directory, file
// failures become warnings; for a single file, read and parse failures are errors.
// For equivalent sessions, the first record in scan order wins.
func ImportSessionsFromPath(filePath string, kind ImportSourceKind) (ImportBatchResult, error) {
	var result ImportBatchResult
	switch kind {
	case ImportSourceAuto, ImportSourceSSHConfig, ImportSourceFinalShell, ImportSourceXshell, ImportSourceTermiusJSON, ImportSourceTermiusCSV, ImportSourcePuTTYReg,
		ImportSourceMobaXterm, ImportSourceSecureCRT, ImportSourceTabby, ImportSourceWindTerm:
	default:
		return result, errors.New("unknown session import source")
	}
	if filePath == "" {
		return result, errors.New("missing session import path")
	}
	root := filepath.Clean(expandHome(filePath))
	info, err := os.Stat(root)
	if err != nil {
		return result, err
	}
	isDir := info.IsDir()
	type sessionKey struct {
		host, user, name, group string
		port                    int
	}
	seen := make(map[sessionKey]bool)
	importFile := func(file string, info fs.FileInfo) error {
		result.FilesScanned++
		data, err := readImportFile(file, info)
		if err != nil {
			return err
		}
		sessions, warnings, err := parseImportFile(data, file, kind)
		result.Warnings = append(result.Warnings, warnings...)
		for _, s := range sessions {
			if s.Source == ImportSourceSecureCRT && isDir {
				s.GroupName = secureCRTGroup(file, root)
			}
			c := s.ToConnection()
			key := sessionKey{strings.ToLower(c.Host), c.Username, strings.ToLower(c.Name), c.GroupName, c.Port}
			if !seen[key] {
				seen[key] = true
				result.Sessions = append(result.Sessions, s)
			}
		}
		return err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return result, fmt.Errorf("%s: session import requires a regular file", root)
		}
		err := importFile(root, info)
		if err != nil {
			return result, fmt.Errorf("%s: %w", root, err)
		}
		return result, nil
	}
	depthWarned := false
	err = fs.WalkDir(os.DirFS(root), ".", func(rel string, entry fs.DirEntry, walkErr error) error {
		file := filepath.Join(root, filepath.FromSlash(rel))
		if walkErr != nil {
			if rel == "." {
				return walkErr
			}
			result.Warnings = append(result.Warnings, walkErr.Error())
			return nil
		}
		if entry.IsDir() {
			if strings.Count(rel, "/") >= maxImportDepth {
				if !depthWarned {
					result.Warnings = append(result.Warnings, fmt.Sprintf("%s: skipped directories deeper than %d levels", root, maxImportDepth))
					depthWarned = true
				}
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if result.FilesScanned >= maxImportFiles {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: stopped at the %d file scan limit", root, maxImportFiles))
			return filepath.SkipAll
		}
		info, err := entry.Info()
		if err == nil {
			err = importFile(file, info)
		} else {
			result.FilesScanned++
		}
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %v", file, err))
		}
		return nil
	})
	return result, err
}

func readImportFile(file string, info fs.FileInfo) ([]byte, error) {
	if !info.Mode().IsRegular() {
		return nil, errors.New("session import requires a regular file")
	}
	tooLarge := errors.New("file exceeds the 16 MiB session import limit")
	if info.Size() > maxImportFileBytes {
		return nil, tooLarge
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImportFileBytes+1))
	if len(data) > maxImportFileBytes {
		return nil, tooLarge
	}
	return data, err
}

func parseImportFile(data []byte, file string, kind ImportSourceKind) ([]ImportedSession, []string, error) {
	if kind == ImportSourceAuto {
		if strings.EqualFold(filepath.Base(file), "user.sessions") {
			kind = ImportSourceWindTerm
		}
		switch strings.ToLower(filepath.Ext(file)) {
		case ".xsh":
			kind = ImportSourceXshell
		case ".reg":
			kind = ImportSourcePuTTYReg
		case ".csv":
			kind = ImportSourceTermiusCSV
		case ".mxtsessions":
			kind = ImportSourceMobaXterm
		case ".json":
			return parseImportJSON(data, file, kind)
		}
	}
	switch kind {
	case ImportSourceFinalShell, ImportSourceTermiusJSON, ImportSourceWindTerm:
		return parseImportJSON(data, file, kind)
	case ImportSourceMobaXterm:
		return ParseMobaXtermSessions(data, file)
	case ImportSourceSecureCRT:
		s, warnings, err := ParseSecureCRTINI(data, file)
		return oneImportedSession(s), warnings, err
	case ImportSourceTabby:
		return ParseTabbyConfig(data, file)
	case ImportSourceTermiusCSV:
		return ParseTermiusCSV(data, file)
	case ImportSourcePuTTYReg:
		return ParsePuTTYReg(data, file)
	case ImportSourceXshell:
		s, warnings, err := ParseXshellXSH(data, file)
		return oneImportedSession(s), warnings, err
	}

	text, err := decodeImportText(data)
	if err != nil {
		return nil, nil, err
	}
	if kind == ImportSourceAuto {
		// Full MobaXterm INI files often have unrelated sections before bookmarks.
		if strings.EqualFold(filepath.Ext(file), ".ini") {
			for raw := range strings.SplitSeq(text, "\n") {
				line := strings.ToLower(strings.TrimSpace(raw))
				if strings.HasSuffix(line, "]") && isMobaBookmarkSection(strings.Trim(line, "[]")) {
					return parseMobaXtermText(text, file)
				}
				if strings.HasPrefix(line, `s:"protocol name"=`) {
					s, warnings, err := parseSecureCRTText(text, file)
					return oneImportedSession(s), warnings, err
				}
			}
		}
		for raw := range strings.SplitSeq(text, "\n") {
			line := strings.ToLower(strings.TrimSpace(raw))
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
				continue
			}
			switch {
			case strings.HasPrefix(line, "windows registry editor version "), line == "regedit4", strings.HasPrefix(line, "["+puttySessionSection):
				return parsePuTTYText(text, file)
			case line == "[connection]", line == "[sessioninfo]", strings.HasPrefix(line, "[connection:"):
				s, warnings, err := parseXshellText(text, file)
				return oneImportedSession(s), warnings, err
			case strings.HasSuffix(line, "]") && isMobaBookmarkSection(strings.Trim(line, "[]")):
				return parseMobaXtermText(text, file)
			case strings.HasPrefix(line, `s:"protocol name"=`), strings.HasPrefix(line, `s:"hostname"=`), strings.HasPrefix(line, `d:"[ssh2] port"=`):
				s, warnings, err := parseSecureCRTText(text, file)
				return oneImportedSession(s), warnings, err
			case strings.HasPrefix(line, "{"), strings.HasPrefix(line, "["):
				return parseImportJSON([]byte(text), file, kind)
			case strings.Contains(line, ","):
				if columns, err := csv.NewReader(strings.NewReader(line)).Read(); err == nil && slices.ContainsFunc(columns, func(column string) bool {
					return slices.Contains(termiusCSVHostColumns, importCSVColumn(column))
				}) {
					return ParseTermiusCSV([]byte(text), file)
				}
			}
			break
		}
		if isTabbyYAML(text) {
			return parseTabbyYAML(text, file)
		}
	}
	return parseImportedSSHConfig(text, file)
}

func oneImportedSession(s ImportedSession) []ImportedSession {
	if s.Host == "" {
		return nil
	}
	return []ImportedSession{s}
}

func parseImportedSSHConfig(text, file string) ([]ImportedSession, []string, error) {
	// Use the in-memory parser so Include never reads beyond the scanned files.
	hosts := ParseSSHConfigText(text)
	var sessions []ImportedSession
	for _, h := range hosts {
		sessions = append(sessions, ImportedSession{
			Source:       ImportSourceSSHConfig,
			SourceFile:   file,
			Name:         h.Alias,
			GroupName:    "SSH Config",
			Host:         h.HostName,
			Port:         h.Port,
			Username:     h.User,
			AuthType:     importAuth("", h.IdentityFile, false),
			IdentityFile: h.IdentityFile,
			JumpChain:    h.ProxyJump,
		})
	}
	hasHost, hasInclude := false, false
	for raw := range strings.SplitSeq(text, "\n") {
		key, value := splitDirective(raw)
		if value == "" {
			continue
		}
		hasHost = hasHost || strings.EqualFold(key, "host")
		hasInclude = hasInclude || strings.EqualFold(key, "include")
	}
	if len(hosts) == 0 && !hasHost && !hasInclude {
		return nil, nil, errors.New("unrecognized session export format")
	}
	if hasInclude {
		return sessions, []string{file + ": OpenSSH Include skipped; select the referenced files to import them"}, nil
	}
	return sessions, nil, nil
}

func visitImportSections(text string, visit func(string, map[string]string)) {
	visitImportINISections(text, func(section string, entries []importINIEntry) {
		fields := make(map[string]string, len(entries))
		for _, entry := range entries {
			fields[strings.ToLower(entry.key)] = entry.value
		}
		visit(section, fields)
	})
}

type importINIEntry struct{ key, value string }

func visitImportINISections(text string, visit func(string, []importINIEntry)) {
	var section string
	var fields []importINIEntry
	haveSection := false
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if len(line) >= 2 && line[0] == '[' && line[len(line)-1] == ']' {
			if haveSection {
				visit(section, fields)
			}
			section = strings.TrimSpace(line[1 : len(line)-1])
			fields, haveSection = nil, true
		} else if key, value, ok := strings.Cut(line, "="); haveSection && ok {
			fields = append(fields, importINIEntry{strings.TrimSpace(key), strings.TrimSpace(value)})
		}
	}
	if haveSection {
		visit(section, fields)
	}
}

func decodeImportText(data []byte) (string, error) {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		order, data = binary.LittleEndian, data[2:]
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		order, data = binary.BigEndian, data[2:]
	case bytes.HasPrefix(data, []byte(utf8ImportBOM)):
		data = data[len(utf8ImportBOM):]
	default:
		// ASCII section names create alternating zero bytes in BOM-less UTF-16.
		var even, odd int
		for i := 0; i+1 < min(len(data), 256); i += 2 {
			if data[i] == 0 {
				even++
			}
			if data[i+1] == 0 {
				odd++
			}
		}
		if odd >= 2 && odd > 2*even {
			order = binary.LittleEndian
		} else if even >= 2 && even > 2*odd {
			order = binary.BigEndian
		}
	}
	if order == nil {
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return "", errors.New("expected UTF-8 or UTF-16 session text")
		}
		return string(data), nil
	}
	if len(data)%2 != 0 {
		return "", errors.New("truncated UTF-16 session text")
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = order.Uint16(data[2*i:])
	}
	return string(utf16.Decode(units)), nil
}

func firstImportValue(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func isImportSSH(protocol string) bool {
	switch strings.ToLower(protocol) {
	case "", "ssh", "ssh1", "ssh2":
		return true
	}
	return false
}

var errInvalidImportPort = errors.New("invalid SSH port; expected 1–65535")

func parseImportPort(value string, base int) (int, error) {
	if value == "" {
		return 0, nil
	}
	port, err := strconv.ParseUint(value, base, 16)
	if err != nil || port == 0 {
		return 0, errInvalidImportPort
	}
	return int(port), nil
}

func importAuth(method, identity string, hasPassword bool) AuthMethod {
	switch strings.ToLower(method) {
	case "key", "publickey", "public key", "public_key", "public-key":
		return AuthKey
	case "password", "keyboard-interactive", "keyboardinteractive":
		return AuthPassword
	case "agent", "ssh-agent", "ssh_agent":
		return AuthAgent
	}
	if strings.TrimSpace(identity) != "" {
		return AuthKey
	}
	if hasPassword {
		return AuthPassword
	}
	return AuthAgent
}

func splitImportList(value string) []string {
	var result []string
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' }) {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}

func importStringList(value any) []string {
	if list, ok := value.([]any); ok {
		var result []string
		for _, item := range list {
			if s := firstImportValue(importString(item), importObjectValue(item).text("label", "name")); s != "" {
				result = append(result, s)
			}
		}
		return result
	}
	return splitImportList(importString(value))
}
