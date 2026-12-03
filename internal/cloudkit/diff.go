package cloudkit

import (
	"fmt"
	"sort"
	"strings"
)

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

func unifiedLineDiff(fromLabel, toLabel string, a, b []string) (string, int, int) {
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var ops []diffOp
	i, j := 0, 0
	added, removed := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			ops = append(ops, diffOp{kind: diffEqual, line: a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, diffOp{kind: diffDelete, line: a[i]})
			removed++
			i++
		} else {
			ops = append(ops, diffOp{kind: diffInsert, line: b[j]})
			added++
			j++
		}
	}
	for i < m {
		ops = append(ops, diffOp{kind: diffDelete, line: a[i]})
		removed++
		i++
	}
	for j < n {
		ops = append(ops, diffOp{kind: diffInsert, line: b[j]})
		added++
		j++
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
