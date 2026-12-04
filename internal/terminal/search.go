package terminal

import (
	"regexp"
	"slices"
	"unicode/utf8"
)

// SearchMatch identifies a matched span on a 0-based physical row (matching ScrollToRow).
type SearchMatch struct {
	Row      int
	StartCol int
	EndCol   int
}

// Lines returns the physical rows of the screen and scrollback, indexed from top to bottom.
func (t *Terminal) Lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return nil
	}
	return t.term.Lines()
}

// Search finds all matches of query across the terminal's scrollback and active screen.
// Non-regex search is case-insensitive.
func (t *Terminal) Search(query string, useRegex bool) ([]SearchMatch, error) {
	if query == "" {
		return nil, nil
	}
	var re *regexp.Regexp
	var err error
	if useRegex {
		re, err = regexp.Compile(query)
		if err != nil {
			return nil, err
		}
	} else {
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	}
	lines := t.Lines()
	var matches []SearchMatch
	for row, line := range lines {
		locs := re.FindAllStringIndex(line, -1)
		for _, loc := range locs {
			if loc[0] == loc[1] {
				continue
			}
			startCol := utf8.RuneCountInString(line[:loc[0]])
			endCol := startCol + utf8.RuneCountInString(line[loc[0]:loc[1]])
			matches = append(matches, SearchMatch{
				Row:      row,
				StartCol: startCol,
				EndCol:   endCol,
			})
		}
	}
	return matches, nil
}

// SetSearchHighlight updates the highlighted search matches drawn by paint.
func (t *Terminal) SetSearchHighlight(matches []SearchMatch, current int) {
	t.mu.Lock()
	t.searchMatches = slices.Clone(matches)
	t.searchCurrent = current
	t.mu.Unlock()
	t.redraw()
}

// SearchHighlight returns a copy of the active search highlight matches and current index.
func (t *Terminal) SearchHighlight() ([]SearchMatch, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.searchMatches), t.searchCurrent
}
