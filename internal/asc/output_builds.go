package asc

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// BuildUploadResult represents CLI output for build upload operations.
type BuildUploadResult struct {
	UploadID            string            `json:"uploadId"`
	FileID              string            `json:"fileId"`
	FileName            string            `json:"fileName"`
	FileSize            int64             `json:"fileSize"`
	Operations          []UploadOperation `json:"operations,omitempty"`
	Uploaded            *bool             `json:"uploaded,omitempty"`
	ChecksumVerified    *bool             `json:"checksumVerified,omitempty"`
	SourceFileChecksums *Checksums        `json:"sourceFileChecksums,omitempty"`
	// BuildID is the build resource created from this upload, set once the
	// command resolves it (--wait, --test-notes, or --verify-timeout).
	BuildID string `json:"buildId,omitempty"`
	// AlreadyUploaded reports that App Store Connect had already accepted an
	// upload with the same version, build number, and platform, so nothing
	// was sent.
	AlreadyUploaded bool `json:"alreadyUploaded,omitempty"`
	// UploadWarnings lists the warnings App Store Connect attached to the
	// build upload. They do not stop the build.
	UploadWarnings []StateDetail `json:"uploadWarnings,omitempty"`
}

// BuildBetaGroupsUpdateResult represents CLI output for build beta group updates.
type BuildBetaGroupsUpdateResult struct {
	BuildID  string   `json:"buildId"`
	GroupIDs []string `json:"groupIds"`
	Action   string   `json:"action"`
	DryRun   bool     `json:"dryRun,omitempty"`
	// AlreadyCoveredGroupIDs lists internal groups with access to all builds
	// that App Store Connect refused to assign because they receive the build
	// automatically.
	AlreadyCoveredGroupIDs []string `json:"alreadyCoveredGroupIds,omitempty"`
	// ExternalBuildState is the build's external beta state when an external
	// group was added without a beta app review submission.
	ExternalBuildState string `json:"externalBuildState,omitempty"`
	// These report the beta app review submission of --submit.
	BetaReviewSubmitted    *bool  `json:"betaReviewSubmitted,omitempty"`
	BetaReviewSubmissionID string `json:"betaReviewSubmissionId,omitempty"`
	BetaReviewState        string `json:"betaReviewState,omitempty"`
}

// BuildIndividualTestersUpdateResult represents CLI output for build individual tester updates.
type BuildIndividualTestersUpdateResult struct {
	BuildID   string   `json:"buildId"`
	TesterIDs []string `json:"testerIds"`
	Action    string   `json:"action"`
}

// BuildsCountResult represents the output of the builds count command.
type BuildsCountResult struct {
	AppID string `json:"appId"`
	Total int    `json:"total"`
}

func buildsCountRows(result *BuildsCountResult) ([]string, [][]string) {
	headers := []string{"App ID", "Total Builds"}
	rows := [][]string{{result.AppID, fmt.Sprintf("%d", result.Total)}}
	return headers, rows
}

// BuildsNextBuildNumberResult represents CLI output for next build number selection.
type BuildsNextBuildNumberResult struct {
	LatestProcessedBuildNumber *string  `json:"latestProcessedBuildNumber"`
	LatestUploadBuildNumber    *string  `json:"latestUploadBuildNumber"`
	LatestObservedBuildNumber  *string  `json:"latestObservedBuildNumber"`
	NextBuildNumber            string   `json:"nextBuildNumber"`
	SourcesConsidered          []string `json:"sourcesConsidered"`
}

// BuildExpireAllItem represents a build selected for expiration.
type BuildExpireAllItem struct {
	ID           string `json:"id"`
	Version      string `json:"version"`
	UploadedDate string `json:"uploadedDate"`
	AgeDays      int    `json:"ageDays"`
	Expired      *bool  `json:"expired,omitempty"`
}

