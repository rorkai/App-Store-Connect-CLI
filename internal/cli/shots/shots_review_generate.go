package shots

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
)

const (
	defaultShotsReviewRawDir    = "./screenshots/raw"
	defaultShotsReviewFramedDir = "./screenshots/framed"
	defaultShotsReviewOutputDir = "./screenshots/review"
)

// NewShotsReviewGenerateCommand returns screenshots review-generate subcommand.
func NewShotsReviewGenerateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-generate", flag.ExitOnError)
	rawDir := fs.String("raw-dir", defaultShotsReviewRawDir, "Directory containing raw screenshots (optional)")
	shared.AllowBlankFlags(fs, "raw-dir") // empty reviews the framed images only
	framedDir := fs.String("framed-dir", defaultShotsReviewFramedDir, "Directory containing framed screenshots (required)")
	outputDir := fs.String("output-dir", defaultShotsReviewOutputDir, "Directory to write HTML and JSON review artifacts")
	approvalPath := fs.String("approval-path", "", "Optional approvals file path (default: <output-dir>/approved.json)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "review-generate",
		ShortUsage: "asc screenshots review-generate [flags]",
		ShortHelp:  "Generate HTML side-by-side review and JSON manifest.",
		LongHelp: `Generate review artifacts for screenshots:

- HTML report for visual QA (raw vs framed side-by-side)
- JSON manifest for agent checks (size, locale/device grouping, approval state)`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			framed := *framedDir
			if strings.TrimSpace(framed) == "" {
				return d.RequiredFlag("--framed-dir")
			}

			result, err := screenshots.GenerateReview(ctx, screenshots.ReviewRequest{
				RawDir:       userPath(d, *rawDir),
				FramedDir:    userPath(d, framed),
				OutputDir:    userPath(d, *outputDir),
				ApprovalPath: *approvalPath,
			})
			if err != nil {
				err = fmt.Errorf("screenshots review-generate: %w", err)
				if _, ok := errors.AsType[*screenshots.FramedDirectoryError](err); ok {
					return shared.ClassifyLocalFileError(err, "--framed-dir", "")
				}
				return err
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}
