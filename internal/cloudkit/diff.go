package cloudkit

import (
	"fmt"
	"sort"
	"strings"
)

// MaxSchemaFileBytes caps local .ckdb schema files read by schema commands.
const MaxSchemaFileBytes int64 = 10 << 20

// SchemaDiffResult holds deterministic diff results between two .ckdb schemas.
type SchemaDiffResult struct {
	Container          string   `json:"container,omitempty"`
	From               string   `json:"from"`
	To                 string   `json:"to"`
	HasChanges         bool     `json:"hasChanges"`
	AddedLines         int      `json:"addedLines"`
	RemovedLines       int      `json:"removedLines"`
	RecordTypesAdded   []string `json:"recordTypesAdded,omitempty"`
	RecordTypesRemoved []string `json:"recordTypesRemoved,omitempty"`
	RecordTypesChanged []string `json:"recordTypesChanged,omitempty"`
	UnifiedDiff        string   `json:"unifiedDiff"`
}

// DiffSchemas computes a deterministic unified diff and record-type summary
// between two CloudKit .ckdb schema documents.
func DiffSchemas(fromLabel, toLabel, fromContent, toContent string) SchemaDiffResult {
	fromNorm := normalizeSchemaLines(fromContent)
	toNorm := normalizeSchemaLines(toContent)

	addedTypes, removedTypes, changedTypes := diffRecordTypeBlocks(fromNorm, toNorm)
	unified, added, removed := unifiedLineDiff(fromLabel, toLabel, fromNorm, toNorm)

	return SchemaDiffResult{
		From:               fromLabel,
		To:                 toLabel,
		HasChanges:         added > 0 || removed > 0,
		AddedLines:         added,
		RemovedLines:       removed,
		RecordTypesAdded:   addedTypes,
		RecordTypesRemoved: removedTypes,
		RecordTypesChanged: changedTypes,
		UnifiedDiff:        unified,
	}
}

func normalizeSchemaLines(content string) []string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.TrimRight(normalized, "\n")
	if normalized == "" {
		return nil
	}
	return strings.Split(normalized, "\n")
}

func diffRecordTypeBlocks(fromLines, toLines []string) (added, removed, changed []string) {
	fromBlocks := parseRecordTypeBlocks(fromLines)
	toBlocks := parseRecordTypeBlocks(toLines)

	for name := range toBlocks {
		if _, ok := fromBlocks[name]; !ok {
			added = append(added, name)
		}
	}
	for name, fromBody := range fromBlocks {
		toBody, ok := toBlocks[name]
		if !ok {
			removed = append(removed, name)
			continue
		}
		if fromBody != toBody {
			changed = append(changed, name)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	return added, removed, changed
}

func parseRecordTypeBlocks(lines []string) map[string]string {
	blocks := make(map[string]string)
	var currentName string
	var currentBody []string
	depth := 0

	flush := func() {
		if currentName != "" {
			blocks[currentName] = strings.Join(currentBody, "\n")
		}
		currentName = ""
		currentBody = nil
		depth = 0
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if currentName == "" {
			if strings.HasPrefix(trimmed, "RECORD TYPE ") {
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "RECORD TYPE "))
				name := strings.FieldsFunc(rest, func(r rune) bool {
					return r == ' ' || r == '\t' || r == '('
				})
				if len(name) > 0 && name[0] != "" {
					currentName = name[0]
					currentBody = []string{trimmed}
					depth = strings.Count(line, "(") - strings.Count(line, ")")
					if depth <= 0 && strings.Contains(line, ")") {
						flush()
					}
				}
			}
			continue
		}
		currentBody = append(currentBody, trimmed)
		depth += strings.Count(line, "(") - strings.Count(line, ")")
		if depth <= 0 {
			flush()
		}
	}
	flush()
	return blocks
}

type diffOpKind byte

const (
	diffEqual  diffOpKind = ' '
	diffDelete diffOpKind = '-'
	diffInsert diffOpKind = '+'
)

type diffOp struct {
	kind diffOpKind
	line string
}

type diffHunk struct {
	start int
	end   int
}

func collectDiffHunks(ops []diffOp, contextLines int) []diffHunk {
	var hunks []diffHunk
	for idx, op := range ops {
		if op.kind == diffEqual {
			continue
		}
		s := max(0, idx-contextLines)
		e := min(len(ops), idx+contextLines+1)
		if len(hunks) > 0 && s <= hunks[len(hunks)-1].end {
			hunks[len(hunks)-1].end = e
		} else {
			hunks = append(hunks, diffHunk{start: s, end: e})
		}
	}
	return hunks
}

func lcsRow(a, b []string) []int {
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for _, lineA := range a {
		curr[0] = 0
		for j, lineB := range b {
			if lineA == lineB {
				curr[j+1] = prev[j] + 1
			} else if prev[j+1] >= curr[j] {
				curr[j+1] = prev[j+1]
			} else {
				curr[j+1] = curr[j]
			}
		}
		prev, curr = curr, prev
	}
	return prev
}

