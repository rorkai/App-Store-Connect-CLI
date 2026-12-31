package snitch

import (
	"cmp"
	"slices"
	"strings"
)

var (
	credentialStdinFlag  = lazyMustCompile(`(?i)^--?(?:(?:[a-z0-9]+-)*(?:token|password|passphrase|passwd|secret|key)-stdin|with-token)(?:=(?:1|t|true))?$`)
	valueStdinFlag       = lazyMustCompile(`(?i)^--?value-stdin(?:=(?:1|t|true))?$`)
	secretMarkerFlag     = lazyMustCompile(`(?i)^--?secret(?:=(?:1|t|true))?$`)
	shellVariableWord    = lazyMustCompile(`^"?\$(?:\{\w+\}|\w+(?::\w+)?)"?$`)
	printfDirectives     = lazyMustCompile(`^(?:%[sb]|\\[nr])+$`)
	redirectionOperators = strings.NewReplacer("<", " ", ">", " ")
	literalOutputOptions = []string{"-n", "-e", "-E", "-ne", "-en", "--", "-NoNewline"}
)

// stdinLineScanLimit bounds the scan that starts at each line, so that many
// lines with unbalanced quotes stay cheap.
const stdinLineScanLimit = 8 * 1024

// shellPipe is a pipeline: the spans of its commands and of the bodies of
// their here-documents.
type shellPipe struct {
	commands [][2]int
	bodies   [][2]int
}

// redactCredentialStdin redacts the literal text that a pipeline feeds to a
// command that reads a credential from stdin, such as
// asc cloudkit auth login --token-stdin: the arguments of echo or printf,
// here-strings and here-documents. It reads commands from the start and again
// from each line, so an apostrophe in earlier prose cannot hide a command. When
// a form is unclear, it redacts too much rather than too little.
func redactCredentialStdin(value string) (string, bool) {
	if lower := strings.ToLower(value); !strings.Contains(lower, "-stdin") && !strings.Contains(lower, "with-token") {
		return value, false
	}
	var spans [][2]int
	closings := hereDocumentClosings(value)
	scan := func(start, limit int) int {
		pipes, next := shellPipelines(value, start, limit, closings)
		for _, pipe := range pipes {
			spans = append(spans, credentialStdinLiterals(value, pipe)...)
		}
		return next
	}
	for start := 0; start < len(value); {
		start = scan(start, len(value))
	}
	for start := 0; start < len(value); {
		scan(start, min(len(value), start+stdinLineScanLimit))
		newline := strings.IndexByte(value[start:], '\n')
		if newline < 0 {
			break
		}
		start += newline + 1
	}

	slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
	var replacements []textReplacement
	for _, span := range spans {
		if last := len(replacements) - 1; last >= 0 && span[0] < replacements[last].end {
			replacements[last].end = max(replacements[last].end, span[1])
			continue
		}
		replacements = append(replacements, textReplacement{span[0], span[1], redactionMarker})
	}
	return applyTextReplacements(value, replacements), len(replacements) > 0
}

// shellGroups maps the word that opens a compound command to the one that
// closes it.
var shellGroups = map[string]string{"{": "}", "if": "fi", "for": "done", "while": "done", "until": "done", "case": "esac"}

