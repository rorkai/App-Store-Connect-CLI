package snitch

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	shellAssignmentWord               = lazyMustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	sensitiveCommandSubstitutionStart = lazyMustCompile(`(?i)(?:^|\s)(?:` + sensitiveShellFlagToken + `(?:[ \t]+|[ \t]*=[ \t]*)|` + sensitivePrefixedName + `\b[ \t]*[:=][ \t]*)(\$\(|\(|\x60)`)
	envLongSplitStringOption          = lazyMustCompile(`(?i)--split-string[ \t]*=`)
)

// redactCommandScopedSensitiveFlags keeps generic credential flags scoped to
// commands that may consume their values. Text-producing commands such as
// echo and grep commonly appear in diagnostics as examples; redacting their
// prose would both corrupt useful reports and make the sanitizer surprising.
// Nested substitutions are handled before this pass, so a command such as
// echo "$(curl --user ...)" still redacts the inner command's credential.
func redactCommandScopedSensitiveFlags(value string) (string, bool) {
	result := value
	changed := false
	for start := 0; start < len(result); {
		end := findScopedSensitiveCommandEnd(result, start)
		command := result[start:end]
		if !isBenignTextCommand(command) {
			redacted, commandChanged := redactCommandScopedFlagValues(command)
			changed = changed || commandChanged
			if redacted != command {
				result = result[:start] + redacted + result[end:]
				command = redacted
			}
		}

		separator := start + len(command)
		if separator >= len(result) {
			break
		}
		start = separator + 1
		if result[separator] == '\r' && start < len(result) && result[start] == '\n' {
			start++
		}
	}
	return result, changed
}

func findScopedSensitiveCommandEnd(value string, start int) int {
	end := findShellCommandEnd(value, start)
	for end < len(value) {
		if end == 0 || (value[end-1] != '^' && value[end-1] != '`') {
			break
		}
		if value[end] == '\r' && end+1 < len(value) && value[end+1] == '\n' {
			end += 2
		} else if value[end] == '\n' {
			end++
		} else {
			break
		}
		end = findShellCommandEnd(value, end)
	}
	return end
}

func isBenignTextCommand(command string) bool {
	words := shellWordValues(splitCredentialShellWordSpans(command))
	return credentialCommandIndex(words, "echo", "printf", "grep", "rg", "ripgrep") >= 0
}

// redactShellCommands applies redact to each command of value. Commands end at
// a newline or a ;, & or | operator outside quotes and parentheses.
func redactShellCommands(value string, redact func(command string) (string, bool)) (string, bool) {
	result := value
	changed := false
	for start := 0; start < len(result); {
		end := findShellCommandEnd(result, start)
		command := result[start:end]
		if next, commandChanged := redact(command); commandChanged {
			result = result[:start] + next + result[end:]
			command = next
			changed = true
		}

		separator := start + len(command)
		if separator >= len(result) {
			break
		}
		start = separator + 1
		if result[separator] == '\r' && start < len(result) && result[start] == '\n' {
			start++
		}
	}
	return result, changed
}

// redactCommandFrom redacts command from its start-th byte, the first byte of
// the program word, so words before the program are never treated as options.
func redactCommandFrom(command string, start int, redact func(string) (string, bool)) (string, bool) {
	redacted, changed := redact(command[start:])
	if !changed {
		return command, false
	}
	return command[:start] + redacted, true
}

func shellWordValues(spans []credentialShellWord) []string {
	words := make([]string, 0, len(spans))
	for _, span := range spans {
		words = append(words, span.value)
	}
	return words
}

// credentialCommandIndex returns the index of the first word that runs one of
// names after only assignments, shell keywords and transparent wrappers, or -1.
func credentialCommandIndex(words []string, names ...string) int {
	for index, word := range words {
		if slices.Contains(names, commandBaseName(word)) && isCredentialCommandPrefix(words[:index]) {
			return index
		}
	}
	return -1
}

func quoteFlagAlternation(flags []string) string {
	escapedFlags := make([]string, 0, len(flags))
	for _, flag := range flags {
		escapedFlags = append(escapedFlags, regexp.QuoteMeta(flag))
	}
	return strings.Join(escapedFlags, "|")
}

