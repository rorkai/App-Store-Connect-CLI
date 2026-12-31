package snitch

import (
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type yamlAnchorLocation struct {
	line      int
	anchorEnd int
}

type yamlExplicitMappingRestoration struct {
	keyLine                  int
	valueLine                int
	key                      string
	keyOriginal              string
	keyContinuationOriginals []string
	valueOriginal            string
	originalValueStart       int
	normalizedValueText      string
}

func redactKubernetesSecretData(value string) (string, bool) {
	redacted, yamlChanged := redactKubernetesSecretYAMLData(value)
	redacted, jsonChanged := redactAtEachJSONEscapeDepth(redacted, redactKubernetesSecretJSONData)
	return redacted, yamlChanged || jsonChanged
}

type k8sYAMLRedactor struct {
	lines           []string
	secretIndent    int
	containerIndent int
	blockIndent     int
	secretActive    bool
	scalarAnchors   map[string]string
	anchorLocations map[string]yamlAnchorLocation
	changed         bool
}

func redactKubernetesSecretYAMLData(value string) (string, bool) {
	value, flowChanged := redactKubernetesSecretYAMLFlowData(value)
	lines := strings.SplitAfter(value, "\n")
	explicitRestorations := normalizeYAMLExplicitMappings(lines)
	r := &k8sYAMLRedactor{
		lines:           lines,
		secretIndent:    -1,
		containerIndent: -1,
		blockIndent:     -1,
		scalarAnchors:   make(map[string]string),
		anchorLocations: make(map[string]yamlAnchorLocation),
		changed:         flowChanged,
	}

	for line := 0; line < len(r.lines); line++ {
		content, ending := splitLineEnding(r.lines[line])
		trimmed := strings.TrimSpace(content)
		if yamlDocumentBoundary.MatchString(trimmed) {
			r.resetDocument()
			continue
		}

		indent := leadingIndent(content)
		if r.handleBlockScalarLine(line, content, trimmed, ending, indent) {
			continue
		}
		if r.handleFlowObjectLine(line, content, ending) {
			continue
		}
		if r.handleContainerLine(line, content, trimmed, ending, indent) {
			continue
		}
		r.handleMappingLine(line, content, ending)
	}
	restoreYAMLExplicitMappings(r.lines, explicitRestorations)
	return strings.Join(r.lines, ""), r.changed
}

func (r *k8sYAMLRedactor) resetSecret() {
	r.secretIndent = -1
	r.containerIndent = -1
	r.blockIndent = -1
	r.secretActive = false
}

func (r *k8sYAMLRedactor) resetDocument() {
	r.resetSecret()
	clear(r.scalarAnchors)
	clear(r.anchorLocations)
}

func (r *k8sYAMLRedactor) handleBlockScalarLine(line int, content, trimmed, ending string, indent int) bool {
	if r.blockIndent < 0 {
		return false
	}
	if trimmed == "" || strings.HasPrefix(trimmed, "#") && indent <= r.blockIndent {
		return true
	}
	if indent > r.blockIndent {
		if trimmed == redactionMarker || trimmed == privateKeyRedactionMarker {
			return true
		}
		if strings.HasPrefix(trimmed, "*") {
			redactKubernetesYAMLAnchorAliases(r.lines, trimmed, r.anchorLocations)
		}
		r.lines[line] = content[:indent] + redactionMarker + ending
		r.changed = true
		return true
	}
	r.blockIndent = -1
	return false
}

func (r *k8sYAMLRedactor) handleFlowObjectLine(line int, content, ending string) bool {
	flowStart := yamlFlowMapStart(content)
	if flowStart < 0 {
		return false
	}
	close := findYAMLFlowEnd(content, flowStart)
	if close < flowStart {
		return false
	}
	flow, flowChanged := redactKubernetesSecretYAMLFlowObject(content[flowStart : close+1])
	if !flowChanged {
		return false
	}
	r.lines[line] = content[:flowStart] + flow + content[close+1:] + ending
	r.changed = true
	return true
}

func (r *k8sYAMLRedactor) handleContainerLine(line int, content, trimmed, ending string, indent int) bool {
	if r.containerIndent < 0 {
		return false
	}
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return true
	}
	if indent > r.containerIndent {
		if _, valueStart, ok := parseYAMLMappingLine(content); ok {
			if next, scalarChanged, blockScalar := redactKubernetesYAMLScalar(content, valueStart); scalarChanged {
				if alias := kubernetesYAMLScalar(content[valueStart:]); strings.HasPrefix(alias, "*") {
					if location, exists := r.anchorLocations[strings.TrimPrefix(alias, "*")]; exists {
						redactKubernetesYAMLAnchorDefinition(r.lines, location)
					}
				}
				r.lines[line] = next + ending
				r.changed = true
				if blockScalar {
					r.blockIndent = indent
				} else if redactYAMLScalarContinuations(r.lines, line, indent, content, valueStart) {
					r.changed = true
				}
			} else if isEmptyYAMLValue(content[valueStart:]) {
				r.blockIndent = indent
			}
		} else if isYAMLSequenceItemAtIndent(content, indent) {
			r.lines[line] = content[:indent] + "- " + redactionMarker + ending
			r.changed = true
		}
		return true
	}
	r.containerIndent = -1
	return false
}

