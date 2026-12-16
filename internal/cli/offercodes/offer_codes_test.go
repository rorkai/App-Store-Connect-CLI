package offercodes

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"path/filepath"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestOfferCodesUsageErrorsWriteToDepsStderr(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	tests := []struct {
		name           string
		build          func(*shared.Deps) *ffcli.Command
		args           []string
		wantStderr     string
		wantDiagnostic *shared.Diagnostic
	}{
		{
			name:       "values without batch ID",
			build:      NewOfferCodesValuesCommand,
			wantStderr: "Error: --batch-id is required\n",
		},
		{
			name:       "values with an unknown file format",
			build:      NewOfferCodesValuesCommand,
			args:       []string{"--batch-id", "BATCH", "--format", "xml"},
			wantStderr: "Error: --format must be text or csv\n",
		},
		{
			name:           "values with --app without --redeem-url",
			build:          NewOfferCodesValuesCommand,
			args:           []string{"--batch-id", "BATCH", "--app", "6837858011"},
			wantStderr:     "Error: --app requires --redeem-url\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--app"},
		},
		{
			name:           "values with --redeem-url without app ID",
			build:          NewOfferCodesValuesCommand,
			args:           []string{"--batch-id", "BATCH", "--redeem-url"},
			wantStderr:     "Error: --app is required\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticRequiredInputMissing, Parameter: "--app"},
		},
		{
			name:       "generate without offer code ID",
			build:      NewOfferCodesGenerateCommand,
			wantStderr: "Error: --offer-code-id is required\n\n",
		},
		{
			name:           "generate without quantity",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--expiration-date", "2026-12-31"},
			wantStderr:     "Error: --quantity is required\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticRequiredInputMissing, Parameter: "--quantity"},
		},
		{
			name:           "generate with explicit zero quantity",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "0", "--expiration-date", "2026-12-31"},
			wantStderr:     "Error: --quantity must be a positive integer\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:           "generate with explicit negative quantity",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "-5", "--expiration-date", "2026-12-31"},
			wantStderr:     "Error: --quantity must be a positive integer\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:           "generate production batch below Apple's minimum",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "10", "--expiration-date", "2026-12-31"},
			wantStderr:     "Error: --quantity must be between 500 and 25000 for PRODUCTION batches\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:           "generate production batch above Apple's maximum",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "30000", "--expiration-date", "2026-12-31", "--environment", "production"},
			wantStderr:     "Error: --quantity must be between 500 and 25000 for PRODUCTION batches\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:           "generate SANDBOX batch below Apple's minimum",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "5", "--expiration-date", "2026-12-31", "--environment", "SANDBOX"},
			wantStderr:     "Error: --quantity must be between 10 and 10000 for SANDBOX batches\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:           "generate SANDBOX batch above Apple's maximum",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "10001", "--expiration-date", "2026-12-31", "--environment", "SANDBOX"},
			wantStderr:     "Error: --quantity must be between 10 and 10000 for SANDBOX batches\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:           "generate with a past expiration date",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "500", "--expiration-date", "2020-01-01"},
			wantStderr:     "Error: --expiration-date must be after today (2026-12-16 in US Pacific time)\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--expiration-date"},
		},
		{
			name:           "generate expiring today",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "500", "--expiration-date", "2026-12-16"},
			wantStderr:     "Error: --expiration-date must be after today (2026-12-16 in US Pacific time)\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--expiration-date"},
		},
		{
			name:           "generate with --redeem-url without --output",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "500", "--expiration-date", "2026-12-31", "--redeem-url"},
			wantStderr:     "Error: --redeem-url requires --output\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--redeem-url"},
		},
		{
			name:           "generate with --app without --redeem-url",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "500", "--expiration-date", "2026-12-31", "--output", "./codes.txt", "--app", "6837858011"},
			wantStderr:     "Error: --app requires --redeem-url\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--app"},
		},
		{
			name:           "generate with --redeem-url without app ID",
			build:          NewOfferCodesGenerateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--quantity", "500", "--expiration-date", "2026-12-31", "--output", "./codes.txt", "--redeem-url"},
			wantStderr:     "Error: --app is required\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticRequiredInputMissing, Parameter: "--app"},
		},
		{
			name:           "custom code create with explicit zero quantity",
			build:          newOfferCodeCustomCodesCreateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--code", "SPRING", "--quantity", "0"},
			wantStderr:     "Error: --quantity must be a positive integer\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:           "custom code create with explicit negative quantity",
			build:          newOfferCodeCustomCodesCreateCommand,
			args:           []string{"--offer-code-id", "OFFER", "--code", "SPRING", "--quantity", "-5"},
			wantStderr:     "Error: --quantity must be a positive integer\n",
			wantDiagnostic: &shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--quantity"},
		},
		{
			name:       "custom code create with a bad expiration date",
			build:      newOfferCodeCustomCodesCreateCommand,
			args:       []string{"--offer-code-id", "OFFER", "--code", "SPRING", "--quantity", "1", "--expiration-date", "soon"},
			wantStderr: "Error: --expiration-date must be in YYYY-MM-DD format\n",
		},
		{
			name: "active update without ID",
			build: func(d *shared.Deps) *ffcli.Command {
				return NewActiveUpdateCommand(ActiveUpdateCommandConfig{FlagSetName: "update", Name: "update", IDFlag: "custom-code-id", Deps: d})
			},
			wantStderr: "Error: --custom-code-id is required\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := test.build(&shared.Deps{
				IO:  &shared.IO{Out: &stdout, ErrOut: &stderr},
				Now: func() time.Time { return time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC) },
			})
			cmd.FlagSet.Init(cmd.Name, flag.ContinueOnError)
			if err := cmd.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Exec(context.Background(), cmd.FlagSet.Args())
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", err)
			}
			if stdout.Len() != 0 {
				t.Fatalf("expected empty stdout, got %q", stdout.String())
			}
			if stderr.String() != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr.String(), test.wantStderr)
			}
			if test.wantDiagnostic != nil {
				got, ok := shared.DiagnosticFromError(err)
				if !ok {
					t.Fatalf("expected diagnostic %+v, got none", *test.wantDiagnostic)
				}
				if got.Code != test.wantDiagnostic.Code || got.Parameter != test.wantDiagnostic.Parameter {
					t.Fatalf("diagnostic = %+v, want %+v", got, *test.wantDiagnostic)
				}
			}
		})
	}
}
