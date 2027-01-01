package metadata

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type metadataKeywordsPushSummary struct {
	VersionID           string                           `json:"versionId"`
	InputFile           string                           `json:"inputFile"`
	ContinueOnError     bool                             `json:"continueOnError"`
	Total               int                              `json:"total"`
	Created             int                              `json:"created"`
	Updated             int                              `json:"updated"`
	Succeeded           int                              `json:"succeeded"`
	Failed              int                              `json:"failed"`
	FailureArtifactPath string                           `json:"failureArtifactPath,omitempty"`
	Results             []metadataKeywordsPushResultItem `json:"results"`
}

type metadataKeywordsPushResultItem struct {
	Locale         string `json:"locale"`
	Action         string `json:"action"`
	Status         string `json:"status"`
	LocalizationID string `json:"localizationId,omitempty"`
	Error          string `json:"error,omitempty"`
}

type metadataKeywordsPushFailureArtifact struct {
	VersionID   string                           `json:"versionId"`
	InputFile   string                           `json:"inputFile"`
	Failed      int                              `json:"failed"`
	GeneratedAt string                           `json:"generatedAt"`
	Results     []metadataKeywordsPushResultItem `json:"results"`
}

type metadataKeywordsPushEntry struct {
	Locale   string
	Keywords string
}

type metadataKeywordsPushInputObject struct {
	Keywords *string `json:"keywords"`
}

// newMetadataKeywordsPushCommand pushes locale-keyed keyword input directly to ASC.
func newMetadataKeywordsPushCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("metadata keywords push", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required)")
	inputPath := fs.String("input", "", "Input JSON file path (required)")
	continueOnError := fs.String("continue-on-error", "true", "Continue processing locales after failures (default true)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "push",
		ShortUsage: "asc metadata keywords push --version-id \"VERSION_ID\" --input \"./keywords.json\" [flags]",
		ShortHelp:  "Push locale-keyed keywords directly to an App Store version.",
		LongHelp: `Push locale-keyed keywords directly to an App Store version.

This command bypasses local metadata files and mutates App Store Connect
version localizations directly by App Store version ID.

Input JSON must be an object keyed by locale. Each value may be either:
  - a keyword string
  - an object with a "keywords" field

Examples:
  asc metadata keywords push --version-id "VERSION_ID" --input "./keywords.json"
  asc metadata keywords push --version-id "VERSION_ID" --input "./keywords.json" --continue-on-error=false`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			vid := strings.TrimSpace(*versionID)
			if vid == "" {
				return d.RequiredFlag("--version-id")
			}

			inputValue := strings.TrimSpace(*inputPath)
			if inputValue == "" {
				return d.RequiredFlag("--input")
			}

			entries, err := readMetadataKeywordsPushEntries(d, inputValue)
			if err != nil {
				return d.UsageErr(err)
			}

			continueOnErrorValue, err := shared.ParseBoolFlag(*continueOnError, "--continue-on-error")
			if err != nil {
				return d.UsageErr(err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("metadata keywords push: %w", err)
			}

			listCtx, listCancel := d.Timeout(ctx)
			existing, err := client.GetAppStoreVersionLocalizations(asc.WithNoRedirectReads(listCtx), vid, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
			listCancel()
			if err != nil {
				return fmt.Errorf("metadata keywords push: failed to fetch localizations: %w", err)
			}

			existingByLocale := make(map[string]asc.Resource[asc.AppStoreVersionLocalizationAttributes])
			for _, item := range existing.Data {
				localeKey := strings.ToLower(strings.TrimSpace(item.Attributes.Locale))
				if localeKey == "" {
					continue
				}
				existingByLocale[localeKey] = item
			}

			summary := &metadataKeywordsPushSummary{
				VersionID:       vid,
				InputFile:       filepath.Clean(inputValue),
				ContinueOnError: continueOnErrorValue,
				Total:           len(entries),
				Results:         make([]metadataKeywordsPushResultItem, 0, len(entries)),
			}

			refused, firstCause := executeMetadataKeywordsPush(ctx, d, client, vid, entries, existingByLocale, continueOnErrorValue, summary)

			var failureArtifactErr error
			if summary.Failed > 0 {
				artifactPath, artifactErr := writeMetadataKeywordsPushFailureArtifact(d, summary)
				if artifactErr != nil {
					failureArtifactErr = fmt.Errorf("metadata keywords push: write failure artifact: %w", artifactErr)
				} else {
					summary.FailureArtifactPath = artifactPath
				}
			}

			if err := d.PrintOutputWithRenderers(
				summary,
				*output.Output,
				*output.Pretty,
				func() error { return renderMetadataKeywordsPushSummary(summary, false) },
				func() error { return renderMetadataKeywordsPushSummary(summary, true) },
			); err != nil {
				return err
			}

			if failureArtifactErr != nil {
				if refused != nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: %s\n", shared.SanitizeTerminal(failureArtifactErr.Error()))
				}
				return shared.NewErrorWithCause(failureArtifactErr, refused)
			}
			if summary.Failed > 0 {
				return shared.NewReportedError(shared.NewBatchWriteError(fmt.Sprintf("metadata keywords push: %d locale(s) failed", summary.Failed), cmp.Or(refused, firstCause)))
			}
			return nil
		},
	}
}