func (r *k8sYAMLRedactor) redactInlineFlowData(line, flowValueStart int, content, ending string) {
	if close := findYAMLFlowEnd(content, flowValueStart); close >= flowValueStart {
		originalFlow := content[flowValueStart : close+1]
		redactKubernetesYAMLAnchorAliases(r.lines, originalFlow, r.anchorLocations)
		if flow, nestedFlowChanged := redactKubernetesSecretFlowMap(originalFlow); nestedFlowChanged {
			r.lines[line] = content[:flowValueStart] + flow + content[close+1:] + ending
			r.changed = true
		}
		return
	}

	remaining := strings.Join(r.lines[line:], "")
	if close := findYAMLFlowEnd(remaining, flowValueStart); close >= flowValueStart {
		originalFlow := remaining[flowValueStart : close+1]
		redactKubernetesYAMLAnchorAliases(r.lines, originalFlow, r.anchorLocations)
		if flow, nestedFlowChanged := redactKubernetesSecretFlowMap(originalFlow); nestedFlowChanged {
			updated := remaining[:flowValueStart] + flow + remaining[close+1:]
			r.lines = append(r.lines[:line], strings.SplitAfter(updated, "\n")...)
			r.changed = true
		}
		return
	}

	r.lines[line] = content[:flowValueStart] + redactionMarker + ending
	r.blockIndent = yamlKeyIndent(content)
	r.changed = true
}

