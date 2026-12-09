package safety

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"mewossh/internal/vault"
)

const sensitiveKey = `(?:password|passwd|secret|api_key|access_key|private_key|token)`

var secretPatterns = []struct {
	pattern *regexp.Regexp
	group   int
	kind    string
}{
	{regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9-]+ )*PRIVATE KEY-----.*?(?:-----END (?:[A-Z0-9-]+ )*PRIVATE KEY-----|\z)`), 0, "PRIVATE_KEY"},
	{regexp.MustCompile(`(?i)"(?:` + sensitiveKey + `|authorization)"[ \t\r\n]*:[ \t\r\n]*"((?:[^"\\]|\\(?:[\s\S]|\z))*)(?:"|\z)`), 1, "SECRET"},
	{regexp.MustCompile(`(?i)\b` + sensitiveKey + `[ \t]*=[ \t]*((?:[^\s;|&<>"'\\]|\\(?:\r?\n|.|\z)|"(?:[^"\\]|\\(?:[\s\S]|\z))*(?:"|\z)|'[^']*(?:'|\z))+)`), 1, "SECRET"},
	{regexp.MustCompile(`(?i)\bbearer[ \t]+([a-z0-9._~+/-]+=*)`), 1, "BEARER"},
	{regexp.MustCompile(`\b(?:sk-(?:ant-)?|AIza|ghp_|gho_|github_pat_|xox[baprs]-)[0-9A-Za-z_-]+|\bAKIA[0-9A-Z]{16}\b`), 0, "API_KEY"},
	{regexp.MustCompile(`\beyJ[0-9A-Za-z_-]*\.eyJ[0-9A-Za-z_-]*\.[0-9A-Za-z_-]+=*`), 0, "JWT"},
}

var (
	authorizationHeader = regexp.MustCompile(`(?i)\bauthorization[ \t]*:[ \t]*`)
	urlUserInfo         = regexp.MustCompile(`[a-zA-Z0-9+.-]+://[^:/\s]+:([^@\s]+)@`)
	ipv4Address         = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	ipv6Candidate       = regexp.MustCompile(`[0-9a-fA-F:.]*:[0-9a-fA-F:.]*:[0-9a-fA-F:.]+(?:%[a-zA-Z0-9_~-]+)?|[0-9a-fA-F:]*::`)
)

type redactedSpan struct {
	start, end  int
	replacement string
	address     bool
}

// SanitizeContext masks credentials and, in privacy mode, display IPs. Each
// overlapping set of matches counts once, e.g. a JWT in a Bearer token.
func SanitizeContext(text string, privacyMask bool, extraSecrets ...string) (cleaned string, redactionCount int) {
	cleaned, spans := redactContext(text, 0, privacyMask, extraSecrets)
	return cleaned, len(spans)
}

