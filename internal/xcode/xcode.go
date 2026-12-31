package xcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

var (
	runtimeGOOS          = runtime.GOOS
	lookPathFn           = exec.LookPath
	statPathFn           = os.Stat
	commandContextFn     = exec.CommandContext
	activeDeveloperDirFn = activeDeveloperDir
	altoolHelpOutputFn   = readAltoolHelpOutput
)

const xcodebuildErrorTailLimit = 64 * 1024

func validateWorkspaceProjectPair(workspacePath, projectPath string) error {
	hasWorkspace := workspacePath != ""
	hasProject := projectPath != ""
	if hasWorkspace == hasProject {
		return fmt.Errorf("exactly one of --workspace or --project is %w", inputerror.ErrRequired)
	}
	return nil
}

func normalizeDirectoryPath(pathValue string) string {
	trimmed := strings.TrimSpace(pathValue)
	if trimmed == "" {
		return ""
	}
	cleaned, _ := cleanFollowingSymlinks(trimmed, false)
	return cleaned
}

// cleanFollowingSymlinks cleans path without changing what it names.
// filepath.Clean turns link/../App into App, but the operating system goes to
// the parent of the directory that link points to. It returns path as given with
// an error when a symlink before ".." leads nowhere, or, if strict is set, when
// anything before ".." is not an existing directory.
func cleanFollowingSymlinks(path string, strict bool) (string, error) {
	current := filepath.VolumeName(path)
	rest := path[len(current):]
	if rest != "" && os.IsPathSeparator(rest[0]) {
		current += string(filepath.Separator)
	}
	for _, component := range strings.FieldsFunc(rest, func(r rune) bool { return r < utf8.RuneSelf && os.IsPathSeparator(uint8(r)) }) {
		if component == ".." && current != "" {
			info, err := os.Lstat(current)
			isLink := err == nil && info.Mode()&os.ModeSymlink != 0
			if (isLink || strict) && !existingDirectory(current) {
				return path, fmt.Errorf("%s goes up from %s, which is not an existing directory", path, current)
			}
			if isLink {
				if current, err = filepath.EvalSymlinks(current); err != nil {
					return path, err
				}
			}
		}
		current = filepath.Join(current, component)
	}
	if current == ".." || strings.HasPrefix(current, ".."+string(filepath.Separator)) {
		// The shell may have entered the working directory through a symlink.
		if directory, err := os.Getwd(); err == nil {
			if resolved, err := filepath.EvalSymlinks(directory); err == nil && resolved != directory {
				return filepath.Join(resolved, current), nil
			}
		}
	}
	return current, nil
}

// InputPathNotFoundError reports that an input path named by Flag does not exist.
type InputPathNotFoundError struct {
	Flag string
	Err  error
}

func (e *InputPathNotFoundError) Error() string {
	return fmt.Sprintf("%s: %v", e.Flag, e.Err)
}

func (e *InputPathNotFoundError) Unwrap() error {
	return e.Err
}

func statInputPath(pathValue, flagName string) (os.FileInfo, error) {
	info, err := os.Stat(pathValue)
	if errors.Is(err, os.ErrNotExist) {
		return nil, &InputPathNotFoundError{Flag: flagName, Err: err}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flagName, err)
	}
	return info, nil
}

func validateExistingPath(pathValue, suffix, flagName string) error {
	trimmed := strings.TrimSpace(pathValue)
	if trimmed == "" {
		return missingFlag(flagName)
	}
	normalized := filepath.Clean(trimmed)
	if !strings.EqualFold(filepath.Ext(normalized), suffix) {
		return inputErrorf(flagName, "%s must end with %s", flagName, suffix)
	}
	info, err := statInputPath(normalized, flagName)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return inputErrorf(flagName, "%s must point to a directory", flagName)
	}
	return nil
}

