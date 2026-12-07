package xcode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

func truncateUTF8Prefix(value string, limit int) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	if len(value) <= limit {
		return value
	}
	prefix := []byte(value[:limit])
	for len(prefix) > 0 && !utf8.Valid(prefix) {
		prefix = prefix[:len(prefix)-1]
	}
	return string(prefix)
}

func runCommandWithBoundedOutput(ctx context.Context, name string, args []string, logWriter io.Writer, action string, commandLabel string) error {
	return runCommandWithBoundedOutputEnvironmentMode(ctx, name, args, nil, "", logWriter, action, commandLabel, false)
}

func runCommandWithBoundedOutputMode(ctx context.Context, name string, args []string, logWriter io.Writer, action string, commandLabel string, preserveProcessError bool) error {
	return runCommandWithBoundedOutputEnvironmentMode(ctx, name, args, nil, "", logWriter, action, commandLabel, preserveProcessError)
}

func runCommandWithBoundedOutputEnvironment(ctx context.Context, name string, args, environment []string, logWriter io.Writer, action string, commandLabel string, terminateProcessGroup bool) error {
	return runCommandWithBoundedOutputEnvironmentMode(ctx, name, args, environment, "", logWriter, action, commandLabel, false, terminateProcessGroup)
}

func runCommandWithBoundedOutputEnvironmentMode(ctx context.Context, name string, args, environment []string, dir string, logWriter io.Writer, action string, commandLabel string, preserveProcessError bool, terminateProcessGroup ...bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if name == "xcodebuild" && (len(args) != 1 || args[0] != "-version") {
		args = append([]string{"-hideShellScriptEnvironment"}, args...)
	}
	cmd, err := trustedXcodeCommand(ctx, name, args, environment)
	if err != nil {
		return err
	}
	cmd.Dir = dir
	outputWindow := newXcodeDiagnosticBuffer(xcodebuildErrorTailLimit, logWriter)
	cmd.Stdout = outputWindow
	cmd.Stderr = outputWindow
	cleanupProcessGroup := len(terminateProcessGroup) > 0 && terminateProcessGroup[0]
	run := runXcodeCommand
	if cleanupProcessGroup {
		run = runXcodeCommandWithProcessGroupCleanup
	}
	if err := run(cmd); err != nil {
		return formatCommandOutputError(ctx, err, outputWindow, action, commandLabel, preserveProcessError)
	}
	return nil
}

type formattedCommandOutput interface {
	String() string
	Truncated() bool
	TruncationDescription() string
}

// CommandFailureError reports that a local Xcode tool ran and exited
// unsuccessfully, as opposed to asc failing to start it or the caller's
// context ending. Its message is the rendered tool failure; Unwrap exposes the
// process error only when the caller preserved it.
type CommandFailureError struct {
	message string
	err     error
}

func (e *CommandFailureError) Error() string { return e.message }

func (e *CommandFailureError) Unwrap() error { return e.err }

func formatCommandOutputError(ctx context.Context, err error, output formattedCommandOutput, action string, commandLabel string, preserveProcessError bool) error {
	detail := strings.TrimSpace(output.String())
	if ctxErr := ctx.Err(); ctxErr != nil {
		if detail != "" {
			if output.Truncated() {
				return fmt.Errorf(
					"%s %s timed out or was canceled (%s): %s: %w",
					commandLabel,
					action,
					output.TruncationDescription(),
					detail,
					ctxErr,
				)
			}
			return fmt.Errorf("%s %s timed out or was canceled: %s: %w", commandLabel, action, detail, ctxErr)
		}
		return fmt.Errorf("%s %s timed out or was canceled: %w", commandLabel, action, ctxErr)
	}
	if !isToolExitFailure(err) {
		// asc could not run the tool to completion (startup, output, or cleanup
		// failed), so this is not the tool reporting a problem with the input.
		return formatCommandRunnerError(err, detail, output, action, commandLabel, preserveProcessError)
	}
	if detail != "" {
		message := fmt.Sprintf("%s %s failed: %s", commandLabel, action, detail)
		if output.Truncated() {
			message = fmt.Sprintf("%s %s failed (%s): %s", commandLabel, action, output.TruncationDescription(), detail)
		}
		if !preserveProcessError {
			return &CommandFailureError{message: message}
		}
		return &CommandFailureError{message: fmt.Sprintf("%s: %v", message, err), err: err}
	}
	return &CommandFailureError{message: fmt.Sprintf("%s %s failed: %v", commandLabel, action, err), err: err}
}

