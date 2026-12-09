package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ParseTabbyConfig reads Tabby profiles and groups from YAML or JSON.
func ParseTabbyConfig(data []byte, sourceFile string) ([]ImportedSession, []string, error) {
	text, err := decodeImportText(data)
	if err != nil {
		return nil, nil, err
	}
	switch trimmed := strings.TrimSpace(text); {
	case strings.HasPrefix(trimmed, "["), strings.HasPrefix(trimmed, "{"):
		return parseImportJSON([]byte(trimmed), sourceFile, ImportSourceTabby)
	default:
		return parseTabbyYAML(text, sourceFile)
	}
}

func isTabbyYAML(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if key, _, ok := yamlPair(line); ok && key == "profiles" && !strings.HasPrefix(line, " ") {
			return true
		}
	}
	return false
}

type tabbyYAMLLine struct {
	text   string
	indent int
	number int
}

type tabbyYAML struct {
	lines []tabbyYAMLLine
	pos   int
}

func parseTabbyYAML(text, sourceFile string) ([]ImportedSession, []string, error) {
	var p tabbyYAML
	number := 0
	for raw := range strings.SplitSeq(text, "\n") {
		number++
		trimmed := strings.TrimLeft(raw, " ")
		line := yamlWithoutComment(trimmed)
		if line == "" || line == "---" || line == "..." {
			continue
		}
		p.lines = append(p.lines, tabbyYAMLLine{line, len(raw) - len(trimmed), number})
	}
	batch := importJSONBatch{groups: make(map[string]importGroup)}
	found := false
	for p.pos < len(p.lines) {
		line := p.take()
		if line.indent != 0 {
			continue
		}
		key, raw, ok := yamlPair(line.text)
		if !ok || key != "profiles" && key != "groups" && key != "profileGroups" {
			continue
		}
		value, err := p.value(raw, 0, 0, line.number)
		if err != nil {
			return nil, nil, err
		}
		if p.pos < len(p.lines) && p.lines[p.pos].indent > 0 {
			return nil, nil, yamlImportError(p.lines[p.pos].number)
		}
		if key == "profiles" {
			rows, ok := value.([]any)
			if !ok && value != nil {
				return nil, nil, fmt.Errorf("Tabby line %d: profiles must be a list", line.number)
			}
			batch.rows, found = rows, true
		} else {
			addImportGroups(batch.groups, value, "", 0)
		}
	}
	if !found {
		return nil, nil, errors.New("missing Tabby profiles list")
	}
	return parseImportJSONRows(batch, sourceFile, ImportSourceTabby)
}

const tabbyYAMLMaxDepth = 32

func (p *tabbyYAML) take() tabbyYAMLLine {
	line := p.lines[p.pos]
	p.pos++
	return line
}

func yamlImportError(line int) error {
	return fmt.Errorf("Tabby line %d: unsupported YAML syntax or indentation", line)
}

func (p *tabbyYAML) block(indent, depth int) (any, error) {
	if depth >= tabbyYAMLMaxDepth {
		return nil, yamlImportError(p.lines[p.pos].number)
	}
	if _, _, list := yamlListItem(p.lines[p.pos].text); !list {
		return p.mapping(indent, depth, nil, tabbyYAMLLine{})
	}
	var items []any
	for p.pos < len(p.lines) && p.lines[p.pos].indent == indent {
		line := p.lines[p.pos]
		rest, offset, list := yamlListItem(line.text)
		if !list {
			break
		}
		p.pos++
		var value any
		var err error
		if _, _, mapping := yamlPair(rest); mapping && !strings.HasPrefix(rest, "{") {
			first := tabbyYAMLLine{rest, indent + offset, line.number}
			value, err = p.mapping(first.indent, depth+1, make(map[string]any), first)
		} else if rest == "" {
			if p.pos < len(p.lines) && p.lines[p.pos].indent > indent {
				value, err = p.block(p.lines[p.pos].indent, depth+1)
			}
		} else {
			value, err = p.value(rest, indent, depth, line.number)
		}
		if err != nil {
			return nil, err
		}
		items = append(items, value)
	}
	return items, nil
}

func (p *tabbyYAML) mapping(indent, depth int, fields map[string]any, first tabbyYAMLLine) (any, error) {
	if fields == nil {
		fields = make(map[string]any)
	} else if err := p.field(fields, first, depth); err != nil {
		return nil, err
	}
	for p.pos < len(p.lines) && p.lines[p.pos].indent == indent {
		if _, _, list := yamlListItem(p.lines[p.pos].text); list {
			break
		}
		if err := p.field(fields, p.take(), depth); err != nil {
			return nil, err
		}
	}
	return fields, nil
}

func (p *tabbyYAML) field(fields map[string]any, line tabbyYAMLLine, depth int) error {
	key, raw, ok := yamlPair(line.text)
	if !ok {
		return yamlImportError(line.number)
	}
	v, err := p.value(raw, line.indent, depth, line.number)
	if err == nil {
		fields[key] = v
	}
	return err
}