// shellPipelines returns the pipelines of the command line at start, reading
// commands up to limit, and the position after it. A compound command such as
// { echo VALUE; } is one command that also spans lines.
func shellPipelines(value string, start, limit int, closings map[string][][2]int) ([]shellPipe, int) {
	text := value[:limit]
	pipes := []shellPipe{{}}
	type hereDocument struct {
		pipe      int
		delimiter string
		stripTabs bool
	}
	var pending []hereDocument
	readBodies := func(position int) int {
		for _, document := range pending {
			end, next := hereDocumentEnd(value, position, closings[hereDocumentKey(document.delimiter, document.stripTabs)])
			pipes[document.pipe].bodies = append(pipes[document.pipe].bodies, [2]int{position, end})
			if next < 0 {
				break
			}
			position = next
		}
		pending = nil
		return position
	}
	type group struct {
		start   int
		closing string
	}
	var groups []group
	for {
		end := shellSimpleCommandEnd(text, start)
		pipe := len(pipes) - 1
		commandStart := start
		if words := strings.Fields(text[start:end]); len(words) > 0 {
			if closing, opens := shellGroups[words[0]]; opens {
				groups = append(groups, group{start, closing})
			} else if last := len(groups) - 1; last >= 0 && words[0] == groups[last].closing {
				commandStart = groups[last].start
				groups = groups[:last]
			}
		}
		pipes[pipe].commands = append(pipes[pipe].commands, [2]int{commandStart, end})
		eachRedirection(text[start:end], func(operator string, word [2]int) {
			if strings.HasPrefix(operator, "<<") && operator != "<<<" {
				pending = append(pending, hereDocument{pipe, normalizeCredentialShellOptionToken(text[start+word[0] : start+word[1]]), operator == "<<-"})
			}
		})
		if end >= len(text) {
			return pipes, len(text)
		}
		start = end + 1
		switch {
		case text[end] == '|' && !strings.HasPrefix(text[start:], "|"):
			if strings.HasPrefix(text[start:], "&") {
				start++
			}
			for start < len(text) && strings.IndexByte(" \t\r\n", text[start]) >= 0 {
				start++
				if text[start-1] == '\n' {
					start = min(readBodies(start), len(text))
				}
			}
		case text[end] == '\n' || text[end] == '\r':
			if text[end] == '\r' && strings.HasPrefix(text[start:], "\n") {
				start++
			}
			afterBodies := readBodies(start)
			if len(groups) == 0 {
				return pipes, start
			}
			start = min(afterBodies, len(text))
			pipes = append(pipes, shellPipe{})
		default:
			if text[end] != ';' && start < len(text) && text[start] == text[end] {
				start++
			}
			pipes = append(pipes, shellPipe{})
		}
	}
}

// shellSimpleCommandEnd is findShellCommandEnd that reads on past redirections
// such as 2>&1, &>file and >|file.
func shellSimpleCommandEnd(text string, start int) int {
	for from := start; ; {
		end := min(findShellCommandEnd(text, from), len(text))
		if end == len(text) || text[end] != '&' && text[end] != '|' {
			return end
		}
		afterRedirection := end > start && (text[end-1] == '>' || text[end-1] == '<')
		if !afterRedirection && (text[end] != '&' || !strings.HasPrefix(text[end+1:], ">")) {
			return end
		}
		from = end + 1
	}
}

func hereDocumentKey(delimiter string, stripTabs bool) string {
	if stripTabs {
		return "-" + delimiter
	}
	return "=" + delimiter
}

// hereDocumentClosings maps the hereDocumentKey of each line that could close a
// here-document to the spans of those lines.
func hereDocumentClosings(value string) map[string][][2]int {
	closings := make(map[string][][2]int)
	position := 0
	for line := range strings.SplitAfterSeq(value, "\n") {
		span := [2]int{position, position + len(line)}
		content, _ := splitLineEnding(line)
		for _, key := range []string{hereDocumentKey(content, false), hereDocumentKey(strings.TrimLeft(content, "\t"), true)} {
			closings[key] = append(closings[key], span)
		}
		position = span[1]
	}
	return closings
}

// hereDocumentEnd returns the end of the body at start and the position after
// its closing line, which is -1 when that line is missing.
func hereDocumentEnd(value string, start int, closings [][2]int) (int, int) {
	index, _ := slices.BinarySearchFunc(closings, start, func(span [2]int, start int) int { return cmp.Compare(span[0], start) })
	if index == len(closings) {
		return len(value), -1
	}
	return closings[index][0], closings[index][1]
}

