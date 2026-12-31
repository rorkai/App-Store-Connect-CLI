package metadata

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// NewReviewDetailsCommand shares metadata's review-information file and reconciliation engine.
func NewReviewDetailsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "details",
		ShortUsage: "asc review details <subcommand> [flags]",
		ShortHelp:  "Plan and set review details from a JSON file.",
	}, newReviewDetailsFileCommand(d, false), newReviewDetailsFileCommand(d, true))
}

func newReviewDetailsFileCommand(d *shared.Deps, apply bool) *ffcli.Command {
	name, help := "plan", "Show review detail changes without writing."
	if apply {
		name, help = "set", "Create or update review details from a JSON file."
	}
	fs := d.NewFlagSet(name, flag.ExitOnError)
	appID := fs.String("app", "", "App Store Connect app ID to constrain the version (or ASC_APP_ID env)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required)")
	file := fs.String("file", "", "Review information JSON file (required)")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       name,
		ShortUsage: "asc review details " + name + " --version-id VERSION_ID --file review-information.json",
		ShortHelp:  help,
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		LongHelp: `The file uses the same fields as
metadata's review-information.json: contactFirstName, contactLastName,
contactPhone, contactEmail, demoAccountRequired, demoAccountName,
demoAccountPassword, and notes. Only supplied fields are managed; omitted
fields stay unchanged. Empty strings, unknown and duplicate fields fail.

The attributes printed by "asc review details-get" can be the file: a null field
and the "(redacted)" password placeholder leave the saved value unchanged.

Example file:
  {"contactFirstName":"Dev","contactPhone":"+1 408 555 0100","demoAccountRequired":false,"notes":"Use the guest flow."}

A new record needs contactFirstName, contactPhone and an explicit
demoAccountRequired value (true or false). When demoAccountRequired
is true, both demoAccountName and demoAccountPassword must be present in the
file or existing record. Passwords must use "@env:NAME" or "@file:relative-path";
file references stay beneath the JSON file's directory. Output redacts passwords.

plan reads Apple state and prints the difference. set validates the entire file,
reads current state, writes only changed fields, and verifies them by reading
back. An identical second set reports noop and sends no mutation. Concurrent
edits can still conflict; inspect the error and plan again.

The JSON output has versionId, reviewDetailId, action, status and changes, one
{field, from, to} for each field that differs. set also prints notesLength, the
number of characters in the saved notes. asc review details-get --version-id
VERSION_ID prints the whole record.

When --app, ASC_APP_ID, or the configured default selects an app, the version
must belong to it before details are read or changed. Without a selected app,
--version-id alone selects the resource.

Examples:
  asc review details plan --version-id VERSION_ID --file review-information.json
  asc review details set --version-id VERSION_ID --file review-information.json`,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return d.UsageError("unexpected positional arguments")
			}
			id := strings.TrimSpace(*versionID)
			if id == "" {
				return d.RequiredFlag("--version-id")
			}
			if strings.TrimSpace(*file) == "" {
				return d.RequiredFlag("--file")
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			path, err := filepath.Abs(strings.TrimSpace(*file))
			if err != nil {
				return err
			}
			scope := reviewInformationSettingScope
			scope.fileName = filepath.Base(path)
			var nullFields []string
			hiddenPassword := false
			scope.skipUnset = func(field metadataSettingField, hidden bool) {
				if hidden {
					hiddenPassword = true
				} else {
					nullFields = append(nullFields, field.name)
				}
			}
			detailID, savedNotes := "", ""
			scope.fetch = func(ctx context.Context, d *shared.Deps, client *asc.Client, target metadataSettingTarget) (map[string]string, error) {
				resp, err := fetchReviewDetail(ctx, d, client, target.versionID)
				if err != nil || resp == nil {
					return nil, err
				}
				detailID, savedNotes = resp.Data.ID, resp.Data.Attributes.Notes
				return reviewInformationValues(resp.Data.Attributes), nil
			}
			local, err := readMetadataSettingFile(d, filepath.Dir(path), scope, "--file", "--file does not exist:", metadataSecretsResolved)
			if err != nil {
				return err
			}
			if len(local) == 0 {
				message := "invalid review details file: --file must contain at least one field"
				if len(nullFields) > 0 || hiddenPassword {
					message += " with a value; null and the hidden password placeholder leave the saved value unchanged"
				}
				err := d.InvalidUsageError(message)
				d.PrintHint(reviewDetailsFileSchemaHint)
				return settingsSchemaError{
					error:     shared.WithDiagnostic(err, shared.DiagnosticFileInvalidFormat, "--file"),
					parameter: "--file",
				}
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review details %s: %w", name, err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			var versionErr error
			if selector := d.ResolveAppSelector(*appID); selector.Value != "" {
				requestCtx = asc.WithNoRedirectReads(requestCtx)
				selectedAppID, err := shared.ResolveScopedAppID(requestCtx, client, selector)
				if err != nil {
					return fmt.Errorf("review details %s: resolve app: %w", name, err)
				}
				_, versionErr = shared.ResolveOwnedAppStoreVersionByID(requestCtx, client, selectedAppID, id, "")
			} else {
				_, versionErr = client.GetAppStoreVersion(requestCtx, id)
			}
			if versionErr != nil {
				return fmt.Errorf("review details %s: read version: %w", name, versionErr)
			}
			target := metadataSettingTarget{versionID: id}
			remote, err := scope.fetch(requestCtx, d, client, target)
			if err != nil {
				return fmt.Errorf("review details %s: %w", name, err)
			}
			noteUnsetReviewDetailFields(d, nullFields, hiddenPassword, remote)
			desired := map[string]string{}
			maps.Copy(desired, remote)
			maps.Copy(desired, local)
			if remote == nil {
				for _, field := range []string{"contactFirstName", "contactPhone", "demoAccountRequired"} {
					if strings.TrimSpace(desired[field]) == "" {
						return d.MissingUsageErrorf("%s is required to create review details", field)
					}
				}
			}
			if err := scope.validate(desired, true); err != nil {
				return d.UsageErr(err)
			}
			plan, adds, updates := buildMetadataSettingPlan(scope, local, remote)
			changes := append(adds, updates...)
			sortPlanItems(changes)
			result := asc.ReviewDetailsResult{VersionID: id, Action: plan.action, Status: "planned", Changes: make([]asc.ReviewDetailsChange, 0, len(changes))}
			for _, change := range changes {
				result.Changes = append(result.Changes, asc.ReviewDetailsChange{
					Field: change.Field,
					From:  reviewDetailsRedaction(change.Field, change.From),
					To:    reviewDetailsRedaction(change.Field, change.To),
				})
			}
			var applyErr error
			if len(plan.changed) == 0 {
				result.Action = "noop"
				result.Status = "unchanged"
			} else if apply {
				receipt, err := applyMetadataSettingPlan(requestCtx, d, client, target, plan)
				result.Action, result.Status, result.Error = receipt.Action, receipt.Status, receipt.Error
				applyErr = err
			}
			result.ReviewDetailID = detailID
			if apply && applyErr == nil {
				length := validation.ReviewNotesLength(savedNotes)
				result.NotesLength = &length
			}
			if err := d.PrintOutput(&result, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if applyErr != nil {
				return shared.NewReportedError(applyErr)
			}
			return nil
		},
	}
}

