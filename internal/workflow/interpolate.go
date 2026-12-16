package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

var stepOutputPattern = &lazyregexp.Regexp{Expr: `\$\{steps\.([a-zA-Z0-9_-]+)\.([a-zA-Z0-9_]+)\}`}

var (
	errShellComment   = errors.New("cannot interpolate a multi-line step output inside a shell comment; pass the value via step env")
	errAmbiguousHash  = errors.New("cannot interpolate step output after a # that may not start a comment (for example inside [[ =~ ]]); pass the value via step env")
	errParamExpansion = errors.New("cannot interpolate step output after a ${...} that contains quotes, backslashes, newlines, or nested expansions; pass the value via step env")
)

func interpolateCommand(input string, outputs map[string]map[string]string) (string, error) {
	return interpolateStepOutputs(input, outputs, true)
}

func interpolateMapValues(values map[string]string, outputs map[string]map[string]string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	resolved := make(map[string]string, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		value, err := interpolateStepOutputs(values[key], outputs, false)
		if err != nil {
			return nil, err
		}
		resolved[key] = value
	}
	return resolved, nil
}

// resolveKnownStepOutputs substitutes the step output references that resolve
// and leaves the rest as written, so a step's if can read its env before the
// step is known to run.
func resolveKnownStepOutputs(values map[string]string, outputs map[string]map[string]string) map[string]string {
	resolved := make(map[string]string, len(values))
	for key, value := range values {
		resolved[key] = stepOutputPattern.ReplaceAllStringFunc(value, func(ref string) string {
			match := stepOutputPattern.FindStringSubmatch(ref)
			if v, ok := outputs[match[1]][match[2]]; ok {
				return v
			}
			return ref
		})
	}
	return resolved
}

func interpolateStepOutputs(input string, outputs map[string]map[string]string, shellEscape bool) (string, error) {
	matches := stepOutputPattern.FindAllStringSubmatchIndex(input, -1)
	if len(matches) == 0 {
		return input, nil
	}

	var b strings.Builder
	var spans []heredocValueSpan
	last := 0
	for _, match := range matches {
		stepName := input[match[2]:match[3]]
		outputName := input[match[4]:match[5]]

		value, ok := outputs[stepName][outputName]
		if !ok {
			return "", markError(fmt.Errorf("unknown step output %q", "steps."+stepName+"."+outputName), ErrStepOutputUnavailable)
		}

		b.WriteString(input[last:match[0]])
		if shellEscape {
			escaped, heredocs, err := escapeStepOutput(input, match[0], value)
			if err != nil {
				return "", fmt.Errorf("steps.%s.%s: %w", stepName, outputName, err)
			}
			value = escaped
			if len(heredocs) > 0 {
				spans = append(spans, heredocValueSpan{start: b.Len(), end: b.Len() + len(value), heredocs: heredocs, ref: "steps." + stepName + "." + outputName})
			}
		}
		b.WriteString(value)
		last = match[1]
	}
	b.WriteString(input[last:])
	out := b.String()
	// A value can end its heredoc early together with the template text on
	// its first or last line, so check the lines as interpolated.
	for _, span := range spans {
		lineStart := strings.LastIndexByte(out[:span.start], '\n') + 1
		lineEnd := len(out)
		if idx := strings.IndexByte(out[span.end:], '\n'); idx >= 0 {
			lineEnd = span.end + idx
		}
		for _, line := range strings.Split(out[lineStart:lineEnd], "\n") {
			for _, heredoc := range span.heredocs {
				candidate := line
				if heredoc.stripTabs {
					candidate = strings.TrimLeft(candidate, "\t")
				}
				if candidate == heredoc.delimiter {
					return "", fmt.Errorf("%s: cannot interpolate step output that forms the heredoc closing delimiter %q; pass the value via step env", span.ref, heredoc.delimiter)
				}
			}
		}
	}
	return out, nil
}

type heredocValueSpan struct {
	start, end int
	heredocs   []shellHeredocSpec
	ref        string
}

// unquotedHeredocError rejects a value inside an unquoted heredoc body, where
// the shell expands it.
type unquotedHeredocError struct {
	spec shellHeredocSpec
}