type metadataKeywordsPushOutcome struct {
	result  metadataKeywordsPushResultItem
	created bool
	updated bool
	refused error
}

func executeMetadataKeywordsPush(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	versionID string,
	entries []metadataKeywordsPushEntry,
	existingByLocale map[string]asc.Resource[asc.AppStoreVersionLocalizationAttributes],
	continueOnError bool,
	summary *metadataKeywordsPushSummary,
) (error, error) {
	var refused, firstCause error
	record := func(outcome metadataKeywordsPushOutcome) bool {
		summary.Results = append(summary.Results, outcome.result)
		if outcome.result.Status == "failed" {
			refused = shared.KeepReadOnlyRefusal(refused, outcome.refused)
			if firstCause == nil {
				firstCause = outcome.refused
			}
			summary.Failed++
			return false
		}
		if outcome.created {
			summary.Created++
		}
		if outcome.updated {
			summary.Updated++
		}
		summary.Succeeded++
		return true
	}

	if !continueOnError || len(entries) <= 1 {
		for _, entry := range entries {
			if !record(pushMetadataKeywordEntry(ctx, d, client, versionID, entry, existingByLocale)) && !continueOnError {
				break
			}
		}
		return refused, firstCause
	}

	outcomes := make([]metadataKeywordsPushOutcome, len(entries))
	shared.RunBounded(len(entries), metadataWriteConcurrency, func(index int) {
		outcomes[index] = pushMetadataKeywordEntry(ctx, d, client, versionID, entries[index], existingByLocale)
	})

	for _, outcome := range outcomes {
		record(outcome)
	}
	return refused, firstCause
}

func pushMetadataKeywordEntry(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	versionID string,
	entry metadataKeywordsPushEntry,
	existingByLocale map[string]asc.Resource[asc.AppStoreVersionLocalizationAttributes],
) metadataKeywordsPushOutcome {
	result := metadataKeywordsPushResultItem{Locale: entry.Locale}
	existingItem, exists := existingByLocale[strings.ToLower(entry.Locale)]

	if exists {
		result.Action = "update"

		updateCtx, updateCancel := d.Timeout(ctx)
		resp, updateErr := client.UpdateAppStoreVersionLocalization(updateCtx, existingItem.ID, asc.AppStoreVersionLocalizationUpdateAttributes{
			Keywords: entry.Keywords,
		})
		updateCancel()
		if updateErr != nil {
			result.Status = "failed"
			result.Error = fmt.Sprintf("update locale %q keywords: %v", entry.Locale, updateErr)
			return metadataKeywordsPushOutcome{result: result, refused: updateErr}
		}

		result.Status = "succeeded"
		result.LocalizationID = resp.Data.ID
		return metadataKeywordsPushOutcome{result: result, updated: true}
	}

	result.Action = "create"

	createCtx, createCancel := d.Timeout(ctx)
	resp, createErr := client.CreateAppStoreVersionLocalization(createCtx, versionID, asc.AppStoreVersionLocalizationCreateAttributes{
		Locale:   entry.Locale,
		Keywords: entry.Keywords,
	})
	createCancel()
	if createErr != nil {
		result.Status = "failed"
		result.Error = fmt.Sprintf("create locale %q keywords: %v", entry.Locale, createErr)
		return metadataKeywordsPushOutcome{result: result, refused: createErr}
	}

	result.Status = "succeeded"
	result.LocalizationID = resp.Data.ID
	return metadataKeywordsPushOutcome{result: result, created: true}
}