func lcsRowRev(a, b []string) []int {
	n := len(b)
	prev := make([]int, n+1)
	curr := make([]int, n+1)
	for i := len(a) - 1; i >= 0; i-- {
		lineA := a[i]
		curr[0] = 0
		for j := 0; j < n; j++ {
			if lineA == b[n-1-j] {
				curr[j+1] = prev[j] + 1
			} else if prev[j+1] >= curr[j] {
				curr[j+1] = prev[j+1]
			} else {
				curr[j+1] = curr[j]
			}
		}
		prev, curr = curr, prev
	}
	return prev
}

func splitLCS(a, b []string) (int, int) {
	mid := len(a) / 2
	l1 := lcsRow(a[:mid], b)
	l2 := lcsRowRev(a[mid:], b)
	n := len(b)
	bestK := 0
	bestScore := -1
	for k := 0; k <= n; k++ {
		if score := l1[k] + l2[n-k]; score > bestScore {
			bestScore = score
			bestK = k
		}
	}
	return mid, bestK
}

func hirschbergOps(a, b []string, out *[]diffOp) {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		*out = append(*out, diffOp{kind: diffEqual, line: a[prefix]})
		prefix++
	}
	a = a[prefix:]
	b = b[prefix:]

	suffix := 0
	for suffix < len(a) && suffix < len(b) && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	tail := a[len(a)-suffix:]
	a = a[:len(a)-suffix]
	b = b[:len(b)-suffix]

	switch {
	case len(a) == 0:
		for _, line := range b {
			*out = append(*out, diffOp{kind: diffInsert, line: line})
		}
	case len(b) == 0:
		for _, line := range a {
			*out = append(*out, diffOp{kind: diffDelete, line: line})
		}
	case len(a) == 1:
		match := -1
		for j, line := range b {
			if line == a[0] {
				match = j
				break
			}
		}
		if match >= 0 {
			for _, line := range b[:match] {
				*out = append(*out, diffOp{kind: diffInsert, line: line})
			}
			*out = append(*out, diffOp{kind: diffEqual, line: a[0]})
			for _, line := range b[match+1:] {
				*out = append(*out, diffOp{kind: diffInsert, line: line})
			}
		} else {
			*out = append(*out, diffOp{kind: diffDelete, line: a[0]})
			for _, line := range b {
				*out = append(*out, diffOp{kind: diffInsert, line: line})
			}
		}
	case len(b) == 1:
		match := -1
		for i, line := range a {
			if line == b[0] {
				match = i
				break
			}
		}
		if match >= 0 {
			for _, line := range a[:match] {
				*out = append(*out, diffOp{kind: diffDelete, line: line})
			}
			*out = append(*out, diffOp{kind: diffEqual, line: b[0]})
			for _, line := range a[match+1:] {
				*out = append(*out, diffOp{kind: diffDelete, line: line})
			}
		} else {
			for _, line := range a {
				*out = append(*out, diffOp{kind: diffDelete, line: line})
			}
			*out = append(*out, diffOp{kind: diffInsert, line: b[0]})
		}
	default:
		mid, k := splitLCS(a, b)
		hirschbergOps(a[:mid], b[:k], out)
		hirschbergOps(a[mid:], b[k:], out)
	}

	for _, line := range tail {
		*out = append(*out, diffOp{kind: diffEqual, line: line})
	}
}

func unifiedLineDiff(fromLabel, toLabel string, a, b []string) (string, int, int) {
	ops := make([]diffOp, 0, max(len(a), len(b)))
	hirschbergOps(a, b, &ops)

	added, removed := 0, 0
	for _, op := range ops {
		switch op.kind {
		case diffInsert:
			added++
		case diffDelete:
			removed++
		}
	}
	if added == 0 && removed == 0 {
		return "", 0, 0
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", fromLabel, toLabel)
	for _, h := range collectDiffHunks(ops, 3) {
		aStart, bStart := 1, 1
		for k := 0; k < h.start; k++ {
			switch ops[k].kind {
			case diffEqual:
				aStart++
				bStart++
			case diffDelete:
				aStart++
			case diffInsert:
				bStart++
			}
		}
		aCount, bCount := 0, 0
		for k := h.start; k < h.end; k++ {
			switch ops[k].kind {
			case diffEqual:
				aCount++
				bCount++
			case diffDelete:
				aCount++
			case diffInsert:
				bCount++
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", aStart, aCount, bStart, bCount)
		for k := h.start; k < h.end; k++ {
			sb.WriteByte(byte(ops[k].kind))
			sb.WriteString(ops[k].line)
			sb.WriteByte('\n')
		}
	}

	return sb.String(), added, removed
}