func (e *unquotedHeredocError) Error() string {
	return fmt.Sprintf("cannot interpolate step output inside an unquoted heredoc (<<%s); quote the delimiter (<<'%s') or pass the value via step env", e.spec.delimiter, e.spec.delimiter)
}

// escapeStepOutput escapes value for its shell context at pos and returns the
// heredocs whose body it lands in. It fails closed: where a shell would read
// the value as code, or the lexer cannot be sure of the context, it refuses.
func escapeStepOutput(input string, pos int, value string) (string, []shellHeredocSpec, error) {
	ctx, err := shellContextAt(input, pos)
	var heredocs []shellHeredocSpec
	for err == nil && ctx.kind == shellQuoteContextQuotedHeredoc {
		heredocs = append(heredocs, shellHeredocSpec{delimiter: ctx.heredocDelimiter, stripTabs: ctx.stripTabs})
		if ctx.inner == nil {
			err = ctx.innerErr
			break
		}
		ctx = *ctx.inner
	}
	if err != nil {
		return "", nil, err
	}
	if ctx.kind == shellQuoteContextComment {
		// A comment that starts a line runs to the newline, so one line
		// stays text; a newline would end the comment.
		if strings.Contains(value, "\n") {
			return "", nil, errShellComment
		}
		return value, heredocs, nil
	}
	return escapeShellValue(value, ctx.kind), heredocs, nil
}

type shellQuoteContext int

const (
	shellQuoteContextNone shellQuoteContext = iota
	shellQuoteContextSingle
	shellQuoteContextDouble
	shellQuoteContextQuotedHeredoc
	shellQuoteContextComment
)

type shellLexMode int

const (
	shellLexNone shellLexMode = iota
	shellLexSingle
	shellLexDouble
	shellLexAnsiC
	shellLexBacktick
)

type shellLexFrame struct {
	mode       shellLexMode
	escaped    bool
	inSubshell bool
	parenDepth int
	// arith marks a $(( or (( frame. A << inside it is held in shifts until
	// the frame closes with an adjacent )) on the same line (an arithmetic
	// shift); otherwise the frame was a subshell and the << is a heredoc.
	arith     bool
	shifts    []shellHeredocSpec
	lastClose int
	// subst marks a $( or $(( frame: its closing ) ends a word part, so a #
	// right after it is literal rather than a comment.
	subst bool
}

func newArithFrame(subst bool) shellLexFrame {
	return shellLexFrame{mode: shellLexNone, inSubshell: true, parenDepth: 2, arith: true, lastClose: -1, subst: subst}
}

type shellHeredocSpec struct {
	delimiter string
	quoted    bool
	stripTabs bool
}

type shellContext struct {
	kind             shellQuoteContext
	heredocDelimiter string
	stripTabs        bool
	// bodyStart and inner describe a quoted heredoc: the body may be a script
	// (bash <<'EOF', ssh host <<'EOF'), so the value is escaped for its
	// context within the body lexed as shell.
	bodyStart int
	inner     *shellContext
	// innerErr is set instead of inner when the body position is one a shell
	// would not take a value in (comment, backticks). The body may be plain
	// text (cat <<'EOF'), so values that stay inert there are still allowed.
	innerErr error
}

