package suggest

import (
	"sort"
	"strings"
)

type candidate struct {
	name  string
	score int
	dist  int
}

// Commands returns up to three likely command-name suggestions for the provided
// input, ranked by prefix relationship, then whole hyphen-component
// containment, then edit distance. It is intentionally conservative: if we
// aren't reasonably confident, it returns nil.
func Commands(input string, candidates []string) []string {
	in := strings.ToLower(strings.TrimSpace(input))
	if in == "" {
		return nil
	}

	collected := make([]candidate, 0, len(candidates))
	for _, raw := range candidates {
		name := strings.ToLower(strings.TrimSpace(raw))
		if score, d, ok := ScoreNormalizedCandidate(in, name); ok {
			collected = append(collected, candidate{name: name, score: score, dist: d})
		}
	}

	if len(collected) == 0 {
		return nil
	}

	sort.Slice(collected, func(i, j int) bool {
		if collected[i].score != collected[j].score {
			return collected[i].score < collected[j].score
		}
		if collected[i].dist != collected[j].dist {
			return collected[i].dist < collected[j].dist
		}
		return collected[i].name < collected[j].name
	})

	const max = 3
	out := make([]string, 0, max)
	seen := make(map[string]struct{}, max)
	for _, c := range collected {
		if _, ok := seen[c.name]; ok {
			continue
		}
		seen[c.name] = struct{}{}
		out = append(out, c.name)
		if len(out) >= max {
			break
		}
	}
	return out
}

// ScoreNormalizedCandidate classifies an already lowercased, trimmed candidate
// against an already lowercased, trimmed input using the same matching and
// threshold rules as Commands.
func ScoreNormalizedCandidate(in, name string) (score, dist int, ok bool) {
	if in == "" || name == "" || name == in {
		return 0, 0, false
	}

	score = 2
	// Strong matches admit arbitrary distance and still use the exact
	// distance to rank candidates within their category.
	if strings.HasPrefix(name, in) || strings.HasPrefix(in, name) {
		score = 0
	} else if isSubstringMatch(in, name) {
		score = 1
	} else {
		// Insertions and deletions cannot close a length difference larger
		// than the weak-match threshold, including with transpositions.
		lengthDifference := len(in) - len(name)
		if lengthDifference < 0 {
			lengthDifference = -lengthDifference
		}
		if !withinThreshold(in, lengthDifference) {
			return 0, 0, false
		}
	}

	d := editDistance(in, name)
	if score == 2 && !withinThreshold(in, d) {
		return 0, 0, false
	}
	return score, d, true
}

// Flags returns likely flag-name suggestions, including command-specific
// identifier forms such as id/version-id and subscription-id/id.
func Flags(input string, candidates []string) []string {
	suggestions := Commands(input, candidates)
	if len(suggestions) >= 3 {
		return suggestions
	}

	in := strings.ToLower(strings.TrimSpace(input))
	if in == "" {
		return suggestions
	}

	seen := make(map[string]struct{}, len(suggestions))
	for _, suggestion := range suggestions {
		seen[suggestion] = struct{}{}
	}

	suffixMatches := make([]string, 0)
	for _, raw := range candidates {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" || name == in {
			continue
		}
		identifierTypo := strings.HasSuffix(name, "-id") && withinThreshold(in, editDistance(in, "id"))
		if strings.HasSuffix(name, "-"+in) || strings.HasSuffix(in, "-"+name) || identifierTypo {
			if _, ok := seen[name]; !ok {
				suffixMatches = append(suffixMatches, name)
			}
		}
	}
	sort.Strings(suffixMatches)

	for _, match := range suffixMatches {
		suggestions = append(suggestions, match)
		if len(suggestions) == 3 {
			break
		}
	}
	return suggestions
}

// minSubstringMatchLength keeps tiny hyphen components from matching half the
// command tree: a component span needs at least this many characters to count.
const minSubstringMatchLength = 3

func isSubstringMatch(input, name string) bool {
	if min(len(input), len(name)) < minSubstringMatchLength {
		return false
	}
	return strings.Contains("-"+name+"-", "-"+input+"-")
}

func withinThreshold(input string, dist int) bool {
	n := len(input)
	// Edit-distance suggestions never exceed two edits; short command names use
	// a stricter one-edit limit.
	switch {
	case n <= 4:
		return dist <= 1
	case n <= 7:
		return dist <= 2
	default:
		return dist <= 2
	}
}

// editDistance computes the optimal string alignment distance (Levenshtein
// plus adjacent transpositions counted as one edit), so `lsit` sits one edit
// from `list`.
//
// One of the two strings is whatever the caller typed, which the OS caps at
// hundreds of kilobytes rather than at anything command-shaped, so the matrix
// is never materialized: the transposition rule needs the two preceding rows,
// and three rolling rows over the shorter string keep memory proportional to
// the command name being compared. The distance is symmetric, so ordering the
// pair by length does not change the result.
func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return len(b)
	}
	if b == "" {
		return len(a)
	}
	if len(b) > len(a) {
		a, b = b, a
	}

	const maxStackRow = 64
	rowLen := len(b) + 1
	var stackBuf [3 * maxStackRow]int
	var prev2, prev, cur []int
	if rowLen <= maxStackRow {
		prev2 = stackBuf[:rowLen:rowLen]
		prev = stackBuf[rowLen : 2*rowLen : 2*rowLen]
		cur = stackBuf[2*rowLen : 3*rowLen : 3*rowLen]
	} else {
		prev2 = make([]int, rowLen)
		prev = make([]int, rowLen)
		cur = make([]int, rowLen)
	}
	for j := 0; j <= len(b); j++ {
		prev[j] = j
	}

	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			best := min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				best = min(best, prev2[j-2]+1)
			}
			cur[j] = best
		}
		prev2, prev, cur = prev, cur, prev2
	}

	return prev[len(b)]
}

// Distance exposes the suggestion edit-distance metric to API operation lookup.
func Distance(a, b string) int {
	return editDistance(a, b)
}
