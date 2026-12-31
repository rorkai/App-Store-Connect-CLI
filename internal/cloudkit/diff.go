package cloudkit

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// Schema change kinds.
const (
	ChangeRecordTypeAdded    = "recordTypeAdded"
	ChangeRecordTypeRemoved  = "recordTypeRemoved"
	ChangeFieldAdded         = "fieldAdded"
	ChangeFieldRemoved       = "fieldRemoved"
	ChangeFieldTypeChanged   = "fieldTypeChanged"
	ChangeIndexAdded         = "indexAdded"
	ChangeIndexRemoved       = "indexRemoved"
	ChangePermissionsChanged = "permissionsChanged"
	ChangeRoleAdded          = "roleAdded"
	ChangeRoleRemoved        = "roleRemoved"
	// ChangeUnknown is an operation in Apple's deploy diff that asc cannot
	// read. It is breaking, so schema deploy refuses it.
	ChangeUnknown = "unknown"
)

// Change severities.
const (
	SeverityBreaking    = "breaking"
	SeverityNonBreaking = "nonBreaking"
)

// DiffSchemas lists what applying the from schema to the to schema would
// change. Both are compared in a canonical form: comments and layout are
// dropped, record types, fields, indexes and grants are sorted, and the
// system fields every record type has are filled in with their implicit
// types, so a file and Apple's export of the same schema are equal. Changes
// are breaking only when toIsProduction: CloudKit rejects a schema that would
// "result in potential data loss with respect to the current production
// schema", and omitting a field's index options "drops the index on the
// field".
func DiffSchemas(ctx context.Context, fromLabel, toLabel, fromContent, toContent string, toIsProduction bool) (asc.CloudKitSchemaDiffResult, error) {
	from, to := parseSchema(fromContent), parseSchema(toContent)
	unified, added, removed, err := unifiedLineDiff(ctx, toLabel, fromLabel, to.canonicalLines(), from.canonicalLines())
	if err != nil {
		return asc.CloudKitSchemaDiffResult{}, err
	}
	result := asc.CloudKitSchemaDiffResult{
		From:         fromLabel,
		To:           toLabel,
		AddedLines:   added,
		RemovedLines: removed,
		UnifiedDiff:  unified,
		Changes:      compareSchemas(from, to, toIsProduction),
	}
	result.HasChanges = len(result.Changes) > 0
	if toIsProduction {
		result.BreakingChanges = []asc.CloudKitSchemaChange{}
	}
	changed := map[string]bool{}
	for _, c := range result.Changes {
		switch {
		case c.Kind == ChangeRecordTypeAdded:
			result.RecordTypesAdded = append(result.RecordTypesAdded, c.RecordType)
		case c.Kind == ChangeRecordTypeRemoved:
			result.RecordTypesRemoved = append(result.RecordTypesRemoved, c.RecordType)
		case c.RecordType != "" && !changed[c.RecordType]:
			changed[c.RecordType] = true
			result.RecordTypesChanged = append(result.RecordTypesChanged, c.RecordType)
		}
		if c.Severity == SeverityBreaking {
			result.BreakingChanges = append(result.BreakingChanges, c)
		}
	}
	result.Summary = summarize(result, toIsProduction)
	result.Warnings = LintSchema(fromContent)
	return result, nil
}

// BreakingChanges lists what deploying candidate over the deployed production
// schema would remove or redefine.
func BreakingChanges(candidate, deployed string) []asc.CloudKitSchemaChange {
	changes := []asc.CloudKitSchemaChange{}
	for _, c := range compareSchemas(parseSchema(candidate), parseSchema(deployed), true) {
		if c.Severity == SeverityBreaking {
			changes = append(changes, c)
		}
	}
	return changes
}

// Removals returns the changes that drop or redefine something the target
// schema has: removed record types, fields, indexes and roles, and changed
// field types.
func Removals(changes []asc.CloudKitSchemaChange) []asc.CloudKitSchemaChange {
	removed := []asc.CloudKitSchemaChange{}
	for _, c := range changes {
		switch c.Kind {
		case ChangeRecordTypeRemoved, ChangeFieldRemoved, ChangeIndexRemoved, ChangeRoleRemoved, ChangeFieldTypeChanged:
			removed = append(removed, c)
		}
	}
	return removed
}

type schemaModel struct {
	recordTypes map[string]map[string]schemaField
	grants      map[string]map[string]string
	roles       []string
}

