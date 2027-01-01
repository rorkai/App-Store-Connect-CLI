package reviews

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newReviewDetailsAttachmentsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("attachments-list", flag.ExitOnError)

	target := bindReviewAttachmentTarget(fs)
	fields := fs.String("fields", "", "Fields to include: "+strings.Join(reviewAttachmentFieldList(), ", "))
	detailFields := fs.String("detail-fields", "", "Review detail fields to include: "+strings.Join(reviewDetailFieldList(), ", "))
	include := fs.String("include", "", "Include relationships: "+strings.Join(reviewAttachmentIncludeList(), ", "))
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "attachments-list",
		ShortUsage: "asc review attachments-list (--review-detail REVIEW_DETAIL_ID | --version-id VERSION_ID | --app APP_ID --version VERSION | --next URL) [flags]",
		ShortHelp:  "List review attachments for a review detail.",
		LongHelp: `List review attachments for a review detail.

To add one, use asc review attachments-upload.

` + reviewAttachmentSelectorHelp + `

Examples:
  asc review attachments-list --review-detail "REVIEW_DETAIL_ID"
  asc review attachments-list --version-id "VERSION_ID"
  asc review attachments-list --app "APP_ID" --version "1.2.3"
  asc review attachments-list --review-detail "REVIEW_DETAIL_ID" --fields "fileName,fileSize" --limit 50
  asc review attachments-list --review-detail "REVIEW_DETAIL_ID" --paginate
  asc review attachments-list --next "<links.next>"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "review attachments-list", 200, "fields", "detail-fields", "include", "limit", "version-id", "version", "platform", "app"); err != nil {
				return err
			}
			nextValue := strings.TrimSpace(*next)

			if nextValue == "" {
				if err := target.validate(d); err != nil {
					return err
				}
				if strings.TrimSpace(*target.version) == "" {
					target.app = target.app.ForRead(*target.detailID, *target.versionID)
				}
			}

			fieldsValue, err := normalizeReviewAttachmentFields(*fields)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("review attachments-list: %w", err)), shared.DiagnosticInvalidInput, "--fields")
			}
			detailFieldsValue, err := normalizeReviewDetailFields(*detailFields)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("review attachments-list: %w", err)), shared.DiagnosticInvalidInput, "--detail-fields")
			}
			includeValue, err := normalizeReviewAttachmentInclude(*include)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("review attachments-list: %w", err)), shared.DiagnosticInvalidInput, "--include")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review attachments-list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			reviewDetailValue := ""
			if nextValue == "" {
				if reviewDetailValue, err = target.resolve(requestCtx, client, "review attachments-list"); err != nil {
					return err
				}
				if shared.FlagProvided(fs, "version-id", "app", "version") {
					requestCtx = asc.WithNoRedirectReads(requestCtx)
				}
			}

			opts := []asc.AppStoreReviewAttachmentsOption{
				asc.WithAppStoreReviewAttachmentsFields(fieldsValue),
				asc.WithAppStoreReviewAttachmentReviewDetailFields(detailFieldsValue),
				asc.WithAppStoreReviewAttachmentsInclude(includeValue),
				asc.Limit[asc.AppStoreReviewAttachmentsOption](*limit),
				asc.NextURL[asc.AppStoreReviewAttachmentsOption](*next),
			}

			if *paginate {
				paginateOpts := opts
				if nextValue == "" {
					paginateOpts = append(paginateOpts, asc.Limit[asc.AppStoreReviewAttachmentsOption](200))
				}
				pages, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						resp, err := client.GetAppStoreReviewAttachmentsForReviewDetail(ctx, reviewDetailValue, paginateOpts...)
						if err != nil || *includeSensitive {
							return resp, err
						}
						return asc.RedactAppStoreReviewDetailIncludesInListResponse(resp)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						resp, err := client.GetAppStoreReviewAttachmentsForReviewDetail(ctx, "", asc.NextURL[asc.AppStoreReviewAttachmentsOption](nextURL))
						if err != nil || *includeSensitive {
							return resp, err
						}
						return asc.RedactAppStoreReviewDetailIncludesInListResponse(resp)
					},
				)
				if err != nil {
					return fmt.Errorf("review attachments-list: %w", err)
				}

				shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
				return d.PrintOutput(pages, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppStoreReviewAttachmentsForReviewDetail(requestCtx, reviewDetailValue, opts...)
			if err != nil {
				return fmt.Errorf("review attachments-list: failed to fetch: %w", err)
			}

			shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
			if *includeSensitive {
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}
			safe, err := asc.RedactAppStoreReviewDetailIncludesInListResponse(resp)
			if err != nil {
				return fmt.Errorf("review attachments-list: %w", err)
			}
			return d.PrintOutput(safe, *output.Output, *output.Pretty)
		},
	}
}

func newReviewDetailsAttachmentsGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("attachments-get", flag.ExitOnError)

	attachmentID := shared.BindResourceIDFlag(fs, "id", "appStoreReviewAttachments", "Review attachment ID (required)")
	fields := fs.String("fields", "", "Fields to include: "+strings.Join(reviewAttachmentFieldList(), ", "))
	detailFields := fs.String("detail-fields", "", "Review detail fields to include: "+strings.Join(reviewDetailFieldList(), ", "))
	include := fs.String("include", "", "Include relationships: "+strings.Join(reviewAttachmentIncludeList(), ", "))
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "attachments-get",
		ShortUsage: "asc review attachments-get --id \"ATTACHMENT_ID\"",
		ShortHelp:  "Get a review attachment by ID.",
		LongHelp: `Get a review attachment by ID.