func (p *tabbyYAML) value(raw string, indent, depth, line int) (any, error) {
	if raw == "" {
		if p.pos < len(p.lines) {
			next := p.lines[p.pos]
			_, _, list := yamlListItem(next.text)
			if next.indent > indent || next.indent == indent && list {
				return p.block(next.indent, depth+1) // js-yaml allows an indentless sequence after a key.
			}
		}
		return nil, nil
	}
	switch raw {
	case "|", ">", "|-", "|+", ">-", ">+":
		// Tabby may serialize script bodies as block scalars. Consume the
		// lines without treating the script as configuration or running it.
		for p.pos < len(p.lines) && p.lines[p.pos].indent > indent {
			p.pos++
		}
		return nil, nil
	}
	value, ok := yamlScalar(raw, depth)
	if !ok {
		return nil, yamlImportError(line)
	}
	return value, nil
}

func yamlListItem(line string) (rest string, offset int, ok bool) {
	if line == "-" {
		return "", 2, true
	}
	if strings.HasPrefix(line, "- ") {
		rest = strings.TrimLeft(line[1:], " ")
		return rest, len(line) - len(rest), true
	}
	return "", 0, false
}

// Walk runes outside quotes and flow containers. A quote inside a plain
// scalar (e.g. Bob's server) is literal; quotes start only at token boundaries.
func yamlOutside(s string, visit func(int, byte, int) bool) {
	var quote byte
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			switch {
			case ch == '\\' && quote == '"' && i+1 < len(s):
				i++
			case ch == quote:
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					quote = 0
				}
			}
			continue
		}
		if (ch == '"' || ch == '\'') && (i == 0 || strings.ContainsRune(" \t:[{,?", rune(s[i-1]))) {
			quote = ch
			continue
		}
		if visit(i, ch, depth) {
			return
		}
		switch ch {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		}
	}
}

func yamlWithoutComment(s string) string {
	end := len(s)
	yamlOutside(s, func(i int, ch byte, _ int) bool {
		if ch == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			end = i
			return true
		}
		return false
	})
	return strings.TrimRight(s[:end], " \t\r")
}

func yamlPair(s string) (key, value string, ok bool) {
	yamlOutside(s, func(i int, ch byte, depth int) bool {
		if ch != ':' || depth != 0 || i == 0 {
			return false
		}
		if i+1 < len(s) && s[i+1] != ' ' && s[i+1] != '\t' && s[i-1] != '"' && s[i-1] != '\'' {
			return false
		}
		rawKey := strings.TrimSpace(s[:i])
		if rawKey == "" || strings.ContainsAny(rawKey[:1], "[{") {
			return true
		}
		key, value, ok = strings.Trim(rawKey, "\"'"), strings.TrimSpace(s[i+1:]), true
		return true
	})
	return
}

func yamlScalar(raw string, depth int) (any, bool) {
	if depth >= tabbyYAMLMaxDepth {
		return nil, false
	}
	if raw == "" || raw == "~" || strings.EqualFold(raw, "null") {
		return nil, true
	}
	switch raw[0] {
	case '"':
		var decoded string
		if err := json.Unmarshal([]byte(raw), &decoded); err == nil {
			return decoded, true
		}
		decoded, err := strconv.Unquote(raw)
		return decoded, err == nil
	case '\'':
		if len(raw) < 2 || raw[len(raw)-1] != '\'' {
			return nil, false
		}
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'"), true
	case '[', '{':
		closing := byte(']')
		if raw[0] == '{' {
			closing = '}'
		}
		// A plain bracketed IPv6 address without a separating space is accepted
		// when it appears as an option value, not as a flow sequence.
		if raw[0] == '[' && strings.Count(raw, ":") >= 2 && !strings.ContainsAny(raw, ", {\"'") {
			if host, _, _, ok := ParseQuickHostPaste(raw); ok {
				return host, true
			}
		}
		if len(raw) < 2 || raw[len(raw)-1] != closing {
			return nil, false
		}
		var parts []string
		inner := raw[1 : len(raw)-1]
		start := 0
		yamlOutside(inner, func(i int, ch byte, depth int) bool {
			if ch == ',' && depth == 0 {
				parts = append(parts, strings.TrimSpace(inner[start:i]))
				start = i + 1
			}
			return false
		})
		if tail := strings.TrimSpace(inner[start:]); tail != "" {
			parts = append(parts, tail)
		}
		if raw[0] == '[' {
			list := make([]any, 0, len(parts))
			for _, part := range parts {
				value, ok := yamlScalar(part, depth+1)
				if !ok {
					return nil, false
				}
				list = append(list, value)
			}
			return list, true
		}
		m := make(map[string]any, len(parts))
		for _, part := range parts {
			key, scalar, ok := yamlPair(part)
			if !ok {
				return nil, false
			}
			v, ok := yamlScalar(scalar, depth+1)
			if !ok {
				return nil, false
			}
			m[key] = v
		}
		return m, true
	case '&', '*', '!':
		return nil, false // Anchors, aliases and custom tags are outside the supported export subset.
	default:
		return raw, true
	}
}
