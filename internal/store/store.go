package store

import (
	"slices"
	"strings"
	"unicode"
)

const SystemUIFont = "System Default"

var (
	InterfaceSizes        = []string{"11", "12", "13", "14", "15", "16", "18"}
	TerminalSizes         = []string{"11", "12", "13", "14", "15", "16", "18", "20", "24"}
	LineHeightOptions     = []string{"1.0", "1.1", "1.2", "1.3", "1.4", "1.5"}
	ScrollbackOptions     = []string{"1", "5", "10", "25", "50", "100"}
	CursorStyleOptions    = []string{"block", "bar", "underline"}
	DefaultShortcutChords = [5]string{"⌘T", "⌘W", "⌘⇧B", "⌘,", "⌘⇧L"}
)

func NormalizeCursorStyle(s string) string {
	switch s {
	case "bar", "underline":
		return s
	default:
		return "block"
	}
}

func ValidSingleLine(s string) bool {
	return strings.TrimSpace(s) != "" && !strings.ContainsFunc(s, unicode.IsControl)
}

func NormalizeQuickCommandGroup(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

func NormalizeQuickCommand(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func ValidQuickCommand(s string) bool {
	s = NormalizeQuickCommand(s)
	return strings.TrimSpace(s) != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	})
}

func ValidShortcutChord(chord string) bool {
	if chord == "—" {
		return true
	}
	tail, ok := strings.CutPrefix(chord, "⌘")
	if !ok {
		return false
	}
	hasAltOrShift := false
	for _, glyph := range []string{"⌥", "⇧"} {
		if rest, found := strings.CutPrefix(tail, glyph); found {
			tail = rest
			hasAltOrShift = true
		}
	}
	if tail == "," {
		return true
	}
	if len(tail) == 1 && tail[0] >= 'A' && tail[0] <= 'Z' &&
		(hasAltOrShift || !strings.Contains("ACHMQVXZ", tail)) {
		return true
	}
	return false
}

func NormalizeAppearance(source string) string {
	switch source {
	case "light", "dark":
		return source
	default:
		return "system"
	}
}

func NormalizeThemeStyle(id string) string {
	switch id {
	case "ocean", "forest":
		return id
	default:
		return ""
	}
}

func containsString(list []string, target string) bool {
	return slices.Contains(list, target)
}
