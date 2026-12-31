package snitch

import (
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	yamlCredentialScalar      = lazyMustCompile(`(?i)^([ \t]*(?:-[ \t]+)?` + yamlMappingKeyProperties + `(?:["']?` + yamlCredentialName + `["']?)[ \t]*:[ \t]*)(?:(?:[!&][^\s#]+)[ \t]*)*[|>](?:[+-]?[1-9]?|[1-9][+-]?)[ \t]*(?:#[^\r\n]*)?$`)
	yamlCredentialMapping     = lazyMustCompile(`(?i)^([ \t]*(?:-[ \t]+)?` + yamlMappingKeyProperties + `(?:["']?` + yamlCredentialName + `["']?)[ \t]*:)[ \t]*(?:(?:[!&][^\s#]+)[ \t]*)*(?:#[^\r\n]*)?$`)
	yamlCredentialPlainScalar = lazyMustCompile(`(?i)^([ \t]*(?:-[ \t]+)?` + yamlMappingKeyProperties + `(?:["']?` + yamlCredentialName + `["']?)[ \t]*:[ \t]*)[^"'[\{\s\r\n][^\r\n]*$`)
	yamlCredentialFlowStart   = lazyMustCompile(`(?im)^([ \t]*(?:-[ \t]+)?` + yamlMappingKeyProperties + `(?:["']?` + yamlCredentialName + `["']?)[ \t]*:[ \t]*)([\[{])`)
	yamlExplicitCredentialKey = lazyMustCompile(`(?i)^[ \t]*(?:-[ \t]+)?\?[ \t]+` + yamlMappingKeyProperties + `(?:["']?` + yamlCredentialName + `["']?)[ \t]*(?:#[^\r\n]*)?$`)
	yamlBlockScalarIndicator  = lazyMustCompile(`^[|>](?:[+-]?[1-9]?|[1-9][+-]?)$`)
	yamlCredentialAlias       = lazyMustCompile(`(?im)(?:^[ \t]*(?:-[ \t]+)?|[{,][ \t]*)` + yamlMappingKeyProperties + `(?:["']?` + yamlCredentialName + `["']?)[ \t]*:(?:[ \t]*(?:#[^\r\n]*)?\r?\n)*[ \t]*\*([a-z0-9_-]+)`)
	yamlDocumentBoundary      = lazyMustCompile(`^(?:---|\.\.\.)(?:[ \t]|$)`)
	yamlValueAlias            = lazyMustCompile(`\*([a-zA-Z0-9_-]+)\b`)
	yamlAnchor                = lazyMustCompile(`&([a-zA-Z0-9_-]+)\b`)
	yamlSensitiveNameAnchor   = lazyMustCompile(`(?im)&([a-zA-Z0-9_-]+)[ \t]+(?:(?:` + yamlNodeTag + `)[ \t]+)*(?:["']?` + yamlCredentialName + `["']?)[ \t]*(?:#[^\r\n]*)?$`)
	yamlAliasMappingKey       = lazyMustCompile(`(?i)^([ \t]*(?:-[ \t]+)?)(\*([a-zA-Z0-9_-]+))([ \t]*:)`)
	yamlExplicitAliasKey      = lazyMustCompile(`(?i)^([ \t]*(?:-[ \t]+)?\?[ \t]+)(\*([a-zA-Z0-9_-]+))([ \t]*(?:#[^\r\n]*)?)$`)
	yamlCredentialNamePattern = lazyMustCompile(`(?i)^(?:` + yamlCredentialName + `)$`)
	jsonQuotedScalarLine      = lazyMustCompile(`^"(?:\\.|[^"\\])*"[ \t]*,?[ \t]*$`)
)

// yamlFlowProperty is one key: value pair of a YAML flow mapping. value spans
// flow[start:end] without surrounding whitespace.
type yamlFlowProperty struct {
	key        string
	value      string
	start, end int
}