func (r *k8sYAMLRedactor) handleMappingLine(line int, content, ending string) {
	key, valueStart, ok := parseYAMLMappingLine(content)
	if !ok {
		return
	}
	value := strings.TrimSpace(content[valueStart:])
	keyIndent := yamlKeyIndent(content)
	if r.secretActive && keyIndent < r.secretIndent {
		r.resetSecret()
	}
	rawValue := content[valueStart:]
	if anchor := yamlAnchor.FindStringSubmatchIndex(rawValue); len(anchor) == 4 {
		anchorName := rawValue[anchor[2]:anchor[3]]
		r.anchorLocations[anchorName] = yamlAnchorLocation{
			line:      line,
			anchorEnd: valueStart + anchor[1],
		}
		if scalar := yamlMappingScalar(r.lines, line, content, valueStart); scalar != "" && scalar != value {
			r.scalarAnchors[anchorName] = scalar
		}
	}
	if key == "<<" && yamlEffectiveMergeKindIsSecret(r.lines, line, keyIndent, content, valueStart, r.anchorLocations, r.scalarAnchors) {
		r.secretIndent = keyIndent
		r.secretActive = true
		r.containerIndent = -1
		r.blockIndent = -1
	}
	if !r.secretActive && (strings.EqualFold(key, "data") || strings.EqualFold(key, "stringData")) && yamlSecretKindFollows(r.lines, line+1, keyIndent, r.anchorLocations, r.scalarAnchors) {
		r.secretIndent = keyIndent
		r.secretActive = true
	}
	if strings.EqualFold(key, "kind") {
		kind := resolveYAMLAlias(yamlMappingScalar(r.lines, line, content, valueStart), r.scalarAnchors)
		if strings.EqualFold(kind, "Secret") {
			if !r.secretActive || keyIndent <= r.secretIndent {
				r.secretIndent = keyIndent
			}
			r.secretActive = true
			r.containerIndent = -1
			r.blockIndent = -1
		} else if r.secretActive && keyIndent <= r.secretIndent {
			r.resetSecret()
		}
		return
	}
	if !r.secretActive || keyIndent != r.secretIndent || !strings.EqualFold(key, "data") && !strings.EqualFold(key, "stringData") {
		return
	}

	_, propertyOffset := trimYAMLNodeProperties(content[valueStart:])
	flowValueStart := valueStart + propertyOffset
	if flowValueStart < len(content) && content[flowValueStart] == '{' {
		r.redactInlineFlowData(line, flowValueStart, content, ending)
		return
	}
	if remainder, _ := trimYAMLNodeProperties(value); value != "" && (strings.TrimSpace(remainder) == "" || strings.HasPrefix(strings.TrimSpace(remainder), "#")) {
		r.containerIndent = keyIndent
		return
	}
	if value != "" && !strings.HasPrefix(value, "#") {
		if value == redactionMarker || value == privateKeyRedactionMarker {
			return
		}
		if alias := kubernetesYAMLScalar(value); strings.HasPrefix(alias, "*") {
			if location, exists := r.anchorLocations[strings.TrimPrefix(alias, "*")]; exists {
				redactKubernetesYAMLAnchorDefinition(r.lines, location)
			}
		}
		r.lines[line] = content[:valueStart] + redactionMarker + ending
		r.changed = true
		return
	}
	r.containerIndent = keyIndent
}

func yamlMergeHasSecretKind(lines []string, line int, content string, valueStart int, locations map[string]yamlAnchorLocation, scalarAnchors map[string]string) bool {
	value := content[valueStart:]
	if anchor := yamlAnchor.FindStringSubmatchIndex(value); len(anchor) == 4 {
		anchorName := value[anchor[2]:anchor[3]]
		location, exists := locations[anchorName]
		if !exists {
			location = yamlAnchorLocation{line: line, anchorEnd: valueStart + anchor[1]}
		}
		if yamlMappingAnchorHasSecretKind(lines, location, scalarAnchors) {
			return true
		}
	}
	remainder, _ := trimYAMLNodeProperties(value)
	remainder = strings.TrimSpace(remainder)
	if strings.HasPrefix(remainder, "{") {
		return yamlFlowMappingHasSecretKind(remainder, scalarAnchors)
	}
	if !strings.HasPrefix(remainder, "*") && !strings.HasPrefix(remainder, "[") {
		return false
	}
	for _, alias := range yamlValueAlias.FindAllStringSubmatch(remainder, -1) {
		if location, exists := locations[alias[1]]; exists && yamlMappingAnchorHasSecretKind(lines, location, scalarAnchors) {
			return true
		}
	}
	return false
}

func yamlEffectiveMergeKindIsSecret(lines []string, line, keyIndent int, content string, valueStart int, locations map[string]yamlAnchorLocation, scalarAnchors map[string]string) bool {
	if explicitKind, exists := yamlExplicitKindForMapping(lines, line, keyIndent, scalarAnchors); exists {
		return strings.EqualFold(explicitKind, "Secret")
	}
	return yamlMergeHasSecretKind(lines, line, content, valueStart, locations, scalarAnchors)
}