Examples:
  asc review attachments-get --id "ATTACHMENT_ID"
  asc review attachments-get --id "ATTACHMENT_ID" --fields "fileName,fileSize"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			attachmentValue := strings.TrimSpace(*attachmentID)
			if attachmentValue == "" {
				return d.RequiredFlag("--id")
			}

			fieldsValue, err := normalizeReviewAttachmentFields(*fields)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("review attachments-get: %w", err)), shared.DiagnosticInvalidInput, "--fields")
			}
			detailFieldsValue, err := normalizeReviewDetailFields(*detailFields)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("review attachments-get: %w", err)), shared.DiagnosticInvalidInput, "--detail-fields")
			}
			includeValue, err := normalizeReviewAttachmentInclude(*include)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("review attachments-get: %w", err)), shared.DiagnosticInvalidInput, "--include")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review attachments-get: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetAppStoreReviewAttachment(
				requestCtx, attachmentValue,
				asc.WithAppStoreReviewAttachmentsFields(fieldsValue),
				asc.WithAppStoreReviewAttachmentReviewDetailFields(detailFieldsValue),
				asc.WithAppStoreReviewAttachmentsInclude(includeValue),
			)
			if err != nil {
				return fmt.Errorf("review attachments-get: failed to fetch: %w", err)
			}

			shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
			if *includeSensitive {
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}
			safe, err := asc.RedactAppStoreReviewDetailIncludesInSingleResponse(resp)
			if err != nil {
				return fmt.Errorf("review attachments-get: %w", err)
			}
			return d.PrintOutput(safe, *output.Output, *output.Pretty)
		},
	}
}

func newReviewDetailsAttachmentsUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("attachments-upload", flag.ExitOnError)

	target := bindReviewAttachmentTarget(fs)
	filePath := fs.String("file", "", "Path to attachment file (required)")
	replace := fs.Bool("replace", false, "Delete the attachment the review detail already has, then upload the file (requires --confirm)")
	confirm := fs.Bool("confirm", false, "Confirm the deletion performed by --replace (required with --replace)")
	wait := fs.Bool("wait", false, "Wait until App Store Connect has processed the attachment (COMPLETE or FAILED)")
	timeout := fs.Duration("timeout", reviewAttachmentWaitTimeout, "Maximum time to wait for processing with --wait")
	pollInterval := shared.BindMediaPollIntervalFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "attachments-upload",
		ShortUsage: "asc review attachments-upload (--review-detail REVIEW_DETAIL_ID | --version-id VERSION_ID | --app APP_ID --version VERSION) --file ./attachment.pdf [flags]",
		ShortHelp:  "Upload a review attachment.",
		LongHelp: `Upload a review attachment.

` + reviewAttachmentSelectorHelp + `

App Store Connect keeps one attachment per version, so a new file can only be
uploaded after the old attachment is deleted. --replace --confirm does both; the
local file is checked first. If the upload then fails, the old attachment is
gone and the error says so. To do it by hand, find the attachment with "asc
review attachments-list", then run "asc review attachments-delete --id
ATTACHMENT_ID --confirm".

The command returns once the file is uploaded, while App Store Connect may still
be processing it (UPLOAD_COMPLETE). --wait waits for COMPLETE and fails on
FAILED.

Examples:
  asc review attachments-upload --review-detail "REVIEW_DETAIL_ID" --file ./review-doc.pdf
  asc review attachments-upload --version-id "VERSION_ID" --file ./review-doc.pdf --wait
  asc review attachments-upload --app "APP_ID" --version "1.2.3" --file ./demo.mp4 --replace --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := target.validate(d); err != nil {
				return err
			}
			if *replace && !*confirm {
				return d.RequiredFlagError("--confirm", "--confirm is required with --replace, which deletes the attachment the review detail already has")
			}
			if *confirm && !*replace {
				return shared.WithDiagnostic(d.InvalidUsageError("--confirm only applies to --replace"), shared.DiagnosticInvalidInput, "--confirm")
			}
			if !*wait && shared.FlagProvided(fs, "timeout", "poll-interval") {
				return d.InvalidUsageError("--timeout and --poll-interval require --wait")
			}
			if *timeout <= 0 {
				return d.InvalidUsageError("--timeout must be greater than 0")
			}
			ctx, err := pollInterval.ApplyWith(ctx, d)
			if err != nil {
				return err
			}

			pathValue := *filePath
			if strings.TrimSpace(pathValue) == "" {
				return d.RequiredFlag("--file")
			}

			if strings.TrimSpace(filepath.Base(pathValue)) == "" {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review attachments-upload: the name of the file %q is blank; App Store Connect requires a file name", pathValue)), shared.DiagnosticFileInvalidFormat, "--file")
			}

			info, err := os.Lstat(pathValue)
			if err != nil {
				code := shared.DiagnosticFileInvalidFormat
				switch {
				case errors.Is(err, os.ErrNotExist):
					code = shared.DiagnosticFileNotFound
				case errors.Is(err, os.ErrPermission):
					code = shared.DiagnosticFilePermissionDenied
				}
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review attachments-upload: %w", err)), code, "--file")
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review attachments-upload: refusing to read symlink %q", pathValue)), shared.DiagnosticFileInvalidFormat, "--file")
			}
			if info.IsDir() {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review attachments-upload: %q is a directory", pathValue)), shared.DiagnosticFileInvalidFormat, "--file")
			}
			if info.Size() <= 0 {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review attachments-upload: file size must be greater than 0")), shared.DiagnosticFileInvalidFormat, "--file")
			}
			// The same open file is checked and uploaded, so a file that changes
			// place after --replace deleted the old attachment does no harm.
			source, err := shared.OpenExistingNoFollow(pathValue)
			if err != nil {
				code := shared.DiagnosticFileInvalidFormat
				switch {
				case errors.Is(err, os.ErrNotExist):
					code = shared.DiagnosticFileNotFound
				case errors.Is(err, os.ErrPermission):
					code = shared.DiagnosticFilePermissionDenied
				}
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review attachments-upload: upload failed: %w", err)), code, "--file")
			}
			defer source.Close()
			if info, err = source.Stat(); err != nil {
				return fmt.Errorf("review attachments-upload: %w", err)
			}
			if !info.Mode().IsRegular() || info.Size() <= 0 {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review attachments-upload: %q changed while it was opened; run the command again", pathValue)), shared.DiagnosticFileInvalidFormat, "--file")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review attachments-upload: %w", err)
			}

			checksum, err := asc.ComputeFileChecksumFromFile(source, asc.ChecksumAlgorithmMD5)
			if err != nil {
				return fmt.Errorf("review attachments-upload: checksum failed: %w", err)
			}

			resolveCtx, resolveCancel := d.Timeout(ctx)
			detailID, err := target.resolve(resolveCtx, client, "review attachments-upload")
			resolveCancel()
			if err != nil {
				return err
			}

			var replaced []asc.Resource[asc.AppStoreReviewAttachmentAttributes]
			if *replace {
				if replaced, err = deleteReviewAttachments(ctx, d, client, detailID); err != nil {
					return fmt.Errorf("review attachments-upload: nothing was uploaded: %w", err)
				}
			}

			resp, err := uploadReviewAttachment(ctx, d, client, detailID, filepath.Base(pathValue), source, info.Size(), checksum.Hash, *replace)
			if err != nil {
				return withDeletedReviewAttachments(fmt.Errorf("review attachments-upload: %w", err), reviewAttachmentAfterReplaceHint, detailID, replaced)
			}
			_ = source.Close() // Windows keeps an open file from being moved.
			if *wait {
				if resp, err = waitForReviewAttachment(ctx, d, client, resp, *timeout); err != nil {
					return withDeletedReviewAttachments(fmt.Errorf("review attachments-upload: %w", err), "", detailID, replaced)
				}
			}
			if len(replaced) == 0 {
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}
			result := &asc.AppStoreReviewAttachmentReplaceResult{AppStoreReviewAttachmentResponse: resp}
			for _, attachment := range replaced {
				result.ReplacedAttachmentIDs = append(result.ReplacedAttachmentIDs, attachment.ID)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

const reviewAttachmentWaitTimeout = 10 * time.Minute

// deleteReviewAttachments deletes every attachment of the review detail and
// returns those it deleted.
func deleteReviewAttachments(ctx context.Context, d *shared.Deps, client *asc.Client, detailID string) ([]asc.Resource[asc.AppStoreReviewAttachmentAttributes], error) {
	listCtx, cancel := d.Timeout(asc.WithNoRedirectReads(ctx))
	existing, err := client.GetAppStoreReviewAttachmentsForReviewDetail(listCtx, detailID, asc.Limit[asc.AppStoreReviewAttachmentsOption](200))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("failed to list the attachments to replace: %w", err)
	}
	var deleted []asc.Resource[asc.AppStoreReviewAttachmentAttributes]
	for _, attachment := range existing.Data {
		deleteCtx, cancel := d.Timeout(ctx)
		err := client.DeleteAppStoreReviewAttachment(deleteCtx, attachment.ID)
		cancel()
		if err != nil && !asc.IsNotFound(err) {
			return nil, withDeletedReviewAttachments(fmt.Errorf("failed to delete attachment %s: %w", attachment.ID, err), reviewAttachmentAfterReplaceHint, detailID, deleted)
		}
		fmt.Fprintf(d.IO.ErrOut, "Deleted attachment %s\n", describeReviewAttachment(attachment))
		deleted = append(deleted, attachment)
	}
	return deleted, nil
}

func describeReviewAttachment(attachment asc.Resource[asc.AppStoreReviewAttachmentAttributes]) string {
	return asc.SanitizeTerminalText(fmt.Sprintf("%s (%s)", attachment.ID, attachment.Attributes.FileName))
}

// withDeletedReviewAttachments adds to a failure which attachments are already
// gone, followed by nextStep.
func withDeletedReviewAttachments(err error, nextStep, detailID string, deleted []asc.Resource[asc.AppStoreReviewAttachmentAttributes]) error {
	if len(deleted) == 0 {
		return err
	}
	names := make([]string, 0, len(deleted))
	for _, attachment := range deleted {
		names = append(names, describeReviewAttachment(attachment))
	}
	hint := strings.TrimSpace("--replace had already deleted " + strings.Join(names, ", ") + ". " + withReviewDetailID(nextStep, detailID))
	recovery := reviewAttachmentDeletedJSONHint
	if nextStep != "" {
		recovery = reviewAttachmentDeletedNextStepJSONHint
	}
	if inner, ok := errors.AsType[*shared.HintedError](err); ok && inner.Hint != "" {
		hint = inner.Hint + " " + hint
	}
	if inner := shared.CarriedJSONHint(err); inner != "" {
		recovery = inner + " " + recovery
	}
	return shared.WithRecoveryHints(err, hint, recovery)
}

// withReviewDetailID puts the review detail ID in the commands a hint names.
func withReviewDetailID(hint, detailID string) string {
	if quoted, ok := shared.ShellQuote(detailID); ok {
		return strings.ReplaceAll(hint, "REVIEW_DETAIL_ID", quoted)
	}
	return hint
}

func uploadReviewAttachment(ctx context.Context, d *shared.Deps, client *asc.Client, detailID, fileName string, source *os.File, size int64, checksum string, replace bool) (*asc.AppStoreReviewAttachmentResponse, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	resp, err := client.CreateAppStoreReviewAttachment(requestCtx, detailID, fileName, size)
	if err != nil {
		err = fmt.Errorf("failed to create: %w", err)
		if replace {
			return nil, withReviewAttachmentConflictHint(err, withReviewDetailID(reviewAttachmentReplaceConflictHint, detailID), reviewAttachmentReplaceConflictHint)
		}
		return nil, withReviewAttachmentConflictHint(err, withReviewDetailID(reviewAttachmentCreateConflictHint, detailID), reviewAttachmentCreateConflictHint)
	}
	if resp == nil || strings.TrimSpace(resp.Data.ID) == "" {
		return nil, shared.WithDiagnostic(errors.New("the reservation response is missing its ID"), shared.DiagnosticRequestFailed, "")
	}
	if len(resp.Data.Attributes.UploadOperations) == 0 {
		err := shared.WithDiagnostic(errors.New("no upload operations returned"), shared.DiagnosticRequestFailed, "")
		return nil, discardReviewAttachmentReservation(ctx, d, client, resp.Data.ID, err)
	}

	uploadCtx, uploadCancel := d.UploadTimeout(ctx)
	err = asc.ExecuteUploadOperationsFromFile(uploadCtx, source, resp.Data.Attributes.UploadOperations)
	uploadCancel()
	if err != nil {
		return nil, discardReviewAttachmentReservation(ctx, d, client, resp.Data.ID, fmt.Errorf("upload failed: %w", err))
	}

	uploaded := true
	updateAttrs := asc.AppStoreReviewAttachmentUpdateAttributes{
		SourceFileChecksum: &checksum,
		Uploaded:           &uploaded,
	}

	// A commit's outcome can be unknown, so the reservation is kept from here on.
	commitCtx, commitCancel := d.UploadTimeout(ctx)
	commitResp, err := client.UpdateAppStoreReviewAttachment(commitCtx, resp.Data.ID, updateAttrs)
	commitCancel()
	if err != nil {
		return nil, withReviewAttachmentConflictHint(fmt.Errorf("failed to commit upload: %w", err), reviewAttachmentCommitConflictHint, reviewAttachmentCommitConflictHint)
	}
	return commitResp, reviewAttachmentDeliveryFailure(resp.Data.ID, commitResp)
}

// waitForReviewAttachment reads an uploaded attachment until App Store Connect
// has processed it.
func waitForReviewAttachment(ctx context.Context, d *shared.Deps, client *asc.Client, uploaded *asc.AppStoreReviewAttachmentResponse, timeout time.Duration) (*asc.AppStoreReviewAttachmentResponse, error) {
	if reviewAttachmentState(uploaded) == "COMPLETE" {
		return uploaded, nil
	}
	attachmentID := uploaded.Data.ID
	last := uploaded
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := asc.PollMediaUntil(waitCtx, func(ctx context.Context) (*asc.AppStoreReviewAttachmentResponse, bool, error) {
		readCtx, cancel := d.Timeout(ctx)
		defer cancel()
		resp, err := client.GetAppStoreReviewAttachment(readCtx, attachmentID)
		if err != nil {
			return nil, false, err
		}
		last = resp
		return resp, reviewAttachmentState(resp) == "COMPLETE", reviewAttachmentDeliveryFailure(attachmentID, resp)
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})
	state := reviewAttachmentState(last)
	if err == nil || state == "FAILED" {
		return resp, err
	}
	stateText := ""
	if state != "" {
		stateText = " in state " + state
	}
	if waitCtx.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("attachment %s was uploaded, but App Store Connect did not finish processing it within --timeout %s%s; do not upload it again, check it with `asc review attachments-get --id %s`: %w", attachmentID, timeout, stateText, attachmentID, err)
		return nil, shared.MarkTimeoutFlagDeadline(shared.MediaDeliveryTimeout(err, state))
	}
	err = fmt.Errorf("attachment %s was uploaded, but the wait for App Store Connect to process it ended%s; check it with `asc review attachments-get --id %s`: %w", attachmentID, stateText, attachmentID, err)
	return nil, shared.MediaDeliveryTimeout(err, state)
}

func reviewAttachmentState(resp *asc.AppStoreReviewAttachmentResponse) string {
	delivery := resp.Data.Attributes.AssetDeliveryState
	if delivery == nil || delivery.State == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(*delivery.State))
}

const (
	reviewAttachmentDeletedJSONHint         shared.JSONHint = "--replace had already deleted the previous attachment."
	reviewAttachmentDeletedNextStepJSONHint shared.JSONHint = reviewAttachmentDeletedJSONHint + " " + reviewAttachmentAfterReplaceHint
)

const (
	reviewAttachmentAfterReplaceHint    = "See what the review detail holds with `asc review attachments-list --review-detail REVIEW_DETAIL_ID`, then upload a file again."
	reviewAttachmentCreateConflictHint  = "App Store Connect refused the attachment for the current state of this review detail. It keeps one attachment per version: check for one with `asc review attachments-list --review-detail REVIEW_DETAIL_ID`. To put this file in its place, delete it with `asc review attachments-delete --id ATTACHMENT_ID --confirm` and upload again, or rerun this upload with --replace --confirm."
	reviewAttachmentReplaceConflictHint = "App Store Connect refused the attachment for the current state of this review detail."
	reviewAttachmentCommitConflictHint  = "App Store Connect refused to finish this attachment. Check its state with `asc review attachments-get --id ATTACHMENT_ID`. If it is not complete, delete it with `asc review attachments-delete --id ATTACHMENT_ID --confirm` before retrying the upload."
	reviewAttachmentFailedHint          = "App Store Connect could not process this attachment. Check its state and errors with `asc review attachments-get --id ATTACHMENT_ID --output json`. If it is still FAILED, delete it with `asc review attachments-delete --id ATTACHMENT_ID --confirm`, then upload a corrected file."
	reviewAttachmentDiscardFailedHint   = "This upload could not delete the attachment it reserved. Delete it with `asc review attachments-delete --id ATTACHMENT_ID --confirm` before retrying the upload."
)

// reviewAttachmentDeliveryFailure reports an attachment that App Store Connect
// accepted but marked FAILED in the response to the commit.
func reviewAttachmentDeliveryFailure(attachmentID string, resp *asc.AppStoreReviewAttachmentResponse) error {
	if resp == nil || reviewAttachmentState(resp) != "FAILED" {
		return nil
	}
	delivery := resp.Data.Attributes.AssetDeliveryState
	message := fmt.Sprintf("App Store Connect marked attachment %s as FAILED", attachmentID)
	if details := asc.FormatStateDetails(delivery.Errors); details != "" {
		message += ": " + details
	}
	err := shared.WithDiagnostic(errors.New(asc.SanitizeTerminalText(message)), shared.DiagnosticRequestFailed, "")
	return shared.WithRecoveryHints(err, reviewAttachmentFailedHint, reviewAttachmentFailedHint)
}

// withReviewAttachmentConflictHint adds hint to App Store Connect's 409 on
// creating or committing a review attachment. Any other error is returned
// unchanged.
func withReviewAttachmentConflictHint(err error, hint string, jsonHint shared.JSONHint) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict {
		return err
	}
	return shared.WithRecoveryHints(err, hint, jsonHint)
}

// discardReviewAttachmentReservation deletes the attachment this invocation
// reserved before any commit, so a failed upload leaves nothing behind. When
// the delete fails, the hint names the attachment to delete.
func discardReviewAttachmentReservation(ctx context.Context, d *shared.Deps, client *asc.Client, attachmentID string, cause error) error {
	deleteCtx, cancel := d.Timeout(context.WithoutCancel(ctx))
	defer cancel()
	if err := client.DeleteAppStoreReviewAttachment(deleteCtx, attachmentID); err != nil && !asc.IsNotFound(err) {
		cause = fmt.Errorf("%w; deleting the reserved attachment %s also failed: %s", cause, attachmentID, err.Error())
		textHint := reviewAttachmentDiscardFailedHint
		if quoted, ok := shared.ShellQuote(attachmentID); ok {
			textHint = fmt.Sprintf("This upload could not delete the attachment it reserved. Delete it with `asc review attachments-delete --id %s --confirm` before retrying the upload.", quoted)
		}
		return shared.WithJSONRecoveryHint(&shared.HintedError{Err: cause, Hint: textHint}, reviewAttachmentDiscardFailedHint)
	}
	fmt.Fprintf(d.IO.ErrOut, "Deleted reserved attachment %s\n", asc.SanitizeTerminalText(attachmentID))
	return cause
}

func newReviewDetailsAttachmentsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:       d,
		Name:       "attachments-delete",
		ShortUsage: "asc review attachments-delete --id \"ATTACHMENT_ID\" --confirm",
		ShortHelp:  "Delete a review attachment.",
		LongHelp: `Delete a review attachment.