// eachYAMLFlowProperty visits the properties of a {key: value} flow mapping
// until visit returns false. It reports false for a malformed mapping.
func eachYAMLFlowProperty(flow string, visit func(yamlFlowProperty) bool) bool {
	for cursor := 1; cursor < len(flow)-1; {
		cursor = skipYAMLFlowSpaceAndComments(flow, cursor, len(flow)-1)
		if cursor >= len(flow)-1 {
			break
		}
		colon := findKubernetesFlowColon(flow, cursor)
		if colon < 0 {
			return false
		}
		valueStart := colon + 1
		for valueStart < len(flow)-1 && isYAMLFlowSpace(flow[valueStart]) {
			valueStart++
		}
		valueEnd := findKubernetesFlowValueEnd(flow, valueStart)
		if valueEnd < valueStart {
			return false
		}
		trimmedEnd := valueEnd
		for trimmedEnd > valueStart && isYAMLFlowSpace(flow[trimmedEnd-1]) {
			trimmedEnd--
		}
		if !visit(yamlFlowProperty{key: decodeYAMLMappingKey(flow[cursor:colon]), value: flow[valueStart:trimmedEnd], start: valueStart, end: trimmedEnd}) {
			return true
		}
		cursor = valueEnd
	}
	return true
}

func parseYAMLFlowMapping(flow string) ([]yamlFlowProperty, bool) {
	var properties []yamlFlowProperty
	ok := eachYAMLFlowProperty(flow, func(property yamlFlowProperty) bool {
		properties = append(properties, property)
		return true
	})
	return properties, ok
}

func isYAMLFlowSpace(character byte) bool {
	return character == ' ' || character == '\t' || character == '\r' || character == '\n'
}

// resolveYAMLAlias returns the scalar an *alias names, or scalar itself.
func resolveYAMLAlias(scalar string, scalarAnchors map[string]string) string {
	if alias, ok := strings.CutPrefix(scalar, "*"); ok {
		return scalarAnchors[alias]
	}
	return scalar
}

// redactYAMLScalarContinuations clears the continuation lines of the scalar
// at content[valueStart:], a multi-line plain scalar indented beyond indent or
// a quoted scalar that does not close on its first line.
func redactYAMLScalarContinuations(lines []string, line, indent int, content string, valueStart int) bool {
	value, _ := trimYAMLNodeProperties(content[valueStart:])
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "[") || strings.HasPrefix(value, "{") {
		return false
	}

	quote := byte(0)
	if value[0] == '\'' || value[0] == '"' {
		quote = value[0]
		if yamlQuotedScalarCloses(value[1:], quote) {
			return false
		}
	}

	changed := false
	for nextLine := line + 1; nextLine < len(lines); nextLine++ {
		nextContent, _ := splitLineEnding(lines[nextLine])
		trimmed := strings.TrimSpace(nextContent)
		if quote == 0 && trimmed != "" && leadingIndent(nextContent) <= indent {
			break
		}
		if quote != 0 && yamlQuotedScalarCloses(nextContent, quote) {
			lines[nextLine] = ""
			return true
		}
		if trimmed != "" {
			lines[nextLine] = ""
			changed = true
		}
	}
	return changed
}

func yamlQuotedScalarCloses(value string, quote byte) bool {
	for index := 0; index < len(value); index++ {
		var nextQuote byte
		index, nextQuote = stepYAMLQuotedScalar(value, index, quote)
		if nextQuote == 0 {
			return true
		}
	}
	return false
}

func parseYAMLMappingLine(content string) (string, int, bool) {
	cursor := leadingIndent(content)
	if cursor >= len(content) || content[cursor] == '#' {
		return "", 0, false
	}
	if next, isDash := skipYAMLSequenceIndicator(content, cursor); isDash {
		if next < 0 {
			return "", 0, false
		}
		cursor = next
	}
	keyStart := cursor
	var quote byte
	for cursor < len(content) {
		switch content[cursor] {
		case '\'', '"':
			switch quote {
			case 0:
				quote = content[cursor]
			case content[cursor]:
				quote = 0
			}
		case ':':
			if quote == 0 {
				key := decodeYAMLMappingKey(content[keyStart:cursor])
				if key == "" {
					return "", 0, false
				}
				return key, skipHorizontalSpace(content, cursor+1), true
			}
		}
		cursor++
	}
	return "", 0, false
}

func kubernetesYAMLScalar(value string) string {
	value = strings.TrimSpace(value)
	if comment := strings.Index(value, " #"); comment >= 0 {
		value = strings.TrimSpace(value[:comment])
	}
	value, _ = trimYAMLNodeProperties(value)
	return decodeYAMLScalar(value)
}

func decodeYAMLScalar(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < 2 || value[0] != value[len(value)-1] {
		return strings.Trim(value, "\"'")
	}
	switch value[0] {
	case '"':
		if decoded, err := strconv.Unquote(value); err == nil {
			return decoded
		}
	case '\'':
		return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
	}
	return strings.Trim(value, "\"'")
}