// isToolExitFailure reports whether err only records a tool exiting with a
// non-zero status. A startup, output, or process-group cleanup failure, alone
// or joined with the exit, is an asc execution failure instead.
func isToolExitFailure(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		parts := joined.Unwrap()
		for _, part := range parts {
			if !isToolExitFailure(part) {
				return false
			}
		}
		return len(parts) > 0
	}
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() > 0
}

func formatCommandRunnerError(err error, detail string, output formattedCommandOutput, action string, commandLabel string, preserveProcessError bool) error {
	if detail != "" {
		if output.Truncated() {
			if preserveProcessError {
				return fmt.Errorf("%s %s failed (%s): %s: %w", commandLabel, action, output.TruncationDescription(), detail, err)
			}
			return fmt.Errorf("%s %s failed (%s): %s", commandLabel, action, output.TruncationDescription(), detail)
		}
		if preserveProcessError {
			return fmt.Errorf("%s %s failed: %s: %w", commandLabel, action, detail, err)
		}
		return fmt.Errorf("%s %s failed: %s", commandLabel, action, detail)
	}
	return fmt.Errorf("%s %s failed: %w", commandLabel, action, err)
}

const (
	xcodeDiagnosticLineLimit   = 8 * 1024
	xcodeDiagnosticPrefixLimit = 16 * 1024
)

var sourceLocationXcodeErrorPattern = &lazyregexp.Regexp{Expr: `^.+:[0-9]+(:[0-9]+)?:[[:space:]]+(fatal[[:space:]]+)?error:[[:space:]]+[^[:space:]]`}

var xcodeErrorToolPrefixes = map[string]struct{}{
	"actool":     {},
	"clang":      {},
	"clang++":    {},
	"codesign":   {},
	"ibtool":     {},
	"ld":         {},
	"swiftc":     {},
	"xcodebuild": {},
	"xcrun":      {},
}

var xcodeDiagnosticPathExtensions = map[string]struct{}{
	".app":          {},
	".appex":        {},
	".c":            {},
	".cc":           {},
	".cpp":          {},
	".entitlements": {},
	".framework":    {},
	".h":            {},
	".hpp":          {},
	".m":            {},
	".metal":        {},
	".mm":           {},
	".modulemap":    {},
	".plist":        {},
	".storyboard":   {},
	".strings":      {},
	".swift":        {},
	".xcassets":     {},
	".xcconfig":     {},
	".xcodeproj":    {},
	".xcworkspace":  {},
	".xib":          {},
}

type xcodeDiagnosticBuffer struct {
	mu              sync.Mutex
	limit           int
	tail            *tailBuffer
	logWriter       io.Writer
	totalBytes      int64
	diagnostics     []string
	diagnosticSet   map[string]struct{}
	diagnosticBytes int
	pending         []byte
	overflow        bool
}

func newXcodeDiagnosticBuffer(limit int, logWriter io.Writer) *xcodeDiagnosticBuffer {
	return &xcodeDiagnosticBuffer{
		limit:         max(0, limit),
		tail:          newTailBuffer(max(0, limit)),
		logWriter:     logWriter,
		diagnosticSet: make(map[string]struct{}),
	}
}

func (b *xcodeDiagnosticBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.logWriter != nil {
		written, err := b.logWriter.Write(p)
		if err != nil {
			return written, err
		}
		if written != len(p) {
			return written, io.ErrShortWrite
		}
	}
	written := len(p)
	b.totalBytes += int64(written)
	_, _ = b.tail.Write(p)
	b.consumeDiagnosticLinesLocked(p)
	return written, nil
}

func (b *xcodeDiagnosticBuffer) consumeDiagnosticLinesLocked(p []byte) {
	for len(p) > 0 {
		newline := bytes.IndexByte(p, '\n')
		if newline < 0 {
			b.appendDiagnosticFragmentLocked(p)
			return
		}
		b.appendDiagnosticFragmentLocked(p[:newline])
		b.finishDiagnosticLineLocked()
		p = p[newline+1:]
	}
}

