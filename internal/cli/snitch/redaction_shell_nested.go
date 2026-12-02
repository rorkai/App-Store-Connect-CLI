package snitch

import "strings"

func redactShellCommandSubstitutionContents(value string, depth int) (string, bool) {
	return redactNestedShellCommands(value, depth, true, shellCommandSubstitutionStart)
}

// shellCommandSubstitutionStart returns the opening parenthesis or backtick of
// a command or process substitution at index and the start of its command,
// or -1 and -1.
func shellCommandSubstitutionStart(value string, index int) (int, int) {
	switch {
	case value[index] == '$' && index+1 < len(value) && value[index+1] == '(' &&
		(index+2 >= len(value) || value[index+2] != '('):
		return index, index + 2
	case value[index] == '`' && isShellBacktickSubstitutionStart(value, index):
		return index, index + 1
	case (value[index] == '<' || value[index] == '>') && index+1 < len(value) && value[index+1] == '(':
		return index + 1, index + 2
	case value[index] == '(' && (index+1 >= len(value) || value[index+1] != '(') &&
		(index == 0 || !strings.ContainsRune("$<>=()", rune(value[index-1]))) &&
		!isWithinShellArithmeticExpression(value, index) && !isWithinShellArraySubscript(value, index):
		return index, index + 1
	}
	return -1, -1
}

// readShellQuoting reads value[index] while quote is the open quote, or 0. It
// returns the index of the last byte read, which includes an escaped byte, the
// open quote, and whether the byte was quoted, escaped or a quote.
func readShellQuoting(value string, index int, quote byte) (int, byte, bool) {
	switch {
	case quote == '\'':
		if value[index] == '\'' {
			quote = 0
		}
		return index, quote, true
	case value[index] == '\\':
		return index + 1, quote, true
	case quote != 0:
		if value[index] == quote {
			quote = 0
		}
		return index, quote, true
	case value[index] == '\'' || value[index] == '"' || value[index] == '`':
		return index, value[index], true
	}
	return index, quote, false
}

func isWithinShellArithmeticExpression(value string, position int) bool {
	var quote byte
	var quoting bool
	for index := 0; index < position; index++ {
		if index, quote, quoting = readShellQuoting(value, index, quote); quoting {
			continue
		}

		open := -1
		if value[index] == '$' && index+2 < position && value[index+1] == '(' && value[index+2] == '(' {
			open = index
		} else if value[index] == '(' && index+1 < position && value[index+1] == '(' {
			open = index
		}
		if open < 0 {
			continue
		}
		close := findShellCommandSubstitutionEnd(value, open)
		if close >= position {
			return true
		}
		if close >= 0 {
			index = close
		}
	}
	return false
}

func isWithinShellArraySubscript(value string, position int) bool {
	type subscript struct {
		fishSlice bool
	}
	openers := make([]subscript, 0, 2)
	closedFishSlice := make(map[int]bool)
	var quote byte
	var quoting bool
	for index := 0; index < position; index++ {
		if index, quote, quoting = readShellQuoting(value, index, quote); quoting {
			continue
		}
		switch value[index] {
		case '[':
			identifierStart := index
			for identifierStart > 0 {
				character := value[identifierStart-1]
				if !isCredentialShellIdentifierStart(character) && (character < '0' || character > '9') {
					break
				}
				identifierStart--
			}
			fishSlice := identifierStart > 0 && value[identifierStart-1] == '$'
			if !fishSlice && index > 0 && value[index-1] == ']' {
				fishSlice = closedFishSlice[index-1]
			}
			openers = append(openers, subscript{fishSlice: fishSlice})
		case ']':
			if len(openers) > 0 {
				closedFishSlice[index] = openers[len(openers)-1].fishSlice
				openers = openers[:len(openers)-1]
			}
		}
	}
	if len(openers) == 0 {
		return false
	}
	return !openers[len(openers)-1].fishSlice
}