func readMetadataKeywordsPushEntries(d *shared.Deps, path string) ([]metadataKeywordsPushEntry, error) {
	payload, err := d.ReadJSONFilePayload(path)
	if err != nil {
		return nil, fmt.Errorf("read input %q: %w", path, err)
	}

	// Read the members one by one: a map would keep only the last of two equal
	// locales.
	decoder := json.NewDecoder(bytes.NewReader(payload))
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("parse input %q: %w", path, err)
	}
	var entries []metadataKeywordsPushEntry
	seen := make(map[string]string)
	for decoder.More() {
		var value json.RawMessage
		key, err := decoder.Token()
		if err == nil {
			err = decoder.Decode(&value)
		}
		if err != nil {
			return nil, fmt.Errorf("parse input %q: %w", path, err)
		}
		locale, _ := key.(string)
		normalizedLocale := strings.TrimSpace(locale)
		if normalizedLocale == "" {
			return nil, fmt.Errorf("locale keys must not be empty")
		}
		canonicalLocale, err := validateMetadataKeywordLocale(normalizedLocale)
		if err != nil {
			return nil, err
		}

		lower := strings.ToLower(canonicalLocale)
		if previous, ok := seen[lower]; ok {
			if previous == canonicalLocale {
				return nil, fmt.Errorf("duplicate locale %q: list each locale once in %q", canonicalLocale, path)
			}
			return nil, fmt.Errorf("duplicate locale %q conflicts with %q", canonicalLocale, previous)
		}
		seen[lower] = canonicalLocale

		keywords, err := parseMetadataKeywordsPushKeywords(value)
		if err != nil {
			return nil, fmt.Errorf("invalid entry for locale %q: %w", canonicalLocale, err)
		}
		trimmedKeywords := strings.TrimSpace(keywords)
		if trimmedKeywords == "" {
			return nil, fmt.Errorf("invalid entry for locale %q: keywords must not be empty", canonicalLocale)
		}
		if err := shared.RejectValueReference("keywords", trimmedKeywords); err != nil {
			return nil, fmt.Errorf("invalid entry for locale %q: %w", canonicalLocale, err)
		}
		if err := shared.ValidateVersionLocalizationAttributes(asc.AppStoreVersionLocalizationAttributes{Keywords: trimmedKeywords}); err != nil {
			return nil, fmt.Errorf("invalid entry for locale %q: %w", canonicalLocale, err)
		}

		entries = append(entries, metadataKeywordsPushEntry{
			Locale:   canonicalLocale,
			Keywords: trimmedKeywords,
		})
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("input %q must include at least one locale entry", path)
	}

	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Locale) < strings.ToLower(entries[j].Locale)
	})

	return entries, nil
}

func parseMetadataKeywordsPushKeywords(value json.RawMessage) (string, error) {
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return "", fmt.Errorf("value must not be null")
	}

	var asString string
	if err := json.Unmarshal(value, &asString); err == nil {
		return asString, nil
	}

	var object metadataKeywordsPushInputObject
	if err := json.Unmarshal(value, &object); err == nil && object.Keywords != nil {
		return *object.Keywords, nil
	}

	return "", fmt.Errorf("value must be a keyword string or object with a keywords field")
}

func writeMetadataKeywordsPushFailureArtifact(d *shared.Deps, summary *metadataKeywordsPushSummary) (string, error) {
	failures := make([]metadataKeywordsPushResultItem, 0, summary.Failed)
	for _, result := range summary.Results {
		if result.Status == "failed" {
			failures = append(failures, result)
		}
	}

	artifact := metadataKeywordsPushFailureArtifact{
		VersionID:   summary.VersionID,
		InputFile:   summary.InputFile,
		Failed:      summary.Failed,
		GeneratedAt: d.Now().UTC().Format(time.RFC3339),
		Results:     failures,
	}

	data, err := json.MarshalIndent(artifact, "", "  ")
	if err != nil {
		return "", err
	}

	path := filepath.Join(
		".asc",
		"reports",
		"metadata-keywords-push",
		fmt.Sprintf("failures-%d.json", d.Now().UTC().UnixNano()),
	)
	if _, err := d.WriteStreamToFile(path, bytes.NewReader(data)); err != nil {
		return "", err
	}

	return filepath.Clean(path), nil
}

func renderMetadataKeywordsPushSummary(summary *metadataKeywordsPushSummary, markdown bool) error {
	if summary == nil {
		return fmt.Errorf("summary is nil")
	}

	render := asc.RenderTable
	if markdown {
		render = asc.RenderMarkdown
	}

	render(
		[]string{"Version ID", "Input File", "Continue On Error", "Total", "Created", "Updated", "Succeeded", "Failed", "Failure Artifact"},
		[][]string{{
			summary.VersionID,
			summary.InputFile,
			fmt.Sprintf("%t", summary.ContinueOnError),
			fmt.Sprintf("%d", summary.Total),
			fmt.Sprintf("%d", summary.Created),
			fmt.Sprintf("%d", summary.Updated),
			fmt.Sprintf("%d", summary.Succeeded),
			fmt.Sprintf("%d", summary.Failed),
			summary.FailureArtifactPath,
		}},
	)

	headers := []string{"Locale", "Action", "Status", "Localization ID", "Error"}
	rows := make([][]string, 0, len(summary.Results))
	for _, result := range summary.Results {
		rows = append(rows, []string{
			result.Locale,
			result.Action,
			result.Status,
			result.LocalizationID,
			result.Error,
		})
	}

	if len(rows) == 0 {
		return nil
	}

	render(headers, rows)
	return nil
}