func (b *xcodeDiagnosticBuffer) appendDiagnosticFragmentLocked(fragment []byte) {
	remaining := xcodeDiagnosticLineLimit - len(b.pending)
	if remaining > 0 {
		prefixLength := min(remaining, len(fragment))
		b.pending = append(b.pending, fragment[:prefixLength]...)
		fragment = fragment[prefixLength:]
	}
	if len(fragment) > 0 {
		b.overflow = true
	}
}

func (b *xcodeDiagnosticBuffer) finishDiagnosticLineLocked() {
	if len(b.pending) == 0 && !b.overflow {
		return
	}

	line := strings.TrimSuffix(strings.ToValidUTF8(string(b.pending), ""), "\r")
	if b.overflow {
		const omissionMarker = "…"
		line = truncateUTF8Prefix(line, xcodeDiagnosticLineLimit-len(omissionMarker)) + omissionMarker
	}
	b.pending = b.pending[:0]
	b.overflow = false

	line = strings.TrimSpace(line)
	if !isXcodeErrorDiagnostic(line) {
		return
	}
	b.addDiagnosticLocked(line)
}

func (b *xcodeDiagnosticBuffer) addDiagnosticLocked(line string) {
	if _, exists := b.diagnosticSet[line]; exists {
		return
	}

	remaining := b.diagnosticBudget() - b.diagnosticBytes
	required := len(line) + 1
	if required > remaining {
		return
	}

	b.diagnosticSet[line] = struct{}{}
	b.diagnostics = append(b.diagnostics, line)
	b.diagnosticBytes += required
}

func (b *xcodeDiagnosticBuffer) diagnosticBudget() int {
	return min(b.limit/2, xcodeDiagnosticPrefixLimit)
}

func (b *xcodeDiagnosticBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.finishDiagnosticLineLocked()
	tail := strings.ToValidUTF8(b.tail.String(), "")
	if b.totalBytes <= int64(b.limit) {
		return tail
	}

	tailDiagnostics := newXcodeDiagnosticTailIndex(tail)
	diagnostics := make([]string, 0, len(tailDiagnostics.diagnostics)+len(b.diagnostics))
	diagnosticSet := make(map[string]struct{}, cap(diagnostics))
	for _, diagnostic := range append(tailDiagnostics.diagnostics, b.diagnostics...) {
		if _, exists := diagnosticSet[diagnostic]; exists {
			continue
		}
		diagnosticSet[diagnostic] = struct{}{}
		diagnostics = append(diagnostics, diagnostic)
	}

	prefixBytes := 0
	for {
		boundary := max(0, len(tail)-(b.limit-prefixBytes))
		newPrefixBytes := appendMissingXcodeDiagnostics(
			nil, diagnostics, tailDiagnostics, boundary, b.diagnosticBudget(),
		)
		if newPrefixBytes <= prefixBytes {
			break
		}
		prefixBytes = newPrefixBytes
	}
	boundary := max(0, len(tail)-(b.limit-prefixBytes))

	var prefix strings.Builder
	prefix.Grow(prefixBytes)
	appendMissingXcodeDiagnostics(&prefix, diagnostics, tailDiagnostics, boundary, b.diagnosticBudget())
	diagnosticPrefix := prefix.String()
	// Preserve the calculated tail boundary when complete-line packing leaves unused prefix space.
	tail = truncateUTF8Suffix(tail, b.limit-prefixBytes)
	return diagnosticPrefix + tail
}

func appendMissingXcodeDiagnostics(
	destination *strings.Builder,
	diagnostics []string,
	tailDiagnostics xcodeDiagnosticTailIndex,
	boundary int,
	limit int,
) int {
	written := 0
	for _, diagnostic := range diagnostics {
		if tailDiagnostics.containsAtOrAfter(diagnostic, boundary) {
			continue
		}
		required := len(diagnostic) + 1
		if required > limit-written {
			continue
		}
		if destination != nil {
			destination.WriteString(diagnostic)
			destination.WriteByte('\n')
		}
		written += required
	}
	return written
}

type xcodeDiagnosticTailIndex struct {
	lines       map[string]int
	diagnostics []string
}

