package terminal

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// urlPattern finds the URLs programs print as text, which a Command+click
// opens as it does hyperlinks.
var urlPattern = regexp.MustCompile(`(?:https?|ftp|file)://[^\s"'<>` + "`" + `\x00-\x1f]+|mailto:[^\s"'<>` + "`" + `]+`)

// pathPattern finds the file paths programs print as text: absolute, from
// ~, ./ or ../, with a slash, or a file name with a :line; each may end in
// :line or :line:col.
var pathPattern = regexp.MustCompile(`(?:(?:~|\.{1,2})?/[^\s"'<>` + "`" + `\x00-\x1f:]+|[\w.@+-]+(?:/[\w.@+-]+)+/?)(?::\d+(?::\d+)?)?|[\w@+-][\w.@+-]*\.\w+:\d+(?::\d+)?`)

// urlAt returns the URL of text, a row whose runes are in columns cols, at
// column col, or "".
func urlAt(text []rune, cols []int, col int) string {
	return matchAt(urlPattern, text, cols, col)
}

// pathAt returns the file path of text at column col, as urlAt, or "".
func pathAt(text []rune, cols []int, col int) string {
	return matchAt(pathPattern, text, cols, col)
}

func matchAt(re *regexp.Regexp, text []rune, cols []int, col int) string {
	s := string(text)
	for _, m := range re.FindAllStringIndex(s, -1) {
		u := trimURL(s[m[0]:m[1]])
		if u == "" {
			continue
		}
		start := len([]rune(s[:m[0]]))
		end := start + len([]rune(u))
		if start < len(cols) && cols[start] <= col && col <= cols[end-1] {
			return u
		}
	}
	return ""
}

// trimURL trims what likely ends the sentence around a URL rather than the
// URL: punctuation, and closing brackets that the URL did not open.
func trimURL(u string) string {
	for len(u) > 0 {
		switch last := u[len(u)-1]; last {
		case '.', ',', ';', ':', '!', '?':
			u = u[:len(u)-1]
			continue
		case ')', ']', '}':
			open := map[byte]string{')': "(", ']': "[", '}': "{"}[last]
			if strings.Count(u, open) < strings.Count(u, string(last)) {
				u = u[:len(u)-1]
				continue
			}
		}
		return u
	}
	return u
}

var lineColSuffix = regexp.MustCompile(`^(.*?):(\d+)(?::(\d+))?$`)

// ResolveLink classifies a terminal link and resolves local file paths (including
// optional :line or :line:col suffixes and ~/ or relative paths against cwd).
func ResolveLink(link, cwd string) (target string, line, col int, isLocalPath bool) {
	link = strings.TrimSpace(link)
	if link == "" {
		return "", 0, 0, false
	}
	lower := strings.ToLower(link)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ftp://") || strings.HasPrefix(lower, "mailto:") {
		return link, 0, 0, false
	}
	if strings.HasPrefix(lower, "file://") {
		p := fileURLPath(link)
		if p == "" {
			return link, 0, 0, false
		}
		return filepath.Clean(p), 0, 0, true
	}

	raw := link
	if m := lineColSuffix.FindStringSubmatch(raw); len(m) == 4 && m[1] != "" {
		raw = m[1]
		line, _ = strconv.Atoi(m[2])
		if m[3] != "" {
			col, _ = strconv.Atoi(m[3])
		}
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if raw == "~" {
				raw = home
			} else {
				raw = filepath.Join(home, raw[2:])
			}
		}
	} else if !filepath.IsAbs(raw) && cwd != "" {
		raw = filepath.Join(cwd, raw)
	}
	cleaned := filepath.Clean(raw)
	if _, err := os.Stat(cleaned); err == nil {
		return cleaned, line, col, true
	}
	return link, 0, 0, false
}