func yamlExplicitKindForMapping(lines []string, currentLine, mappingIndent int, scalarAnchors map[string]string) (string, bool) {
	start, end := yamlMappingLines(lines, currentLine, mappingIndent)
	for line := start; line < end; line++ {
		content, _ := splitLineEnding(lines[line])
		key, valueStart, ok := parseYAMLMappingLine(content)
		if !ok || yamlKeyIndent(content) != mappingIndent || !strings.EqualFold(key, "kind") {
			continue
		}
		kind := resolveYAMLAlias(yamlMappingScalar(lines, line, content, valueStart), scalarAnchors)
		return kind, true
	}
	return "", false
}

func yamlMappingAnchorHasSecretKind(lines []string, location yamlAnchorLocation, scalarAnchors map[string]string) bool {
	if location.line < 0 || location.line >= len(lines) {
		return false
	}
	content, _ := splitLineEnding(lines[location.line])
	if location.anchorEnd < len(content) {
		remainder := strings.TrimSpace(content[location.anchorEnd:])
		if strings.HasPrefix(remainder, "{") && yamlFlowMappingHasSecretKind(remainder, scalarAnchors) {
			return true
		}
	}

	parentIndent := yamlKeyIndent(content)
	childIndent := -1
	for line := location.line + 1; line < len(lines); line++ {
		candidate, _ := splitLineEnding(lines[line])
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if yamlDocumentBoundary.MatchString(trimmed) || leadingIndent(candidate) <= parentIndent {
			break
		}
		key, valueStart, ok := parseYAMLMappingLine(candidate)
		if !ok {
			continue
		}
		keyIndent := yamlKeyIndent(candidate)
		if childIndent < 0 {
			childIndent = keyIndent
		}
		if keyIndent != childIndent || !strings.EqualFold(key, "kind") {
			continue
		}
		kind := resolveYAMLAlias(yamlMappingScalar(lines, line, candidate, valueStart), scalarAnchors)
		return strings.EqualFold(kind, "Secret")
	}
	return false
}

func yamlFlowMappingHasSecretKind(flow string, scalarAnchors map[string]string) bool {
	close := findYAMLFlowEnd(flow, 0)
	if len(flow) < 2 || flow[0] != '{' || close < 1 {
		return false
	}
	secret := false
	eachYAMLFlowProperty(flow[:close+1], func(property yamlFlowProperty) bool {
		if !strings.EqualFold(property.key, "kind") {
			return true
		}
		secret = strings.EqualFold(resolveYAMLAlias(kubernetesYAMLScalar(property.value), scalarAnchors), "Secret")
		return false
	})
	return secret
}

func redactKubernetesYAMLAnchorAliases(lines []string, value string, locations map[string]yamlAnchorLocation) {
	for _, alias := range yamlValueAlias.FindAllStringSubmatch(value, -1) {
		if location, exists := locations[alias[1]]; exists {
			redactKubernetesYAMLAnchorDefinition(lines, location)
		}
	}
}

func redactKubernetesYAMLAnchorDefinition(lines []string, location yamlAnchorLocation) {
	if location.line < 0 || location.line >= len(lines) {
		return
	}
	content, ending := splitLineEnding(lines[location.line])
	cursor := skipHorizontalSpace(content, location.anchorEnd)
	if cursor >= len(content) || content[cursor] == '#' {
		prefix := content[:cursor]
		if prefix != "" && prefix[len(prefix)-1] != ' ' && prefix[len(prefix)-1] != '\t' {
			prefix += " "
		}
		lines[location.line] = prefix + redactionMarker + ending
		indent := leadingIndent(content)
		for line := location.line + 1; line < len(lines); line++ {
			nextContent, _ := splitLineEnding(lines[line])
			trimmed := strings.TrimSpace(nextContent)
			if trimmed != "" && leadingIndent(nextContent) <= indent {
				if strings.HasPrefix(trimmed, "#") {
					continue
				}
				break
			}
			if trimmed != "" {
				lines[line] = ""
			}
		}
		return
	}
	if strings.HasPrefix(content[cursor:], redactionMarker) {
		return
	}
	redactYAMLScalarContinuations(lines, location.line, leadingIndent(content), content, cursor)
	lines[location.line] = content[:cursor] + redactionMarker + ending
}

