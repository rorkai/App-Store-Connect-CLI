package builds

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type testNotesCopyOptions struct {
	sourceBuildID string
	overwrite     bool
	dryRun        bool
}

// copyTestNotes writes the What to Test notes of an earlier build to the
// selected build, in every language. Languages that already have other notes
// there are kept unless opts.overwrite is set.
func copyTestNotes(ctx context.Context, d *shared.Deps, fs *flag.FlagSet, selectors testNotesBuildSelectorFlags, opts testNotesCopyOptions, output shared.OutputFlags) error {
	if err := selectors.validateForWrite(fs); err != nil {
		return fmt.Errorf("builds test-notes create: %w", err)
	}
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("builds test-notes create: %w", err)
	}
	buildResp, err := selectors.resolveBuild(ctx, client)
	if err != nil {
		return fmt.Errorf("builds test-notes create: %w", err)
	}
	buildID := buildResp.Data.ID
	if buildID == opts.sourceBuildID {
		return shared.WithDiagnostic(d.InvalidUsageErrorf("builds test-notes create: --from is the build to write to (%s); pass the ID of the build to copy from", shared.SanitizeTerminal(buildID)), shared.DiagnosticInvalidInput, "--from")
	}

	readCtx, cancelRead := d.Timeout(ctx)
	defer cancelRead()
	source, err := readBuildTestNotes(readCtx, client, opts.sourceBuildID)
	if err != nil {
		return fmt.Errorf("builds test-notes create: failed to read the notes of --from build %q: %w", opts.sourceBuildID, err)
	}
	if len(source) == 0 {
		return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("builds test-notes create: build %q has no What to Test notes to copy", opts.sourceBuildID)), shared.DiagnosticResourceNotFound, "--from")
	}
	for i := range source {
		normalized, err := shared.NormalizeTestNotes(source[i].Notes)
		if err != nil {
			return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("builds test-notes create: %s notes of build %q: %w", source[i].Locale, opts.sourceBuildID, err)), shared.DiagnosticInvalidInput, "--from")
		}
		if notice := normalized.Notice(); notice != "" {
			fmt.Fprintln(d.IO.ErrOut, source[i].Locale+": "+notice)
		}
		source[i].Notes = normalized.Notes
	}
	existing, err := readBuildTestNotes(readCtx, client, buildID)
	if err != nil {
		return fmt.Errorf("builds test-notes create: failed to read the notes of build %q: %w", buildID, err)
	}

	result := &asc.TestNotesCopyResult{SourceBuildID: opts.sourceBuildID, BuildID: buildID, DryRun: opts.dryRun}
	var pending []shared.LocalizedTestNotes
	var kept []string
	for _, item := range source {
		row := asc.TestNotesCopyLocale{Locale: item.Locale, WhatsNew: item.Notes}
		index := slices.IndexFunc(existing, func(other shared.LocalizedTestNotes) bool { return strings.EqualFold(other.Locale, item.Locale) })
		switch {
		case index < 0:
			row.Action = asc.TestNotesCopyActionWouldSave
		case existing[index].Notes == item.Notes:
			row.Action = asc.TestNotesCopyActionUnchanged
		case opts.overwrite:
			row.Action, row.ExistingWhatsNew = asc.TestNotesCopyActionWouldReplace, existing[index].Notes
		default:
			row.Action, row.ExistingWhatsNew = asc.TestNotesCopyActionKept, existing[index].Notes
			kept = append(kept, item.Locale)
		}
		if row.Action == asc.TestNotesCopyActionWouldSave || row.Action == asc.TestNotesCopyActionWouldReplace {
			pending = append(pending, item)
		}
		result.Locales = append(result.Locales, row)
	}
	if len(kept) > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Note: kept the different notes that the build already has: %s. To see what --overwrite would replace, add --overwrite --dry-run.\n", strings.Join(kept, ", "))
	}
	if opts.dryRun {
		return d.PrintOutput(result, *output.Output, *output.Pretty)
	}

	timeout := time.Duration(max(len(pending), 1)) * d.ResolveTimeout(shared.RequestTimeoutSetting, asc.DefaultTimeout)
	writeCtx, cancelWrite := shared.ContextWithTimeoutDuration(ctx, timeout)
	defer cancelWrite()
	_, saveErr := shared.UpsertTestNotes(writeCtx, client, buildID, pending, shared.UpsertBetaBuildLocalizationOptions{KeepExisting: !opts.overwrite, Diagnostics: d.IO.ErrOut})
	partial, _ := errors.AsType[*shared.TestNotesLanguagesError](saveErr)
	for i := range result.Locales {
		row := &result.Locales[i]
		if row.Action != asc.TestNotesCopyActionWouldSave && row.Action != asc.TestNotesCopyActionWouldReplace {
			continue
		}
		switch {
		case partial != nil && slices.Contains(partial.Failed, row.Locale):
			row.Action = asc.TestNotesCopyActionFailed
		case partial != nil && slices.Contains(partial.Unconfirmed, row.Locale):
			row.Action = asc.TestNotesCopyActionUnconfirmed
		case row.Action == asc.TestNotesCopyActionWouldReplace:
			row.Action = asc.TestNotesCopyActionReplaced
		default:
			row.Action = asc.TestNotesCopyActionSaved
		}
	}
	if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
		return errors.Join(saveErr, err)
	}
	if saveErr != nil {
		return shared.NewReportedError(fmt.Errorf("builds test-notes create: %w", saveErr))
	}
	return nil
}

// readBuildTestNotes returns the languages of buildID that have notes, sorted.
func readBuildTestNotes(ctx context.Context, client *asc.Client, buildID string) ([]shared.LocalizedTestNotes, error) {
	resp, err := client.GetBetaBuildLocalizations(ctx, buildID, asc.Limit[asc.BetaBuildLocalizationsOption](200))
	if err != nil {
		return nil, err
	}
	var notes []shared.LocalizedTestNotes
	for _, localization := range resp.Data {
		if text := strings.TrimSpace(localization.Attributes.WhatsNew); text != "" {
			notes = append(notes, shared.LocalizedTestNotes{Locale: strings.TrimSpace(localization.Attributes.Locale), Notes: text})
		}
	}
	slices.SortFunc(notes, func(a, b shared.LocalizedTestNotes) int { return strings.Compare(a.Locale, b.Locale) })
	return notes, nil
}