Examples:
  asc review attachments-delete --id "ATTACHMENT_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "Review attachment ID (required)",
		IDType:  "appStoreReviewAttachments",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteAppStoreReviewAttachment(ctx, id)
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
}

func normalizeReviewAttachmentFields(value string) ([]string, error) {
	fields := shared.SplitCSV(value)
	if len(fields) == 0 {
		return nil, nil
	}
	allowed := map[string]struct{}{}
	for _, field := range reviewAttachmentFieldList() {
		allowed[field] = struct{}{}
	}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return nil, fmt.Errorf("--fields must be one of: %s", strings.Join(reviewAttachmentFieldList(), ", "))
		}
	}
	return fields, nil
}

func normalizeReviewDetailFields(value string) ([]string, error) {
	fields := shared.SplitCSV(value)
	if len(fields) == 0 {
		return nil, nil
	}
	allowed := map[string]struct{}{}
	for _, field := range reviewDetailFieldList() {
		allowed[field] = struct{}{}
	}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return nil, fmt.Errorf("--detail-fields must be one of: %s", strings.Join(reviewDetailFieldList(), ", "))
		}
	}
	return fields, nil
}

func normalizeReviewAttachmentInclude(value string) ([]string, error) {
	include := shared.SplitCSV(value)
	if len(include) == 0 {
		return nil, nil
	}
	allowed := map[string]struct{}{}
	for _, item := range reviewAttachmentIncludeList() {
		allowed[item] = struct{}{}
	}
	for _, item := range include {
		if _, ok := allowed[item]; !ok {
			return nil, fmt.Errorf("--include must be one of: %s", strings.Join(reviewAttachmentIncludeList(), ", "))
		}
	}
	return include, nil
}

func reviewAttachmentFieldList() []string {
	return []string{
		"fileSize",
		"fileName",
		"sourceFileChecksum",
		"uploadOperations",
		"assetDeliveryState",
		"appStoreReviewDetail",
	}
}

func reviewAttachmentIncludeList() []string {
	return []string{"appStoreReviewDetail"}
}

func reviewDetailFieldList() []string {
	return []string{
		"contactFirstName",
		"contactLastName",
		"contactPhone",
		"contactEmail",
		"demoAccountName",
		"demoAccountPassword",
		"demoAccountRequired",
		"notes",
		"appStoreVersion",
		"appStoreReviewAttachments",
	}
}
