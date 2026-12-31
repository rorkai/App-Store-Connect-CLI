package asc

import (
	"encoding/json"
	"fmt"
	"strings"
)

// AppStoreVersionSubmissionResult represents CLI output for submissions.
type AppStoreVersionSubmissionResult struct {
	SubmissionID string  `json:"submissionId"`
	CreatedDate  *string `json:"createdDate,omitempty"`
}

// AppStoreVersionSubmissionCreateResult represents CLI output for submission creation.
type AppStoreVersionSubmissionCreateResult struct {
	SubmissionID string  `json:"submissionId"`
	VersionID    string  `json:"versionId"`
	BuildID      string  `json:"buildId"`
	CreatedDate  *string `json:"createdDate,omitempty"`
}

// AppStoreVersionSubmissionStatusResult represents CLI output for submission status.
type AppStoreVersionSubmissionStatusResult struct {
	ID            string  `json:"id"`
	VersionID     string  `json:"versionId,omitempty"`
	VersionString string  `json:"versionString,omitempty"`
	Platform      string  `json:"platform,omitempty"`
	State         string  `json:"state,omitempty"`
	CreatedDate   *string `json:"createdDate,omitempty"`
}

// AppStoreVersionSubmissionCancelResult represents CLI output for submission cancellation.
type AppStoreVersionSubmissionCancelResult struct {
	ID        string `json:"id"`
	Cancelled bool   `json:"cancelled"`
	State     string `json:"state,omitempty"`
}

// AppStoreVersionDetailResult represents CLI output for version details.
type AppStoreVersionDetailResult struct {
	ID            string `json:"id"`
	VersionString string `json:"versionString,omitempty"`
	Platform      string `json:"platform,omitempty"`
	State         string `json:"state,omitempty"`
	// Downloadable mirrors Apple's nullable appStoreVersions attribute. The
	// pointer keeps false distinct from an attribute Apple did not return.
	Downloadable *bool                               `json:"downloadable,omitempty"`
	BuildID      string                              `json:"buildId,omitempty"`
	BuildVersion string                              `json:"buildVersion,omitempty"`
	BuildNumber  string                              `json:"buildNumber,omitempty"`
	SubmissionID string                              `json:"submissionId,omitempty"`
	MetadataCopy *AppStoreVersionMetadataCopySummary `json:"metadataCopy,omitempty"`
	// Copyright, ReleaseType, ReviewType and EarliestReleaseDate are the values
	// App Store Connect returned, not the requested ones.
	Copyright           string `json:"copyright,omitempty"`
	ReleaseType         string `json:"releaseType,omitempty"`
	ReviewType          string `json:"reviewType,omitempty"`
	EarliestReleaseDate string `json:"earliestReleaseDate,omitempty"`
	// IdempotentWriteReceipt is populated by versions create; update leaves it
	// empty so its output is unchanged.
	IdempotentWriteReceipt
	// Data names the version as an API response does, for scripts that read
	// data.id after a write.
	Data ResourceData `json:"data"`
}

// AppStoreVersionMetadataCopySummary represents metadata carry-forward details during version creation.
type AppStoreVersionMetadataCopySummary struct {
	SourceVersion      string   `json:"sourceVersion"`
	SourceVersionID    string   `json:"sourceVersionId,omitempty"`
	SelectedFields     []string `json:"selectedFields,omitempty"`
	CopiedLocales      int      `json:"copiedLocales"`
	CopiedFieldUpdates int      `json:"copiedFieldUpdates"`
	SkippedLocales     []string `json:"skippedLocales,omitempty"`

	// CopiedLocaleNames, FailedLocales and NotAttemptedLocales are set only
	// when a copy failed. The counts then cover only the copied locales.
	CopiedLocaleNames   []string `json:"copiedLocaleNames,omitempty"`
	FailedLocales       []string `json:"failedLocales,omitempty"`
	NotAttemptedLocales []string `json:"notAttemptedLocales,omitempty"`

	// WhatsNewLocales are the locales whose What's New was copied. They are
	// for the caller's note, not part of the receipt.
	WhatsNewLocales []string `json:"-"`
}

// AppStoreVersionAttachBuildResult represents CLI output for build attachment.
type AppStoreVersionAttachBuildResult struct {
	VersionID string `json:"versionId"`
	BuildID   string `json:"buildId"`
	// BuildVersion and BuildNumber name the attached build. They are empty when
	// the build could not be read after the attach.
	BuildVersion string `json:"buildVersion,omitempty"`
	BuildNumber  string `json:"buildNumber,omitempty"`
	Attached     bool   `json:"attached"`
	// Data names the version, as in AppStoreVersionDetailResult.
	Data ResourceData `json:"data"`
}

