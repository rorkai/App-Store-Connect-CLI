package snitch

import (
	"strconv"
	"strings"
)

var (
	tomlCredentialName           = lazyMustCompile(`(?i)^(?:` + sensitivePrefixedName + `)$`)
	tomlMultilineCredentialStart = lazyMustCompile(`(?i)(?:^|[^-a-z0-9_])(?:` + sensitivePrefixedName + `\b|` + tomlQuotedSensitiveKey + `)[ \t]*=[ \t]*("""|''')`)
)

func redactTOMLCredentialValues(value string) (string, bool) {
	redacted := value
	changed := false
	tableSensitive := false
	for lineStart := 0; lineStart < len(redacted); {
		if sensitive, header := parseTOMLTableHeader(redacted, lineStart); header {
			tableSensitive = sensitive
			lineStart = nextTOMLLineStart(redacted, lineStart)
			continue
		}

		keyStart := skipHorizontalSpace(redacted, lineStart)
		keyEnd, sensitiveKey, validKey := parseTOMLKeyPath(redacted, keyStart)
		sensitiveKey = sensitiveKey || tableSensitive
		if !validKey {
			lineStart = nextTOMLLineStart(redacted, lineStart)
			continue
		}

		equals := skipHorizontalSpace(redacted, keyEnd)
		if equals >= len(redacted) || redacted[equals] != '=' || !sensitiveKey {
			lineStart = nextTOMLLineStart(redacted, lineStart)
			continue
		}

		valueStart := skipHorizontalSpace(redacted, equals+1)
		if valueStart >= len(redacted) || redacted[valueStart] == '\r' || redacted[valueStart] == '\n' {
			lineStart = nextTOMLLineStart(redacted, lineStart)
			continue
		}
		compositeValue := redacted[valueStart] == '{' || redacted[valueStart] == '['
		structuredKey := strings.ContainsAny(redacted[keyStart:keyEnd], `.\`)
		if !compositeValue && !structuredKey && !tableSensitive {
			lineStart = nextTOMLLineStart(redacted, lineStart)
			continue
		}
		valueEnd := findTOMLValueEnd(redacted, valueStart)
		if valueEnd <= valueStart {
			lineStart = nextTOMLLineStart(redacted, lineStart)
			continue
		}
		if redacted[valueStart:valueEnd] != redactionMarker {
			redacted = redacted[:valueStart] + redactionMarker + redacted[valueEnd:]
			changed = true
		}
		lineStart = nextTOMLLineStart(redacted, valueStart+len(redactionMarker))
	}
	return redacted, changed
}

func parseTOMLTableHeader(value string, lineStart int) (bool, bool) {
	if lineStart < 0 || lineStart >= len(value) {
		return false, false
	}
	lineEnd := lineStart + strings.IndexByte(value[lineStart:], '\n')
	if lineEnd < lineStart {
		lineEnd = len(value)
	}
	start := lineStart
	for start < lineEnd && (value[start] == ' ' || value[start] == '\t') {
		start++
	}
	arrayTable := strings.HasPrefix(value[start:lineEnd], "[[")
	if !arrayTable && (start >= lineEnd || value[start] != '[') {
		return false, false
	}
	keyStart := start + 1
	if arrayTable {
		keyStart++
	}
	keyEnd, sensitive, valid := parseTOMLKeyPath(value, keyStart)
	if !valid {
		return false, false
	}
	close := "]"
	if arrayTable {
		close = "]]"
	}
	rest := strings.TrimSpace(value[keyEnd:lineEnd])
	if !strings.HasPrefix(rest, close) {
		return false, false
	}
	if trailing := strings.TrimSpace(rest[len(close):]); trailing != "" && !strings.HasPrefix(trailing, "#") {
		return false, false
	}
	return sensitive, true
}

func parseTOMLKeyPath(value string, start int) (int, bool, bool) {
	component, componentEnd, valid := parseTOMLKey(value, start)
	if !valid {
		return start, false, false
	}
	sensitive := tomlCredentialName.MatchString(component)
	for {
		dot := skipHorizontalSpace(value, componentEnd)
		if dot >= len(value) || value[dot] != '.' {
			return componentEnd, sensitive, true
		}

		next := skipHorizontalSpace(value, dot+1)
		component, componentEnd, valid = parseTOMLKey(value, next)
		if !valid {
			return start, false, false
		}
		sensitive = sensitive || tomlCredentialName.MatchString(component)
	}
}

func parseTOMLKey(value string, start int) (string, int, bool) {
	if start < 0 || start >= len(value) {
		return "", start, false
	}
	switch value[start] {
	case '"':
		end := findTOMLQuotedStringEnd(value, start, '"')
		if end <= start {
			return "", start, false
		}
		key, err := strconv.Unquote(value[start:end])
		return key, end, err == nil
	case '\'':
		end := findTOMLQuotedStringEnd(value, start, '\'')
		if end <= start+1 || end > len(value) || value[end-1] != '\'' {
			return "", start, false
		}
		return value[start+1 : end-1], end, true
	default:
		end := start
		for end < len(value) && isTOMLBareKeyCharacter(value[end]) {
			end++
		}
		if end == start {
			return "", start, false
		}
		return value[start:end], end, true
	}
}

func isTOMLBareKeyCharacter(character byte) bool {
	return character == '_' || character == '-' || character >= 'a' && character <= 'z' ||
		character >= 'A' && character <= 'Z' || character >= '0' && character <= '9'
}

func nextTOMLLineStart(value string, start int) int {
	if start < 0 || start >= len(value) {
		return len(value)
	}
	newline := strings.IndexByte(value[start:], '\n')
	if newline < 0 {
		return len(value)
	}
	return start + newline + 1
}

func findTOMLValueEnd(value string, start int) int {
	if strings.HasPrefix(value[start:], `"""`) || strings.HasPrefix(value[start:], `'''`) {
		end := findTOMLMultilineStringEnd(value, start)
		if end < 0 {
			return len(value)
		}
		return end + 1
	}
	switch value[start] {
	case '"', '\'':
		return findTOMLQuotedStringEnd(value, start, value[start])
	case '{', '[':
		return findTOMLCompositeEnd(value, start)
	default:
		end := start
		for end < len(value) && value[end] != '#' && value[end] != '\r' && value[end] != '\n' {
			end++
		}
		for end > start && (value[end-1] == ' ' || value[end-1] == '\t') {
			end--
		}
		return end
	}
}

func findTOMLQuotedStringEnd(value string, start int, quote byte) int {
	for index := start + 1; index < len(value); index++ {
		if value[index] == '\r' || value[index] == '\n' {
			return index
		}
		if quote == '"' && value[index] == '\\' {
			index++
			continue
		}
		if value[index] == quote {
			return index + 1
		}
	}
	return len(value)
}

func findTOMLCompositeEnd(value string, start int) int {
	stack := make([]byte, 0, 4)
	stringDelimiter := ""
	for index := start; index < len(value); {
		if stringDelimiter != "" {
			if stringDelimiter[0] == '"' && value[index] == '\\' {
				index += 2
				continue
			}
			if strings.HasPrefix(value[index:], stringDelimiter) {
				index += len(stringDelimiter)
				stringDelimiter = ""
				continue
			}
			index++
			continue
		}

		if value[index] == '#' {
			for index < len(value) && value[index] != '\n' {
				index++
			}
			continue
		}
		if strings.HasPrefix(value[index:], `"""`) || strings.HasPrefix(value[index:], `'''`) {
			stringDelimiter = value[index : index+3]
			index += 3
			continue
		}
		switch value[index] {
		case '"', '\'':
			stringDelimiter = value[index : index+1]
			index++
		case '{', '[':
			stack = append(stack, value[index])
			index++
		case '}':
			if len(stack) > 0 && stack[len(stack)-1] == '{' {
				stack = stack[:len(stack)-1]
			}
			index++
			if len(stack) == 0 {
				return index
			}
		case ']':
			if len(stack) > 0 && stack[len(stack)-1] == '[' {
				stack = stack[:len(stack)-1]
			}
			index++
			if len(stack) == 0 {
				return index
			}
		default:
			index++
		}
	}
	return len(value)
}

func redactTOMLMultilineCredentials(value string) (string, bool) {
	return redactDelimitedValues(value, tomlMultilineCredentialStart, func(value string, open int) int {
		return exclusiveEnd(findTOMLMultilineStringEnd(value, open))
	})
}

func findTOMLMultilineStringEnd(value string, open int) int {
	if open < 0 || open+3 > len(value) {
		return -1
	}
	delimiter := value[open : open+3]
	if delimiter != `"""` && delimiter != `'''` {
		return -1
	}

	for index := open + 3; index+3 <= len(value); index++ {
		if delimiter == `"""` && value[index] == '\\' {
			index++
			continue
		}
		if value[index:index+3] == delimiter {
			return index + 2
		}
	}
	return -1
}
