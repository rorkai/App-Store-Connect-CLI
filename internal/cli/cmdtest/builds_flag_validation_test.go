package cmdtest

import (
	"path/filepath"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestBuildsInvalidInputFailsBeforeNetwork(t *testing.T) {
	const (
		processingStateErr = "Error: --processing-state must be one of VALID, PROCESSING, FAILED, INVALID, or all"
		betaReviewStateErr = "Error: --beta-review-state must be a comma-separated list of: WAITING_FOR_REVIEW, IN_REVIEW, REJECTED, APPROVED"
		includeErr         = "Error: --include must be a comma-separated list of: preReleaseVersion, individualTesters, betaGroups, betaBuildLocalizations, appEncryptionDeclaration, betaAppReviewSubmission, app, buildBetaDetail, appStoreVersion, icons, buildBundles, buildUpload"
	)

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	tests := []struct {
		name     string
		args     []string
		wantExit int
		wantErr  string
	}{
		{
			name:     "test-notes list invalid locale",
			args:     []string{"builds", "test-notes", "list", "--build-id", "build-1", "--locale", "!!!bad!!!"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  `Error: builds test-notes list: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
		},
		{
			name:     "test-notes create invalid locale",
			args:     []string{"builds", "test-notes", "create", "--build-id", "build-1", "--locale", "!!!bad!!!", "--whats-new", "test"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  `Error: builds test-notes create: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
		},
		{
			name:     "upload invalid test-notes locale",
			args:     []string{"builds", "upload", "--app", "123456789", "--ipa", ipaPath, "--version", "1.0.0", "--build-number", "42", "--test-notes", "test", "--locale", "!!!bad!!!"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  `Error: builds upload: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
		},
		{
			name:     "upload dry-run with reserve-only",
			args:     []string{"builds", "upload", "--app", "123456789", "--ipa", ipaPath, "--version", "1.0.0", "--build-number", "42", "--dry-run", "--reserve-only"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds upload: --dry-run and --reserve-only are mutually exclusive",
		},
		{
			name:     "upload reserve-only with wait",
			args:     []string{"builds", "upload", "--app", "123456789", "--ipa", ipaPath, "--version", "1.0.0", "--build-number", "42", "--reserve-only", "--wait"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds upload: --wait is not supported with --reserve-only",
		},
		{
			name:     "upload timeout without a wait",
			args:     []string{"builds", "upload", "--app", "123456789", "--ipa", ipaPath, "--version", "1.0.0", "--build-number", "42", "--timeout", "10m"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds upload: --timeout requires --wait, --test-notes, or --from-dir; ASC_UPLOAD_TIMEOUT bounds the file transfer",
		},
		{
			name:     "upload zero timeout",
			args:     []string{"builds", "upload", "--app", "123456789", "--ipa", ipaPath, "--version", "1.0.0", "--build-number", "42", "--wait", "--timeout", "0"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds upload: --timeout must be greater than 0",
		},
		{
			name:     "test-notes update invalid locale",
			args:     []string{"builds", "test-notes", "update", "--build-id", "build-1", "--locale", "!!!bad!!!", "--whats-new", "test"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  `Error: builds test-notes update: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
		},
		{
			name:     "list unknown fields",
			args:     []string{"builds", "list", "--app", "123", "--fields", "invalidField"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds list: --fields must be one of:",
		},
		{
			name:     "list empty fields",
			args:     []string{"builds", "list", "--app", "123", "--fields", ","},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds list: --fields must not be empty",
		},
		{
			name:     "list blank group",
			args:     []string{"builds", "list", "--app", "123456789", "--group", ""},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --group must not be empty",
		},
		{
			name:     "count blank group",
			args:     []string{"builds", "count", "--app", "123456789", "--group", ","},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --group must not be empty",
		},
		{
			name:     "list invalid limit",
			args:     []string{"builds", "list", "--app", "123456789", "--limit", "999"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds list: --limit must be between 1 and 200",
		},
		{
			name:     "wait build-id with since",
			args:     []string{"builds", "wait", "--build-id", "build-1", "--since", "2026-03-02T18:00:00Z"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --build-id is mutually exclusive with app-scoped selectors (--app, --latest, --version, --build-number, --platform, --since)",
		},
		{
			name:     "list invalid platform",
			args:     []string{"builds", "list", "--app", "123456789", "--platform", "ANDROID"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
		},
		{
			name:     "list invalid processing state",
			args:     []string{"builds", "list", "--app", "123456789", "--processing-state", "WRONG"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  processingStateErr,
		},
		{
			name:     "info latest invalid processing state",
			args:     []string{"builds", "info", "--app", "123456789", "--latest", "--processing-state", "WRONG"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  processingStateErr,
		},
		{
			name:     "info wait with build id",
			args:     []string{"builds", "info", "--build-id", "build-1", "--wait"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --wait requires --app with --latest or --build-number",
		},
		{
			name:     "info timeout without wait",
			args:     []string{"builds", "info", "--app", "123456789", "--latest", "--timeout", "1m"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --timeout and --poll-interval require --wait",
		},
		{
			name:     "update invalid uses-non-exempt-encryption",
			args:     []string{"builds", "update", "--build-id", "build-99", "--uses-non-exempt-encryption=maybe"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --uses-non-exempt-encryption must be 'true' or 'false'",
		},
		{
			name:     "list unknown beta review state",
			args:     []string{"builds", "list", "--app", "123456789", "--beta-review-state", "WAITING_FOR_REVIEW,PENDING"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  betaReviewStateErr,
		},
		{
			name:     "list blank beta review state",
			args:     []string{"builds", "list", "--app", "123456789", "--beta-review-state", ","},
			wantExit: rootcmd.ExitUsage,
			wantErr:  betaReviewStateErr,
		},
		{
			name:     "count blank beta review state",
			args:     []string{"builds", "count", "--app", "123456789", "--beta-review-state", ","},
			wantExit: rootcmd.ExitUsage,
			wantErr:  betaReviewStateErr,
		},
		{
			name:     "count unknown beta review state",
			args:     []string{"builds", "count", "--app", "123456789", "--beta-review-state", "PENDING"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  betaReviewStateErr,
		},
		{
			name:     "list unknown include",
			args:     []string{"builds", "list", "--app", "123456789", "--include", "app,buildBundle"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  includeErr + ` (unknown value "buildBundle")`,
		},
		{
			name:     "list blank include",
			args:     []string{"builds", "list", "--app", "123456789", "--include", ","},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: --include must not be empty",
		},
		{
			name:     "list unknown sort key",
			args:     []string{"builds", "list", "--app", "123456789", "--sort", "expirationDate"},
			wantExit: rootcmd.ExitUsage,
			wantErr:  "Error: builds: --sort must be one of: version, -version, uploadedDate, -uploadedDate, preReleaseVersion, -preReleaseVersion; version is the build number",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			asctest.NewRegistry(t).Install()

			assertExitStderr(t, test.args, test.wantExit, test.wantErr)
		})
	}
}