// parseSchema reads the record types, their fields and grants, and the roles
// of a .ckdb document, filling in omitted system fields.
func parseSchema(content string) schemaModel {
	content = stripSchemaComments(content)
	m := schemaModel{recordTypes: map[string]map[string]schemaField{}, grants: map[string]map[string]string{}}
	for name, block := range parseRecordTypeBlocks(normalizeSchemaLines(content)) {
		fieldList, grants := parseRecordFields(name, block)
		fields := make(map[string]schemaField, len(fieldList)+len(systemFieldTypes))
		for field, typ := range systemFieldTypes {
			fields[field] = schemaField{name: field, typ: typ}
		}
		for _, f := range fieldList {
			fields[f.name] = f
		}
		m.recordTypes[name] = fields
		m.grants[name] = grants
	}
	for _, match := range createRole.FindAllStringSubmatch(content, -1) {
		m.roles = append(m.roles, strings.Trim(match[1], `"`))
	}
	sort.Strings(m.roles)
	m.roles = slices.Compact(m.roles)
	return m
}

var createRole = &lazyregexp.Regexp{Expr: `(?im)^[ \t]*CREATE[ \t]+ROLE[ \t]+("[^"]+"|[^\s;]+)[ \t]*;`}

// canonicalLines renders m with one field or grant per line in sorted order.
func (m schemaModel) canonicalLines() []string {
	if len(m.recordTypes) == 0 && len(m.roles) == 0 {
		return nil
	}
	lines := []string{"DEFINE SCHEMA"}
	for _, role := range m.roles {
		lines = append(lines, "", "    CREATE ROLE "+quoteIdent(role)+";")
	}
	for _, name := range sortedKeys(m.recordTypes) {
		lines = append(lines, "", "    RECORD TYPE "+quoteIdent(name)+" (")
		var items []string
		for _, field := range sortedKeys(m.recordTypes[name]) {
			f := m.recordTypes[name][field]
			items = append(items, strings.Join(append([]string{quoteIdent(f.name), f.typ}, f.options...), " "))
		}
		for _, role := range sortedKeys(m.grants[name]) {
			items = append(items, "GRANT "+m.grants[name][role]+" TO "+quoteIdent(role))
		}
		for i, item := range items {
			if i < len(items)-1 {
				item += ","
			}
			lines = append(lines, "        "+item)
		}
		lines = append(lines, "    );")
	}
	return lines
}

func quoteIdent(name string) string {
	if name == "" || strings.HasPrefix(name, "_") || strings.ContainsFunc(name, func(r rune) bool { return r > 127 || !isIdentByte(byte(r)) }) {
		return `"` + name + `"`
	}
	return name
}

// compareSchemas lists what applying from to to would change, sorted by
// record type, field and kind.
func compareSchemas(from, to schemaModel, toIsProduction bool) []asc.CloudKitSchemaChange {
	changes := []asc.CloudKitSchemaChange{}
	add := func(recordType, field, kind, detail string, breaking bool) {
		severity := SeverityNonBreaking
		if breaking && toIsProduction {
			severity = SeverityBreaking
		}
		changes = append(changes, asc.CloudKitSchemaChange{RecordType: recordType, Field: field, Kind: kind, Severity: severity, Detail: detail})
	}
	for _, role := range from.roles {
		if !slices.Contains(to.roles, role) {
			add("", "", ChangeRoleAdded, role, false)
		}
	}
	for _, role := range to.roles {
		if !slices.Contains(from.roles, role) {
			add("", "", ChangeRoleRemoved, role, false)
		}
	}
	names := sortedKeys(from.recordTypes)
	for _, name := range sortedKeys(to.recordTypes) {
		if _, ok := from.recordTypes[name]; !ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		fromFields, inFrom := from.recordTypes[name]
		toFields, inTo := to.recordTypes[name]
		switch {
		case !inTo:
			add(name, "", ChangeRecordTypeAdded, "record type only in the source schema", false)
			continue
		case !inFrom:
			add(name, "", ChangeRecordTypeRemoved, "record type only in the target schema", true)
			continue
		}
		fieldNames := sortedKeys(fromFields)
		for _, field := range sortedKeys(toFields) {
			if _, ok := fromFields[field]; !ok {
				fieldNames = append(fieldNames, field)
			}
		}
		sort.Strings(fieldNames)
		for _, field := range fieldNames {
			cand, inFrom := fromFields[field]
			dep, inTo := toFields[field]
			switch {
			case !inTo:
				add(name, field, ChangeFieldAdded, cand.typ, false)
				continue
			case !inFrom:
				add(name, field, ChangeFieldRemoved, "field only in the target schema", true)
				continue
			}
			if cand.typ != dep.typ {
				breaking := dep.typ != "NUMBER" || !strings.HasPrefix(cand.typ, "NUMBER PREFERRED AS ")
				add(name, field, ChangeFieldTypeChanged, dep.typ+" -> "+cand.typ, breaking)
				if breaking {
					continue
				}
			}
			for _, opt := range dep.options {
				if !slices.Contains(cand.options, opt) {
					add(name, field, ChangeIndexRemoved, opt, true)
				}
			}
			for _, opt := range cand.options {
				if !slices.Contains(dep.options, opt) {
					add(name, field, ChangeIndexAdded, opt, false)
				}
			}
		}
		roles := sortedKeys(from.grants[name])
		for _, role := range sortedKeys(to.grants[name]) {
			if _, ok := from.grants[name][role]; !ok {
				roles = append(roles, role)
			}
		}
		sort.Strings(roles)
		for _, role := range roles {
			before, after := to.grants[name][role], from.grants[name][role]
			if before != after {
				add(name, "", ChangePermissionsChanged, fmt.Sprintf("%s: %s -> %s", role, grantText(before), grantText(after)), false)
			}
		}
	}
	return changes
}