func normalizeYAMLExplicitMappings(lines []string) []yamlExplicitMappingRestoration {
	var restorations []yamlExplicitMappingRestoration
	for line := 0; line < len(lines); line++ {
		content, ending := splitLineEnding(lines[line])
		cursor := yamlKeyIndent(content)
		if cursor >= len(content) || content[cursor] != '?' || cursor+1 >= len(content) || content[cursor+1] != ' ' && content[cursor+1] != '\t' {
			continue
		}

		keyText := strings.TrimSpace(content[cursor+1:])
		if comment := strings.Index(keyText, " #"); comment >= 0 {
			keyText = strings.TrimSpace(keyText[:comment])
		}
		key, valueLine, blockScalarKey := decodeYAMLExplicitBlockScalarKey(lines, line, cursor, keyText)
		scalarKey := blockScalarKey
		if !blockScalarKey {
			key, scalarKey = decodeYAMLExplicitScalarKey(keyText)
			valueLine = nextYAMLContentLine(lines, line+1)
		}
		if !scalarKey || valueLine >= len(lines) {
			continue
		}

		valueContent, valueEnding := splitLineEnding(lines[valueLine])
		indicator := leadingIndent(valueContent)
		if indicator != cursor || indicator >= len(valueContent) || valueContent[indicator] != ':' || indicator+1 < len(valueContent) && valueContent[indicator+1] != ' ' && valueContent[indicator+1] != '\t' {
			continue
		}
		originalValueStart := skipHorizontalSpace(valueContent, indicator+1)
		value := valueContent[originalValueStart:]

		restorations = append(restorations, yamlExplicitMappingRestoration{
			keyLine:                  line,
			valueLine:                valueLine,
			key:                      key,
			keyOriginal:              lines[line],
			keyContinuationOriginals: append([]string(nil), lines[line+1:valueLine]...),
			valueOriginal:            lines[valueLine],
			originalValueStart:       originalValueStart,
			normalizedValueText:      value,
		})
		normalizedKey := key
		if blockScalarKey {
			normalizedKey = strconv.Quote(key)
			for continuation := line + 1; continuation < valueLine; continuation++ {
				_, continuationEnding := splitLineEnding(lines[continuation])
				lines[continuation] = continuationEnding
			}
		}
		normalized := content[:cursor] + normalizedKey + ":"
		if value != "" {
			normalized += " " + value
		}
		lines[line] = normalized + ending
		lines[valueLine] = valueEnding
	}
	return restorations
}

func restoreYAMLExplicitMappings(lines []string, restorations []yamlExplicitMappingRestoration) {
	for _, restoration := range restorations {
		valueLine := restoration.valueOriginal
		if !strings.EqualFold(restoration.key, "kind") && restoration.keyLine < len(lines) {
			normalizedContent, _ := splitLineEnding(lines[restoration.keyLine])
			_, valueStart, ok := parseYAMLMappingLine(normalizedContent)
			if ok {
				redactedValue := normalizedContent[valueStart:]
				if redactedValue != restoration.normalizedValueText {
					originalContent, originalEnding := splitLineEnding(restoration.valueOriginal)
					valueLine = originalContent[:restoration.originalValueStart] + redactedValue + originalEnding
				}
			}
		}
		if restoration.keyLine < len(lines) {
			lines[restoration.keyLine] = restoration.keyOriginal
		}
		for offset, original := range restoration.keyContinuationOriginals {
			continuation := restoration.keyLine + 1 + offset
			if continuation < len(lines) {
				lines[continuation] = original
			}
		}
		if restoration.valueLine < len(lines) {
			lines[restoration.valueLine] = valueLine
		}
	}
}

