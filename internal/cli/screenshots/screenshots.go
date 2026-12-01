package screenshots

import (
	"context"
	"flag"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/assets"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shots"
)

// NewScreenshotsCommand returns the top-level screenshots command.
func NewScreenshotsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("screenshots", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "screenshots",
		ShortUsage: "asc screenshots <subcommand> [flags]",
		ShortHelp:  "Upload and manage App Store screenshots, including local capture, framing, and matrices.",
		LongHelp: `Manage the full screenshot workflow from local capture to App Store upload.

If you face issues, please file feedback at:
https://github.com/rorkai/App-Store-Connect-CLI/issues/new/choose

Local workflow:
  asc screenshots validate-plan --plan .asc/screenshots.json
  asc screenshots run --plan .asc/screenshots.json
  asc screenshots matrix --plan .asc/screenshots-matrix.json
  asc screenshots capture --bundle-id "com.example.app" --name home
  asc screenshots frame --input ./screenshots/raw/home.png --device iphone-air
  asc screenshots review-generate --framed-dir ./screenshots/framed
  asc screenshots review-open --output-dir ./screenshots/review
  asc screenshots review-approve --all-ready --output-dir ./screenshots/review
  asc screenshots plan --app "123456789" --version "1.2.3"
  asc screenshots apply --app "123456789" --version "1.2.3" --confirm
  asc screenshots list-frame-devices --output json

App Store workflow:
  asc screenshots list --version-localization "VERSION_LOCALIZATION_ID"
  asc screenshots list --version "VERSION_ID" --locale "en-US"
  asc screenshots list --app "123456789" --version "1.2.3"
  asc screenshots list --set-id "SET_ID"
  asc screenshots sizes
  asc screenshots sizes --all
  asc screenshots validate --path "./screenshots/iphone" --device-type "IPHONE_65"
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots/iphone" --device-type "IPHONE_65"
  asc screenshots upload --app "123456789" --version "1.2.3" --path "./screenshots" --device-type "IPHONE_65"
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots/ipad" --device-type "IPAD_PRO_3GEN_129"
  asc screenshots download --version-localization "VERSION_LOCALIZATION_ID" --output-dir "./screenshots/downloaded"
  asc screenshots reorder --set-id "SET_ID" --ids "THIRD_ID,FIRST_ID,SECOND_ID"
  asc screenshots delete --id "SCREENSHOT_ID" --confirm

For most iOS submissions, one iPhone set (IPHONE_65) and one iPad set
(IPAD_PRO_3GEN_129) are enough. "asc screenshots sizes" focuses on these by
default; use --all only when you need the full matrix.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			shots.NewShotsRunCommand(d),
			shots.NewShotsValidatePlanCommand(d),
			shots.NewShotsMatrixCommand(d),
			shots.NewShotsCaptureCommand(d),
			shots.NewShotsFrameCommand(d),
			shots.NewShotsFramesListDevicesCommand(d),
			shots.NewShotsReviewGenerateCommand(d),
			shots.NewShotsReviewOpenCommand(d),
			shots.NewShotsReviewApproveCommand(d),
			assets.NewAssetsScreenshotsPlanCommand(d),
			assets.NewAssetsScreenshotsApplyCommand(d),
			assets.NewAssetsScreenshotsListCommand(d),
			assets.NewAssetsScreenshotsSizesCommand(d),
			assets.NewAssetsScreenshotsCoverageCommand(d),
			assets.NewAssetsScreenshotsValidateCommand(d),
			assets.NewAssetsScreenshotsUploadCommand(d),
			assets.NewAssetsScreenshotsDownloadCommand(d),
			assets.NewAssetsScreenshotsReorderCommand(d),
			assets.NewAssetsScreenshotsDeleteCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}