func shellContextAt(input string, pos int) (shellContext, error) {
	stack := []shellLexFrame{{mode: shellLexNone}}
	var pendingHeredocs []shellHeredocSpec
	substClose := -1
	atWordStart := func(idx int) bool {
		return (substClose < 0 || idx-1 != substClose) && isShellCommentStart(input, idx)
	}

	i := 0
	for i < pos {
		frame := &stack[len(stack)-1]
		ch := input[i]

		switch frame.mode {
		case shellLexSingle:
			if ch == '\'' {
				frame.mode = shellLexNone
			}
			i++
		case shellLexAnsiC:
			if frame.escaped {
				frame.escaped = false
				i++
				continue
			}
			if ch == '\\' {
				frame.escaped = true
				i++
				continue
			}
			if ch == '\'' {
				frame.mode = shellLexNone
			}
			i++
		case shellLexBacktick:
			if frame.escaped {
				frame.escaped = false
				i++
				continue
			}
			if ch == '\\' {
				frame.escaped = true
				i++
				continue
			}
			if ch == '`' {
				stack = stack[:len(stack)-1]
			}
			i++
		case shellLexDouble:
			if frame.escaped {
				frame.escaped = false
				i++
				continue
			}
			if ch == '\\' {
				frame.escaped = true
				i++
				continue
			}
			if ch == '"' {
				frame.mode = shellLexNone
				i++
				continue
			}
			if ch == '`' {
				stack = append(stack, shellLexFrame{mode: shellLexBacktick})
				i++
				continue
			}
			if ch == '$' && i+1 < pos && input[i+1] == '{' {
				next, err := skipParamExpansion(input, i, pos)
				if err != nil {
					return shellContext{}, err
				}
				i = next
				continue
			}
			if ch == '$' && i+1 < pos && input[i+1] == '(' {
				if i+2 < pos && input[i+2] == '(' {
					stack = append(stack, newArithFrame(true))
					i += 3
					continue
				}
				stack = append(stack, shellLexFrame{mode: shellLexNone, inSubshell: true, parenDepth: 1, subst: true})
				i += 2
				continue
			}
			i++
		case shellLexNone:
			if frame.escaped {
				frame.escaped = false
				i++
				continue
			}
			switch ch {
			case '\\':
				frame.escaped = true
				i++
			case '\'':
				frame.mode = shellLexSingle
				i++
			case '"':
				frame.mode = shellLexDouble
				i++
			case '`':
				stack = append(stack, shellLexFrame{mode: shellLexBacktick})
				i++
			case '$':
				if i+1 < pos && input[i+1] == '\'' {
					frame.mode = shellLexAnsiC
					i += 2
					continue
				}
				if i+1 < pos && input[i+1] == '{' {
					next, err := skipParamExpansion(input, i, pos)
					if err != nil {
						return shellContext{}, err
					}
					i = next
					continue
				}
				if i+1 < pos && input[i+1] == '(' {
					if i+2 < pos && input[i+2] == '(' {
						stack = append(stack, newArithFrame(true))
						i += 3
						continue
					}
					stack = append(stack, shellLexFrame{mode: shellLexNone, inSubshell: true, parenDepth: 1, subst: true})
					i += 2
					continue
				}
				i++
			case '(':
				if i+1 < pos && input[i+1] == '(' && atWordStart(i) {
					stack = append(stack, newArithFrame(false))
					i += 2
					continue
				}
				if frame.inSubshell {
					frame.parenDepth++
				}
				i++
			case ')':
				if frame.inSubshell {
					frame.parenDepth--
					if frame.parenDepth == 0 {
						if frame.arith && frame.lastClose != i-1 {
							pendingHeredocs = append(pendingHeredocs, frame.shifts...)
						}
						if frame.subst {
							substClose = i
						}
						stack = stack[:len(stack)-1]
					} else {
						frame.lastClose = i
					}
				}
				i++
			case '#':
				if !atWordStart(i) {
					i++
					continue
				}
				end := strings.IndexByte(input[i:], '\n')
				if end < 0 {
					end = len(input)
				} else {
					end += i
				}
				if isLineStart(input, i) {
					if pos < end {
						return shellContext{kind: shellQuoteContextComment}, nil
					}
				} else if pos < end || strings.ContainsAny(input[i+1:end], "'\"`$\\(){}<") {
					// Mid-line, bash may read # as text ([[ =~ ]], ${x#*}),
					// so only a line that reads the same either way is skipped.
					return shellContext{}, errAmbiguousHash
				}
				i = end
			case '<':
				if strings.HasPrefix(input[i:], "<<<") {
					i += 3
					continue
				}
				if spec, nextIdx, ok := parseHeredocSpec(input, i, pos); ok {
					if frame.arith {
						frame.shifts = append(frame.shifts, spec)
					} else {
						pendingHeredocs = append(pendingHeredocs, spec)
					}
					i = nextIdx
					continue
				}
				i++
			case '\n':
				i++
				// A newline inside $((...)) is still arithmetic; only a bare
				// (( may turn out to be nested subshells.
				if frame.arith && !frame.subst {
					pendingHeredocs = append(pendingHeredocs, frame.shifts...)
					frame.shifts = nil
				}
				if len(pendingHeredocs) > 0 {
					ctx, nextIdx, matched, err := scanHeredocsBeforePos(input, i, pos, pendingHeredocs)
					pendingHeredocs = nil
					if err != nil {
						return shellContext{}, err
					}
					if matched {
						if ctx.kind == shellQuoteContextQuotedHeredoc {
							inner, err := shellContextAt(input[ctx.bodyStart:], pos-ctx.bodyStart)
							if err != nil {
								ctx.innerErr = fmt.Errorf("%w (heredoc body read as shell)", err)
							} else {
								ctx.inner = &inner
							}
						}
						return ctx, nil
					}
					i = nextIdx
				}
			default:
				i++
			}
		}
	}

	top := stack[len(stack)-1]
	switch top.mode {
	case shellLexSingle:
		return shellContext{kind: shellQuoteContextSingle}, nil
	case shellLexDouble:
		return shellContext{kind: shellQuoteContextDouble}, nil
	case shellLexAnsiC:
		return shellContext{}, fmt.Errorf("cannot interpolate step output inside ANSI-C $'...' quoting")
	case shellLexBacktick:
		return shellContext{}, fmt.Errorf("cannot interpolate step output inside backtick command substitution; use $(...) instead")
	default:
		return shellContext{kind: shellQuoteContextNone}, nil
	}
}