func grantText(privileges string) string {
	if privileges == "" {
		return "none"
	}
	return privileges
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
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

var listTypeSpacing = &lazyregexp.Regexp{Expr: `\s*([<>])\s*`}

type schemaField struct {
	name    string
	typ     string
	options []string
}

var privilegeOrder = []string{"READ", "CREATE", "WRITE"}

// parseRecordFields reads the field definitions of a block produced by
// parseRecordTypeBlocks, with sorted index options, and its grants as a map
// from role to its privileges in READ, CREATE, WRITE order.
func parseRecordFields(name, block string) ([]schemaField, map[string]string) {
	grants := map[string]string{}
	rest := strings.TrimPrefix(block, "RECORD TYPE "+name)
	open := strings.IndexByte(rest, '(')
	if open < 0 {
		return nil, grants
	}
	rest = strings.TrimSuffix(rest[open+1:], ")")

	var fields []schemaField
	privileges := map[string]map[string]bool{}
	var pending []string
	for _, item := range splitTopLevelCommas(rest) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		// GRANT READ, CREATE, WRITE TO "role" spans several comma-separated items.
		if first, _, _ := strings.Cut(item, " "); pending != nil || strings.EqualFold(first, "GRANT") {
			tokens := strings.Fields(item)
			to := slices.IndexFunc(tokens, func(tok string) bool { return strings.EqualFold(tok, "TO") })
			if to < 0 {
				pending = append(pending, tokens...)
				continue
			}
			pending = append(pending, tokens[:to]...)
			role := strings.Trim(strings.Join(tokens[to+1:], " "), `"`)
			if privileges[role] == nil {
				privileges[role] = map[string]bool{}
			}
			for _, tok := range pending {
				if upper := strings.ToUpper(tok); upper != "GRANT" {
					privileges[role][upper] = true
				}
			}
			pending = nil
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
		sort.Strings(f.options)
		f.options = slices.Compact(f.options)
		f.typ = listTypeSpacing.ReplaceAllString(strings.Join(typ, " "), "$1")
		fields = append(fields, f)
	}
	for role, set := range privileges {
		var list []string
		for _, p := range privilegeOrder {
			if set[p] {
				list = append(list, p)
				delete(set, p)
			}
		}
		list = append(list, sortedKeys(set)...)
		grants[role] = strings.Join(list, ", ")
	}
	return fields, grants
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

var recordTypeHeader = &lazyregexp.Regexp{Expr: `^(?i:RECORD\s+TYPE)\s+("(?:[^"\\]|\\.)*"|[^\s(]+)`}

// parseRecordTypeBlocks maps each RECORD TYPE name to its definition with
// whitespace collapsed. Comments must be stripped; parentheses inside quoted
// identifiers do not count toward the block's nesting.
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

// stripSchemaComments drops the //, -- and /* */ comments of a .ckdb document,
// leaving quoted identifiers as they are.
func stripSchemaComments(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '"':
			end := closingQuote(text, i)
			out.WriteString(text[i : end+1])
			i = end
		case (c == '/' || c == '-') && i+1 < len(text) && text[i+1] == c:
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				return out.String()
			}
			i += end - 1
		case c == '/' && i+1 < len(text) && text[i+1] == '*':
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return out.String()
			}
			i += end + 3
			out.WriteByte(' ')
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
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