// startAt selects a suffix of the source. Scan before slicing so the suffix
// still masks a secret that begins outside the selected lines.
func redactContext(text string, startAt int, privacyMask bool, extraSecrets []string) (string, []redactedSpan) {
	var spans []redactedSpan
	add := func(start, end int, kind string) {
		if start < end {
			spans = append(spans, redactedSpan{start, end, "[REDACTED:" + kind + "]", false})
		}
	}
	for _, rule := range secretPatterns {
		for _, m := range rule.pattern.FindAllStringSubmatchIndex(text, -1) {
			add(m[2*rule.group], m[2*rule.group+1], rule.kind)
		}
	}
	for _, m := range authorizationHeader.FindAllStringIndex(text, -1) {
		start, end := m[1], m[1]
		var quote byte
		if m[0] > 0 && (text[m[0]-1] == '"' || text[m[0]-1] == '\'') {
			quote = text[m[0]-1]
		}
		for end < len(text) && text[end] != '\r' && text[end] != '\n' && text[end] != quote {
			if quote == '"' && text[end] == '\\' && end+1 < len(text) {
				end++
			}
			end++
		}
		add(start, end, "AUTHORIZATION")
	}
	// Use the vault sanitizer for URL credentials; the capture locates the
	// password so overlaps with explicit secrets are removed in one pass.
	for _, m := range urlUserInfo.FindAllStringSubmatchIndex(text, -1) {
		authority := text[m[0]:m[1]]
		if vault.SanitizeLogText(authority) != authority {
			add(m[2], m[3], "URL_CREDENTIALS")
		}
	}
	for _, secret := range extraSecrets {
		if utf8.RuneCountInString(secret) < 4 {
			continue
		}
		for offset := 0; offset < len(text); {
			n := strings.Index(text[offset:], secret)
			if n < 0 {
				break
			}
			start := offset + n
			add(start, start+len(secret), "SECRET")
			offset = start + 1
		}
	}
	if privacyMask {
		for _, m := range ipv4Address.FindAllStringIndex(text, -1) {
			ip := text[m[0]:m[1]]
			if masked := vault.RedactDisplay(ip, true); masked != ip {
				spans = append(spans, redactedSpan{m[0], m[1], masked, true})
			}
		}
		for _, m := range ipv6Candidate.FindAllStringIndex(text, -1) {
			// A sentence's trailing period is not part of the address.
			ip := strings.TrimRight(text[m[0]:m[1]], ".")
			if addr, err := netip.ParseAddr(ip); err == nil && addr.Is6() {
				spans = append(spans, redactedSpan{m[0], m[0] + len(ip), "•••", true})
			}
		}
	}
	if len(spans) == 0 {
		return text[startAt:], nil
	}

	// Merge against the original offsets so masking a token never hides the
	// start of a larger secret or splits a credential into visible fragments.
	slices.SortStableFunc(spans, func(a, b redactedSpan) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return b.end - a.end
	})
	merged := spans[:0]
	for _, span := range spans {
		if len(merged) > 0 && span.start < merged[len(merged)-1].end {
			prev := &merged[len(merged)-1]
			prev.end = max(prev.end, span.end)
			if prev.address && (!span.address || span.replacement == "•••") {
				prev.replacement, prev.address = span.replacement, false
			}
			continue
		}
		merged = append(merged, span)
	}
	var out strings.Builder
	last := startAt
	included := merged[:0]
	for _, span := range merged {
		if span.end <= startAt {
			continue
		}
		out.WriteString(text[last:max(last, span.start)])
		last, span.start = span.end, out.Len()
		out.WriteString(span.replacement)
		span.end = out.Len()
		included = append(included, span)
	}
	out.WriteString(text[last:])
	return out.String(), included
}

// ContextSnapshot is the set of fields available for attachment to a prompt.
type ContextSnapshot struct {
	SessionTitle, HostLabel, OSInfo, CWD string
	TerminalTail, SelectedText           string
	ActiveFilePath, ActiveFileSnippet    string
	LastErrorOutput                      string
	PrivacyMask                          bool
	MaxTailLines, MaxBytes               int
}

// BuiltContext contains the attachment and counts for the included text.
type BuiltContext struct {
	SystemContext, PreviewSummary string
	TailLines, RedactionCount     int
}

