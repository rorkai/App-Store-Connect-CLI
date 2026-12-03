package cloudkit

import (
	"context"
	"fmt"
	"regexp"
	"slices"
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
	// BreakingChanges is non-nil only when the diff target is production.
	BreakingChanges []SchemaBreakingChange `json:"breakingChanges,omitzero"`
}

// SchemaBreakingChange is something the deployed production schema has that
// the candidate schema lacks or defines differently.
type SchemaBreakingChange struct {
	RecordType string `json:"recordType"`
	Field      string `json:"field,omitempty"`
	Kind       string `json:"kind"`
	Detail     string `json:"detail"`
}

// Breaking change kinds.
const (
	BreakingRecordTypeRemoved = "recordTypeRemoved"
	BreakingFieldRemoved      = "fieldRemoved"
	BreakingFieldTypeChanged  = "fieldTypeChanged"
	BreakingIndexRemoved      = "indexRemoved"
)

// DiffSchemas computes a deterministic unified diff and record-type summary
// between two CloudKit .ckdb schema documents.
func DiffSchemas(ctx context.Context, fromLabel, toLabel, fromContent, toContent string) (SchemaDiffResult, error) {
	fromNorm := normalizeSchemaLines(fromContent)
	toNorm := normalizeSchemaLines(toContent)

	addedTypes, removedTypes, changedTypes := diffRecordTypeBlocks(fromNorm, toNorm)
	unified, added, removed, err := unifiedLineDiff(ctx, fromLabel, toLabel, fromNorm, toNorm)
	if err != nil {
		return SchemaDiffResult{}, err
	}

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
	}, nil
}

// BreakingChanges lists what deploying candidate over the deployed production
// schema would remove or redefine. CloudKit rejects a schema that would
// "result in potential data loss with respect to the current production
// schema", and when a field's index options are omitted it "drops the index
// on the field". System fields (prefixed "___") are never removed, so omitting
// one only drops its indexes, and their types can't change.
func BreakingChanges(candidate, deployed string) []SchemaBreakingChange {
	candTypes := parseRecordTypeBlocks(normalizeSchemaLines(candidate))
	depTypes := parseRecordTypeBlocks(normalizeSchemaLines(deployed))
	names := make([]string, 0, len(depTypes))
	for name := range depTypes {
		names = append(names, name)
	}
	sort.Strings(names)

	changes := []SchemaBreakingChange{}
	for _, name := range names {
		candBody, ok := candTypes[name]
		if !ok {
			changes = append(changes, SchemaBreakingChange{RecordType: name, Kind: BreakingRecordTypeRemoved, Detail: "record type missing from candidate schema"})
			continue
		}
		candOrder := parseRecordFields(name, candBody)
		candFields := make(map[string]schemaField, len(candOrder))
		for _, f := range candOrder {
			candFields[f.name] = f
		}
		for _, dep := range parseRecordFields(name, depTypes[name]) {
			cand, ok := candFields[dep.name]
			if !ok {
				if !strings.HasPrefix(dep.name, "___") {
					changes = append(changes, SchemaBreakingChange{RecordType: name, Field: dep.name, Kind: BreakingFieldRemoved, Detail: "field missing from candidate schema"})
					continue
				}
				cand = schemaField{name: dep.name, typ: dep.typ}
			}
			delete(candFields, dep.name)
			if cand.typ != dep.typ && (dep.typ != "NUMBER" || !strings.HasPrefix(cand.typ, "NUMBER PREFERRED AS ")) {
				changes = append(changes, SchemaBreakingChange{RecordType: name, Field: dep.name, Kind: BreakingFieldTypeChanged, Detail: dep.typ + " -> " + cand.typ})
				continue
			}
			for _, opt := range dep.options {
				if !slices.Contains(cand.options, opt) {
					changes = append(changes, SchemaBreakingChange{RecordType: name, Field: dep.name, Kind: BreakingIndexRemoved, Detail: opt})
				}
			}
		}
		for _, cand := range candOrder {
			_, undeployed := candFields[cand.name]
			if typ, ok := systemFieldTypes[cand.name]; ok && undeployed && cand.typ != typ {
				changes = append(changes, SchemaBreakingChange{RecordType: name, Field: cand.name, Kind: BreakingFieldTypeChanged, Detail: typ + " -> " + cand.typ})
			}
		}
	}
	return changes
}

// systemFieldTypes are the implicit types of the fields every record type has.
var systemFieldTypes = map[string]string{
	"___createTime": "TIMESTAMP",
	"___createdBy":  "REFERENCE",
	"___etag":       "STRING",
	"___modTime":    "TIMESTAMP",
	"___modifiedBy": "REFERENCE",
	"___recordID":   "REFERENCE",
}

var listTypeSpacing = regexp.MustCompile(`\s*([<>])\s*`)