// eachRedirection visits the <<, <<-, <<< and <( operators outside quotes with
// the span of the word, or the substitution's content, behind each.
func eachRedirection(command string, visit func(operator string, word [2]int)) {
	var quote byte
	var quoting bool
	for index := 0; index < len(command); index++ {
		if index, quote, quoting = readShellQuoting(command, index, quote); quoting || index >= len(command) || command[index] != '<' {
			continue
		}
		operator := ""
		for _, candidate := range []string{"<<<", "<<-", "<<", "<("} {
			if strings.HasPrefix(command[index:], candidate) {
				operator = candidate
				break
			}
		}
		if operator == "" {
			continue
		}
		start := skipHorizontalSpace(command, index+len(operator))
		for strings.HasPrefix(command[start:], "\\\n") || strings.HasPrefix(command[start:], "\\\r\n") {
			start = skipHorizontalSpace(command, start+strings.IndexByte(command[start:], '\n')+1)
		}
		end := findCredentialShellWordEnd(command, start)
		if operator == "<(" {
			if end = findShellCommandSubstitutionEnd(command, index+1); end < 0 {
				end = len(command)
			}
		}
		visit(operator, [2]int{start, end})
		index = max(end, start) - 1
	}
}

func readsCredentialStdin(command string) bool {
	words := splitCredentialShellWords(redirectionOperators.Replace(command))
	return !isBenignTextCommand(command) && (slices.ContainsFunc(words, credentialStdinFlag.MatchString) ||
		slices.ContainsFunc(words, valueStdinFlag.MatchString) && slices.ContainsFunc(words, secretMarkerFlag.MatchString))
}

// credentialStdinLiterals returns the literal input of pipe when one of its
// commands reads a credential from stdin.
func credentialStdinLiterals(value string, pipe shellPipe) [][2]int {
	if !slices.ContainsFunc(pipe.commands, func(span [2]int) bool { return readsCredentialStdin(value[span[0]:span[1]]) }) {
		return nil
	}
	var spans [][2]int
	add := func(start, end int) {
		text := strings.TrimRight(value[start:end], " \t\r\n")
		if text != "" && text != redactionMarker && !shellVariableWord.MatchString(text) {
			spans = append(spans, [2]int{start, start + len(text)})
		}
	}
	for _, body := range pipe.bodies {
		if text := strings.TrimRight(value[body[0]:body[1]], "\r\n"); text != "" && text != redactionMarker {
			spans = append(spans, [2]int{body[0], body[0] + len(text)})
		}
	}
	for index, span := range pipe.commands {
		start := span[0]
		eachRedirection(value[start:span[1]], func(operator string, word [2]int) {
			if operator == "<<<" || operator == "<(" {
				add(start+word[0], start+word[1])
			}
		})
		if index == len(pipe.commands)-1 {
			break
		}
		if literal := literalOutputStart(value[start:span[1]]); literal >= 0 {
			add(start+literal, span[1])
		}
	}
	return spans
}

// literalOutputStart returns where the text that command writes starts, or -1
// when the command writes no literal text.
func literalOutputStart(command string) int {
	words := splitCredentialShellWordSpans(command)
	if len(words) > 0 && strings.ContainsAny(command[words[0].start:words[0].start+1], `"'@`) {
		return words[0].start // a PowerShell string
	}
	index := slices.IndexFunc(words, func(word credentialShellWord) bool {
		return slices.Contains([]string{"echo", "printf", "write-output"}, strings.ToLower(commandBaseName(strings.TrimLeft(word.value, "({"))))
	}) + 1
	if index == 0 {
		return -1
	}
	for index < len(words) && slices.Contains(literalOutputOptions, words[index].value) {
		index++
	}
	if index+1 < len(words) && printfDirectives.MatchString(words[index].value) {
		index++
	}
	if index >= len(words) {
		return -1
	}
	return words[index].start
}
