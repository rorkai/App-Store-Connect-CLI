package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestXcodeTestRejectsEmptyAuthenticationEqualsValuesWithBuiltBinary(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("asc xcode test refuses non-macOS hosts before validating flags")
	}
	binaryPath := buildASCBlackboxBinary(t)
	configPath := filepath.Join(t.TempDir(), "config.json")

	for _, authFlag := range []string{"-authenticationKeyPath", "-authenticationKeyID", "-authenticationKeyIssuerID"} {
		for _, value := range []string{"", "   "} {
			t.Run(authFlag+"/"+fmt.Sprintf("%q", value), func(t *testing.T) {
				raw := authFlag + "=" + value
				command := exec.Command(
					binaryPath,
					"xcode", "test",
					"--project", filepath.Join(t.TempDir(), "Missing.xcodeproj"),
					"--scheme", "Demo",
					"--destination", "generic/platform=iOS",
					"--xcodebuild-flag="+raw,
				)
				command.Env = isolatedCLITestEnv(configPath)
				var stdout, stderr bytes.Buffer
				command.Stdout = &stdout
				command.Stderr = &stderr

				err := command.Run()
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("error = %v, want usage failure", err)
				}
				if exitErr.ExitCode() != ExitUsage {
					t.Fatalf("exit code = %d, want %d; stderr=%q", exitErr.ExitCode(), ExitUsage, stderr.String())
				}
				wantError := fmt.Sprintf("--xcodebuild-flag %q cannot have an empty value", strings.TrimSpace(raw))
				wantPrefix := "Error: " + wantError + "\n"
				if stderr.String() != wantPrefix {
					t.Fatalf("stderr = %q, want exact usage diagnostic %q", stderr.String(), wantPrefix)
				}
				for _, unwanted := range []string{"DESCRIPTION", "USAGE", "FLAGS"} {
					if strings.Contains(stderr.String(), unwanted) {
						t.Fatalf("stderr should not dump command usage block, got %q", stderr.String())
					}
				}
				if stdout.Len() != 0 {
					t.Fatalf("stdout = %q, want empty", stdout.String())
				}
			})
		}
	}
}