func decodeYAMLExplicitBlockScalarKey(lines []string, line, cursor int, keyText string) (string, int, bool) {
	if !isYAMLBlockScalarHeader(keyText) {
		return "", 0, false
	}

	valueLine := line + 1
	for valueLine < len(lines) {
		content, _ := splitLineEnding(lines[valueLine])
		indent := leadingIndent(content)
		if indent == cursor && indent < len(content) && content[indent] == ':' &&
			(indent+1 == len(content) || content[indent+1] == ' ' || content[indent+1] == '\t') {
			break
		}
		trimmed := strings.TrimSpace(content)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && indent <= cursor {
			return "", 0, false
		}
		valueLine++
	}
	if valueLine >= len(lines) {
		return "", 0, false
	}

	var fragment strings.Builder
	for keyLine := line; keyLine < valueLine; keyLine++ {
		content, ending := splitLineEnding(lines[keyLine])
		if len(content) < cursor {
			return "", 0, false
		}
		fragment.WriteString(content[cursor:])
		if ending == "" {
			ending = "\n"
		}
		fragment.WriteString(ending)
	}
	fragment.WriteString(": null\n")

	mapping, ok := unmarshalSingleYAMLMapping(fragment.String())
	if !ok || mapping.Content[0].Kind != yaml.ScalarNode || mapping.Content[0].Value == "" {
		return "", 0, false
	}
	return mapping.Content[0].Value, valueLine, true
}

func decodeYAMLExplicitScalarKey(value string) (string, bool) {
	value, _ = trimYAMLNodeProperties(value)
	value = strings.TrimSpace(value)
	if value == "" || value[0] == '[' || value[0] == '{' {
		return "", false
	}
	key := decodeYAMLScalar(value)
	return key, key != ""
}

func redactKubernetesSecretYAMLFlowData(value string) (string, bool) {
	lower := strings.ToLower(value)
	if !strings.Contains(lower, "kind") || !strings.Contains(lower, "secret") ||
		!strings.Contains(lower, "data") && !strings.Contains(lower, "stringdata") {
		return value, false
	}
	redacted := value
	changed := false
	for lineStart := 0; lineStart < len(redacted); {
		lineEnd := len(redacted)
		if relativeEnd := strings.IndexByte(redacted[lineStart:], '\n'); relativeEnd >= 0 {
			lineEnd = lineStart + relativeEnd
		}
		relative := yamlFlowMapStart(redacted[lineStart:lineEnd])
		if relative < 0 {
			if lineEnd == len(redacted) {
				break
			}
			lineStart = lineEnd + 1
			continue
		}
		open := lineStart + relative
		close := findYAMLFlowEnd(redacted, open)
		if close < open {
			break
		}
		flow, flowChanged := redactKubernetesSecretYAMLFlowObject(redacted[open : close+1])
		if flowChanged {
			redacted = redacted[:open] + flow + redacted[close+1:]
			changed = true
			close = open + len(flow) - 1
		}
		nextLine := strings.IndexByte(redacted[close+1:], '\n')
		if nextLine < 0 {
			break
		}
		lineStart = close + 1 + nextLine + 1
	}
	return redacted, changed
}