// AppStoreVersionReleaseRequestResult represents CLI output for release requests.
type AppStoreVersionReleaseRequestResult struct {
	ReleaseRequestID string `json:"releaseRequestId"`
	VersionID        string `json:"versionId"`
	// Reconciled is true when Apple answered with an error but the version
	// readback showed the release was accepted, so no request ID is known.
	Reconciled   bool   `json:"reconciled,omitempty"`
	VersionState string `json:"versionState,omitempty"`
}

// AppStoreVersionRatingResetCreateResult represents CLI output for scheduling a rating reset.
type AppStoreVersionRatingResetCreateResult struct {
	RatingResetRequestID string `json:"ratingResetRequestId"`
	VersionID            string `json:"versionId"`
	Scheduled            bool   `json:"scheduled"`
}

// AppStoreVersionRatingResetDeleteResult represents CLI output for cancelling a rating reset.
type AppStoreVersionRatingResetDeleteResult struct {
	RatingResetRequestID string `json:"ratingResetRequestId"`
	Cancelled            bool   `json:"cancelled"`
}

// AppStoreVersionsLatestResult represents a computed latest-version list.
// Unlike a raw API response, its pagination fields describe only the selected
// items and cannot retain stale metadata from the aggregated source pages.
type AppStoreVersionsLatestResult struct {
	Items      []Resource[AppStoreVersionAttributes] `json:"items"`
	Included   json.RawMessage                       `json:"included,omitempty"`
	TotalCount int                                   `json:"totalCount"`
	HasMore    bool                                  `json:"hasMore"`
}

func appStoreVersionsRows(resp *AppStoreVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Version", "Platform", "State", "Created"}
	links := make([]appStoreVersionLinks, len(resp.Data))
	showBuild, showSubmission := false, false
	for i, item := range resp.Data {
		links[i] = appStoreVersionLinkedIDs(item.Relationships)
		showBuild = showBuild || links[i].buildRequested
		showSubmission = showSubmission || links[i].submissionRequested
	}
	buildVersions := includedBuildVersions(resp.Included)
	if showBuild {
		headers = append(headers, "Build ID", "Build Version")
	}
	if showSubmission {
		headers = append(headers, "Submission ID")
	}

	rows := make([][]string, 0, len(resp.Data))
	for i, item := range resp.Data {
		state := item.Attributes.AppVersionState
		if state == "" {
			state = item.Attributes.AppStoreState
		}
		row := []string{
			item.ID,
			item.Attributes.VersionString,
			displayPlatform(string(item.Attributes.Platform)),
			state,
			item.Attributes.CreatedDate,
		}
		if showBuild {
			row = append(row, links[i].buildID, buildVersions[links[i].buildID])
		}
		if showSubmission {
			row = append(row, links[i].submissionID)
		}
		rows = append(rows, row)
	}
	return headers, rows
}

// appStoreVersionLinks holds a version's build and submission linkages. Apple
// returns a relationship's data only when the request included it, so the
// requested flags tell an unlinked version apart from one not asked about.
type appStoreVersionLinks struct {
	buildID             string
	buildRequested      bool
	submissionID        string
	submissionRequested bool
}

func appStoreVersionLinkedIDs(relationships json.RawMessage) appStoreVersionLinks {
	var rels struct {
		Build struct {
			Data json.RawMessage `json:"data"`
		} `json:"build"`
		Submission struct {
			Data json.RawMessage `json:"data"`
		} `json:"appStoreVersionSubmission"`
	}
	if len(relationships) == 0 || json.Unmarshal(relationships, &rels) != nil {
		return appStoreVersionLinks{}
	}
	return appStoreVersionLinks{
		buildID:             linkageID(rels.Build.Data),
		buildRequested:      rels.Build.Data != nil,
		submissionID:        linkageID(rels.Submission.Data),
		submissionRequested: rels.Submission.Data != nil,
	}
}

func linkageID(data json.RawMessage) string {
	var linkage struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &linkage) != nil {
		return ""
	}
	return linkage.ID
}

// includedBuildVersions maps included build IDs to their build numbers.
func includedBuildVersions(included json.RawMessage) map[string]string {
	var items []struct {
		Type       string `json:"type"`
		ID         string `json:"id"`
		Attributes struct {
			Version string `json:"version"`
		} `json:"attributes"`
	}
	if len(included) == 0 || json.Unmarshal(included, &items) != nil {
		return nil
	}
	versions := make(map[string]string)
	for _, item := range items {
		if item.Type == "builds" {
			versions[item.ID] = item.Attributes.Version
		}
	}
	return versions
}

