package shared

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// PromptInput reads a line of text and uses Default when the line is empty.
type PromptInput struct {
	Message string
	Help    string
	Default string
}

// PromptPassword reads a line without echoing the response.
type PromptPassword struct {
	Message string
	Help    string
}

// PromptSelect lets the user navigate a list of options.
type PromptSelect struct {
	Message string
	Help    string
	Default string
	Options []string
}

type PromptValidator func(string) error

// PromptRequired rejects an empty response.
func PromptRequired(value string) error {
	if value == "" {
		return fmt.Errorf("value is %w", inputerror.ErrRequired)
	}
	return nil
}

type promptSpec struct {
	message      string
	help         string
	defaultValue string
	options      []string
	password     bool
}

func preparePromptSpec(prompt any, target *string) (promptSpec, error) {
	if target == nil {
		return promptSpec{}, fmt.Errorf("prompt target is %w", inputerror.ErrRequired)
	}
	var spec promptSpec
	switch p := prompt.(type) {
	case *PromptInput:
		if p == nil {
			return promptSpec{}, fmt.Errorf("input prompt is %w", inputerror.ErrRequired)
		}
		spec.message, spec.help, spec.defaultValue = p.Message, p.Help, p.Default
		if spec.defaultValue != "" {
			spec.message += " [" + spec.defaultValue + "]"
		}
	case *PromptPassword:
		if p == nil {
			return promptSpec{}, fmt.Errorf("password prompt is %w", inputerror.ErrRequired)
		}
		spec.message, spec.help, spec.password = p.Message, p.Help, true
	case *PromptSelect:
		if p == nil {
			return promptSpec{}, fmt.Errorf("selection prompt is %w", inputerror.ErrRequired)
		}
		spec.message, spec.help, spec.defaultValue = p.Message, p.Help, p.Default
		spec.options = p.Options
		if len(spec.options) == 0 {
			return promptSpec{}, errors.New("selection prompt requires options")
		}
		if spec.defaultValue != "" && !slices.Contains(spec.options, spec.defaultValue) {
			return promptSpec{}, fmt.Errorf("default value %q not found in options", spec.defaultValue)
		}
	default:
		return promptSpec{}, fmt.Errorf("unsupported prompt type %T", prompt)
	}
	return spec, nil
}

// AskOne reads a PromptInput, PromptPassword, or PromptSelect from the terminal.
func AskOne(prompt any, target *string, validators ...PromptValidator) error {
	spec, err := preparePromptSpec(prompt, target)
	if err != nil {
		return err
	}

	input, output := os.Stdin, os.Stderr
	if !term.IsTerminal(int(input.Fd())) {
		ttyInput, ttyOutput, closeTTY, err := openPromptTerminal()
		if err != nil {
			return fmt.Errorf("open prompt terminal: %w", err)
		}
		defer closeTTY()
		input, output = ttyInput, ttyOutput
	} else if !term.IsTerminal(int(output.Fd())) {
		if term.IsTerminal(int(os.Stdout.Fd())) {
			output = os.Stdout
		} else if _, ttyOutput, closeTTY, err := openPromptTerminal(); err == nil {
			defer closeTTY()
			output = ttyOutput
		}
	}

	restoreOutput, err := preparePromptOutput(output)
	if err != nil {
		return fmt.Errorf("prepare prompt output: %w", err)
	}
	defer restoreOutput()

	fd := int(input.Fd())
	// Windows uses an input handle for raw mode and a screen buffer handle for sizing.
	width, height, sizeErr := term.GetSize(int(output.Fd()))
	if sizeErr != nil {
		width, height, _ = term.GetSize(fd)
	}
	state, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("prepare prompt terminal: %w", err)
	}
	defer func() { _ = term.Restore(fd, state) }()

	return askPromptSpec(input, output, width, height, spec, target, validators...)
}

func askPrompt(input io.Reader, output io.Writer, prompt any, target *string, validators ...PromptValidator) error {
	spec, err := preparePromptSpec(prompt, target)
	if err != nil {
		return err
	}
	return askPromptSpec(input, output, 0, 0, spec, target, validators...)
}

// promptInputReader filters out literal U+FFFD and invalid UTF-8 bytes before
// golang.org/x/term reads them. x/term uses utf8.RuneError as its sentinel for
// incomplete input sequences, so an unfiltered U+FFFD or invalid byte wedges
// ReadLine/ReadPassword (including Ctrl-C) indefinitely.
type promptInputReader struct {
	r       io.Reader
	pending []byte
	eof     bool
}

func (p *promptInputReader) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	for {
		n := p.drainValid(dst)
		if n > 0 {
			return n, nil
		}
		if p.eof {
			p.pending = nil
			return 0, io.EOF
		}
		var buf [256]byte
		readN, err := p.r.Read(buf[:])
		if readN > 0 {
			p.pending = append(p.pending, buf[:readN]...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				p.eof = true
				continue
			}
			return 0, err
		}
	}
}

func (p *promptInputReader) drainValid(dst []byte) int {
	written := 0
	for len(p.pending) > 0 && written < len(dst) {
		if !p.eof && !utf8.FullRune(p.pending) {
			break
		}
		r, size := utf8.DecodeRune(p.pending)
		if r == utf8.RuneError {
			// Drop both literal U+FFFD (size == 3) and invalid UTF-8 bytes (size == 1).
			p.pending = p.pending[size:]
			continue
		}
		if written+size > len(dst) {
			break
		}
		copy(dst[written:], p.pending[:size])
		written += size
		p.pending = p.pending[size:]
	}
	return written
}

