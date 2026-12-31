package reviews

import (
	"context"
	"flag"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewReviewCommand returns the review parent command.
func NewReviewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "review",
		ShortUsage: "asc review <subcommand> [flags]",
		ShortHelp:  "Manage App Store review details, attachments, and submissions.",
		LongHelp: `Manage App Store review details, attachments, submissions, and items.

Examples:
  asc review status --app "123456789"
  asc review doctor --app "123456789"
  asc review submit --app "123456789" --version "1.2.3" --build-id "BUILD_ID" --confirm
  asc review details-get --id "DETAIL_ID"
  asc review details-for-version --version-id "VERSION_ID"
  asc review details-create --version-id "VERSION_ID" --contact-first-name "Dev" --contact-last-name "Support" --contact-email "dev@example.com" --contact-phone "+1 408 555 0100"
  asc review details-update --id "DETAIL_ID" --notes "Updated review notes"
  asc review attachments-list --review-detail "DETAIL_ID"
  asc review attachments-upload --review-detail "DETAIL_ID" --file "./walkthrough.mp4"
  asc review submissions list --app "123456789"
  asc review submissions-list --app "123456789"
  asc review submissions-create --app "123456789" --platform IOS
  asc review submissions-submit --id "SUBMISSION_ID" --confirm
  asc review submissions-update --id "SUBMISSION_ID" --canceled=true --confirm
  asc review submissions-items-ids --id "SUBMISSION_ID"
  asc review items list --submission "SUBMISSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type appStoreVersions --item-id "VERSION_ID"
  asc review items update --id "ITEM_ID" --resolved true
  asc review history --app "123456789"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newReviewStatusCommand(d),
			newReviewDoctorCommand(d),
			newReviewSubmitCommand(d),
			metadata.NewReviewDetailsCommand(d),
			newReviewDetailsGetCommand(d),
			newReviewDetailsForVersionCommand(d),
			newReviewDetailsCreateCommand(d),
			newReviewDetailsUpdateCommand(d),
			newReviewDetailsAttachmentsListCommand(d),
			newReviewDetailsAttachmentsGetCommand(d),
			newReviewDetailsAttachmentsUploadCommand(d),
			newReviewDetailsAttachmentsDeleteCommand(d),
			newReviewHistoryCommand(d),
			newReviewSubmissionsCommand(d),
			newReviewSubmissionsListCommand(d),
			newReviewSubmissionsGetCommand(d),
			newReviewSubmissionsCreateCommand(d),
			newReviewSubmissionsSubmitCommand(d),
			newReviewSubmissionsCancelCommand(d),
			newReviewSubmissionsUpdateCommand(d),
			newReviewSubmissionsItemsIDsCommand(d),
			newReviewItemsCommand(d),
			newReviewItemsListCommand(d),
			newReviewItemsAddCommand(d),
			newReviewItemsUpdateCommand(d),
			newReviewItemsRemoveCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 && strings.TrimSpace(args[0]) == "items-get" {
				return removedReviewItemDetailUsageError(d, "asc review items-get")
			}
			return flag.ErrHelp
		},
	}
}