func newCommandCredentialFlagPatternWithSuffix(suffix string, flags ...string) *lazyRegexp {
	return lazyMustCompile(`(^|[ \t]|\\\r?\n)(-(?:` + quoteFlagAlternation(flags) + `)` + suffix + `(?:` + shellCommandPathSeparator + `|[ \t]*=[ \t]*))(?:\[REDACTED(?: PRIVATE KEY)?\]|` + escapeAwareQuotedValue + `|` + unterminatedQuotedValue + `|` + commandFlagUnquotedValue + `)`)
}

func newCommandShortCredentialFlagPattern(flags ...string) *lazyRegexp {
	return lazyMustCompile(`(^|[ \t]|\\\r?\n)(-(?:` + quoteFlagAlternation(flags) + `)(?:(?:[ \t]*=[ \t]*|` + shellCommandPathSeparator + `))?)(?:\[REDACTED(?: PRIVATE KEY)?\]|` + commandShortShellWord + `|` + unterminatedQuotedValue + `)`)
}

func newCommandCredentialFlagValueStartPattern(flags ...string) *lazyRegexp {
	return lazyMustCompile(`(^|[ \t]|\\\r?\n)-(?:` + quoteFlagAlternation(flags) + `)(?:` + shellCommandPathSeparator + `|[ \t]*=[ \t]*)`)
}

func advanceSpansPast(spans []credentialShellWord, index, end int) int {
	for index+1 < len(spans) && spans[index+1].start < end {
		index++
	}
	return index
}

// redactCommandCredentialFlagValuesMatching redacts the shell word after each
// match of pattern, or only the words isSecret accepts when it is not nil.
func redactCommandCredentialFlagValuesMatching(command string, pattern *lazyRegexp, isSecret func(string) bool) (string, bool) {
	result := command
	changed := false
	for searchStart := 0; searchStart < len(result); {
		match := pattern.FindStringIndex(result[searchStart:])
		if match == nil {
			break
		}
		valueStart := searchStart + match[1]
		valueEnd := findCredentialShellWordEnd(result, valueStart)
		if valueEnd <= valueStart {
			searchStart = valueStart
			continue
		}
		if result[valueStart:valueEnd] == redactionMarker || isSecret != nil && !isSecret(result[valueStart:valueEnd]) {
			searchStart = valueEnd
			continue
		}
		result = result[:valueStart] + redactionMarker + result[valueEnd:]
		searchStart = valueStart + len(redactionMarker)
		changed = true
	}
	return result, changed
}

func redactCommandCredentialOptionValues(command string, optionTakesArg func(string) bool, options ...string) (string, bool) {
	spans := splitCredentialShellWordSpans(command)
	replacements := make([]textReplacement, 0, 2)
	for index := 0; index < len(spans); index++ {
		span := spans[index]
		if span.start < len(command) && command[span.start] == '#' {
			break
		}
		option := normalizeCredentialShellOptionToken(command[span.start:span.end])
		if option == "--" {
			break
		}

		matchedOption := ""
		attached := false
		for _, name := range options {
			for _, dashes := range []string{"-", "--"} {
				candidate := dashes + name
				if option == candidate {
					matchedOption = candidate
					break
				}
				if strings.HasPrefix(option, candidate+"=") {
					matchedOption = candidate
					attached = true
					break
				}
			}
			if matchedOption != "" {
				break
			}
		}
		if matchedOption == "" {
			if optionTakesArg != nil && optionTakesArg(option) && !strings.Contains(option, "=") && index+1 < len(spans) {
				argumentSpan := spans[index+1]
				if argumentSpan.start < len(command) && command[argumentSpan.start] == '#' {
					break
				}
				argumentEnd := findCredentialShellWordEnd(command, argumentSpan.start)
				index = advanceSpansPast(spans, index+1, argumentEnd)
			}
			continue
		}

		argumentSpanIndex := index
		if !attached {
			if index+1 >= len(spans) || (spans[index+1].start < len(command) && command[spans[index+1].start] == '#') {
				continue
			}
			argumentSpanIndex = index + 1
		}
		argumentEnd := findCredentialShellWordEnd(command, spans[argumentSpanIndex].start)
		rawArgument := command[spans[argumentSpanIndex].start:argumentEnd]
		contentStart, contentEnd := credentialShellWordContentSpan(rawArgument)
		if attached {
			content := rawArgument[contentStart:contentEnd]
			separator := strings.IndexByte(content, '=')
			if separator < 0 {
				replacements = append(replacements, textReplacement{spans[argumentSpanIndex].start, argumentEnd, redactionMarker})
				continue
			}
			if content[separator+1:] == redactionMarker {
				continue
			}
			replacements = append(replacements, textReplacement{spans[argumentSpanIndex].start + contentStart + separator + 1, spans[argumentSpanIndex].start + contentEnd, redactionMarker})
		} else if rawArgument[contentStart:contentEnd] != redactionMarker {
			replacements = append(replacements, textReplacement{spans[argumentSpanIndex].start, argumentEnd, redactionMarker})
		}
		index = advanceSpansPast(spans, argumentSpanIndex, argumentEnd)
	}

	return applyTextReplacements(command, replacements), len(replacements) > 0
}