func newXcodeDiagnosticTailIndex(tail string) xcodeDiagnosticTailIndex {
	index := xcodeDiagnosticTailIndex{lines: make(map[string]int)}
	diagnosticSet := make(map[string]struct{})
	offset := 0
	for {
		newline := strings.IndexByte(tail[offset:], '\n')
		lineEnd := len(tail)
		if newline >= 0 {
			lineEnd = offset + newline
		}
		line := tail[offset:lineEnd]
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line != "" {
			lineStart := offset + strings.Index(tail[offset:lineEnd], line)
			index.lines[line] = max(index.lines[line], lineStart)
			diagnostic := line
			if len(diagnostic) > xcodeDiagnosticLineLimit {
				const omissionMarker = "…"
				diagnostic = truncateUTF8Prefix(diagnostic, xcodeDiagnosticLineLimit-len(omissionMarker)) + omissionMarker
			}
			if isXcodeErrorDiagnostic(diagnostic) {
				if _, exists := diagnosticSet[diagnostic]; !exists {
					diagnosticSet[diagnostic] = struct{}{}
					index.diagnostics = append(index.diagnostics, diagnostic)
				}
			}
		}
		if newline < 0 {
			return index
		}
		offset = lineEnd + 1
	}
}

func (i xcodeDiagnosticTailIndex) containsAtOrAfter(diagnostic string, boundary int) bool {
	diagnostic = strings.TrimSpace(diagnostic)
	if diagnostic == "" {
		return false
	}
	if start, exists := i.lines[diagnostic]; exists && start >= boundary {
		return true
	}

	if !strings.HasSuffix(diagnostic, "…") {
		return false
	}
	match := strings.TrimSuffix(diagnostic, "…")
	for line, start := range i.lines {
		if start >= boundary && strings.HasPrefix(line, match) {
			return true
		}
	}
	return false
}

func (b *xcodeDiagnosticBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalBytes > int64(b.limit)
}

func (b *xcodeDiagnosticBuffer) TruncationDescription() string {
	return fmt.Sprintf("output truncated to %d bytes; preserving recognized errors and final output", b.limit)
}

func isXcodeErrorDiagnostic(line string) bool {
	line = strings.TrimSpace(line)
	if hasXcodeErrorMessagePrefix(line) || sourceLocationXcodeErrorPattern.MatchString(line) {
		return true
	}

	colon := strings.IndexByte(line, ':')
	if colon <= 0 {
		return false
	}
	prefix := line[:colon]
	if !hasXcodeErrorMessagePrefix(strings.TrimSpace(line[colon+1:])) {
		return false
	}
	if _, ok := xcodeErrorToolPrefixes[prefix]; ok {
		return true
	}
	if strings.ContainsRune(prefix, filepath.Separator) {
		return true
	}
	_, ok := xcodeDiagnosticPathExtensions[strings.ToLower(filepath.Ext(prefix))]
	return ok
}

func hasXcodeErrorMessagePrefix(line string) bool {
	for _, prefix := range []string{"error:", "fatal error:"} {
		if strings.HasPrefix(line, prefix) && strings.TrimSpace(line[len(prefix):]) != "" {
			return true
		}
	}
	return false
}

func truncateUTF8Suffix(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(value) <= limit {
		return value
	}
	value = value[len(value)-limit:]
	for len(value) > 0 && !utf8.RuneStart(value[0]) {
		value = value[1:]
	}
	return value
}

type tailBuffer struct {
	limit     int
	data      []byte
	truncated bool
}

func newTailBuffer(limit int) *tailBuffer {
	return &tailBuffer{limit: limit}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	if len(p) >= b.limit {
		b.data = append(b.data[:0], p[len(p)-b.limit:]...)
		b.truncated = true
		return len(p), nil
	}

	if overflow := len(b.data) + len(p) - b.limit; overflow > 0 {
		if overflow >= len(b.data) {
			b.data = b.data[:0]
		} else {
			b.data = append(b.data[:0], b.data[overflow:]...)
		}
		b.truncated = true
	}

	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *tailBuffer) String() string {
	data := b.data
	if b.truncated {
		for len(data) > 0 && !utf8.RuneStart(data[0]) {
			data = data[1:]
		}
	}
	return string(data)
}

func (b *tailBuffer) Truncated() bool {
	return b.truncated
}

func (b *tailBuffer) TruncationDescription() string {
	return fmt.Sprintf("showing last %d bytes", b.limit)
}
