package shared

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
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

// PromptSelect reads a numbered choice or the name of an option.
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
		return errors.New("value is required")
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
		return promptSpec{}, errors.New("prompt target is required")
	}
	var spec promptSpec
	switch p := prompt.(type) {
	case *PromptInput:
		if p == nil {
			return promptSpec{}, errors.New("input prompt is required")
		}
		spec.message, spec.help, spec.defaultValue = p.Message, p.Help, p.Default
		if spec.defaultValue != "" {
			spec.message += " [" + spec.defaultValue + "]"
		}
	case *PromptPassword:
		if p == nil {
			return promptSpec{}, errors.New("password prompt is required")
		}
		spec.message, spec.help, spec.password = p.Message, p.Help, true
	case *PromptSelect:
		if p == nil {
			return promptSpec{}, errors.New("selection prompt is required")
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
	spec.message += " "
	return spec, nil
}

// AskOne reads a PromptInput, PromptPassword, or PromptSelect from the terminal.
func AskOne(prompt any, target *string, validators ...PromptValidator) error {
	spec, err := preparePromptSpec(prompt, target)
	if err != nil {
		return err
	}

	input, output := os.Stdin, os.Stderr
	var tty *os.File
	openTTY := func() (*os.File, error) {
		if tty != nil {
			return tty, nil
		}
		f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return nil, err
		}
		tty = f
		return tty, nil
	}
	defer func() {
		if tty != nil {
			_ = tty.Close()
		}
	}()

	if !term.IsTerminal(int(input.Fd())) {
		f, err := openTTY()
		if err != nil {
			return fmt.Errorf("open prompt terminal: %w", err)
		}
		input, output = f, f
	} else if !term.IsTerminal(int(output.Fd())) {
		if term.IsTerminal(int(os.Stdout.Fd())) {
			output = os.Stdout
		} else if f, err := openTTY(); err == nil {
			output = f
		}
	}

	fd := int(input.Fd())
	width, height, sizeErr := term.GetSize(fd)
	state, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("prepare prompt terminal: %w", err)
	}
	defer func() { _ = term.Restore(fd, state) }()

	return askPromptSpec(input, output, width, height, sizeErr == nil, spec, target, validators...)
}

func askPrompt(input io.Reader, output io.Writer, prompt any, target *string, validators ...PromptValidator) error {
	spec, err := preparePromptSpec(prompt, target)
	if err != nil {
		return err
	}
	return askPromptSpec(input, output, 0, 0, false, spec, target, validators...)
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

func askPromptSpec(input io.Reader, output io.Writer, width, height int, hasSize bool, spec promptSpec, target *string, validators ...PromptValidator) error {
	terminal := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{&promptInputReader{r: input}, output}, spec.message)
	if hasSize && width > 0 && height > 0 {
		_ = terminal.SetSize(width, height)
	}
	if spec.help != "" {
		if _, err := fmt.Fprintln(terminal, spec.help); err != nil {
			return err
		}
	}
	for i, option := range spec.options {
		marker := ""
		if option == spec.defaultValue {
			marker = " [default]"
		}
		if _, err := fmt.Fprintf(terminal, "%d) %s%s\n", i+1, option, marker); err != nil {
			return err
		}
	}

	for {
		var value string
		var err error
		if spec.password {
			// Raw mode lets the line editor handle Ctrl-C even when the CLI
			// has registered a process-level interrupt handler.
			value, err = terminal.ReadPassword(spec.message)
		} else {
			value, err = terminal.ReadLine()
		}
		if errors.Is(err, term.ErrPasteIndicator) {
			err = nil
		}
		if err != nil {
			_, _ = io.WriteString(output, "\r\n")
			return fmt.Errorf("read prompt response: %w", err)
		}

		switch {
		case value == "" && spec.defaultValue != "":
			value = spec.defaultValue
		case spec.options != nil:
			value, err = promptSelection(value, spec.options)
		}
		for _, validate := range validators {
			if err == nil && validate != nil {
				err = validate(value)
			}
		}
		if err == nil {
			*target = value
			return nil
		}
		if _, writeErr := fmt.Fprintln(terminal, err); writeErr != nil {
			return writeErr
		}
	}
}

func promptSelection(value string, options []string) (string, error) {
	value = strings.TrimSpace(value)
	if i, err := strconv.Atoi(value); err == nil && i >= 1 && i <= len(options) {
		return options[i-1], nil
	}
	if slices.Contains(options, value) {
		return value, nil
	}
	for _, option := range options {
		if strings.EqualFold(value, option) {
			return option, nil
		}
	}
	return "", errors.New("choose an option by number or name")
}