func appStoreVersionsLatestRows(result *AppStoreVersionsLatestResult) ([]string, [][]string) {
	return appStoreVersionsRows(&AppStoreVersionsResponse{Data: result.Items, Included: result.Included})
}

func preReleaseVersionsRows(resp *PreReleaseVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Version", "Platform"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.Version),
			displayPlatform(string(item.Attributes.Platform)),
		})
	}
	return headers, rows
}

func appStoreVersionSubmissionRows(result *AppStoreVersionSubmissionResult) ([]string, [][]string) {
	headers := []string{"Submission ID", "Created Date"}
	createdDate := ""
	if result.CreatedDate != nil {
		createdDate = *result.CreatedDate
	}
	rows := [][]string{{result.SubmissionID, createdDate}}
	return headers, rows
}

func appStoreVersionSubmissionCreateRows(result *AppStoreVersionSubmissionCreateResult) ([]string, [][]string) {
	headers := []string{"Submission ID", "Version ID", "Build ID", "Created Date"}
	createdDate := ""
	if result.CreatedDate != nil {
		createdDate = *result.CreatedDate
	}
	rows := [][]string{{result.SubmissionID, result.VersionID, result.BuildID, createdDate}}
	return headers, rows
}

func appStoreVersionSubmissionStatusRows(result *AppStoreVersionSubmissionStatusResult) ([]string, [][]string) {
	headers := []string{"Submission ID", "Version ID", "Version", "Platform", "State", "Created Date"}
	createdDate := ""
	if result.CreatedDate != nil {
		createdDate = *result.CreatedDate
	}
	rows := [][]string{{result.ID, result.VersionID, result.VersionString, displayPlatform(result.Platform), result.State, createdDate}}
	return headers, rows
}

func appStoreVersionSubmissionCancelRows(result *AppStoreVersionSubmissionCancelResult) ([]string, [][]string) {
	headers := []string{"Submission ID", "Cancelled"}
	row := []string{result.ID, fmt.Sprintf("%t", result.Cancelled)}
	if result.State != "" {
		headers = append(headers, "State")
		row = append(row, result.State)
	}
	return headers, [][]string{row}
}

func appStoreVersionDetailRows(result *AppStoreVersionDetailResult) ([]string, [][]string) {
	headers := []string{"Version ID", "Version", "Platform", "State", "Build ID", "Build Version", "Submission ID"}
	row := []string{result.ID, result.VersionString, displayPlatform(result.Platform), result.State, result.BuildID, result.BuildVersion, result.SubmissionID}
	for _, column := range [][2]string{
		{"Build Number", result.BuildNumber},
		{"Release Type", result.ReleaseType},
		{"Earliest Release Date", result.EarliestReleaseDate},
		{"Review Type", result.ReviewType},
		{"Copyright", compactWhitespace(result.Copyright)},
	} {
		if column[1] != "" {
			headers = append(headers, column[0])
			row = append(row, column[1])
		}
	}
	if result.Action != "" {
		headers = append(headers, "Already Exists", "Action")
		row = append(row, fmt.Sprintf("%t", result.AlreadyExists), result.Action)
	}
	if partial := result.MetadataCopy; partial != nil && len(partial.FailedLocales) > 0 {
		headers = append(headers, "Copied Locales", "Failed Locales", "Not Attempted Locales")
		row = append(row, strings.Join(partial.CopiedLocaleNames, ", "), strings.Join(partial.FailedLocales, ", "), strings.Join(partial.NotAttemptedLocales, ", "))
	}
	rows := [][]string{row}
	return headers, rows
}

func appStoreVersionPhasedReleaseRows(resp *AppStoreVersionPhasedReleaseResponse) ([]string, [][]string) {
	headers := []string{"Phased Release ID", "State", "Start Date", "Current Day", "Progress", "Total Pause Duration"}
	if resp.Data == nil {
		return headers, nil
	}
	attrs := resp.Data.Attributes
	day := attributeCell(*resp.Data, "currentDayNumber", attrs.CurrentDayNumber)
	progress := ""
	if day != "" {
		progress = FormatPhasedReleaseProgressBar(attrs.CurrentDayNumber)
	}
	rows := [][]string{{
		resp.Data.ID,
		string(attrs.PhasedReleaseState),
		attrs.StartDate,
		day,
		progress,
		attributeCell(*resp.Data, "totalPauseDuration", attrs.TotalPauseDuration),
	}}
	return headers, rows
}

// PhasedReleaseGuardCheck records one health check run by the phased-release guard.
type PhasedReleaseGuardCheck struct {
	CurrentDayNumber int    `json:"currentDayNumber"`
	ExitCode         int    `json:"exitCode"`
	TimedOut         bool   `json:"timedOut,omitempty"`
	Action           string `json:"action"`
}

