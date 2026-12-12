package mewossh

import (
	_ "embed"
	"strings"
)

//go:embed CHANGELOG.md
var embeddedChangelog string

// ReleaseNotesFor extracts the Markdown release notes section for version
// from the embedded CHANGELOG.md, matching MyGo's changelog heading rules.
func ReleaseNotesFor(version string) string {
	return extractReleaseNotes(embeddedChangelog, version)
}

func extractReleaseNotes(changelog, version string) string {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	if version == "" {
		return ""
	}
	var lines []string
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(changelog, "\r\n", "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, "## "); ok {
			if in {
				break
			}
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				heading := fields[0]
				if after, ok := strings.CutPrefix(heading, "["); ok {
					heading, _, _ = strings.Cut(after, "]")
				}
				in = strings.TrimPrefix(heading, "v") == version
			}
			continue
		}
		if in {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
