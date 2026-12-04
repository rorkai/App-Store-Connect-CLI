package cloudkit

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/credentialenv"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

type cktoolRunnerFunc func(ctx context.Context, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error

var runCKToolFn cktoolRunnerFunc = xcode.RunCKTool

// SetRunCKToolForTesting replaces the cktool subprocess runner in tests.
func SetRunCKToolForTesting(fn func(ctx context.Context, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error) func() {
	previous := runCKToolFn
	if fn == nil {
		runCKToolFn = xcode.RunCKTool
	} else {
		runCKToolFn = fn
	}
	return func() { runCKToolFn = previous }
}

// envManagementToken is the variable cktool reads its management token from.
// Without it, cktool uses the token saved by `cktool save-token`.
const envManagementToken = "CLOUDKIT_MANAGEMENT_TOKEN"

// cktoolAuthFailures are the messages cktool prints when it finds no
// management token or Apple rejects the one it sent.
var cktoolAuthFailures = []string{
	"No management token found",
	"Session has expired or is invalid",
}

// cktoolValidationFailure is the line cktool prints when the server rejects a
// schema, which it can do while still exiting 0.
const cktoolValidationFailure = "Schema validation failed"

func buildCKToolEnv() []string {
	base := os.Environ()
	filtered := make([]string, 0, len(base))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if credentialenv.IsSensitive(name) && name != envManagementToken {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func execCKTool(ctx context.Context, args []string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	err := runCKToolFn(ctx, args, buildCKToolEnv(), nil, &stdout, &stderr)
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		for _, marker := range cktoolAuthFailures {
			if strings.Contains(detail, marker) {
				return stdout.String(), stderr.String(), fmt.Errorf("cktool %s failed: %w: %s: %w", args[0], ErrManagementToken, marker, err)
			}
		}
		if detail != "" {
			return stdout.String(), stderr.String(), fmt.Errorf("cktool %s failed: %s: %w", args[0], detail, err)
		}
		return stdout.String(), stderr.String(), fmt.Errorf("cktool %s failed: %w", args[0], err)
	}
	for _, output := range []string{stdout.String(), stderr.String()} {
		if strings.Contains(output, cktoolValidationFailure) {
			return stdout.String(), stderr.String(), fmt.Errorf("cktool %s failed: %s", args[0], strings.TrimSpace(output))
		}
	}
	return stdout.String(), stderr.String(), nil
}

// ExportSchema exports a container's .ckdb schema using cktool.
func ExportSchema(ctx context.Context, teamID, containerID, environment string) ([]byte, error) {
	args := []string{
		"export-schema",
		"--team-id", strings.TrimSpace(teamID),
		"--container-id", strings.TrimSpace(containerID),
		"--environment", strings.TrimSpace(environment),
	}
	stdout, _, err := execCKTool(ctx, args)
	if err != nil {
		return nil, err
	}
	return []byte(stdout), nil
}

// ValidateSchema validates a local .ckdb schema file against a container environment.
func ValidateSchema(ctx context.Context, teamID, containerID, environment, filePath string) (string, error) {
	args := []string{
		"validate-schema",
		"--team-id", strings.TrimSpace(teamID),
		"--container-id", strings.TrimSpace(containerID),
		"--environment", strings.TrimSpace(environment),
		"--file", filePath,
	}
	stdout, stderr, err := execCKTool(ctx, args)
	if err != nil {
		return "", err
	}
	msg := strings.TrimSpace(stdout)
	if msg == "" {
		msg = strings.TrimSpace(stderr)
	}
	return msg, nil
}

// ImportSchema imports a local .ckdb schema file into the development environment.
func ImportSchema(ctx context.Context, teamID, containerID, environment, filePath string, validate bool) (string, error) {
	environment = strings.ToLower(strings.TrimSpace(environment))
	if environment != "development" {
		return "", fmt.Errorf("cktool import-schema only supports the development environment; promote schemas to production in CloudKit Console")
	}
	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(fmt.Sprintf("cktool import-schema %s (%s)", strings.TrimSpace(containerID), environment))); err != nil {
		return "", err
	}
	args := []string{
		"import-schema",
		"--team-id", strings.TrimSpace(teamID),
		"--container-id", strings.TrimSpace(containerID),
		"--environment", environment,
		"--file", filePath,
	}
	if validate {
		args = append(args, "--validate")
	}
	stdout, stderr, err := execCKTool(ctx, args)
	if err != nil {
		return "", err
	}
	msg := strings.TrimSpace(stdout)
	if msg == "" {
		msg = strings.TrimSpace(stderr)
	}
	return msg, nil
}

// ResetSchema resets a container's development schema to match production and
// deletes all development data, using cktool reset-schema.
func ResetSchema(ctx context.Context, teamID, containerID string) (string, error) {
	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(fmt.Sprintf("cktool reset-schema %s (development)", strings.TrimSpace(containerID)))); err != nil {
		return "", err
	}
	args := []string{
		"reset-schema",
		"--team-id", strings.TrimSpace(teamID),
		"--container-id", strings.TrimSpace(containerID),
	}
	stdout, stderr, err := execCKTool(ctx, args)
	if err != nil {
		return "", err
	}
	msg := strings.TrimSpace(stdout)
	if msg == "" {
		msg = strings.TrimSpace(stderr)
	}
	return msg, nil
}
