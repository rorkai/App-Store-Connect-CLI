package cmdtest

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestEndDateBeforeStartDateFailsBeforeAnyRequest(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	winBackCreate := []string{
		"subscriptions", "offers", "win-back", "create",
		"--subscription-id", "8000000003", "--reference-name", "spring", "--offer-id", "OFFER-1",
		"--duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--period-count", "1",
		"--eligibility-paid-months", "6", "--eligibility-last-subscribed-min", "3", "--eligibility-last-subscribed-max", "12",
		"--priority", "HIGH", "--territory", "USA",
	}

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name: "introductory create",
			args: []string{
				"subscriptions", "offers", "introductory", "create",
				"--subscription-id", "8000000003", "--all-territories", "--dry-run",
				"--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1",
				"--start-date", "2027-02-01", "--end-date", "2027-01-01",
			},
			wantErr: "--end-date must not be before --start-date",
		},
		{
			name:    "win-back create",
			args:    append(append([]string{}, winBackCreate...), "--start-date", "2027-02-01", "--end-date", "2027-01-01"),
			wantErr: "subscriptions offers win-back create: --end-date must not be before --start-date",
		},
		{
			name:    "win-back update",
			args:    []string{"subscriptions", "offers", "win-back", "update", "--id", "WB_ID", "--start-date", "2027-02-01", "--end-date", "2027-01-01"},
			wantErr: "subscriptions offers win-back update: --end-date must not be before --start-date",
		},
		{
			name: "nominations create",
			args: []string{
				"nominations", "create", "--app", "APP_ID", "--name", "Launch", "--type", "APP_LAUNCH",
				"--description", "desc", "--submitted=false",
				"--publish-start-date", "2027-03-01T08:00:00Z", "--publish-end-date", "2027-01-01T08:00:00Z",
			},
			wantErr: "--publish-end-date must not be before --publish-start-date",
		},
		{
			name: "nominations update",
			args: []string{
				"nominations", "update", "--id", "NOM_ID", "--submitted=false",
				"--publish-start-date", "2027-03-01T08:00:00Z", "--publish-end-date", "2027-01-01T08:00:00Z",
			},
			wantErr: "--publish-end-date must not be before --publish-start-date",
		},
		{
			name: "introductory import row",
			args: []string{
				"subscriptions", "offers", "introductory", "import",
				"--subscription-id", "8000000003", "--dry-run",
				"--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1",
				"--input", writeTempIntroOffersCSV(t, "territory,start_date,end_date\nUSA,2027-02-01,2027-01-01\n"),
			},
			wantErr: "row 1: end_date must not be before start_date",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitCodeWithDeps(t, test.args, test.wantErr)
		})
	}

	t.Run("same-day window passes the check", func(t *testing.T) {
		stdout, stderr, err := runRootWithDeps(t, nil,
			"subscriptions", "offers", "introductory", "create",
			"--subscription-id", "8000000003", "--territory", "USA", "--dry-run",
			"--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1",
			"--start-date", "2027-02-01", "--end-date", "2027-02-01",
		)
		if err != nil {
			t.Fatalf("run error: %v (stderr=%q)", err, stderr)
		}
		if !strings.Contains(stdout, `"created":1`) {
			t.Fatalf("expected a dry-run summary, got %q", stdout)
		}
	})
}