// BuildExpireAllFailure represents a failed expiration attempt.
type BuildExpireAllFailure struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// BuildExpireAllResult represents CLI output for batch build expiration.
type BuildExpireAllResult struct {
	DryRun              bool                    `json:"dryRun"`
	AppID               string                  `json:"appId"`
	Version             *string                 `json:"version,omitempty"`
	Platform            string                  `json:"platform,omitempty"`
	OlderThan           *string                 `json:"olderThan,omitempty"`
	KeepLatest          *int                    `json:"keepLatest,omitempty"`
	SelectedCount       int                     `json:"selectedCount"`
	ExpiredCount        int                     `json:"expiredCount"`
	SkippedExpiredCount *int                    `json:"skippedExpiredCount,omitempty"`
	SkippedInvalidCount *int                    `json:"skippedInvalidCount,omitempty"`
	Builds              []BuildExpireAllItem    `json:"builds"`
	Failures            []BuildExpireAllFailure `json:"failures,omitempty"`
}

// DSYMDownloadResult is the structured output for dSYM downloads.
type DSYMDownloadResult struct {
	BuildID     string             `json:"buildId,omitempty"`
	Version     string             `json:"version,omitempty"`
	BuildNumber string             `json:"buildNumber,omitempty"`
	Dir         string             `json:"dir"`
	Status      string             `json:"status,omitempty"`
	Files       []DSYMDownloadFile `json:"files"`
}

// DSYMDownloadFile describes one downloaded dSYM file.
type DSYMDownloadFile struct {
	BuildID     string `json:"buildId,omitempty"`
	Version     string `json:"version,omitempty"`
	BuildNumber string `json:"buildNumber,omitempty"`
	BundleID    string `json:"bundleId,omitempty"`
	FileName    string `json:"fileName"`
	FilePath    string `json:"filePath"`
	FileSize    int64  `json:"fileSize"`
	SHA256      string `json:"sha256,omitempty"`
	Skipped     bool   `json:"skipped,omitempty"`
}

// BuildWaitResult represents CLI output for builds wait: the resolved build
// resource plus computed wait metadata.
type BuildWaitResult struct {
	Data            Resource[BuildAttributes] `json:"data"`
	Links           Links                     `json:"links,omitempty"`
	BuildID         string                    `json:"buildId"`
	Version         string                    `json:"version,omitempty"`
	BuildNumber     string                    `json:"buildNumber,omitempty"`
	ProcessingState string                    `json:"processingState"`
	Elapsed         string                    `json:"elapsed"`
	// UploadWarnings lists the warnings App Store Connect attached to the
	// build upload. They do not stop the build.
	UploadWarnings []StateDetail `json:"uploadWarnings,omitempty"`
}

// BuildWaitPendingResult is the builds wait --report-pending receipt for a
// wait whose --timeout expired before the build reached a terminal processing
// state. Status is always "pending"; Phase is "discovery" while no build
// matches the selector yet and "processing" once the build exists.
type BuildWaitPendingResult struct {
	Status          string                  `json:"status"`
	Phase           string                  `json:"phase"`
	Summary         string                  `json:"summary"`
	AppID           string                  `json:"appId,omitempty"`
	BuildID         string                  `json:"buildId,omitempty"`
	Version         string                  `json:"version,omitempty"`
	BuildNumber     string                  `json:"buildNumber,omitempty"`
	Platform        string                  `json:"platform,omitempty"`
	ProcessingState string                  `json:"processingState,omitempty"`
	Upload          *BuildWaitPendingUpload `json:"upload,omitempty"`
	Elapsed         string                  `json:"elapsed"`
	Timeout         string                  `json:"timeout"`
	ResumeCommand   string                  `json:"resumeCommand,omitempty"`
	// UploadWarnings lists the warnings App Store Connect attached to the
	// build upload so far.
	UploadWarnings []StateDetail `json:"uploadWarnings,omitempty"`
}

// BuildWaitPendingUpload describes the newest build upload that matches a
// builds wait selector while no build is visible for it yet.
type BuildWaitPendingUpload struct {
	ID           string `json:"id"`
	State        string `json:"state,omitempty"`
	Version      string `json:"version,omitempty"`
	BuildNumber  string `json:"buildNumber,omitempty"`
	Platform     string `json:"platform,omitempty"`
	UploadedDate string `json:"uploadedDate,omitempty"`
}

