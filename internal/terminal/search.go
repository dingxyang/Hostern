package terminal

import (
	"regexp"
	"slices"
	"strings"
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
	return t.SearchWithOptions(query, useRegex, useRegex)
}

// SearchWithOptions finds all matches of query with explicit regex and case-sensitivity flags.
func (t *Terminal) SearchWithOptions(query string, useRegex, caseSensitive bool) ([]SearchMatch, error) {
	if query == "" {
		return nil, nil
	}
	pattern := query
	if !useRegex {
		pattern = regexp.QuoteMeta(query)
	}
	if !caseSensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return nil, nil
	}
	lines := t.term.Lines()
	var matches []SearchMatch
	for row, line := range lines {
		locs := re.FindAllStringIndex(line, -1)
		locs = slices.DeleteFunc(locs, func(loc []int) bool { return loc[0] == loc[1] })
		if len(locs) == 0 {
			continue
		}
		if strings.IndexFunc(line, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
			// Translate sorted regexp byte offsets in a single pass through
			// the matching prefix. Partial graphemes highlight the full cell.
			i, offset, startCol := 0, 0, 0
			t.term.VisitScreenRow(row, func(col, width int, cps []uint32) bool {
				next := offset
				for _, cp := range cps {
					next += utf8.RuneLen(rune(cp))
				}
				for i < len(locs) && locs[i][0] < next {
					if locs[i][0] >= offset {
						startCol = col
					}
					if locs[i][1] > next {
						break
					}
					locs[i][0], locs[i][1] = startCol, col+width
					i++
				}
				offset = next
				return i < len(locs)
			})
			locs = locs[:i]
		}
		for _, loc := range locs {
			matches = append(matches, SearchMatch{
				Row:      row,
				StartCol: loc[0],
				EndCol:   loc[1],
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