func validateExistingFile(pathValue, flagName string) error {
	trimmed := strings.TrimSpace(pathValue)
	if trimmed == "" {
		return missingFlag(flagName)
	}
	info, err := statInputPath(trimmed, flagName)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return inputErrorf(flagName, "%s must point to a file", flagName)
	}
	return nil
}

func ensureXcodeAvailable(ctx context.Context) error {
	return ensureXcodeAvailableWithEnvironment(ctx, nil, false)
}

func ensureXcodeAvailableWithEnvironment(ctx context.Context, environment []string, terminateProcessGroup bool) error {
	if runtimeGOOS != "darwin" {
		return fmt.Errorf("supported on macOS only; current platform is %s", runtimeGOOS)
	}
	if err := runXcodebuildWithEnvironment(ctx, []string{"-version"}, environment, io.Discard, terminateProcessGroup); err != nil {
		if isTrustedXcodeToolUnavailable(err, "xcodebuild") {
			return &CommandFailureError{message: "xcodebuild not available; install Xcode and ensure the active developer directory is configured", err: err}
		}
		if contextError(ctx) != nil {
			return fmt.Errorf("xcodebuild not usable: %w", err)
		}
		return &CommandFailureError{message: fmt.Sprintf("xcodebuild not usable: %v", err), err: err}
	}
	return nil
}

func activeDeveloperDir(ctx context.Context) (string, error) {
	if developerDir := strings.TrimSpace(os.Getenv("DEVELOPER_DIR")); developerDir != "" {
		return filepath.Clean(developerDir), nil
	}
	return activeDeveloperDirFromTrustedSelect(ctx, nil)
}

func isBetaXcodePath(pathValue string) bool {
	if strings.TrimSpace(pathValue) == "" {
		return false
	}
	for _, segment := range strings.Split(filepath.Clean(pathValue), string(os.PathSeparator)) {
		normalized := strings.ToLower(strings.TrimSpace(segment))
		if strings.Contains(normalized, "xcode") && strings.Contains(normalized, "beta") {
			return true
		}
	}
	return false
}

func cloneStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	cloned := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		cloned = append(cloned, trimmed)
	}
	return cloned
}

func runXcodebuild(ctx context.Context, args []string, logWriter io.Writer) error {
	return runCommandWithBoundedOutput(ctx, "xcodebuild", args, logWriter, summarizeAction(args), "xcodebuild")
}

func runXcodebuildWithEnvironment(ctx context.Context, args, environment []string, logWriter io.Writer, terminateProcessGroup bool) error {
	return runCommandWithBoundedOutputEnvironment(ctx, "xcodebuild", args, environment, logWriter, summarizeAction(args), "xcodebuild", terminateProcessGroup)
}

func runXcodebuildForBuild(ctx context.Context, args []string, logWriter io.Writer) error {
	return runCommandWithBoundedOutputMode(ctx, "xcodebuild", args, logWriter, summarizeAction(args), "xcodebuild", true)
}

func runXcodebuildForTest(ctx context.Context, dir string, args []string, logWriter io.Writer) error {
	return runCommandWithBoundedOutputEnvironmentMode(ctx, "xcodebuild", args, nil, dir, logWriter, summarizeAction(args), "xcodebuild", true)
}

func summarizeAction(args []string) string {
	if containsArg(args, "-version") {
		return "-version"
	}
	if containsArg(args, "-exportArchive") {
		return "export"
	}
	if containsArg(args, "archive") {
		return "archive"
	}
	if containsArg(args, "build") {
		return "build"
	}
	return "command"
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// missingFlagError reports a required command-line flag that was not given.
// Its MissingFlag method lets the CLI report the flag for JSON callers.
type missingFlagError struct{ flag string }

func missingFlag(flag string) error { return &missingFlagError{flag: flag} }

func (e *missingFlagError) Error() string { return e.flag + " is required" }

// MissingFlag returns the flag that was not given.
func (e *missingFlagError) MissingFlag() string { return e.flag }