type schemaField struct {
	name    string
	typ     string
	options []string
}

// parseRecordFields reads the field definitions of a block produced by
// parseRecordTypeBlocks, skipping GRANT clauses.
func parseRecordFields(name, block string) []schemaField {
	rest := strings.TrimPrefix(block, "RECORD TYPE "+name)
	open := strings.IndexByte(rest, '(')
	if open < 0 {
		return nil
	}
	rest = strings.TrimSuffix(rest[open+1:], ")")

	var fields []schemaField
	inGrant := false
	for _, item := range splitTopLevelCommas(rest) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		// GRANT READ, CREATE, WRITE TO "role" spans several comma-separated items.
		if first, _, _ := strings.Cut(item, " "); inGrant || strings.EqualFold(first, "GRANT") {
			inGrant = !slices.ContainsFunc(strings.Fields(item), func(tok string) bool { return strings.EqualFold(tok, "TO") })
			continue
		}
		var fieldName string
		if item[0] == '"' {
			end := closingQuote(item, 0)
			fieldName, item = strings.Trim(item[:end+1], `"`), item[end+1:]
		} else {
			fieldName, item, _ = strings.Cut(item, " ")
		}
		f := schemaField{name: fieldName}
		var typ []string
		for _, tok := range strings.Fields(item) {
			switch upper := strings.ToUpper(tok); upper {
			case "QUERYABLE", "SORTABLE", "SEARCHABLE":
				f.options = append(f.options, upper)
			default:
				typ = append(typ, upper)
			}
		}
		f.typ = listTypeSpacing.ReplaceAllString(strings.Join(typ, " "), "$1")
		fields = append(fields, f)
	}
	return fields
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			i = closingQuote(s, i)
		case ',':
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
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

var recordTypeHeader = regexp.MustCompile(`^(?i:RECORD\s+TYPE)\s+("(?:[^"\\]|\\.)*"|[^\s(]+)`)

// parseRecordTypeBlocks maps each RECORD TYPE name to its definition with
// whitespace collapsed. Comments (//, --, /* */) are dropped, and parentheses
// inside quoted identifiers do not count toward the block's nesting.
func parseRecordTypeBlocks(lines []string) map[string]string {
	text := strings.Join(lines, "\n")
	blocks := make(map[string]string)
	var body strings.Builder
	name := ""
	inBlock := false
	depth := 0

	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case (c == '/' || c == '-') && i+1 < len(text) && text[i+1] == c:
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				i = len(text)
			} else {
				i += end - 1
			}
			continue
		case c == '/' && i+1 < len(text) && text[i+1] == '*':
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				i = len(text)
			} else {
				i += end + 3
			}
			if inBlock {
				body.WriteByte(' ')
			}
			continue
		case c == '"':
			end := closingQuote(text, i)
			if inBlock {
				body.WriteString(text[i : end+1])
			}
			i = end
			continue
		case !inBlock && (c == 'R' || c == 'r') && (i == 0 || !isIdentByte(text[i-1])):
			if m := recordTypeHeader.FindStringSubmatch(text[i:]); m != nil {
				name = strings.Trim(m[1], `"`)
				inBlock = true
				depth = 0
				body.Reset()
				body.WriteString("RECORD TYPE " + name)
				i += len(m[0]) - 1
				continue
			}
		}
		if !inBlock {
			continue
		}
		body.WriteByte(c)
		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth <= 0 {
				blocks[name] = strings.Join(strings.Fields(body.String()), " ")
				inBlock = false
			}
		}
	}
	if inBlock {
		blocks[name] = strings.Join(strings.Fields(body.String()), " ")
	}
	return blocks
}