// formatEncryptionStatus formats the UsesNonExemptEncryption field for display.
// Returns "required" if true (needs encryption declaration), "exempt" if false,
// or "n/a" if null (no information available).
func formatEncryptionStatus(usesNonExempt *bool) string {
	if usesNonExempt == nil {
		return "n/a"
	}
	if *usesNonExempt {
		return "required"
	}
	return "exempt"
}

// preReleaseVersionInfo holds the marketing version and platform from an
// included preReleaseVersion resource.
type preReleaseVersionInfo struct {
	Version  string
	Platform string
}

// extractPreReleaseVersionMap parses the included JSON array from a builds
// response and returns a map of preReleaseVersion ID → info.
func extractPreReleaseVersionMap(included json.RawMessage) map[string]preReleaseVersionInfo {
	if len(included) == 0 {
		return nil
	}
	var items []Resource[PrereleaseVersionAttributes]
	if err := json.Unmarshal(included, &items); err != nil {
		return nil
	}
	m := make(map[string]preReleaseVersionInfo, len(items))
	for _, item := range items {
		if item.Type != "preReleaseVersions" {
			continue
		}
		m[item.ID] = preReleaseVersionInfo{
			Version:  item.Attributes.Version,
			Platform: string(item.Attributes.Platform),
		}
	}
	return m
}