func normalizeCredentialShellOptionToken(raw string) string {
	var result strings.Builder
	result.Grow(len(raw))
	var quote byte
	ansiCQuote := false
	for index := 0; index < len(raw); index++ {
		character := raw[index]
		if quote == '\'' {
			if ansiCQuote && character == '\\' {
				decoded, _, tail, err := strconv.UnquoteChar(raw[index:], '\'')
				if err == nil {
					result.WriteRune(decoded)
					index += len(raw[index:]) - len(tail) - 1
					continue
				}
			}
			if character == '\'' {
				quote = 0
				ansiCQuote = false
			} else {
				result.WriteByte(character)
			}
			continue
		}
		if quote == '"' {
			if character == '"' {
				quote = 0
				continue
			}
			if character == '\\' && index+1 < len(raw) && strings.ContainsRune("$`\"\\\n", rune(raw[index+1])) {
				index++
				if raw[index] != '\n' {
					result.WriteByte(raw[index])
				}
				continue
			}
			result.WriteByte(character)
			continue
		}
		if character == '$' && index+1 < len(raw) && (raw[index+1] == '\'' || raw[index+1] == '"') {
			continue
		}
		switch character {
		case '\'', '"':
			quote = character
			ansiCQuote = character == '\'' && index > 0 && raw[index-1] == '$'
		case '\\':
			if index+1 < len(raw) {
				index++
				if raw[index] != '\n' {
					result.WriteByte(raw[index])
				}
			}
		default:
			result.WriteByte(character)
		}
	}
	return result.String()
}

func credentialShellArgumentEnd(command string, span credentialShellWord) int {
	end := findCredentialShellWordEnd(command, span.start)
	if end < span.end {
		return span.end
	}
	return end
}

func findCredentialShellWordEnd(value string, start int) int {
	var quote byte
	for index := start; index < len(value); index++ {
		if quote != 0 {
			if value[index] == '\\' && quote == '"' && index+1 < len(value) {
				index++
				continue
			}
			if value[index] == quote {
				quote = 0
			}
			continue
		}
		if value[index] == '\\' && index+1 < len(value) {
			index++
			continue
		}
		if value[index] == '\'' || value[index] == '"' {
			quote = value[index]
			continue
		}

		open := -1
		switch {
		case value[index] == '$' && index+1 < len(value) && value[index+1] == '(':
			open = index
		case value[index] == '`':
			open = index
		case (value[index] == '<' || value[index] == '>') && index+1 < len(value) && value[index+1] == '(':
			open = index + 1
		case value[index] == '(' && (index == start || !strings.ContainsRune(" \t\r\n;&|<>()", rune(value[index-1]))):
			open = index
		}
		if open >= 0 {
			if close := findShellCommandSubstitutionEnd(value, open); close >= 0 {
				index = close
				continue
			}
			return len(value)
		}

		if strings.ContainsRune(" \t\r\n;&|<>()", rune(value[index])) {
			return index
		}
	}
	return len(value)
}

// redactNamedCommandArguments redacts the arguments of every command that runs
// name: first values attached to the short flags in attachedFlags (-pSECRET),
// then the values pattern matches.
func redactNamedCommandArguments(name, attachedFlags string, pattern *lazyRegexp) func(string) (string, bool) {
	return func(value string) (string, bool) {
		return redactNamedCommand(value, name, func(command string) (string, bool) {
			if attachedFlags == "" {
				next := pattern.ReplaceAllString(command, `${1}${2}`+redactionMarker)
				return next, next != command
			}
			return redactFlagArguments(command, attachedFlags, pattern)
		})
	}
}