// isLineStart reports whether only blanks precede idx on its line.
func isLineStart(input string, idx int) bool {
	j := idx - 1
	for j >= 0 && (input[j] == ' ' || input[j] == '\t') {
		j--
	}
	return j < 0 || input[j] == '\n'
}

// skipParamExpansion returns the index after the ${...} that starts at i. Its
// body is skipped as one word; a body with quotes, backslashes, backticks,
// nested $( ${ $', or a newline changes how bash reads it, so it is refused.
func skipParamExpansion(input string, i, pos int) (int, error) {
	for j := i + 2; j < len(input) && j < pos; j++ {
		switch input[j] {
		case '}':
			return j + 1, nil
		case '\'', '"', '`', '\\', '\n':
			return 0, errParamExpansion
		case '$':
			if j+1 < len(input) && strings.IndexByte("({'", input[j+1]) >= 0 {
				return 0, errParamExpansion
			}
		}
	}
	return 0, errParamExpansion
}

func isShellCommentStart(input string, idx int) bool {
	if idx == 0 {
		return true
	}
	switch input[idx-1] {
	case ' ', '\t', '\n', '\r', ';', '&', '|', '(', ')':
		return true
	default:
		return false
	}
}

func parseHeredocSpec(input string, idx, pos int) (shellHeredocSpec, int, bool) {
	if idx+1 >= pos || input[idx] != '<' || input[idx+1] != '<' {
		return shellHeredocSpec{}, idx, false
	}

	j := idx + 2
	stripTabs := false
	if j < pos && input[j] == '-' {
		stripTabs = true
		j++
	}
	for j < pos && (input[j] == ' ' || input[j] == '\t') {
		j++
	}
	if j >= pos || input[j] == '\n' {
		return shellHeredocSpec{}, idx, false
	}

	var delim strings.Builder
	quoted := false
	inSingle := false
	inDouble := false
	escaped := false

	for j < pos {
		ch := input[j]
		if escaped {
			delim.WriteByte(ch)
			escaped = false
			j++
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			} else {
				delim.WriteByte(ch)
			}
			j++
			continue
		}
		if inDouble {
			switch ch {
			case '\\':
				escaped = true
				quoted = true
			case '"':
				inDouble = false
			default:
				delim.WriteByte(ch)
			}
			j++
			continue
		}
		switch ch {
		case ' ', '\t', '\n', '\r', ';', '&', '|', '<', '>', '(', ')':
			return shellHeredocSpec{delimiter: delim.String(), quoted: quoted, stripTabs: stripTabs}, j, delim.Len() > 0
		case '\'':
			quoted = true
			inSingle = true
			j++
		case '"':
			quoted = true
			inDouble = true
			j++
		case '\\':
			quoted = true
			escaped = true
			j++
		default:
			delim.WriteByte(ch)
			j++
		}
	}
	return shellHeredocSpec{delimiter: delim.String(), quoted: quoted, stripTabs: stripTabs}, j, delim.Len() > 0
}