// noteUnsetReviewDetailFields says which fields the file named without a value
// that could be set. A null is only worth a line when a saved value stays.
func noteUnsetReviewDetailFields(d *shared.Deps, nullFields []string, hiddenPassword bool, remote map[string]string) {
	kept := slices.DeleteFunc(nullFields, func(name string) bool { return remote[name] == "" })
	if len(kept) > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Note: null in --file leaves the saved value unchanged: %s\n", strings.Join(kept, ", "))
	}
	if !hiddenPassword {
		return
	}
	if remote["demoAccountPassword"] == "" {
		fmt.Fprintln(d.IO.ErrOut, "Note: demoAccountPassword in --file is the hidden placeholder, not a password, and this version has no saved password; use @env:NAME or @file:PATH to set one")
		return
	}
	fmt.Fprintln(d.IO.ErrOut, "Note: demoAccountPassword in --file is the hidden placeholder; the saved password stays unchanged")
}

// reviewDetailsRedaction prints the marker of command output in place of the
// one that saved metadata plans hold.
func reviewDetailsRedaction(field, value string) string {
	if rest, ok := strings.CutPrefix(value, asc.RedactedPlanValue); ok && field == "demoAccountPassword" {
		return asc.RedactedValuePlaceholder + rest
	}
	return value
}

func validateReviewInformation(values map[string]string, complete bool) error {
	if message := validation.ReviewNotesOverLimit("notes", values["notes"]); message != "" {
		return errors.New(strings.TrimSuffix(message, "."))
	}
	if count, ok := validation.NANPNationalDigitCount(values["contactPhone"]); ok && count != validation.NANPNationalNumberDigits {
		return fmt.Errorf("contactPhone with +1 must have 10 digits after the country code")
	}
	password := values["demoAccountPassword"]
	if utf8.RuneCountInString(password) > 100 {
		return fmt.Errorf("demoAccountPassword must be at most 100 characters")
	}
	if err := asc.ValidateSecretMutationValue(&password); err != nil {
		return err
	}
	if complete && values["demoAccountRequired"] == "true" && (strings.TrimSpace(values["demoAccountName"]) == "" || strings.TrimSpace(password) == "") {
		return fmt.Errorf("demoAccountRequired=true requires demoAccountName and demoAccountPassword")
	}
	return nil
}