func redactNamedCommand(value, name string, redact func(string) (string, bool)) (string, bool) {
	return redactShellCommands(value, func(command string) (string, bool) {
		commandStart, ok := namedCredentialCommandStart(command, name)
		if !ok {
			return command, false
		}
		return redactCommandFrom(command, commandStart, redact)
	})
}

// redactFlagArguments redacts the values attached to the short flags in
// attachedFlags (-pSECRET), then the values pattern matches.
func redactFlagArguments(command, attachedFlags string, pattern *lazyRegexp) (string, bool) {
	redacted, _ := redactAttachedShortCredentialArguments(command, attachedFlags)
	redacted = pattern.ReplaceAllString(redacted, `${1}${2}`+redactionMarker)
	return redacted, redacted != command
}

func redactAttachedShortCredentialArguments(command, flags string) (string, bool) {
	result := command
	changed := false
	for index := 0; index < len(result); {
		if strings.ContainsRune(" \t\r\n;&|<>()", rune(result[index])) {
			index++
			continue
		}
		end := findCredentialShellWordEnd(result, index)
		if end <= index {
			index++
			continue
		}
		word := result[index:end]
		if len(word) <= 2 || word[0] != '-' || word[1] == '-' || !strings.ContainsRune(flags, rune(word[1])) {
			index = end
			continue
		}
		valueStart := 2
		if word[valueStart] == '=' {
			valueStart++
		}
		if valueStart >= len(word) || word[valueStart:] == redactionMarker {
			index = end
			continue
		}
		redacted := word[:valueStart] + redactionMarker
		result = result[:index] + redacted + result[end:]
		index += len(redacted)
		changed = true
	}
	return result, changed
}

func namedCredentialCommandStart(command, commandName string) (int, bool) {
	spans := splitCredentialShellWordSpans(command)
	words := shellWordValues(spans)
	index := credentialCommandIndex(words, commandName, commandName+".exe")
	if index < 0 {
		return 0, false
	}
	return spans[index].start, true
}

func commandBaseName(word string) string {
	prefix := strings.ToLower(strings.Trim(word, `"'`))
	if strings.HasPrefix(prefix, "((") {
		return prefix
	}
	if assignment := strings.Index(prefix, "=("); assignment > 0 && isCredentialShellIdentifier(prefix[:assignment]) {
		return prefix
	}
	prefix = strings.TrimLeft(prefix, "(")
	prefix = strings.TrimRight(prefix, ")")
	windowsPath := (len(prefix) >= 3 && prefix[0] >= 'a' && prefix[0] <= 'z' && prefix[1] == ':' && (prefix[2] == '\\' || prefix[2] == '/')) ||
		strings.HasPrefix(prefix, `\\`) || (strings.HasSuffix(prefix, ".exe") && strings.Contains(prefix, `\`))
	if windowsPath {
		if separator := strings.LastIndexAny(prefix, `/\\`); separator >= 0 {
			prefix = prefix[separator+1:]
		}
	} else if separator := strings.LastIndex(prefix, "/"); separator >= 0 {
		prefix = prefix[separator+1:]
	}
	if !windowsPath {
		var unescaped strings.Builder
		unescaped.Grow(len(prefix))
		for index := 0; index < len(prefix); index++ {
			if prefix[index] == '\\' && index+1 < len(prefix) {
				index++
			}
			unescaped.WriteByte(prefix[index])
		}
		prefix = unescaped.String()
	}
	return prefix
}

func normalizeCredentialCommand(command string) string {
	normalized := strings.NewReplacer("\\\r\n", " ", "\\\n", " ").Replace(command)
	return envLongSplitStringOption.ReplaceAllString(normalized, "-S ")
}

func credentialCommandWords(command string) []string {
	words := splitCredentialShellWords(normalizeCredentialCommand(command))
	for index := 0; index < len(words); index++ {
		if commandBaseName(words[index]) != "env" || !isCredentialCommandPrefix(words[:index]) {
			continue
		}
		for optionIndex := index + 1; optionIndex < len(words); {
			word := strings.Trim(words[optionIndex], `"'`)
			if shellAssignmentWord.MatchString(word) {
				optionIndex++
				continue
			}
			if option, inner, attached := envSplitStringOption(word); option != "" {
				words[optionIndex] = option
				if attached {
					innerWords := splitCredentialShellWords(inner)
					words = append(words[:optionIndex+1], append(innerWords, words[optionIndex+1:]...)...)
				} else if optionIndex+1 < len(words) {
					innerWords := splitCredentialShellWords(words[optionIndex+1])
					words = append(words[:optionIndex+1], append(innerWords, words[optionIndex+2:]...)...)
				}
				break
			}
			if len(word) < 2 || word[0] != '-' || word == "-" {
				break
			}
			_, _, requiresArgument, allowed := envOptions.option(word)
			if !allowed {
				break
			}
			optionIndex++
			if requiresArgument {
				optionIndex++
			}
		}
	}
	return words
}