func scanHeredocsBeforePos(input string, start, pos int, specs []shellHeredocSpec) (shellContext, int, bool, error) {
	idx := start
	for _, spec := range specs {
		closed := false
		bodyStart := idx
		for idx <= pos {
			lineStart := idx
			nextNL := strings.IndexByte(input[lineStart:], '\n')
			var lineEnd int
			var nextLineStart int
			if nextNL < 0 {
				lineEnd = len(input)
				nextLineStart = len(input) + 1
			} else {
				lineEnd = lineStart + nextNL
				nextLineStart = lineEnd + 1
			}
			candidate := input[lineStart:lineEnd]
			if spec.stripTabs {
				candidate = strings.TrimLeft(candidate, "\t")
			}
			if candidate == spec.delimiter && lineEnd < pos {
				idx = nextLineStart
				closed = true
				break
			}
			if lineEnd >= pos {
				if !spec.quoted {
					return shellContext{}, idx, true, &unquotedHeredocError{spec: spec}
				}
				return shellContext{
					kind:             shellQuoteContextQuotedHeredoc,
					heredocDelimiter: spec.delimiter,
					stripTabs:        spec.stripTabs,
					bodyStart:        bodyStart,
				}, idx, true, nil
			}
			idx = nextLineStart
		}
		if !closed {
			if !spec.quoted {
				return shellContext{}, idx, true, &unquotedHeredocError{spec: spec}
			}
			return shellContext{
				kind:             shellQuoteContextQuotedHeredoc,
				heredocDelimiter: spec.delimiter,
				stripTabs:        spec.stripTabs,
				bodyStart:        bodyStart,
			}, idx, true, nil
		}
	}
	return shellContext{}, idx, false, nil
}

func escapeShellValue(value string, ctx shellQuoteContext) string {
	switch ctx {
	case shellQuoteContextSingle:
		return strings.ReplaceAll(value, "'", `'\''`)
	case shellQuoteContextDouble:
		return strings.NewReplacer(
			`\`, `\\`,
			`"`, `\"`,
			`$`, `\$`,
			"`", "\\`",
		).Replace(value)
	default:
		return shellQuote(value)
	}
}

func extractDeclaredOutputs(outputDecls map[string]string, stdout []byte) (map[string]string, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("extract outputs: command stdout was empty")
	}

	// Decode numbers as json.Number so declared outputs keep the exact literal the
	// command emitted. Decoding into float64 would rewrite build numbers and IDs
	// (42 -> 42.000000) and silently lose precision beyond 2^53.
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()

	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("extract outputs: parse command stdout as JSON: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			err = fmt.Errorf("unexpected trailing top-level value")
		}
		return nil, fmt.Errorf("extract outputs: parse command stdout as JSON: %w", err)
	}

	results := make(map[string]string, len(outputDecls))
	for _, outputName := range slices.Sorted(maps.Keys(outputDecls)) {
		value, err := evaluateJSONPath(payload, outputDecls[outputName])
		if err != nil {
			return nil, fmt.Errorf("extract outputs: %s: %w", outputName, err)
		}
		results[outputName] = value
	}
	return results, nil
}

func evaluateJSONPath(payload any, expr string) (string, error) {
	trimmed := strings.TrimSpace(expr)
	if !strings.HasPrefix(trimmed, "$.") {
		return "", fmt.Errorf("unsupported JSON path %q", expr)
	}

	current := payload
	for _, segment := range strings.Split(strings.TrimPrefix(trimmed, "$."), ".") {
		obj, ok := current.(map[string]any)
		if !ok {
			return "", fmt.Errorf("path %q traversed non-object at %q", expr, segment)
		}
		next, ok := obj[segment]
		if !ok {
			return "", fmt.Errorf("path %q missing field %q", expr, segment)
		}
		current = next
	}

	switch value := current.(type) {
	case nil:
		return "", fmt.Errorf("path %q resolved to null", expr)
	case string:
		return value, nil
	case bool:
		if value {
			return "true", nil
		}
		return "false", nil
	case json.Number:
		return value.String(), nil
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("path %q: marshal value: %w", expr, err)
		}
		return string(data), nil
	}
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