func redactShellSubshellGroupContents(value string, depth int) (string, bool) {
	return redactNestedShellCommands(value, depth, false, func(value string, index int) (int, int) {
		if value[index] != '(' || !isShellSubshellGroupStart(value, index) {
			return -1, -1
		}
		return index, index + 1
	})
}

// redactNestedShellCommands redacts, one nesting level deeper, the command
// inside each construct that start finds outside single quotes, and inside
// double quotes when inDoubleQuotes is set.
func redactNestedShellCommands(value string, depth int, inDoubleQuotes bool, start func(value string, index int) (open, contentStart int)) (string, bool) {
	result := value
	changed := false
	var quote byte
	for index := 0; index < len(result); index++ {
		switch quote {
		case '\'':
			if result[index] == '\'' {
				quote = 0
			}
			continue
		case '"':
			if result[index] == '"' {
				quote = 0
				continue
			}
			if !inDoubleQuotes {
				continue
			}
		}
		if result[index] == '\\' {
			index++
			continue
		}
		if result[index] == '"' {
			quote = '"'
			continue
		}
		if quote == 0 && result[index] == '\'' {
			quote = '\''
			continue
		}
		open, contentStart := start(result, index)
		if open < 0 {
			continue
		}
		close := findShellCommandSubstitutionEnd(result, open)
		if close < contentStart {
			continue
		}
		redacted, innerChanged := redactSensitiveTextDepth(result[contentStart:close], depth+1)
		if innerChanged {
			result = result[:contentStart] + redacted + result[close:]
			close = contentStart + len(redacted)
			changed = true
		}
		index = close
	}
	return result, changed
}

func isShellSubshellGroupStart(value string, index int) bool {
	if index < 0 || index >= len(value) || value[index] != '(' {
		return false
	}
	if index+1 < len(value) && value[index+1] == '(' {
		return false
	}
	if index > 0 {
		previous := value[index-1]
		if previous == '$' || previous == '<' || previous == '>' || previous == '(' {
			return false
		}
		if strings.ContainsRune(";&|{!", rune(previous)) {
			return true
		}
		if !strings.ContainsRune(" \t\r\n", rune(previous)) {
			return false
		}
		if previous == '\r' || previous == '\n' {
			return true
		}
		wordEnd := index - 1
		for wordEnd >= 0 && (value[wordEnd] == ' ' || value[wordEnd] == '\t') {
			wordEnd--
		}
		if wordEnd < 0 || value[wordEnd] == '\r' || value[wordEnd] == '\n' || strings.ContainsRune(";&|{!", rune(value[wordEnd])) {
			return true
		}
		wordStart := wordEnd
		for wordStart > 0 && !strings.ContainsRune(" \t\r\n;&|{!", rune(value[wordStart-1])) {
			wordStart--
		}
		switch value[wordStart : wordEnd+1] {
		case "if", "then", "elif", "while", "until", "do", "else":
			return true
		default:
			return isShellFunctionSubshellBodyPrefix(value[:index])
		}
	}
	return true
}

func isShellFunctionSubshellBodyPrefix(value string) bool {
	words := splitCredentialShellWords(value)
	if len(words) == 0 {
		return false
	}
	last := strings.Trim(words[len(words)-1], `"'`)
	if strings.HasSuffix(last, "()") && isCredentialShellIdentifier(strings.TrimSuffix(last, "()")) {
		return true
	}
	if len(words) >= 2 && last == "()" && isCredentialShellIdentifier(strings.Trim(words[len(words)-2], `"'`)) {
		return true
	}
	return len(words) >= 2 && strings.Trim(words[len(words)-2], `"'`) == "function" && isCredentialShellIdentifier(last)
}

func isShellBacktickSubstitutionStart(value string, index int) bool {
	if index == 0 {
		return true
	}
	return strings.ContainsRune(" \t\r\n=([{,:;|&\"", rune(value[index-1]))
}

