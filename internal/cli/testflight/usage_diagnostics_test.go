package testflight

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestTestFlightUsageErrorDiagnosticsPreserveContracts(t *testing.T) {
	outputDirectory := filepath.Join(t.TempDir(), "testers") + string(filepath.Separator)

	tests := []struct {
		name       string
		command    func(*shared.Deps) *ffcli.Command
		args       []string
		wantError  string
		wantStderr string
		wantCode   shared.DiagnosticCode
		wantParam  string
	}{
		{
			name:       "export group and build conflict",
			command:    newBetaTestersExportCommand,
			args:       []string{"--group", "group-1", "--build-id", "build-1"},
			wantError:  "--group cannot be combined with --build-id",
			wantStderr: "Error: --group cannot be combined with --build-id\n",
			wantCode:   shared.DiagnosticConflictingInput,
		},
		{
			name:       "export output must be a file",
			command:    newBetaTestersExportCommand,
			args:       []string{"--app", "app-1", "--output", outputDirectory},
			wantError:  "--output must be a file path",
			wantStderr: "Error: --output must be a file path\n",
			wantCode:   shared.DiagnosticInvalidInput,
			wantParam:  "--output",
		},
		{
			name:       "list group and build conflict",
			command:    newBetaTestersListCommand,
			args:       []string{"--app", "app-1", "--group", "group-1", "--build-id", "build-1"},
			wantError:  "--group cannot be combined with --build-id",
			wantStderr: "Error: --group cannot be combined with --build-id\n",
			wantCode:   shared.DiagnosticConflictingInput,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stderr, runErr := runTestFlightDiagnosticCommand(t, test.command, test.args)
			if runErr == nil {
				t.Fatal("expected usage error")
			}
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("errors.Is(flag.ErrHelp) = false, error = %v", runErr)
			}
			if runErr.Error() != test.wantError {
				t.Fatalf("error = %q, want %q", runErr, test.wantError)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}

			diagnostic, ok := shared.DiagnosticFromError(runErr)
			if !ok {
				t.Fatal("expected structured diagnostic")
			}
			if diagnostic.Code != test.wantCode || diagnostic.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v, want code %q parameter %q", diagnostic, test.wantCode, test.wantParam)
			}
		})
	}
}

func TestBetaTestersCSVUsageErrorDiagnostics(t *testing.T) {
	emptyPath := filepath.Join(t.TempDir(), "empty.csv")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatalf("write empty CSV: %v", err)
	}

	tests := []struct {
		name      string
		run       func(*shared.Deps) error
		wantError string
	}{
		{
			name: "empty file",
			run: func(d *shared.Deps) error {
				_, err := readBetaTestersCSV(d, emptyPath)
				return err
			},
			wantError: "CSV file is empty",
		},
		{
			name: "empty header",
			run: func(d *shared.Deps) error {
				_, err := validateBetaTestersCSVHeader(d, nil)
				return err
			},
			wantError: "CSV header row is required",
		},
		{
			name: "empty column name",
			run: func(d *shared.Deps) error {
				_, err := validateBetaTestersCSVHeader(d, []string{"email", ""})
				return err
			},
			wantError: "CSV header contains an empty column name",
		},
		{
			name: "unknown column",
			run: func(d *shared.Deps) error {
				_, err := validateBetaTestersCSVHeader(d, []string{"email", "mystery"})
				return err
			},
			wantError: "unknown CSV column \"mystery\" (allowed: email, first_name, last_name, groups, _asc_formula_escaping; installed_version and install_date are ignored)",
		},
		{
			name: "duplicate column",
			run: func(d *shared.Deps) error {
				_, err := validateBetaTestersCSVHeader(d, []string{"email", "Email"})
				return err
			},
			wantError: "duplicate CSV column \"email\"",
		},
		{
			name: "missing email column",
			run: func(d *shared.Deps) error {
				_, err := validateBetaTestersCSVHeader(d, []string{"first_name"})
				return err
			},
			wantError: "CSV header must include required column \"email\"",
		},
		{
			name: "empty parsed header",
			run: func(d *shared.Deps) error {
				_, _, err := parseBetaTestersCSVHeader(d, nil)
				return err
			},
			wantError: "CSV header row is required",
		},
		{
			name: "row wider than the header",
			run: func(d *shared.Deps) error {
				path := filepath.Join(t.TempDir(), "testers.csv")
				if err := os.WriteFile(path, []byte("email,first_name,last_name,groups\nada@example.com,Ada,Lovelace,Staff,\nada@example.com,Ada,Lovelace,Staff,Family\n"), 0o600); err != nil {
					return err
				}
				_, err := readBetaTestersCSV(d, path)
				return err
			},
			wantError: "CSV line 3 has more cells than the header. Quote a cell that contains a comma, such as several groups or a group name with a comma",
		},
		{
			name: "malformed legacy row",
			run: func(d *shared.Deps) error {
				_, err := parseLegacyBetaTesterCSVRow(d, []string{"First", "Last"})
				return err
			},
			wantError: "legacy CSV rows must have 3 or 4 columns: first_name,last_name,email[,groups]",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var depsStdout, depsStderr bytes.Buffer
			d := &shared.Deps{IO: &shared.IO{Out: &depsStdout, ErrOut: &depsStderr}}
			var runErr error
			if stderr := captureTestFlightDiagnosticStderr(t, func() {
				runErr = test.run(d)
			}); stderr != "" {
				t.Fatalf("process stderr = %q, want empty", stderr)
			}
			if depsStdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", depsStdout.String())
			}
			stderr := depsStderr.String()
			if runErr == nil {
				t.Fatal("expected usage error")
			}
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("errors.Is(flag.ErrHelp) = false, error = %v", runErr)
			}
			if runErr.Error() != test.wantError {
				t.Fatalf("error = %q, want %q", runErr, test.wantError)
			}
			if stderr != "Error: "+test.wantError+"\n" {
				t.Fatalf("stderr = %q, want %q", stderr, "Error: "+test.wantError+"\\n")
			}

			diagnostic, ok := shared.DiagnosticFromError(runErr)
			if !ok {
				t.Fatal("expected structured diagnostic")
			}
			if diagnostic.Code != shared.DiagnosticFileInvalidFormat || diagnostic.Parameter != "--input" {
				t.Fatalf("diagnostic = %+v, want code %q parameter %q", diagnostic, shared.DiagnosticFileInvalidFormat, "--input")
			}
		})
	}
}

func TestBetaTestersCSVUsageDiagnosticDoesNotLeakInputPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-testers.csv")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write empty CSV: %v", err)
	}
	_, err := readBetaTestersCSV(&shared.Deps{IO: &shared.IO{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}}, path)
	if err == nil {
		t.Fatal("expected usage error")
	}
	if strings.Contains(err.Error(), path) {
		t.Fatalf("error leaked input path: %q", err)
	}
	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatal("expected structured diagnostic")
	}
	if diagnostic.Parameter != "--input" {
		t.Fatalf("diagnostic parameter = %q, want --input", diagnostic.Parameter)
	}
}
