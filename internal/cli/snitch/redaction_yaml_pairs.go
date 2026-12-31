package snitch

import (
	"slices"
	"strings"
)

func redactSensitiveYAMLNameValuePairs(value string) (string, bool) {
	return redactEachYAMLDocument(value, redactSensitiveYAMLNameValueDocument)
}

// redactEachYAMLDocument applies redact to the lines of each YAML document, so
// anchors of one document stay unrelated to those of another.
func redactEachYAMLDocument(value string, redact func(lines []string) (string, bool)) (string, bool) {
	lines := strings.SplitAfter(value, "\n")
	var redacted strings.Builder
	redacted.Grow(len(value))
	changed := false
	documentStart := 0
	for line := 0; line < len(lines); line++ {
		content, _ := splitLineEnding(lines[line])
		if !yamlDocumentBoundary.MatchString(strings.TrimSpace(content)) {
			continue
		}
		boundary := lines[line]
		document, documentChanged := redact(slices.Clone(lines[documentStart:line]))
		redacted.WriteString(document)
		redacted.WriteString(boundary)
		changed = changed || documentChanged
		documentStart = line + 1
	}
	document, documentChanged := redact(lines[documentStart:])
	redacted.WriteString(document)
	return redacted.String(), changed || documentChanged
}

func redactSensitiveYAMLNameValueDocument(lines []string) (string, bool) {
	scalarAnchors := collectYAMLScalarAnchors(lines)
	valueAliases := make(map[string]struct{})
	blockChanged := redactSensitiveYAMLBlockNameValuePairs(lines, scalarAnchors, valueAliases)
	redacted := strings.Join(lines, "")
	redacted, flowChanged := redactSensitiveYAMLFlowNameValuePairs(redacted, scalarAnchors, valueAliases)
	if len(valueAliases) > 0 {
		redacted, _ = redactYAMLAnchorValues(strings.SplitAfter(redacted, "\n"), valueAliases)
	}
	return redacted, blockChanged || flowChanged
}

func collectYAMLScalarAnchors(lines []string) map[string]string {
	anchors := make(map[string]string)
	for line := range lines {
		content, _ := splitLineEnding(lines[line])
		_, valueStart, ok := parseYAMLMappingLine(content)
		if !ok {
			continue
		}
		rawValue := content[valueStart:]
		anchor := yamlAnchor.FindStringSubmatchIndex(rawValue)
		if len(anchor) != 4 {
			continue
		}
		scalar := yamlMappingScalar(lines, line, content, valueStart)
		if scalar == "" || strings.HasPrefix(scalar, "*") {
			continue
		}
		anchors[rawValue[anchor[2]:anchor[3]]] = scalar
	}
	return anchors
}

// redactSensitiveYAMLBlockNameValuePairs redacts the values of credentials and
// adds the anchors that they alias to valueAliases.
func redactSensitiveYAMLBlockNameValuePairs(lines []string, scalarAnchors map[string]string, valueAliases map[string]struct{}) bool {
	changed := false
	for line := 0; line < len(lines); line++ {
		content, _ := splitLineEnding(lines[line])
		key, valueStart, ok := parseYAMLMappingLine(content)
		if !ok || !strings.EqualFold(key, "name") {
			continue
		}
		name := resolveYAMLAlias(yamlMappingScalar(lines, line, content, valueStart), scalarAnchors)
		if !yamlCredentialNamePattern.MatchString(name) {
			continue
		}

		mappingIndent := yamlKeyIndent(content)
		start, end := yamlMappingLines(lines, line, mappingIndent)
		if start > 0 {
			previous, _ := splitLineEnding(lines[start-1])
			previousIndent := leadingIndent(previous)
			if isYAMLSequenceItemAtIndent(previous, previousIndent) && yamlKeyIndent(previous) == mappingIndent {
				start--
			}
		}
		for candidate := start; candidate < end; candidate++ {
			valueContent, ending := splitLineEnding(lines[candidate])
			valueKey, candidateValueStart, valid := parseYAMLMappingLine(valueContent)
			if !valid || yamlKeyIndent(valueContent) != mappingIndent || !strings.EqualFold(valueKey, "value") {
				continue
			}
			scalar := kubernetesYAMLScalar(valueContent[candidateValueStart:])
			if scalar == redactionMarker || scalar == privateKeyRedactionMarker {
				continue
			}
			if isEmptyYAMLValue(valueContent[candidateValueStart:]) {
				next := nextYAMLContentLine(lines, candidate+1)
				if next == len(lines) || leadingIndent(lines[next]) <= mappingIndent {
					continue
				}
				clearYAMLValueLines(lines, next, mappingIndent, valueAliases)
				lines[candidate] = strings.TrimRight(valueContent[:candidateValueStart], " \t") + " " + redactionMarker + ending
				changed = true
				continue
			}
			if alias, ok := strings.CutPrefix(scalar, "*"); ok {
				valueAliases[alias] = struct{}{}
			}
			redactYAMLScalarContinuations(lines, candidate, mappingIndent, valueContent, candidateValueStart)
			lines[candidate] = valueContent[:candidateValueStart] + redactionMarker + ending
			changed = true
		}
	}
	return changed
}