func redactEnvSplitCommandStrings(value string, depth int) (string, bool) {
	return redactShellCommands(value, func(command string) (string, bool) {
		contentStart, contentEnd, ok := envSplitCommandStringSpan(command)
		if !ok {
			return command, false
		}
		inner := command[contentStart:contentEnd]
		redacted, innerChanged := redactSensitiveTextDepth(inner, depth+1)
		if !innerChanged && strings.Contains(inner, `\`) {
			if _, innerChanged = redactSensitiveTextDepth(decodeEnvSplitStringForRedaction(inner), depth+1); innerChanged {
				redacted = redactionMarker
			}
		}
		return command[:contentStart] + redacted + command[contentEnd:], innerChanged
	})
}

func envSplitCommandStringSpan(command string) (int, int, bool) {
	spans := splitCredentialShellWordSpans(command)
	words := shellWordValues(spans)
	index := credentialCommandIndex(words, "env")
	if index < 0 {
		return 0, 0, false
	}
	for optionIndex := index + 1; optionIndex < len(words); {
		option := strings.Trim(words[optionIndex], `"'`)
		if shellAssignmentWord.MatchString(option) {
			optionIndex++
			continue
		}
		if option == "--split-string" {
			if optionIndex+1 >= len(spans) {
				return 0, 0, false
			}
			span := spans[optionIndex+1]
			return span.contentStart, span.contentEnd, true
		}
		if strings.HasPrefix(option, "--split-string=") {
			return attachedEnvSplitStringSpan(command, spans[optionIndex], "--split-string=")
		}
		if splitOption, _, attached := envSplitStringOption(option); splitOption != "" {
			if attached {
				return attachedEnvSplitStringSpan(command, spans[optionIndex], "S")
			}
			if optionIndex+1 >= len(spans) {
				return 0, 0, false
			}
			span := spans[optionIndex+1]
			return span.contentStart, span.contentEnd, true
		}
		if len(option) < 2 || option[0] != '-' || option == "-" {
			break
		}
		_, _, requiresArgument, allowed := envOptions.option(option)
		if !allowed {
			break
		}
		optionIndex++
		if requiresArgument {
			optionIndex++
		}
	}
	return 0, 0, false
}

func attachedEnvSplitStringSpan(command string, span credentialShellWord, marker string) (int, int, bool) {
	raw := command[span.start:span.end]
	markerIndex := strings.Index(raw, marker)
	if markerIndex < 0 {
		return 0, 0, false
	}
	payloadStart := markerIndex + len(marker)
	if payloadStart >= len(raw) {
		return 0, 0, false
	}
	contentStart, contentEnd := credentialShellWordContentSpan(raw[payloadStart:])
	return span.start + payloadStart + contentStart, span.start + payloadStart + contentEnd, true
}

func decodeEnvSplitStringForRedaction(value string) string {
	var decoded strings.Builder
	decoded.Grow(len(value))
	for index := 0; index < len(value); index++ {
		if value[index] != '\\' || index+1 >= len(value) {
			decoded.WriteByte(value[index])
			continue
		}
		index++
		switch value[index] {
		case '_':
			decoded.WriteByte(' ')
		case 'n':
			decoded.WriteByte('\n')
		case 't':
			decoded.WriteByte('\t')
		default:
			decoded.WriteByte(value[index])
		}
	}
	return decoded.String()
}

func redactShellCommandStrings(value string, depth int) (string, bool) {
	return redactShellCommands(value, func(command string) (string, bool) {
		contentStart, contentEnd, ok := shellCommandStringSpan(command)
		if !ok {
			return command, false
		}
		redacted, changed := redactSensitiveTextDepth(command[contentStart:contentEnd], depth+1)
		return command[:contentStart] + redacted + command[contentEnd:], changed
	})
}

// eval is a shell builtin whose arguments are joined and executed as a new
// command. Unlike sh -c, its command text is often quoted, so the ordinary
// quote-aware substitution pass intentionally leaves it untouched. Redact
// each eval argument recursively while preserving its quoting and spacing.
func redactEvalCommandStrings(value string, depth int) (string, bool) {
	return redactShellCommands(value, func(command string) (string, bool) {
		spans := splitCredentialShellWordSpans(command)
		words := shellWordValues(spans)
		evalIndex := credentialCommandIndex(words, "eval")
		if evalIndex < 0 {
			return command, false
		}
		var replacements []textReplacement
		for _, span := range spans[evalIndex+1:] {
			inner := command[span.contentStart:span.contentEnd]
			if redacted, changed := redactSensitiveTextDepth(inner, depth+1); changed && redacted != inner {
				replacements = append(replacements, textReplacement{span.contentStart, span.contentEnd, redacted})
			}
		}
		return applyTextReplacements(command, replacements), len(replacements) > 0
	})
}

// launchctl submit -p supplies the executable separately from the argv passed
// after --. The first word after -- is argv[0], not an argument to the
// executable. Command-specific redactors therefore cannot see the real
// command boundary in the original text (for example, docker's login flags
// appear after a second `docker` word). Redact a synthetic command containing
// the executable and its arguments, then splice only the argument suffix back
// into the original text so formatting and argv[0] remain unchanged.
func redactLaunchctlSubmitEmbeddedCommands(value string, depth int) (string, bool) {
	return redactShellCommands(value, func(command string) (string, bool) {
		return redactLaunchctlSubmitEmbeddedCommand(command, depth)
	})
}

func redactLaunchctlSubmitEmbeddedCommand(command string, depth int) (string, bool) {
	spans := splitCredentialShellWordSpans(command)
	words := shellWordValues(spans)

	for launchctlIndex, word := range words {
		if commandBaseName(word) != "launchctl" || !isCredentialCommandPrefix(words[:launchctlIndex]) {
			continue
		}
		if launchctlIndex+1 >= len(words) || strings.Trim(words[launchctlIndex+1], `"'`) != "submit" {
			continue
		}

		offset := launchctlIndex + 2
		executableOffset, separatorOffset, _, ok := parseLaunchctlSubmitArgs(words[offset:], false)
		if !ok {
			return command, false
		}
		if executableOffset < 0 || separatorOffset < 0 {
			continue
		}
		executableIndex := offset + executableOffset
		separatorIndex := offset + separatorOffset
		if separatorIndex+1 >= len(spans) {
			continue
		}

		argv0Index := separatorIndex + 1
		payloadStart := spans[argv0Index].end
		if payloadStart >= len(command) || strings.TrimSpace(command[payloadStart:]) == "" {
			continue
		}
		rawExecutable := command[spans[executableIndex].start:spans[executableIndex].end]
		effectivePrefix := rawExecutable + " "
		effective := effectivePrefix + command[payloadStart:]
		// OpenSSL supports argv[0]-selected commands. When launchctl's argv[0]
		// is itself a known OpenSSL subcommand, retain it in the synthetic
		// command; arbitrary argv[0] values are skipped as normal process names.
		if commandBaseName(words[executableIndex]) == "openssl" || commandBaseName(words[executableIndex]) == "openssl.exe" {
			if isOpenSSLSubcommandName(words[argv0Index]) {
				rawArgv0 := command[spans[argv0Index].start:spans[argv0Index].end]
				effectivePrefix += rawArgv0 + " "
				effective = effectivePrefix + command[payloadStart:]
			}
		}
		redactedEffective, effectiveChanged := redactSensitiveTextDepth(effective, depth+1)
		if !effectiveChanged {
			continue
		}
		if redactedEffective == redactionMarker {
			return command[:payloadStart] + redactionMarker, true
		}
		if len(redactedEffective) < len(effectivePrefix) {
			continue
		}
		redactedSuffix := redactedEffective[len(effectivePrefix):]
		return command[:payloadStart] + redactedSuffix, true
	}
	return command, false
}

func shellCommandStringSpan(command string) (int, int, bool) {
	spans := splitCredentialShellWordSpans(command)
	words := shellWordValues(spans)
	for index, word := range words {
		if !isCredentialShell(commandBaseName(word)) || !isCredentialCommandPrefix(words[:index]) {
			continue
		}
		commandIndex, ok := shellCommandStringWordIndex(words[index+1:])
		if !ok {
			return 0, 0, false
		}
		span := spans[index+1+commandIndex]
		return span.contentStart, span.contentEnd, true
	}
	return 0, 0, false
}

func isCredentialShell(name string) bool {
	name = strings.TrimSuffix(name, ".exe")
	switch name {
	case "ash", "bash", "dash", "ksh", "mksh", "sh", "zsh":
		return true
	default:
		return false
	}
}

func shellCommandStringWordIndex(words []string) (int, bool) {
	for index := 0; index < len(words); index++ {
		raw := words[index]
		option := strings.Trim(raw, `"'`)
		if option == "--" || len(option) < 2 || option[0] != '-' || option == "-" {
			return 0, false
		}
		if strings.HasPrefix(option, "--") {
			_, _, requiresArgument, allowed := shellOptions.option(option)
			if !allowed {
				return 0, false
			}
			if requiresArgument {
				index++
				if index >= len(words) {
					return 0, false
				}
			}
			continue
		}
		if option == "-o" || option == "-O" {
			index++
			if index >= len(words) {
				return 0, false
			}
			continue
		}
		hasCommandString := false
		for _, flag := range option[1:] {
			if !strings.ContainsRune("abefhiklmnprstuvxBCDEHPTc", flag) {
				return 0, false
			}
			if flag == 'c' {
				hasCommandString = true
			}
		}
		if hasCommandString {
			commandIndex := index + 1
			if commandIndex < len(words) && strings.Trim(words[commandIndex], `"'`) == "--" {
				commandIndex++
			}
			if commandIndex >= len(words) {
				return 0, false
			}
			return commandIndex, true
		}
	}
	return 0, false
}

func findShellCommandEnd(value string, start int) int {
	var quote byte
	var quoting bool
	parenDepth := 0
	for i := start; i < len(value); i++ {
		if i, quote, quoting = readShellQuoting(value, i, quote); quoting {
			continue
		}
		switch value[i] {
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '\r':
			if parenDepth == 0 && i+1 < len(value) && value[i+1] == '\n' {
				return i
			}
		case '\n', ';', '&', '|':
			if parenDepth == 0 {
				return i
			}
		}
	}
	return len(value)
}

func redactSensitiveCommandSubstitutions(value string) (string, bool) {
	return redactDelimitedValues(value, sensitiveCommandSubstitutionStart, func(value string, open int) int {
		return exclusiveEnd(findShellCommandSubstitutionEnd(value, open))
	})
}

func findShellCommandSubstitutionEnd(value string, open int) int {
	if open < 0 || open >= len(value) {
		return -1
	}
	if value[open] == '`' {
		for index := open + 1; index < len(value); index++ {
			if value[index] == '\\' {
				index++
				continue
			}
			if value[index] == '`' {
				return index
			}
		}
		return -1
	}
	contentStart := open + 1
	if value[open] == '$' && open+1 < len(value) && value[open+1] == '(' {
		contentStart++
	} else if value[open] != '(' {
		return -1
	}

	depth := 1
	resumeQuotes := []byte{0}
	var quote byte
	for i := contentStart; i < len(value); i++ {
		if quote == '\'' {
			if value[i] == '\'' {
				quote = 0
			}
			continue
		}
		if value[i] == '\\' {
			i++
			continue
		}
		if value[i] == '$' && i+1 < len(value) && value[i+1] == '(' {
			resumeQuotes = append(resumeQuotes, quote)
			quote = 0
			depth++
			i++
			continue
		}
		if quote != 0 {
			if value[i] == quote {
				quote = 0
			}
			continue
		}

		switch value[i] {
		case '\'', '"', '`':
			quote = value[i]
		case '(':
			resumeQuotes = append(resumeQuotes, 0)
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
			quote = resumeQuotes[len(resumeQuotes)-1]
			resumeQuotes = resumeQuotes[:len(resumeQuotes)-1]
		}
	}
	return -1
}