func askPromptSpec(input io.Reader, output io.Writer, width, height int, spec promptSpec, target *string, validators ...PromptValidator) error {
	filtered := &promptInputReader{r: input}
	if spec.options != nil {
		return askPromptSelect(filtered, output, spec, target, validators)
	}

	message := spec.message + " "
	terminal := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{filtered, output}, message)
	if width > 0 && height > 0 {
		_ = terminal.SetSize(width, height)
	}
	if spec.help != "" {
		if _, err := fmt.Fprintln(terminal, spec.help); err != nil {
			return err
		}
	}

	for {
		var value string
		var err error
		if spec.password {
			// Raw mode lets the line editor handle Ctrl-C even when the CLI
			// has registered a process-level interrupt handler.
			value, err = terminal.ReadPassword(message)
		} else {
			value, err = terminal.ReadLine()
		}
		if errors.Is(err, term.ErrPasteIndicator) {
			err = nil
		}
		if err != nil {
			_, _ = io.WriteString(output, "\r\n")
			return promptReadError(err)
		}

		if value == "" {
			value = spec.defaultValue
		}
		if err := validatePromptValue(value, validators); err == nil {
			*target = value
			return nil
		} else if _, writeErr := fmt.Fprintln(terminal, err); writeErr != nil {
			return writeErr
		}
	}
}

// ErrPromptInterrupted reports that the user ended a prompt, for example with
// Ctrl-C.
var ErrPromptInterrupted error = promptInterruptError{}

type promptInterruptError struct{}

func (promptInterruptError) Error() string { return "interrupt" }

func (promptInterruptError) Unwrap() error { return io.EOF }

func promptReadError(err error) error {
	if errors.Is(err, io.EOF) {
		return ErrPromptInterrupted
	}
	return fmt.Errorf("read prompt response: %w", err)
}

func validatePromptValue(value string, validators []PromptValidator) error {
	for _, validate := range validators {
		if validate != nil {
			if err := validate(value); err != nil {
				return err
			}
		}
	}
	return nil
}

func askPromptSelect(input io.Reader, output io.Writer, spec promptSpec, target *string, validators []PromptValidator) error {
	selected := 0
	if spec.defaultValue != "" {
		selected = slices.Index(spec.options, spec.defaultValue)
	}
	header := strings.Split(spec.message, "\n")
	if spec.help != "" {
		header = append(header, strings.Split(spec.help, "\n")...)
	}
	lines := make([]string, len(header)+len(spec.options))
	copy(lines, header)

	var validationErr error
	previousLines := 0
	render := func() error {
		for i, option := range spec.options {
			marker := "  "
			if i == selected {
				marker = "> "
			}
			lines[len(header)+i] = marker + option
		}
		frame := lines
		if validationErr != nil {
			frame = append(frame, strings.Split(validationErr.Error(), "\n")...)
		}
		if err := redrawPrompt(output, previousLines, frame); err != nil {
			return err
		}
		previousLines = len(frame)
		return nil
	}
	if err := render(); err != nil {
		return err
	}

	keys := bufio.NewReader(input)
	var escape byte
	for {
		key, err := keys.ReadByte()
		if err == nil && (key == '\x03' || key == '\x04') {
			err = io.EOF
		}
		if err != nil {
			_, _ = io.WriteString(output, "\r\n")
			return promptReadError(err)
		}

		if key == '\x1b' {
			escape = key
			continue
		}
		if key == '\r' || key == '\n' {
			escape = 0
			value := spec.options[selected]
			validationErr = validatePromptValue(value, validators)
			if validationErr == nil {
				if err := redrawPrompt(output, previousLines, strings.Split(spec.message+" "+value, "\n")); err != nil {
					return err
				}
				*target = value
				return nil
			}
		} else {
			switch escape {
			case '\x1b':
				escape = 0
				if key == '[' || key == 'O' {
					escape = key
				}
				continue
			case '[', 'O':
				if key < 0x40 {
					continue // Consume CSI parameters without treating them as keys.
				}
				escape = 0
				switch key {
				case 'A':
					key = '\x10'
				case 'B':
					key = '\x0e'
				default:
					continue
				}
			}
			switch key {
			case '\x0e', '\t', 'j':
				selected = (selected + 1) % len(spec.options)
			case '\x10', 'k':
				selected = (selected + len(spec.options) - 1) % len(spec.options)
			default:
				continue
			}
		}
		if err := render(); err != nil {
			return err
		}
	}
}

func redrawPrompt(output io.Writer, previousLines int, lines []string) error {
	var frame strings.Builder
	if previousLines > 0 {
		fmt.Fprintf(&frame, "\x1b[%dA", previousLines)
	}
	for i := range max(previousLines, len(lines)) {
		if i < previousLines {
			frame.WriteString("\r\x1b[2K")
		}
		if i < len(lines) {
			frame.WriteString(lines[i])
		}
		if i+1 < previousLines && i >= len(lines) {
			frame.WriteString("\x1b[1B")
		} else if i < len(lines) {
			frame.WriteString("\r\n")
		}
	}
	if extra := previousLines - len(lines) - 1; extra > 0 {
		fmt.Fprintf(&frame, "\x1b[%dA", extra)
	}
	_, err := io.WriteString(output, frame.String())
	return err
}
