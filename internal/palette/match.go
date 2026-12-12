package palette

import "strings"

func Match(query, target string) (int, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 1, true
	}
	t := strings.ToLower(target)
	if t == q {
		return 1000, true
	}
	if strings.HasPrefix(t, q) {
		return 800 - len(t), true
	}
	if idx := strings.Index(t, q); idx >= 0 {
		return 500 - idx*2 - len(t)/4, true
	}
	// Subsequence fuzzy match.
	qRunes := []rune(q)
	tRunes := []rune(t)
	qi := 0
	score := 0
	consecutive := 0
	for ti := 0; ti < len(tRunes) && qi < len(qRunes); ti++ {
		if tRunes[ti] == qRunes[qi] {
			qi++
			consecutive++
			score += 10 + consecutive*5
			if ti == 0 || tRunes[ti-1] == ' ' || tRunes[ti-1] == '/' || tRunes[ti-1] == '-' || tRunes[ti-1] == '_' {
				score += 15
			}
		} else {
			consecutive = 0
		}
	}
	if qi < len(qRunes) {
		return 0, false
	}
	return score, true
}