// BuildContext masks before clipping, so even a cut through a multiline key
// cannot expose its contents. MaxBytes includes section headings.
func BuildContext(snap ContextSnapshot, extraSecrets ...string) BuiltContext {
	if snap.MaxTailLines <= 0 {
		snap.MaxTailLines = 120
	}
	if snap.MaxBytes <= 0 {
		snap.MaxBytes = 12 * 1024
	}
	sections := []struct{ label, value string }{
		{"Session", snap.SessionTitle}, {"Host", snap.HostLabel}, {"OS", snap.OSInfo},
		{"CWD", snap.CWD}, {"Active file", snap.ActiveFilePath}, {"Last error", snap.LastErrorOutput},
		{"Selected text", snap.SelectedText}, {"Active file snippet", snap.ActiveFileSnippet},
		{"Terminal tail", snap.TerminalTail},
	}
	var out strings.Builder
	var built BuiltContext
	var maskedAddress bool
	for i, s := range sections {
		if out.Len() == snap.MaxBytes {
			break
		}
		raw := strings.ToValidUTF8(StripANSI(s.value), "\uFFFD")
		isTail := i == len(sections)-1
		start := 0
		if isTail {
			start = tailStart(strings.TrimRight(raw, "\r\n"), snap.MaxTailLines)
		}
		value, spans := redactContext(raw, start, snap.PrivacyMask, extraSecrets)
		value = strings.TrimRight(value, "\r\n")
		if strings.TrimSpace(value) == "" {
			continue
		}
		prefix := s.label + ":\n"
		if out.Len() > 0 {
			prefix = "\n\n" + prefix
		}
		remaining := snap.MaxBytes - out.Len()
		lo, hi := contextBounds(value, spans, remaining-len(prefix), isTail)
		if lo == hi && out.Len() == 0 {
			// Tiny budgets still carry useful text without a section heading.
			prefix = ""
			lo, hi = contextBounds(value, spans, remaining, isTail)
		}
		if lo == hi {
			continue
		}
		out.WriteString(prefix)
		out.WriteString(value[lo:hi])
		for _, span := range spans {
			if span.start >= lo && span.end <= hi {
				built.RedactionCount++
				maskedAddress = maskedAddress || span.address
			}
		}
		if isTail {
			built.TailLines = strings.Count(value[lo:hi], "\n") + 1
		}
	}
	built.SystemContext = out.String()
	switch {
	case built.TailLines > 0:
		built.PreviewSummary = fmt.Sprintf("已附带 %d 行终端输出", built.TailLines)
	case built.SystemContext != "":
		built.PreviewSummary = "已附带会话上下文"
	default:
		built.PreviewSummary = "未附带会话上下文"
	}
	if built.RedactionCount > 0 {
		built.PreviewSummary += fmt.Sprintf(" · 已脱敏 %d 处", built.RedactionCount)
		if !maskedAddress {
			built.PreviewSummary += "凭据"
		}
	}
	return built
}

func tailStart(s string, lines int) int {
	start := len(s)
	for range lines {
		start = strings.LastIndexByte(s[:start], '\n')
		if start < 0 {
			return 0
		}
	}
	return start + 1
}

func contextBounds(s string, spans []redactedSpan, budget int, suffix bool) (lo, hi int) {
	if budget <= 0 {
		return 0, 0
	}
	hi = len(s)
	if hi > budget {
		if suffix {
			lo = hi - budget
			for lo < hi && !utf8.RuneStart(s[lo]) {
				lo++
			}
		} else {
			hi = budget
			for hi > lo && !utf8.RuneStart(s[hi]) {
				hi--
			}
		}
	}
	for _, span := range spans {
		if span.start < lo && lo < span.end {
			lo = span.end
		}
		if span.start < hi && hi < span.end {
			hi = span.start
		}
	}
	return lo, max(lo, hi)
}

// StripANSI removes CSI sequences, terminal control strings (such as OSC
// hyperlinks), and short escape sequences, preserving printable UTF-8.
func StripANSI(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		start := i
		r, n := terminalRune(s[i:])
		i += n
		if r == '\x1b' {
			if i == len(s) {
				break
			}
			if strings.IndexByte("[PX]^_\\", s[i]) >= 0 {
				r = rune(s[i]) + 0x40
				i++
			} else {
				for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
					i++
				}
				if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
					i++
				}
				continue
			}
		}
		switch r {
		case 0x9b: // CSI
			for i < len(s) && s[i] >= 0x20 && s[i] < 0x40 {
				i++
			}
			if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
				i++
			}
		case 0x90, 0x98, 0x9d, 0x9e, 0x9f: // DCS, SOS, OSC, PM, APC
			for i < len(s) {
				if strings.HasPrefix(s[i:], "\x1b\\") {
					i += 2
					break
				}
				c, size := terminalRune(s[i:])
				i += size
				if c == 0x9c || (r == 0x9d && c == '\a') {
					break
				}
			}
		default:
			if r == '\n' || r == '\r' || r == '\t' || (r >= 0x20 && (r < 0x7f || r > 0x9f)) {
				out.WriteString(s[start:i])
			}
		}
	}
	return out.String()
}

func terminalRune(s string) (rune, int) {
	r, n := utf8.DecodeRuneInString(s)
	if n == 1 && s[0] >= 0x80 && s[0] <= 0x9f {
		return rune(s[0]), n
	}
	return r, n
}