// buildPreReleaseVersionID extracts the preReleaseVersion relationship ID
// from a build resource's relationships JSON.
func buildPreReleaseVersionID(relationships json.RawMessage) string {
	if len(relationships) == 0 {
		return ""
	}
	var rels struct {
		PreReleaseVersion struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"preReleaseVersion"`
	}
	if err := json.Unmarshal(relationships, &rels); err != nil {
		return ""
	}
	return rels.PreReleaseVersion.Data.ID
}

func buildsRows(resp *BuildsResponse) ([]string, [][]string) {
	preReleaseMap := extractPreReleaseVersionMap(resp.Included)
	hasPreRelease := len(preReleaseMap) > 0

	var headers []string
	if hasPreRelease {
		headers = []string{"ID", "Build", "Version", "Platform", "Uploaded", "Processing", "Expired", "Encryption"}
	} else {
		headers = []string{"ID", "Version", "Uploaded", "Processing", "Expired", "Encryption"}
	}

	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		expired := "-"
		if value, present := item.Attributes.ExpiredValue(); present {
			expired = fmt.Sprintf("%t", value)
		}
		if hasPreRelease {
			info := preReleaseMap[buildPreReleaseVersionID(item.Relationships)]
			rows = append(rows, []string{
				item.ID,
				item.Attributes.Version,
				info.Version,
				info.Platform,
				item.Attributes.UploadedDate,
				item.Attributes.ProcessingState,
				expired,
				formatEncryptionStatus(item.Attributes.UsesNonExemptEncryption),
			})
		} else {
			rows = append(rows, []string{
				item.ID,
				item.Attributes.Version,
				item.Attributes.UploadedDate,
				item.Attributes.ProcessingState,
				expired,
				formatEncryptionStatus(item.Attributes.UsesNonExemptEncryption),
			})
		}
	}
	return headers, rows
}

func buildIconAssetURL(attr BuildIconAttributes) string {
	if attr.IconAsset == nil {
		return ""
	}
	return attr.IconAsset.TemplateURL
}

func buildIconsRows(resp *BuildIconsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Type", "Masked", "Asset URL"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			compactWhitespace(item.Attributes.Name),
			SanitizeTerminalText(string(item.Attributes.IconType)),
			attributeCell(item, "masked", item.Attributes.Masked),
			SanitizeTerminalText(buildIconAssetURL(item.Attributes)),
		})
	}
	return headers, rows
}

func buildUploadState(attr BuildUploadAttributes) string {
	if attr.State == nil || attr.State.State == nil {
		return ""
	}
	return *attr.State.State
}

func buildUploadWarnings(attr BuildUploadAttributes) string {
	if attr.State == nil {
		return ""
	}
	return SanitizeTerminalText(FormatStateDetails(attr.State.Warnings))
}

func buildUploadTimestamp(attr BuildUploadAttributes) string {
	if attr.UploadedDate != nil {
		return *attr.UploadedDate
	}
	if attr.CreatedDate != nil {
		return *attr.CreatedDate
	}
	return ""
}

func buildUploadsRows(resp *BuildUploadsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Version", "Build", "Platform", "State", "Uploaded"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.CFBundleShortVersionString,
			item.Attributes.CFBundleVersion,
			string(item.Attributes.Platform),
			buildUploadState(item.Attributes),
			buildUploadTimestamp(item.Attributes),
		})
	}
	if slices.ContainsFunc(resp.Data, func(item Resource[BuildUploadAttributes]) bool {
		return buildUploadWarnings(item.Attributes) != ""
	}) {
		headers = append(headers, "Warnings")
		for i, item := range resp.Data {
			rows[i] = append(rows[i], buildUploadWarnings(item.Attributes))
		}
	}
	return headers, rows
}

func buildUploadFileState(attr BuildUploadFileAttributes) string {
	if attr.AssetDeliveryState == nil || attr.AssetDeliveryState.State == nil {
		return ""
	}
	return *attr.AssetDeliveryState.State
}

func buildUploadFilesRows(resp *BuildUploadFilesResponse) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "Asset Type", "State", "Uploaded"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		uploaded := ""
		if item.Attributes.Uploaded != nil {
			uploaded = fmt.Sprintf("%t", *item.Attributes.Uploaded)
		}
		rows = append(rows, []string{
			item.ID,
			item.Attributes.FileName,
			attributeCell(item, "fileSize", item.Attributes.FileSize),
			string(item.Attributes.AssetType),
			buildUploadFileState(item.Attributes),
			uploaded,
		})
	}
	return headers, rows
}

func buildUploadOperationsRows(operations []UploadOperation) ([]string, [][]string) {
	headers := []string{"Method", "URL", "Length", "Offset"}
	rows := make([][]string, 0, len(operations))
	for _, op := range operations {
		rows = append(rows, []string{
			op.Method,
			op.URL,
			fmt.Sprintf("%d", op.Length),
			fmt.Sprintf("%d", op.Offset),
		})
	}
	return headers, rows
}

func buildUploadResultRows(result *BuildUploadResult) ([]string, [][]string) {
	headers := []string{"Upload ID", "File ID", "File Name", "File Size"}
	values := []string{
		result.UploadID,
		result.FileID,
		result.FileName,
		fmt.Sprintf("%d", result.FileSize),
	}
	if result.Uploaded != nil {
		headers = append(headers, "Uploaded")
		values = append(values, fmt.Sprintf("%t", *result.Uploaded))
	}
	if result.ChecksumVerified != nil {
		headers = append(headers, "Checksum Verified")
		values = append(values, fmt.Sprintf("%t", *result.ChecksumVerified))
	}
	if result.BuildID != "" {
		headers = append(headers, "Build ID")
		values = append(values, result.BuildID)
	}
	if result.AlreadyUploaded {
		headers = append(headers, "Already Uploaded")
		values = append(values, "true")
	}
	return headers, [][]string{values}
}

func buildExpireAllResultRows(result *BuildExpireAllResult) ([]string, [][]string) {
	status := "expired"
	if result.DryRun {
		status = "would-expire"
	}
	headers := []string{"ID", "Version", "Uploaded", "Age Days", "Status"}
	rows := make([][]string, 0, len(result.Builds))
	for _, item := range result.Builds {
		rows = append(rows, []string{
			item.ID,
			item.Version,
			item.UploadedDate,
			fmt.Sprintf("%d", item.AgeDays),
			status,
		})
	}
	return headers, rows
}

func buildExpireAllFailureRows(failures []BuildExpireAllFailure) ([]string, [][]string) {
	headers := []string{"ID", "Error"}
	rows := make([][]string, 0, len(failures))
	for _, failure := range failures {
		rows = append(rows, []string{failure.ID, compactWhitespace(failure.Error)})
	}
	return headers, rows
}

func buildBetaGroupsUpdateRows(result *BuildBetaGroupsUpdateResult) ([]string, [][]string) {
	headers := []string{"Build ID", "Group IDs", "Action"}
	rows := [][]string{{result.BuildID, strings.Join(result.GroupIDs, ", "), result.Action}}
	if len(result.AlreadyCoveredGroupIDs) > 0 {
		headers = append(headers, "Already Covered Group IDs")
		rows[0] = append(rows[0], strings.Join(result.AlreadyCoveredGroupIDs, ", "))
	}
	return headers, rows
}

func buildIndividualTestersUpdateRows(result *BuildIndividualTestersUpdateResult) ([]string, [][]string) {
	headers := []string{"Build ID", "Tester IDs", "Action"}
	rows := [][]string{{result.BuildID, strings.Join(result.TesterIDs, ", "), result.Action}}
	return headers, rows
}

func buildsLatestNextValue(value *string) string {
	if value == nil {
		return "n/a"
	}
	return *value
}

func buildsLatestNextSources(sources []string) string {
	if len(sources) == 0 {
		return "n/a"
	}
	return strings.Join(sources, ", ")
}

func buildsNextBuildNumberRows(result *BuildsNextBuildNumberResult) ([]string, [][]string) {
	headers := []string{"Latest Processed", "Latest Upload", "Latest Observed", "Next", "Sources"}
	rows := [][]string{{
		buildsLatestNextValue(result.LatestProcessedBuildNumber),
		buildsLatestNextValue(result.LatestUploadBuildNumber),
		buildsLatestNextValue(result.LatestObservedBuildNumber),
		result.NextBuildNumber,
		buildsLatestNextSources(result.SourcesConsidered),
	}}
	return headers, rows
}

func dsymDownloadResultRows(result *DSYMDownloadResult) ([]string, [][]string) {
	headers := []string{"Build ID", "Bundle ID", "File Name", "File Size", "Dir"}
	includeSHA := false
	for _, file := range result.Files {
		if file.SHA256 != "" {
			includeSHA = true
			break
		}
	}
	if includeSHA {
		headers = append(headers, "SHA-256")
	}
	rows := make([][]string, 0, len(result.Files))
	for _, file := range result.Files {
		buildID := file.BuildID
		if buildID == "" {
			buildID = result.BuildID
		}
		row := []string{
			buildID,
			file.BundleID,
			file.FileName,
			fmt.Sprintf("%d", file.FileSize),
			result.Dir,
		}
		if includeSHA {
			row = append(row, file.SHA256)
		}
		rows = append(rows, row)
	}
	return headers, rows
}

func buildWaitResultRows(result *BuildWaitResult) ([]string, [][]string) {
	headers := []string{"Build ID", "Version", "Build Number", "Processing State", "Elapsed"}
	rows := [][]string{{
		result.BuildID,
		result.Version,
		result.BuildNumber,
		result.ProcessingState,
		result.Elapsed,
	}}
	return headers, rows
}

func buildWaitPendingResultRows(result *BuildWaitPendingResult) ([]string, [][]string) {
	headers := []string{"Status", "Phase", "Build ID", "Processing State", "Upload ID", "Upload State", "Elapsed", "Resume Command"}
	uploadID, uploadState := "", ""
	if result.Upload != nil {
		uploadID = result.Upload.ID
		uploadState = result.Upload.State
	}
	rows := [][]string{{
		result.Status,
		result.Phase,
		result.BuildID,
		result.ProcessingState,
		uploadID,
		uploadState,
		result.Elapsed,
		result.ResumeCommand,
	}}
	return headers, rows
}