func decodeYAMLMappingKey(value string) string {
	value, _ = trimYAMLNodeProperties(value)
	return decodeYAMLScalar(value)
}

func yamlMappingScalar(lines []string, line int, content string, valueStart int) string {
	if scalar, ok := decodeYAMLBlockScalarValue(lines, line, content, valueStart); ok {
		return strings.TrimSpace(scalar)
	}
	return kubernetesYAMLScalar(content[valueStart:])
}

func isYAMLBlockScalarHeader(raw string) bool {
	header, _ := trimYAMLNodeProperties(raw)
	header = strings.TrimSpace(header)
	if comment := strings.Index(header, " #"); comment >= 0 {
		header = strings.TrimSpace(header[:comment])
	}
	return yamlBlockScalarIndicator.MatchString(header)
}

func unmarshalSingleYAMLMapping(fragment string) (*yaml.Node, bool) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(fragment), &document); err != nil || len(document.Content) != 1 {
		return nil, false
	}
	mapping := document.Content[0]
	if mapping.Kind != yaml.MappingNode || len(mapping.Content) < 2 {
		return nil, false
	}
	return mapping, true
}

func decodeYAMLBlockScalarValue(lines []string, line int, content string, valueStart int) (string, bool) {
	if !isYAMLBlockScalarHeader(content[valueStart:]) {
		return "", false
	}

	keyIndent := yamlKeyIndent(content)
	end := line + 1
	for end < len(lines) {
		candidate, _ := splitLineEnding(lines[end])
		trimmed := strings.TrimSpace(candidate)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && leadingIndent(candidate) <= keyIndent {
			break
		}
		end++
	}

	var fragment strings.Builder
	fragment.WriteString("value: ")
	fragment.WriteString(content[valueStart:])
	fragment.WriteByte('\n')
	for continuation := line + 1; continuation < end; continuation++ {
		candidate, ending := splitLineEnding(lines[continuation])
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			if ending == "" {
				ending = "\n"
			}
			fragment.WriteString(ending)
			continue
		}
		if strings.HasPrefix(trimmed, "#") && leadingIndent(candidate) <= keyIndent {
			fragment.WriteString(candidate)
			if ending == "" {
				ending = "\n"
			}
			fragment.WriteString(ending)
			continue
		}
		if len(candidate) < keyIndent {
			return "", false
		}
		fragment.WriteString(candidate[keyIndent:])
		if ending == "" {
			ending = "\n"
		}
		fragment.WriteString(ending)
	}

	mapping, ok := unmarshalSingleYAMLMapping(fragment.String())
	if !ok || len(mapping.Content) != 2 || mapping.Content[1].Kind != yaml.ScalarNode {
		return "", false
	}
	return mapping.Content[1].Value, true
}

func trimYAMLNodeProperties(value string) (string, int) {
	offset := len(value) - len(strings.TrimLeft(value, " \t\r\n"))
	for offset < len(value) && (value[offset] == '!' || value[offset] == '&') {
		remaining := value[offset:]
		if strings.HasPrefix(remaining, "!<") {
			end := strings.IndexByte(remaining, '>')
			if end < 0 {
				break
			}
			offset += end + 1
		} else {
			end := strings.IndexAny(remaining, " \t\r\n")
			if end < 0 {
				return "", len(value)
			}
			offset += end
		}
		for offset < len(value) && (value[offset] == ' ' || value[offset] == '\t' || value[offset] == '\r' || value[offset] == '\n') {
			offset++
		}
	}
	return value[offset:], offset
}

func skipYAMLFlowSpaceAndComments(value string, start, limit int) int {
	for start < limit {
		for start < limit && (value[start] == ' ' || value[start] == '\t' || value[start] == '\r' || value[start] == '\n' || value[start] == ',') {
			start++
		}
		if start >= limit || value[start] != '#' {
			return start
		}
		for start < limit && value[start] != '\r' && value[start] != '\n' {
			start++
		}
	}
	return start
}

