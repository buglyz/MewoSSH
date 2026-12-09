package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func importFolderPath(value string) string {
	var parts []string
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, " / ")
}

func isMobaBookmarkSection(section string) bool {
	if section == "bookmarks" {
		return true
	}
	if index, ok := strings.CutPrefix(section, "bookmarks_"); ok {
		_, err := strconv.ParseUint(index, 10, 32)
		return err == nil
	}
	return false
}

// ParseMobaXtermSessions reads SSH bookmarks from .mxtsessions or MobaXterm.ini.
func ParseMobaXtermSessions(data []byte, sourceFile string) ([]ImportedSession, []string, error) {
	text, err := decodeImportText(data)
	if err != nil {
		return nil, nil, err
	}
	return parseMobaXtermText(text, sourceFile)
}

func parseMobaXtermText(text, sourceFile string) ([]ImportedSession, []string, error) {
	var sessions []ImportedSession
	var warnings []string
	found, number := false, 0
	visitImportINISections(text, func(section string, entries []importINIEntry) {
		if !isMobaBookmarkSection(strings.ToLower(section)) {
			return
		}
		found = true
		var group string
		for _, entry := range entries {
			if strings.EqualFold(entry.key, "SubRep") {
				group = importFolderPath(entry.value)
			}
		}
		for _, entry := range entries {
			if strings.EqualFold(entry.key, "SubRep") || strings.EqualFold(entry.key, "ImgNum") {
				continue
			}
			number++
			warn := func(message string) {
				warnings = append(warnings, fmt.Sprintf("%s: MobaXterm bookmark %d: %s", sourceFile, number, message))
			}
			chunks := strings.SplitN(entry.value, "#", 4)
			if len(chunks) < 3 {
				warn("skipped malformed bookmark")
				continue
			}
			// Icons are customizable; the first %-separated field is the protocol.
			fields := strings.Split(chunks[2], "%")
			if fields[0] != "0" {
				warn(nonSSHImport)
				continue
			}
			at := func(i int) string {
				if i < len(fields) {
					return strings.TrimSpace(fields[i])
				}
				return ""
			}
			host := at(1)
			if host == "" {
				warn("skipped session with no host")
				continue
			}
			port, err := parseImportPort(at(2), 10)
			if err != nil {
				warn(err.Error())
				continue
			}
			user := at(3)
			if strings.EqualFold(user, "<default>") {
				user = ""
			}
			identity := strings.Replace(at(14), "_CurrentDrive_", "C", 1)
			auth := importAuth("", identity, false)
			if isInlineImportKey(identity) {
				warn("inline private key skipped; import it into MewoSSH Vault separately")
				identity = ""
			}
			sessions = append(sessions, ImportedSession{
				Source: ImportSourceMobaXterm, SourceFile: sourceFile, Name: firstImportValue(entry.key, host),
				GroupName: group, Host: host, Port: port, Username: user, AuthType: auth, IdentityFile: identity,
			})
		}
	})
	if !found {
		return nil, nil, errors.New("missing MobaXterm Bookmarks section")
	}
	return sessions, warnings, nil
}

// ParseSecureCRTINI reads one SecureCRT session. An unsupported protocol returns
// a zero session and a warning.
func ParseSecureCRTINI(data []byte, sourceFile string) (ImportedSession, []string, error) {
	text, err := decodeImportText(data)
	if err != nil {
		return ImportedSession{}, nil, err
	}
	return parseSecureCRTText(text, sourceFile)
}