func yamlSecretKindFollows(lines []string, start, secretIndent int, anchorLocations map[string]yamlAnchorLocation, scalarAnchors map[string]string) bool {
	for line := start; line < len(lines); line++ {
		content, _ := splitLineEnding(lines[line])
		trimmed := strings.TrimSpace(content)
		if yamlDocumentBoundary.MatchString(trimmed) {
			return false
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := leadingIndent(content)
		if indent < secretIndent || indent == secretIndent && indent < len(content) && content[indent] == '-' {
			return false
		}
		key, valueStart, ok := parseYAMLMappingLine(content)
		if !ok {
			continue
		}
		keyIndent := yamlKeyIndent(content)
		if keyIndent < secretIndent {
			return false
		}
		if keyIndent != secretIndent {
			continue
		}
		if key == "<<" && yamlEffectiveMergeKindIsSecret(lines, line, keyIndent, content, valueStart, anchorLocations, scalarAnchors) {
			return true
		}
		if strings.EqualFold(key, "kind") {
			kind := resolveYAMLAlias(yamlMappingScalar(lines, line, content, valueStart), scalarAnchors)
			return strings.EqualFold(kind, "Secret")
		}
	}
	return false
}

func redactKubernetesSecretYAMLFlowObject(flow string) (string, bool) {
	if len(flow) < 2 || flow[0] != '{' || flow[len(flow)-1] != '}' {
		return flow, false
	}
	properties, ok := parseYAMLFlowMapping(flow)
	if !ok || !slices.ContainsFunc(properties, func(property yamlFlowProperty) bool {
		return strings.EqualFold(property.key, "kind") && strings.EqualFold(kubernetesYAMLScalar(property.value), "Secret")
	}) {
		return flow, false
	}
	var replacements []textReplacement
	for _, property := range properties {
		if !strings.EqualFold(property.key, "data") && !strings.EqualFold(property.key, "stringData") || property.value == "" {
			continue
		}
		if property.value[0] == '{' {
			if child, childChanged := redactKubernetesSecretFlowMap(property.value); childChanged {
				replacements = append(replacements, textReplacement{property.start, property.end, child})
			}
			continue
		}
		if property.value != redactionMarker {
			replacements = append(replacements, textReplacement{property.start, property.end, redactionMarker})
		}
	}
	return applyTextReplacements(flow, replacements), len(replacements) > 0
}

func redactKubernetesYAMLScalar(content string, valueStart int) (string, bool, bool) {
	if valueStart >= len(content) {
		return content, false, false
	}
	value := strings.TrimSpace(content[valueStart:])
	if value == "" || strings.HasPrefix(value, "#") || value == redactionMarker {
		return content, false, false
	}
	blockScalar := strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") || isEmptyYAMLValue(value)
	return content[:valueStart] + redactionMarker, true, blockScalar
}

func redactKubernetesSecretFlowMap(flow string) (string, bool) {
	if len(flow) < 2 || flow[0] != '{' || flow[len(flow)-1] != '}' {
		return flow, false
	}
	var replacements []textReplacement
	for cursor := 1; cursor < len(flow)-1; {
		for cursor < len(flow)-1 && (flow[cursor] == ' ' || flow[cursor] == '\t' || flow[cursor] == '\r' || flow[cursor] == '\n' || flow[cursor] == ',') {
			cursor++
		}
		if cursor >= len(flow)-1 {
			break
		}
		colon := findKubernetesFlowColon(flow, cursor)
		if colon < 0 {
			break
		}
		valueStart := colon + 1
		for valueStart < len(flow)-1 && isYAMLFlowSpace(flow[valueStart]) {
			valueStart++
		}
		valueEnd := findKubernetesFlowValueEnd(flow, valueStart)
		if valueEnd < valueStart {
			break
		}
		trimmedEnd := valueEnd
		for trimmedEnd > valueStart && isYAMLFlowSpace(flow[trimmedEnd-1]) {
			trimmedEnd--
		}
		if trimmedEnd <= valueStart || flow[valueStart:trimmedEnd] == redactionMarker {
			cursor = valueEnd
			continue
		}
		replacementStart, replacementEnd := unquotedYAMLFlowValue(flow, valueStart, trimmedEnd)
		if flow[replacementStart:replacementEnd] == redactionMarker {
			cursor = valueEnd
			continue
		}
		replacements = append(replacements, textReplacement{start: replacementStart, end: replacementEnd, text: redactionMarker})
		cursor = valueEnd
	}
	return applyTextReplacements(flow, replacements), len(replacements) > 0
}

func findKubernetesFlowColon(value string, start int) int {
	if colon := findYAMLFlowDelimiter(value, start, ':'); colon >= 0 && value[colon] == ':' {
		return colon
	}
	return -1
}

func findKubernetesFlowValueEnd(value string, start int) int {
	if end := findYAMLFlowDelimiter(value, start, ','); end >= 0 {
		return end
	}
	return len(value) - 1
}