// clearYAMLValueLines clears the value that starts on lines[start], the lines
// indented beyond indent, and adds the anchors that it aliases to aliases.
func clearYAMLValueLines(lines []string, start, indent int, aliases map[string]struct{}) {
	first, _ := splitLineEnding(lines[start])
	redactYAMLScalarContinuations(lines, start, indent, first, leadingIndent(first))
	for line := start; line < len(lines); line++ {
		trimmed := strings.TrimSpace(lines[line])
		if leadingIndent(lines[line]) <= indent {
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			return
		}
		for _, alias := range yamlValueAlias.FindAllStringSubmatch(trimmed, -1) {
			aliases[alias[1]] = struct{}{}
		}
		lines[line] = ""
	}
}

func redactSensitiveYAMLFlowNameValuePairs(value string, scalarAnchors map[string]string, valueAliases map[string]struct{}) (string, bool) {
	return redactEachObject(value, nextYAMLFlowObjectStart, findYAMLFlowEnd, false, func(object string) (string, bool) {
		return redactSensitiveYAMLFlowNameValueObject(object, scalarAnchors, valueAliases)
	})
}

func nextYAMLFlowObjectStart(value string, start int) int {
	var quote byte
	inComment := false
	for index := start; index < len(value); index++ {
		if inComment {
			if value[index] == '\r' || value[index] == '\n' {
				inComment = false
			}
			continue
		}
		if quote != 0 {
			index, quote = stepYAMLQuotedScalar(value, index, quote)
			continue
		}
		switch value[index] {
		case '\'', '"':
			quote = value[index]
		case '#':
			inComment = true
		case '{':
			return index
		}
	}
	return -1
}

func redactSensitiveYAMLFlowNameValueObject(object string, scalarAnchors map[string]string, valueAliases map[string]struct{}) (string, bool) {
	if len(object) < 2 || object[0] != '{' || object[len(object)-1] != '}' {
		return object, false
	}
	properties, ok := parseYAMLFlowMapping(object)
	if !ok || !slices.ContainsFunc(properties, func(property yamlFlowProperty) bool {
		return strings.EqualFold(property.key, "name") && yamlCredentialNamePattern.MatchString(resolveYAMLAlias(kubernetesYAMLScalar(property.value), scalarAnchors))
	}) {
		return object, false
	}

	redacted := object
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if !strings.EqualFold(property.key, "value") || property.value == "" {
			continue
		}
		if alias, ok := strings.CutPrefix(property.value, "*"); ok {
			valueAliases[alias] = struct{}{}
		}
		start, end := unquotedYAMLFlowValue(object, property.start, property.end)
		if object[start:end] != redactionMarker {
			redacted = redacted[:start] + redactionMarker + redacted[end:]
		}
	}
	return redacted, redacted != object
}

// unquotedYAMLFlowValue returns the span inside the quotes of a quoted value.
func unquotedYAMLFlowValue(flow string, start, end int) (int, int) {
	if end-start >= 2 && (flow[start] == '\'' || flow[start] == '"') && flow[end-1] == flow[start] {
		return start + 1, end - 1
	}
	return start, end
}