// PhasedReleaseGuardResult is the receipt for asc versions phased-release guard.
type PhasedReleaseGuardResult struct {
	VersionID          string                    `json:"versionId"`
	PhasedReleaseID    string                    `json:"phasedReleaseId"`
	DryRun             bool                      `json:"dryRun"`
	Outcome            string                    `json:"outcome"`
	PhasedReleaseState PhasedReleaseState        `json:"phasedReleaseState"`
	CurrentDayNumber   int                       `json:"currentDayNumber"`
	Checks             []PhasedReleaseGuardCheck `json:"checks"`
}

func phasedReleaseGuardResultRows(result *PhasedReleaseGuardResult) ([]string, [][]string) {
	headers := []string{"Version ID", "Phased Release ID", "Outcome", "State", "Current Day", "Checks", "Dry Run"}
	rows := [][]string{{
		result.VersionID,
		result.PhasedReleaseID,
		result.Outcome,
		string(result.PhasedReleaseState),
		fmt.Sprintf("%d", result.CurrentDayNumber),
		fmt.Sprintf("%d", len(result.Checks)),
		fmt.Sprintf("%t", result.DryRun),
	}}
	return headers, rows
}

func appStoreVersionPhasedReleaseDeleteResultRows(result *AppStoreVersionPhasedReleaseDeleteResult) ([]string, [][]string) {
	headers := []string{"Phased Release ID", "Deleted"}
	rows := [][]string{{result.ID, fmt.Sprintf("%t", result.Deleted)}}
	return headers, rows
}

func appStoreVersionAttachBuildRows(result *AppStoreVersionAttachBuildResult) ([]string, [][]string) {
	headers := []string{"Version ID", "Build ID", "Build Version", "Build Number", "Attached"}
	rows := [][]string{{result.VersionID, result.BuildID, result.BuildVersion, result.BuildNumber, fmt.Sprintf("%t", result.Attached)}}
	return headers, rows
}

func appStoreVersionReleaseRequestRows(result *AppStoreVersionReleaseRequestResult) ([]string, [][]string) {
	if result.Reconciled {
		return []string{"Version ID", "Version State", "Reconciled"}, [][]string{{result.VersionID, result.VersionState, "true"}}
	}
	headers := []string{"Release Request ID", "Version ID"}
	rows := [][]string{{result.ReleaseRequestID, result.VersionID}}
	return headers, rows
}

func appStoreVersionRatingResetCreateRows(result *AppStoreVersionRatingResetCreateResult) ([]string, [][]string) {
	headers := []string{"Rating Reset Request ID", "Version ID", "Scheduled"}
	rows := [][]string{{result.RatingResetRequestID, result.VersionID, fmt.Sprintf("%t", result.Scheduled)}}
	return headers, rows
}

func appStoreVersionRatingResetDeleteRows(result *AppStoreVersionRatingResetDeleteResult) ([]string, [][]string) {
	headers := []string{"Rating Reset Request ID", "Cancelled"}
	rows := [][]string{{result.RatingResetRequestID, fmt.Sprintf("%t", result.Cancelled)}}
	return headers, rows
}

// AppStoreVersionDeleteResult represents CLI output for version deletions.
type AppStoreVersionDeleteResult struct {
	Deleted   bool   `json:"deleted"`
	VersionID string `json:"versionId"`
}

func appStoreVersionDeleteResultRows(result *AppStoreVersionDeleteResult) ([]string, [][]string) {
	return []string{"Version ID", "Deleted"}, [][]string{{result.VersionID, fmt.Sprintf("%t", result.Deleted)}}
}

// AppStoreVersionNextResult is the computed version string for a new App
// Store version, or the unreleased version App Store Connect requires to be
// finished first.
type AppStoreVersionNextResult struct {
	AppID             string  `json:"appId"`
	Platform          string  `json:"platform"`
	CurrentHighest    *string `json:"currentHighest"`
	NextVersion       string  `json:"nextVersion"`
	Bump              string  `json:"bump"`
	Existing          bool    `json:"existing"`
	ExistingVersionID string  `json:"existingVersionId,omitempty"`
	ExistingState     string  `json:"existingState,omitempty"`
	Reason            string  `json:"reason"`
}

func appStoreVersionNextRows(result *AppStoreVersionNextResult) ([]string, [][]string) {
	highest := ""
	if result.CurrentHighest != nil {
		highest = *result.CurrentHighest
	}
	headers := []string{"Platform", "Current Highest", "Next Version", "Existing", "Existing Version ID", "Existing State", "Reason"}
	return headers, [][]string{{result.Platform, highest, result.NextVersion, fmt.Sprintf("%t", result.Existing), result.ExistingVersionID, result.ExistingState, result.Reason}}
}