// findYAMLFlowDelimiter returns the index of the first stop byte or closing
// bracket outside quotes and nested brackets, or -1.
func findYAMLFlowDelimiter(value string, start int, stop byte) int {
	depth := 0
	var quote byte
	for index := start; index < len(value); index++ {
		if quote != 0 {
			index, quote = stepYAMLQuotedScalar(value, index, quote)
			continue
		}
		switch value[index] {
		case '"', '\'':
			quote = value[index]
		case '[', '{':
			depth++
		case ']', '}':
			if depth == 0 {
				return index
			}
			depth--
		case stop:
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

// stepYAMLQuotedScalar reads value[index] inside a scalar quoted by quote. It
// returns the index of the last byte read, which includes an escaped or
// doubled quote, and quote, or 0 when the scalar closed.
func stepYAMLQuotedScalar(value string, index int, quote byte) (int, byte) {
	switch {
	case quote == '"' && value[index] == '\\':
		return index + 1, quote
	case quote == '\'' && value[index] == '\'' && index+1 < len(value) && value[index+1] == '\'':
		return index + 1, quote
	case value[index] == quote:
		return index, 0
	}
	return index, quote
}

func yamlMappingLines(lines []string, line, mappingIndent int) (int, int) {
	start := line
	for start > 0 && yamlLineBelongsToMapping(lines[start-1], mappingIndent) {
		start--
	}
	end := line + 1
	for end < len(lines) && yamlLineBelongsToMapping(lines[end], mappingIndent) {
		end++
	}
	return start, end
}

func yamlLineBelongsToMapping(line string, mappingIndent int) bool {
	content, _ := splitLineEnding(line)
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return true
	}
	if yamlDocumentBoundary.MatchString(content) || leadingIndent(content) < mappingIndent {
		return false
	}
	return !isYAMLSequenceItemAtIndent(content, leadingIndent(content)) || yamlKeyIndent(content) == mappingIndent
}

func yamlFlowMapStart(content string) int {
	start := leadingIndent(content)
	sequenceItem := false
	if next, isDash := skipYAMLSequenceIndicator(content, start); isDash {
		if next < 0 {
			return -1
		}
		sequenceItem = true
		start = next
	}
	if !sequenceItem && leadingIndent(content) != 0 {
		return -1
	}
	if start < len(content) && content[start] == '{' {
		return start
	}
	return -1
}

func normalizeYAMLEscapedCredentialKeys(value string) (string, map[string]string) {
	lines := strings.SplitAfter(value, "\n")
	restorations := make(map[string]string)
	placeholderIndex := 0
	for line := range lines {
		content, ending := splitLineEnding(lines[line])
		keyStart, explicitKey := yamlQuotedKeyStart(content)
		if keyStart < 0 || keyStart >= len(content) || content[keyStart] != '"' {
			continue
		}
		keyEnd := findTOMLQuotedStringEnd(content, keyStart, '"')
		if keyEnd <= keyStart || keyEnd > len(content) {
			continue
		}
		encodedKey := content[keyStart:keyEnd]
		if !strings.Contains(encodedKey, `\`) {
			continue
		}
		decodedKey, err := strconv.Unquote(encodedKey)
		if err != nil || !yamlCredentialNamePattern.MatchString(decodedKey) || !isYAMLMappingKeySuffix(content[keyEnd:], explicitKey) {
			continue
		}

		placeholder := uniquePlaceholder(value, `"_snitch_redaction_`, `_password"`, &placeholderIndex)
		restorations[placeholder] = encodedKey
		lines[line] = content[:keyStart] + placeholder + content[keyEnd:] + ending
	}
	return strings.Join(lines, ""), restorations
}

func normalizeYAMLAliasCredentialKeys(value string) (string, map[string]string) {
	sensitiveAliases := make(map[string]struct{})
	for _, match := range yamlSensitiveNameAnchor.FindAllStringSubmatch(value, -1) {
		sensitiveAliases[match[1]] = struct{}{}
	}
	if len(sensitiveAliases) == 0 {
		return value, nil
	}

	lines := strings.SplitAfter(value, "\n")
	restorations := make(map[string]string)
	placeholderIndex := 0
	patterns := []*lazyRegexp{yamlAliasMappingKey, yamlExplicitAliasKey}
	for line := range lines {
		content, ending := splitLineEnding(lines[line])
		for _, pattern := range patterns {
			match := pattern.FindStringSubmatchIndex(content)
			if match == nil {
				continue
			}
			if _, sensitive := sensitiveAliases[content[match[6]:match[7]]]; !sensitive {
				continue
			}

			placeholder := uniquePlaceholder(value, `_snitch_redaction_`, `_password`, &placeholderIndex)
			original := content[match[4]:match[5]]
			restorations[placeholder] = original
			lines[line] = content[:match[4]] + placeholder + content[match[5]:] + ending
			break
		}
	}
	return strings.Join(lines, ""), restorations
}

func yamlQuotedKeyStart(content string) (int, bool) {
	cursor := skipHorizontalSpace(content, 0)
	explicitKey := false
	if next, isDash := skipYAMLSequenceIndicator(content, cursor); isDash {
		if next < 0 {
			return -1, false
		}
		cursor = next
	}
	if cursor < len(content) && content[cursor] == '?' {
		explicitKey = true
		cursor++
		if cursor >= len(content) || (content[cursor] != ' ' && content[cursor] != '\t') {
			return -1, false
		}
		cursor = skipHorizontalSpace(content, cursor)
	}
	_, propertyOffset := trimYAMLNodeProperties(content[cursor:])
	cursor += propertyOffset
	return cursor, explicitKey
}

func isYAMLMappingKeySuffix(suffix string, explicitKey bool) bool {
	suffix = strings.TrimSpace(suffix)
	if explicitKey {
		return suffix == "" || strings.HasPrefix(suffix, "#")
	}
	return strings.HasPrefix(suffix, ":")
}

func redactYAMLCredentialAliases(value string) (string, bool) {
	if !yamlCredentialAlias.MatchString(value) {
		return value, false
	}
	return redactEachYAMLDocument(value, func(lines []string) (string, bool) {
		aliases := make(map[string]struct{})
		for _, match := range yamlCredentialAlias.FindAllStringSubmatch(strings.Join(lines, ""), -1) {
			aliases[match[1]] = struct{}{}
		}
		return redactYAMLAnchorValues(lines, aliases)
	})
}

// redactYAMLAnchorValues redacts the value behind each anchor that a
// credential's alias names. Inside a flow collection it keeps the properties
// that follow on the same line.
func redactYAMLAnchorValues(lines []string, aliases map[string]struct{}) (string, bool) {
	changed := false
	for line := 0; line < len(lines); line++ {
		content, ending := splitLineEnding(lines[line])
		matches := yamlAnchor.FindAllStringSubmatchIndex(content, -1)
		for _, match := range slices.Backward(matches) {
			if _, sensitive := aliases[content[match[2]:match[3]]]; !sensitive {
				continue
			}
			prefix := content[:match[0]]
			if isInsideYAMLFlow(prefix) {
				if end := findYAMLFlowDelimiter(content, match[1], ','); end >= 0 {
					if strings.TrimSpace(content[match[1]:end]) != redactionMarker {
						content = content[:match[1]] + " " + redactionMarker + content[end:]
						lines[line] = content + ending
						changed = true
					}
					continue
				}
			}
			valueIndent, isValue := yamlAnchorValueIndent(prefix)
			if !isValue {
				continue
			}
			var blockChanged bool
			if lines, blockChanged = redactYAMLValueBlock(lines, line, content[:match[1]]+" ", content[match[1]:], valueIndent); blockChanged {
				content, ending = splitLineEnding(lines[line])
				changed = true
			}
		}
	}
	return strings.Join(lines, ""), changed
}

// redactRemovedYAMLAliasAnchors redacts the values that redacted aliases stood
// for: an alias that a document of original has more often than the same
// document of redacted was removed as a credential.
func redactRemovedYAMLAliasAnchors(original, redacted string) (string, bool) {
	if !yamlAnchor.MatchString(redacted) || !yamlValueAlias.MatchString(original) {
		return redacted, false
	}
	countAliases := func(value string) []map[string]int {
		var documents []map[string]int
		redactEachYAMLDocument(value, func(lines []string) (string, bool) {
			counts := make(map[string]int)
			for _, alias := range yamlValueAlias.FindAllStringSubmatch(strings.Join(lines, ""), -1) {
				counts[alias[1]]++
			}
			documents = append(documents, counts)
			return "", false
		})
		return documents
	}
	before, after := countAliases(original), countAliases(redacted)
	document := -1
	return redactEachYAMLDocument(redacted, func(lines []string) (string, bool) {
		document++
		removed := make(map[string]struct{})
		for index, counts := range before {
			if len(before) == len(after) && index != document {
				continue // documents correspond unless redaction removed a boundary
			}
			for alias, count := range counts {
				if count > after[document][alias] {
					removed[alias] = struct{}{}
				}
			}
		}
		return redactYAMLAnchorValues(lines, removed)
	})
}

// isInsideYAMLFlow reports whether prefix ends inside an open flow collection.
func isInsideYAMLFlow(prefix string) bool {
	depth := 0
	var quote byte
	for index := 0; index < len(prefix); index++ {
		if quote != 0 {
			index, quote = stepYAMLQuotedScalar(prefix, index, quote)
			continue
		}
		switch prefix[index] {
		case '\'', '"':
			quote = prefix[index]
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return depth > 0
}

// isEmptyYAMLValue reports whether raw, the text behind a key, holds no value:
// only node properties or a comment. The value may follow on later lines.
func isEmptyYAMLValue(raw string) bool {
	rest, _ := trimYAMLNodeProperties(raw)
	rest = strings.TrimSpace(rest)
	return rest == "" || strings.HasPrefix(rest, "#")
}

// redactYAMLValueBlock replaces the value inlineValue on lines[line] after
// prefix, and the following lines indented beyond indent, with the marker.
func redactYAMLValueBlock(lines []string, line int, prefix, inlineValue string, indent int) ([]string, bool) {
	inlineValue = strings.TrimSpace(inlineValue)
	end := line + 1
	hasIndentedContent := false
	for next := line + 1; next < len(lines); next++ {
		child, _ := splitLineEnding(lines[next])
		trimmed := strings.TrimSpace(child)
		if trimmed == "" {
			continue
		}
		if leadingIndent(child) <= indent {
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			break
		}
		hasIndentedContent = true
		end = next + 1
	}
	if !hasIndentedContent && (inlineValue == "" || strings.HasPrefix(inlineValue, "#") || inlineValue == redactionMarker) {
		return lines, false
	}
	_, ending := splitLineEnding(lines[line])
	lines[line] = prefix + redactionMarker + ending
	return append(lines[:line+1], lines[end:]...), true
}

func yamlAnchorValueIndent(prefix string) (int, bool) {
	if colon := strings.LastIndexByte(prefix, ':'); colon >= 0 {
		if rest, _ := trimYAMLNodeProperties(prefix[colon+1:]); strings.TrimSpace(rest) == "" {
			return yamlKeyIndent(prefix), true
		}
	}
	if strings.TrimSpace(prefix) == "-" {
		return leadingIndent(prefix), true
	}
	if trimmed := strings.TrimSpace(prefix); trimmed == "" || strings.HasSuffix(trimmed, ",") || strings.HasSuffix(trimmed, "[") || strings.HasSuffix(trimmed, "{") {
		return max(leadingIndent(prefix)-1, 0), true // on the line below its key or in a flow collection
	}
	return 0, false
}

func redactYAMLExplicitCredentialMappings(value string) (string, bool) {
	lines := strings.SplitAfter(value, "\n")
	changed := false
	for line := 0; line < len(lines)-1; line++ {
		key, _ := splitLineEnding(lines[line])
		if !yamlExplicitCredentialKey.MatchString(key) {
			continue
		}

		keyIndent := yamlKeyIndent(key)
		valueLine := nextYAMLContentLine(lines, line+1)
		if valueLine >= len(lines) {
			continue
		}
		valueContent, _ := splitLineEnding(lines[valueLine])
		if leadingIndent(valueContent) != keyIndent {
			continue
		}
		indicator := valueContent[keyIndent:]
		if indicator == "" || indicator[0] != ':' || (len(indicator) > 1 && indicator[1] != ' ' && indicator[1] != '\t' && indicator[1] != '#') {
			continue
		}
		var blockChanged bool
		if lines, blockChanged = redactYAMLValueBlock(lines, valueLine, valueContent[:keyIndent]+": ", indicator[1:], keyIndent); blockChanged {
			changed = true
			line = valueLine
		}
	}
	return strings.Join(lines, ""), changed
}

// nextYAMLContentLine returns the first line from start that is neither blank
// nor a comment, or len(lines).
func nextYAMLContentLine(lines []string, start int) int {
	for ; start < len(lines); start++ {
		trimmed := strings.TrimSpace(lines[start])
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			break
		}
	}
	return start
}

func redactYAMLCredentialBlocks(value string) (string, bool) {
	lines := strings.SplitAfter(value, "\n")
	changed := false
	for line := 0; line < len(lines); line++ {
		content, ending := splitLineEnding(lines[line])
		match := yamlCredentialScalar.FindStringSubmatch(content)
		blockScalar := match != nil
		plainScalar := false
		separator := ""
		if match == nil {
			match = yamlCredentialMapping.FindStringSubmatch(content)
			separator = " "
		}
		if match == nil {
			match = yamlCredentialPlainScalar.FindStringSubmatch(content)
			plainScalar = match != nil
			separator = ""
		}
		if match == nil {
			continue
		}

		keyIndent := yamlKeyIndent(content)
		end := line + 1
		hasIndentedContent := false
		firstIndentedContent := ""
		for end < len(lines) {
			child, _ := splitLineEnding(lines[end])
			trimmedChild := strings.TrimSpace(child)
			if trimmedChild == "" || !blockScalar && !plainScalar && strings.HasPrefix(trimmedChild, "#") {
				end++
				continue
			}
			childIndent := leadingIndent(child)
			indentlessSequence := !blockScalar && !plainScalar && isYAMLSequenceItemAtIndent(child, keyIndent)
			if childIndent < keyIndent || childIndent == keyIndent && !indentlessSequence {
				break
			}
			hasIndentedContent = true
			if firstIndentedContent == "" {
				firstIndentedContent = trimmedChild
			}
			end++
		}
		if !hasIndentedContent {
			continue
		}
		if !blockScalar && !plainScalar && strings.HasPrefix(strings.TrimSpace(content), `"`) && jsonQuotedScalarLine.MatchString(firstIndentedContent) {
			continue
		}

		lines[line] = match[1] + separator + redactionMarker + ending
		lines = append(lines[:line+1], lines[end:]...)
		changed = true
	}
	return strings.Join(lines, ""), changed
}

func redactYAMLFlowCredentials(value string) (string, bool) {
	redacted := value
	changed := false
	for searchStart := 0; searchStart < len(redacted); {
		match := yamlCredentialFlowStart.FindStringSubmatchIndex(redacted[searchStart:])
		if match == nil {
			break
		}

		start := searchStart + match[0]
		prefixEnd := searchStart + match[3]
		open := searchStart + match[4]
		close := findYAMLFlowEnd(redacted, open)
		if close < 0 {
			close = len(redacted) - 1
		}
		if redacted[open:close+1] == redactionMarker {
			searchStart = open + 1
			continue
		}

		replacement := redacted[start:prefixEnd] + redactionMarker
		redacted = redacted[:start] + replacement + redacted[close+1:]
		changed = true
		searchStart = start + len(replacement)
	}
	return redacted, changed
}

func findYAMLFlowEnd(value string, open int) int {
	if open < 0 || open >= len(value) || (value[open] != '[' && value[open] != '{') {
		return -1
	}

	stack := []byte{value[open]}
	var quote byte
	for i := open + 1; i < len(value); i++ {
		if quote != 0 {
			i, quote = stepYAMLQuotedScalar(value, i, quote)
			continue
		}

		switch value[i] {
		case '"', '\'':
			quote = value[i]
		case '[', '{':
			stack = append(stack, value[i])
		case ']':
			if stack[len(stack)-1] == '[' {
				stack = stack[:len(stack)-1]
			}
		case '}':
			if stack[len(stack)-1] == '{' {
				stack = stack[:len(stack)-1]
			}
		}
		if len(stack) == 0 {
			return i
		}
	}
	return -1
}

func splitLineEnding(line string) (string, string) {
	if strings.HasSuffix(line, "\r\n") {
		return strings.TrimSuffix(line, "\r\n"), "\r\n"
	}
	if strings.HasSuffix(line, "\n") {
		return strings.TrimSuffix(line, "\n"), "\n"
	}
	return line, ""
}

func leadingIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

func skipYAMLSequenceIndicator(content string, indent int) (int, bool) {
	if indent >= len(content) || content[indent] != '-' {
		return indent, false
	}
	if indent+1 >= len(content) || (content[indent+1] != ' ' && content[indent+1] != '\t') {
		return -1, true
	}
	return skipHorizontalSpace(content, indent+1), true
}

func yamlKeyIndent(line string) int {
	indent := leadingIndent(line)
	if next, isDash := skipYAMLSequenceIndicator(line, indent); isDash {
		if next < 0 {
			return indent
		}
		return next
	}
	return indent
}

func isYAMLSequenceItemAtIndent(line string, indent int) bool {
	if indent < 0 || leadingIndent(line) != indent || indent >= len(line) || line[indent] != '-' {
		return false
	}
	return indent+1 == len(line) || line[indent+1] == ' ' || line[indent+1] == '\t'
}