func parseSecureCRTText(text, sourceFile string) (ImportedSession, []string, error) {
	name := path.Base(strings.ReplaceAll(sourceFile, `\`, "/"))
	if strings.EqualFold(name, "Default.ini") || strings.EqualFold(name, "__FolderData__.ini") {
		return ImportedSession{}, nil, nil // Templates and folder metadata are not saved sessions.
	}
	fields := make(map[string]string)
	for raw := range strings.SplitSeq(text, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(raw), "="); ok {
			key = strings.ToLower(strings.TrimSpace(key))
			if strings.HasPrefix(key, `s:"`) || strings.HasPrefix(key, `d:"`) {
				fields[key] = strings.TrimSpace(value)
			}
		}
	}
	protocol := fields[`s:"protocol name"`]
	if protocol == "" {
		return ImportedSession{}, nil, errors.New("missing SecureCRT Protocol Name")
	}
	if !isImportSSH(protocol) {
		return ImportedSession{}, []string{sourceFile + ": " + nonSSHImport}, nil
	}
	host := fields[`s:"hostname"`]
	if host == "" {
		return ImportedSession{}, nil, errors.New("missing SecureCRT hostname")
	}
	rawPort := fields[`d:"[ssh2] port"`]
	if strings.EqualFold(protocol, "ssh1") {
		rawPort = firstImportValue(fields[`d:"[ssh1] port"`], rawPort)
	}
	port, err := parseImportPort(strings.TrimPrefix(strings.ToLower(rawPort), "0x"), 16)
	if err != nil {
		return ImportedSession{}, nil, err
	}
	identity := firstImportValue(fields[`s:"identity filename v2"`], fields[`s:"identity filename"`])
	hasPassword := firstImportValue(fields[`s:"password"`], fields[`s:"password v2"`]) != ""
	auth := importAuth("", identity, hasPassword)
	var warnings []string
	if isInlineImportKey(identity) {
		identity = ""
		warnings = append(warnings, sourceFile+": inline private key skipped; import it into MewoSSH Vault separately")
	}
	if hasPassword {
		warnings = append(warnings, sourceFile+": "+skippedPassword)
	}
	return ImportedSession{
		Source: ImportSourceSecureCRT, SourceFile: sourceFile,
		Name: firstImportValue(strings.TrimSuffix(name, path.Ext(name)), host), GroupName: secureCRTGroup(sourceFile, ""),
		Host: host, Port: port, Username: fields[`s:"username"`], IdentityFile: identity, AuthType: auth,
	}, warnings, nil
}

func secureCRTGroup(file, root string) string {
	portable := strings.ReplaceAll(file, `\`, "/")
	dir := path.Dir(portable)
	parts := strings.Split(dir, "/")
	for i, part := range parts {
		if strings.EqualFold(part, "Sessions") {
			return importFolderPath(strings.Join(parts[i+1:], "/"))
		}
	}
	if root != "" {
		if rel, err := filepath.Rel(root, filepath.Dir(file)); err == nil && rel != "." {
			return importFolderPath(rel)
		}
		return ""
	}
	if dir == "." || dir == "/" || strings.HasSuffix(dir, ":") {
		return ""
	}
	if strings.HasPrefix(dir, "/") || strings.Contains(dir, ":") {
		return path.Base(dir)
	}
	return importFolderPath(dir)
}

// ParseWindTermSessions reads WindTerm's user.sessions JSON.
func ParseWindTermSessions(data []byte, sourceFile string) ([]ImportedSession, []string, error) {
	return parseImportJSON(data, sourceFile, ImportSourceWindTerm)
}

func windTermImportRecord(o importObject) jsonImportRecord {
	protocol := firstImportValue(o.text("session.protocol"), "unknown")
	target := o.text("session.target")
	host, user, port, valid := ParseQuickHostPaste(target)
	rawPort := o["session.port"]
	if importString(rawPort) == "0" || rawPort == "" || rawPort == nil {
		rawPort = strconv.Itoa(port)
	}
	identity := o.text("session.privateKey")
	if identity == "" {
		switch runtime.GOOS {
		case "windows":
			identity = o.text("ssh.identityFilePath.windows")
		case "darwin":
			identity = o.text("ssh.identityFilePath.macos")
		default:
			identity = o.text("ssh.identityFilePath.linux")
		}
		identity = firstImportValue(identity, o.text("ssh.identityFilePath", "ssh.identityFilePath.windows", "ssh.identityFilePath.macos", "ssh.identityFilePath.linux"))
	}
	return jsonImportRecord{
		protocol: protocol, invalidEndpoint: target != "" && !valid, port: rawPort,
		ImportedSession: ImportedSession{
			Name: o.text("session.label"), GroupName: importFolderPath(o.text("session.group")),
			Host: host, Username: firstImportValue(o.text("session.username"), user), IdentityFile: identity,
			JumpChain: importJumpList(o["session.jumpServer"], nil),
		},
	}
}

func tabbyImportRecord(o importObject, groups map[string]importGroup, refs map[string]string) jsonImportRecord {
	opts := importObjectValue(o["options"])
	keys := opts["privateKeys"]
	var identity string
	switch keys.(type) {
	case []any:
		if list := importStringList(keys); len(list) != 0 {
			identity = list[0]
		}
	default:
		identity = importString(keys)
	}
	return jsonImportRecord{
		protocol: firstImportValue(o.text("type"), "unknown"), method: opts.text("auth"), port: opts["port"],
		hasPassword: hasImportedSecret(opts["password"]),
		ImportedSession: ImportedSession{
			Name: o.text("name"), GroupName: importRecordGroup(o, groups),
			Host: opts.text("host"), Username: opts.text("user", "username"), IdentityFile: identity,
			JumpChain: importJumpList(opts["jumpHost"], refs), InitialDir: opts.text("cwd"),
		},
	}
}

func importHostRefs(rows []any, kind ImportSourceKind) map[string]string {
	refs := make(map[string]string)
	for _, row := range rows {
		o := importObjectValue(row)
		var record jsonImportRecord
		if kind == ImportSourceTabby {
			record = tabbyImportRecord(o, nil, nil)
		} else {
			record = termiusImportRecord(o, nil, nil)
		}
		if id := o.text("id", "host_id", "profileId"); id != "" && isImportSSH(record.protocol) {
			host, user, inlinePort, ok := ParseQuickHostPaste(record.Host)
			port, err := parseJSONImportPort(record.port)
			if ok && err == nil {
				if port == 0 {
					port = inlinePort
				}
				endpoint := joinImportEndpoint(host, firstImportValue(record.Username, user), port)
				if _, _, _, valid := ParseQuickHostPaste(endpoint); valid {
					refs[id] = endpoint
				}
			}
		}
	}
	return refs
}

func firstImportJumps(refs map[string]string, records ...importObject) []string {
	for _, o := range records {
		for _, key := range []string{"jump_chain", "chain", "proxy_jump", "proxyjump", "jump_host"} {
			if jumps := importJumpList(o[key], refs); len(jumps) != 0 || strings.EqualFold(importString(o[key]), "none") {
				return jumps
			}
		}
	}
	return nil
}

func importJumpList(value any, refs map[string]string) []string {
	var jumps []string
	var appendJump func(any, int)
	appendJump = func(value any, depth int) {
		if depth >= maxImportGroupDepth {
			return
		}
		switch v := value.(type) {
		case []any:
			for _, item := range v {
				appendJump(item, depth+1)
			}
		case map[string]any:
			o := importObject(v)
			if target := refs[o.text("host_id", "profile_id", "id")]; target != "" {
				jumps = append(jumps, target)
				return
			}
			ssh := importObjectValue(o["ssh_config"])
			raw := firstImportValue(o.text("hostname", "host", "address", "target"), ssh.text("hostname", "host", "address"))
			if raw == "" {
				for _, key := range []string{"hosts", "chain", "items"} {
					appendJump(o[key], depth+1)
				}
				return
			}
			if target := refs[raw]; target != "" {
				jumps = append(jumps, target)
				return
			}
			if host, user, port, ok := ParseQuickHostPaste(raw); ok {
				override, err := parseImportPort(firstImportValue(o.text("port"), ssh.text("port")), 10)
				if err != nil {
					return
				}
				if override > 0 {
					port = override
				}
				user = firstImportValue(o.text("username", "user"), ssh.text("username", "user"), user)
				endpoint := joinImportEndpoint(host, user, port)
				if _, _, _, valid := ParseQuickHostPaste(endpoint); valid {
					jumps = append(jumps, endpoint)
				}
			}
		case string, json.Number:
			for _, raw := range splitImportList(importString(v)) {
				if strings.EqualFold(raw, "none") {
					continue
				}
				if target := refs[raw]; target != "" {
					jumps = append(jumps, target)
				} else if _, numeric := v.(json.Number); !numeric {
					if host, user, port, ok := ParseQuickHostPaste(raw); ok {
						if strings.Contains(raw, "://") || strings.ContainsAny(raw, " \t") {
							raw = joinImportEndpoint(host, user, port)
						}
						jumps = append(jumps, raw)
					}
				}
			}
		}
	}
	appendJump(value, 0)
	return jumps
}
