package shots

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
)

// NewShotsReviewApproveCommand returns screenshots review-approve subcommand.
func NewShotsReviewApproveCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-approve", flag.ExitOnError)
	outputDir := fs.String("output-dir", defaultShotsReviewOutputDir, "Directory containing review artifacts")
	manifestPath := fs.String("manifest-path", "", "Optional manifest path (default: <output-dir>/manifest.json)")
	approvalPath := fs.String("approval-path", "", "Optional approvals path (default: <output-dir>/approved.json)")
	allReady := fs.Bool("all-ready", false, "Approve all entries with status=ready")
	key := shared.OnceCSVFlag(fs, "key", "", "Review key(s) to approve, comma-separated (locale|device|screenshot_id)")
	screenshotID := fs.String("id", "", "Screenshot ID to approve")
	locale := fs.String("locale", "", "Locale selector/filter for matching review entries")
	device := fs.String("device", "", "Device selector/filter for matching review entries")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "review-approve",
		ShortUsage: "asc screenshots review-approve [--all-ready | --key key1,key2 | --id home] [flags]",
		ShortHelp:  "Write/update approved.json from review manifest selectors.",
		LongHelp: `Approve review entries and persist to approved.json.

Selectors:
- --all-ready: approve all status=ready entries
- --key: approve exact review key(s), comma-separated
- --id: approve by screenshot ID (optionally narrowed by --locale/--device)
- --locale/--device: approve all entries matching locale/device filters`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectBlankFlags(fs, "key", "id", "locale", "device"); err != nil {
				return err
			}
			keys := shared.SplitCSV(*key)
			id := strings.TrimSpace(*screenshotID)
			localeVal := strings.TrimSpace(*locale)
			deviceVal := strings.TrimSpace(*device)
			if (*allReady && (len(keys) > 0 || id != "")) || (len(keys) > 0 && id != "") {
				return d.UsageError("choose only one of --all-ready, --key, or --id")
			}
			if !*allReady && len(keys) == 0 && id == "" && localeVal == "" && deviceVal == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: provide at least one selector: --all-ready, --key, --id, --locale, or --device")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticRequiredInputMissing, "")
			}

			result, err := screenshots.ApproveReview(ctx, screenshots.ReviewApproveRequest{
				OutputDir:    userPath(d, *outputDir),
				ManifestPath: *manifestPath,
				ApprovalPath: *approvalPath,
				AllReady:     *allReady,
				Keys:         keys,
				KeyList:      *key,
				ScreenshotID: id,
				Locale:       localeVal,
				Device:       deviceVal,

				ImagesBesideManifest: strings.TrimSpace(*manifestPath) != "" && !shared.FlagProvided(fs, "output-dir"),
			})
			if err != nil {
				return fmt.Errorf("screenshots review-approve: %w", err)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}