func envSplitStringOption(option string) (string, string, bool) {
	if option == "--split-string" {
		return "-S", "", false
	}
	if len(option) < 2 || option[0] != '-' || option[1] == '-' {
		return "", "", false
	}
	for index := 1; index < len(option); index++ {
		switch option[index] {
		case 'i', 'v':
			continue
		case 'S':
			return option[:index+1], option[index+1:], index+1 < len(option)
		default:
			return "", "", false
		}
	}
	return "", "", false
}

type credentialShellWord struct {
	value        string
	start        int
	end          int
	contentStart int
	contentEnd   int
}

func splitCredentialShellWords(value string) []string {
	return shellWordValues(splitCredentialShellWordSpans(value))
}

func splitCredentialShellWordSpans(value string) []credentialShellWord {
	words := make([]credentialShellWord, 0, len(strings.Fields(value)))
	var word strings.Builder
	var quote byte
	started := false
	wordStart := 0
	flush := func(end int) {
		if !started {
			return
		}
		contentStart, contentEnd := credentialShellWordContentSpan(value[wordStart:end])
		words = append(words, credentialShellWord{
			value:        word.String(),
			start:        wordStart,
			end:          end,
			contentStart: wordStart + contentStart,
			contentEnd:   wordStart + contentEnd,
		})
		word.Reset()
		started = false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if !started && character != ' ' && character != '\t' && character != '\r' && character != '\n' {
			wordStart = index
		}
		switch {
		case character == '\\' && quote != '\'' && index+1 < len(value) && value[index+1] == '\n':
			index++
		case character == '\\' && quote != '\'' && index+2 < len(value) && value[index+1] == '\r' && value[index+2] == '\n':
			index += 2
		case character == '\\' && quote != '\'' && index+1 < len(value):
			started = true
			word.WriteByte(character)
			index++
			word.WriteByte(value[index])
		case quote == '\'' && character == '\'':
			quote = 0
		case quote == '"' && character == '"':
			quote = 0
		case quote == 0 && (character == '\'' || character == '"'):
			started = true
			quote = character
		case quote == 0 && (character == ' ' || character == '\t' || character == '\r' || character == '\n'):
			flush(index)
		default:
			started = true
			word.WriteByte(character)
		}
	}
	flush(len(value))
	return words
}

func credentialShellWordContentSpan(raw string) (int, int) {
	quoteStart := 0
	if len(raw) >= 3 && raw[0] == '$' && (raw[1] == '\'' || raw[1] == '"') {
		quoteStart = 1
	}
	if len(raw)-quoteStart < 2 || (raw[quoteStart] != '\'' && raw[quoteStart] != '"') {
		return 0, len(raw)
	}
	quote := raw[quoteStart]
	for index := quoteStart + 1; index < len(raw); index++ {
		if quote == '"' && raw[index] == '\\' && index+1 < len(raw) {
			index++
			continue
		}
		if raw[index] != quote {
			continue
		}
		if index == len(raw)-1 {
			return quoteStart + 1, index
		}
		return 0, len(raw)
	}
	return 0, len(raw)
}

var (
	credentialStdinFlag  = lazyMustCompile(`(?i)^--?(?:(?:[a-z0-9]+-)*(?:token|password|passphrase|passwd|secret|key)-stdin(?:=.*)?|with-token)$`)
	shellVariableWord    = lazyMustCompile(`^"?\$(?:\{\w+\}|\w+(?::\w+)?|\([^()]*\))"?$`)
	printfDirectives     = lazyMustCompile(`^(?:%[sb]|\\[nr])+$`)
	shellHereString      = lazyMustCompile(`<<<[ \t]*`)
	shellHereDocument    = lazyMustCompile(`<<(-?)[ \t]*["'\\]?(\w+)["']?`)
	literalOutputOptions = []string{"-n", "-e", "-E", "-ne", "-en", "--", "-NoNewline"}
)