func closingQuote(text string, open int) int {
	for i := open + 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return len(text) - 1
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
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

// lineDiffer computes a shortest edit script with Myers' linear-space
// algorithm: O((n+m)·D) time for D differing lines and O(n+m) space.
type lineDiffer struct {
	ctx context.Context
	ops []diffOp
	err error
}

func (d *lineDiffer) emit(kind diffOpKind, lines []string) {
	for _, line := range lines {
		d.ops = append(d.ops, diffOp{kind: kind, line: line})
	}
}

func (d *lineDiffer) diff(a, b []string) {
	if d.err != nil {
		return
	}
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	d.emit(diffEqual, a[:prefix])
	a, b = a[prefix:], b[prefix:]

	suffix := 0
	for suffix < len(a) && suffix < len(b) && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	tail := a[len(a)-suffix:]
	a, b = a[:len(a)-suffix], b[:len(b)-suffix]

	switch {
	case len(a) == 0:
		d.emit(diffInsert, b)
	case len(b) == 0:
		d.emit(diffDelete, a)
	default:
		x, y, ok := d.middleSnake(a, b)
		if d.err != nil {
			return
		}
		if !ok {
			d.emit(diffDelete, a)
			d.emit(diffInsert, b)
		} else {
			d.diff(a[:x], b[:y])
			d.diff(a[x:], b[y:])
		}
	}
	d.emit(diffEqual, tail)
}

// middleSnake finds a point on a shortest edit path between a and b by
// running the forward and reverse Myers searches until they overlap. Callers
// trim the common prefix and suffix first, so the point always splits the
// problem into two smaller ones.
func (d *lineDiffer) middleSnake(a, b []string) (int, int, bool) {
	n, m := len(a), len(b)
	maxD := (n + m + 1) / 2
	offset := maxD
	size := 2*maxD + 2
	v1 := make([]int, size)
	v2 := make([]int, size)
	for i := range v1 {
		v1[i] = -1
		v2[i] = -1
	}
	v1[offset+1] = 0
	v2[offset+1] = 0
	delta := n - m
	front := delta%2 != 0
	k1start, k1end, k2start, k2end := 0, 0, 0, 0

	for step := 0; step < maxD; step++ {
		if step%64 == 0 {
			if err := d.ctx.Err(); err != nil {
				d.err = err
				return 0, 0, false
			}
		}
		for k1 := -step + k1start; k1 <= step-k1end; k1 += 2 {
			k1Offset := offset + k1
			var x1 int
			if k1 == -step || (k1 != step && v1[k1Offset-1] < v1[k1Offset+1]) {
				x1 = v1[k1Offset+1]
			} else {
				x1 = v1[k1Offset-1] + 1
			}
			y1 := x1 - k1
			for x1 < n && y1 < m && a[x1] == b[y1] {
				x1++
				y1++
			}
			v1[k1Offset] = x1
			switch {
			case x1 > n:
				k1end += 2
			case y1 > m:
				k1start += 2
			case front:
				k2Offset := offset + delta - k1
				if k2Offset >= 0 && k2Offset < size && v2[k2Offset] != -1 && x1 >= n-v2[k2Offset] {
					return x1, y1, true
				}
			}
		}
		for k2 := -step + k2start; k2 <= step-k2end; k2 += 2 {
			k2Offset := offset + k2
			var x2 int
			if k2 == -step || (k2 != step && v2[k2Offset-1] < v2[k2Offset+1]) {
				x2 = v2[k2Offset+1]
			} else {
				x2 = v2[k2Offset-1] + 1
			}
			y2 := x2 - k2
			for x2 < n && y2 < m && a[n-x2-1] == b[m-y2-1] {
				x2++
				y2++
			}
			v2[k2Offset] = x2
			switch {
			case x2 > n:
				k2end += 2
			case y2 > m:
				k2start += 2
			case !front:
				k1Offset := offset + delta - k2
				if k1Offset >= 0 && k1Offset < size && v1[k1Offset] != -1 {
					x1 := v1[k1Offset]
					y1 := offset + x1 - k1Offset
					if x1 >= n-x2 {
						return x1, y1, true
					}
				}
			}
		}
	}
	return 0, 0, false
}

func unifiedLineDiff(ctx context.Context, fromLabel, toLabel string, a, b []string) (string, int, int, error) {
	d := &lineDiffer{ctx: ctx, ops: make([]diffOp, 0, max(len(a), len(b)))}
	d.diff(a, b)
	if d.err != nil {
		return "", 0, 0, fmt.Errorf("schema diff: %w", d.err)
	}
	ops := d.ops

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
		return "", 0, 0, nil
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", fromLabel, toLabel)
	pos, aLine, bLine := 0, 1, 1
	for _, h := range collectDiffHunks(ops, 3) {
		for ; pos < h.start; pos++ {
			aLine, bLine = advanceDiffLines(ops[pos].kind, aLine, bLine)
		}
		aStart, bStart := aLine, bLine
		for ; pos < h.end; pos++ {
			aLine, bLine = advanceDiffLines(ops[pos].kind, aLine, bLine)
		}
		aCount, bCount := aLine-aStart, bLine-bStart
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", hunkStart(aStart, aCount), aCount, hunkStart(bStart, bCount), bCount)
		for k := h.start; k < h.end; k++ {
			sb.WriteByte(byte(ops[k].kind))
			sb.WriteString(ops[k].line)
			sb.WriteByte('\n')
		}
	}

	return sb.String(), added, removed, nil
}

func advanceDiffLines(kind diffOpKind, aLine, bLine int) (int, int) {
	switch kind {
	case diffEqual:
		return aLine + 1, bLine + 1
	case diffDelete:
		return aLine + 1, bLine
	default:
		return aLine, bLine + 1
	}
}

// hunkStart follows diff -u: an empty range names the line before it.
func hunkStart(start, count int) int {
	if count == 0 {
		return start - 1
	}
	return start
}