// redactCredentialStdin redacts the literal text that a pipeline feeds to a
// command that reads a credential from stdin, such as
// asc cloudkit auth login --token-stdin: the arguments of echo or printf, a
// here-string and a here-document.
func redactCredentialStdin(value string) (string, bool) {
	result, changed := value, false
	for start := 0; start < len(result); {
		commands, end := shellPipeline(result, start)
		if slices.ContainsFunc(commands, func(command [2]int) bool { return readsCredentialStdin(result[command[0]:command[1]]) }) {
			replacements := credentialStdinLiterals(result, commands, end)
			size := len(result)
			result = applyTextReplacements(result, replacements)
			changed = changed || len(replacements) > 0
			end += len(result) - size
		}
		start = max(end, start) + 1
	}
	return result, changed
}

// shellPipeline returns the span of each command of the pipeline at start and
// the end of the last one.
func shellPipeline(value string, start int) ([][2]int, int) {
	var commands [][2]int
	for {
		end := findShellCommandEnd(value, start)
		commands = append(commands, [2]int{start, end})
		if end >= len(value) || value[end] != '|' || strings.HasPrefix(value[end:], "||") {
			return commands, end
		}
		start = end + 1
		if start < len(value) && value[start] == '&' {
			start++
		}
		for start < len(value) && strings.IndexByte(" \t\r\n", value[start]) >= 0 {
			start++
		}
	}
}

func readsCredentialStdin(command string) bool {
	words := splitCredentialShellWords(command)
	return !isBenignTextCommand(command) && (slices.ContainsFunc(words, credentialStdinFlag.MatchString) ||
		slices.Contains(words, "--value-stdin") && secretMarkerPattern.MatchString(command))
}

func credentialStdinLiterals(value string, commands [][2]int, end int) []textReplacement {
	var replacements []textReplacement
	redact := func(start, end int) {
		text := value[start:end]
		if text != "" && text != redactionMarker && !shellVariableWord.MatchString(text) {
			replacements = append(replacements, textReplacement{start, end, redactionMarker})
		}
	}
	for index, span := range commands {
		command := value[span[0]:span[1]]
		if here := shellHereString.FindStringIndex(command); here != nil {
			redact(span[0]+here[1], span[0]+findCredentialShellWordEnd(command, here[1]))
			continue
		}
		if index == len(commands)-1 {
			break
		}
		words := splitCredentialShellWordSpans(command)
		if len(words) == 1 && strings.ContainsRune(`"'`, rune(command[words[0].start])) {
			redact(span[0]+words[0].start, span[0]+words[0].end)
			continue
		}
		first := slices.IndexFunc(words, func(word credentialShellWord) bool {
			return slices.Contains([]string{"echo", "printf", "write-output"}, strings.ToLower(commandBaseName(word.value)))
		}) + 1
		if first == 0 {
			continue
		}
		for first < len(words) && slices.Contains(literalOutputOptions, words[first].value) {
			first++
		}
		if first+1 < len(words) && printfDirectives.MatchString(words[first].value) {
			first++
		}
		if first < len(words) {
			redact(span[0]+words[first].start, span[0]+words[len(words)-1].end)
		}
	}

	pipeline := value[commands[0][0]:end]
	here := shellHereDocument.FindStringSubmatch(strings.ReplaceAll(pipeline, "<<<", "   "))
	if here == nil || end >= len(value) || value[end] != '\n' && value[end] != '\r' {
		return replacements
	}
	bodyStart := end + strings.IndexByte(value[end:], '\n') + 1
	bodyEnd := bodyStart
	for _, line := range strings.SplitAfter(value[bodyStart:], "\n") {
		content, _ := splitLineEnding(line)
		if here[1] != "" {
			content = strings.TrimLeft(content, "\t")
		}
		if content == here[2] {
			break
		}
		bodyEnd += len(line)
	}
	if body := strings.TrimRight(value[bodyStart:bodyEnd], "\r\n"); body != "" {
		redact(bodyStart, bodyStart+len(body))
	}
	return replacements
}
