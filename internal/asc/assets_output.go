package asc

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// AppScreenshotSetWithScreenshots groups a set with its screenshots.
type AppScreenshotSetWithScreenshots struct {
	Set         Resource[AppScreenshotSetAttributes] `json:"set"`
	Screenshots []Resource[AppScreenshotAttributes]  `json:"screenshots"`
}

// AppScreenshotLocalizationListResult groups one App Store version
// localization with its screenshot sets.
type AppScreenshotLocalizationListResult struct {
	Locale                string                            `json:"locale"`
	VersionLocalizationID string                            `json:"versionLocalizationId"`
	Sets                  []AppScreenshotSetWithScreenshots `json:"sets"`
}

// AppScreenshotListResult represents screenshot list output by localization.
// Localizations is populated instead of VersionLocalizationID and Sets when a
// caller lists every localization of a version without selecting a locale.
type AppScreenshotListResult struct {
	VersionLocalizationID string                                `json:"versionLocalizationId"`
	Locale                string                                `json:"locale,omitempty"`
	ScreenshotCount       int                                   `json:"screenshotCount"`
	Sets                  []AppScreenshotSetWithScreenshots     `json:"sets"`
	Localizations         []AppScreenshotLocalizationListResult `json:"localizations,omitempty"`
}

// AppScreenshotSetListResult represents screenshot sets and their screenshots
// for a non-version localization, such as a custom product page or treatment.
type AppScreenshotSetListResult struct {
	LocalizationID string                            `json:"localizationId"`
	Sets           []AppScreenshotSetWithScreenshots `json:"sets"`
}

// AppPreviewSetWithPreviews groups a set with its previews.
type AppPreviewSetWithPreviews struct {
	Set      Resource[AppPreviewSetAttributes] `json:"set"`
	Previews []Resource[AppPreviewAttributes]  `json:"previews"`
}

// AppPreviewLocalizationListResult groups one App Store version localization
// with its preview sets.
type AppPreviewLocalizationListResult struct {
	Locale                string                      `json:"locale"`
	VersionLocalizationID string                      `json:"versionLocalizationId"`
	Sets                  []AppPreviewSetWithPreviews `json:"sets"`
}

// AppPreviewListResult represents preview list output by localization.
// Localizations is populated instead of VersionLocalizationID and Sets when a
// caller lists every localization of a version without selecting a locale.
type AppPreviewListResult struct {
	VersionLocalizationID string                             `json:"versionLocalizationId"`
	Locale                string                             `json:"locale,omitempty"`
	Sets                  []AppPreviewSetWithPreviews        `json:"sets"`
	Localizations         []AppPreviewLocalizationListResult `json:"localizations,omitempty"`
}

// AssetUploadResultItem represents a single uploaded asset.
type AssetUploadResultItem struct {
	FileName string `json:"fileName"`
	FilePath string `json:"filePath"`
	AssetID  string `json:"assetId"`
	State    string `json:"state,omitempty"`
	Skipped  bool   `json:"skipped,omitempty"`
}

// AssetUploadFailureItem represents a failed upload item.
type AssetUploadFailureItem struct {
	FileName string `json:"fileName,omitempty"`
	FilePath string `json:"filePath,omitempty"`
	Error    string `json:"error"`
	// FailedPhase names the upload step the file stopped in (reserve,
	// transfer, commit or processing) when the failure came from one.
	FailedPhase string `json:"failedPhase,omitempty"`
}

// AppScreenshotUploadResult represents screenshot upload output.
type AppScreenshotUploadResult struct {
	VersionLocalizationID string `json:"versionLocalizationId"`
	SetID                 string `json:"setId"`
	DisplayType           string `json:"displayType"`
	DryRun                bool   `json:"dryRun,omitempty"`
	// ExistingCount and SetCount are the screenshots the set held before and
	// holds after the upload. SetCount is left out unless the upload succeeded.
	ExistingCount       *int                     `json:"existingCount,omitempty"`
	SetCount            *int                     `json:"setCount,omitempty"`
	Resumed             bool                     `json:"resumed,omitempty"`
	Total               int                      `json:"total,omitempty"`
	Uploaded            int                      `json:"uploaded,omitempty"`
	Skipped             int                      `json:"skipped,omitempty"`
	Pending             int                      `json:"pending,omitempty"`
	Failed              int                      `json:"failed,omitempty"`
	FailureArtifactPath string                   `json:"failureArtifactPath,omitempty"`
	Results             []AssetUploadResultItem  `json:"results"`
	Failures            []AssetUploadFailureItem `json:"failures,omitempty"`
}

// AppScreenshotLocalizationUploadResult represents one localization in a fan-out screenshot upload.
type AppScreenshotLocalizationUploadResult struct {
	Locale                string `json:"locale"`
	VersionLocalizationID string `json:"versionLocalizationId"`
	SetID                 string `json:"setId"`
	DisplayType           string `json:"displayType"`
	DryRun                bool   `json:"dryRun,omitempty"`
	// ExistingCount and SetCount are the screenshots the set held before and
	// holds after the upload. SetCount is left out unless the upload succeeded.
	ExistingCount       *int                     `json:"existingCount,omitempty"`
	SetCount            *int                     `json:"setCount,omitempty"`
	Total               int                      `json:"total,omitempty"`
	Uploaded            int                      `json:"uploaded,omitempty"`
	Skipped             int                      `json:"skipped,omitempty"`
	Pending             int                      `json:"pending,omitempty"`
	Failed              int                      `json:"failed,omitempty"`
	FailureArtifactPath string                   `json:"failureArtifactPath,omitempty"`
	Results             []AssetUploadResultItem  `json:"results"`
	Failures            []AssetUploadFailureItem `json:"failures,omitempty"`
}

// AppScreenshotFanoutUploadResult represents an app/version-scoped screenshot upload fan-out.
type AppScreenshotFanoutUploadResult struct {
	AppID         string                                  `json:"appId"`
	Version       string                                  `json:"version"`
	VersionID     string                                  `json:"versionId"`
	Platform      string                                  `json:"platform"`
	DisplayType   string                                  `json:"displayType"`
	DryRun        bool                                    `json:"dryRun,omitempty"`
	Localizations []AppScreenshotLocalizationUploadResult `json:"localizations"`
}

// AppPreviewUploadResult represents preview upload output.
type AppPreviewUploadResult struct {
	VersionLocalizationID string                   `json:"versionLocalizationId"`
	SetID                 string                   `json:"setId"`
	PreviewType           string                   `json:"previewType"`
	PreviewFrameTimeCode  string                   `json:"previewFrameTimeCode,omitempty"`
	DryRun                bool                     `json:"dryRun,omitempty"`
	Results               []AssetUploadResultItem  `json:"results"`
	Failures              []AssetUploadFailureItem `json:"failures,omitempty"`
}

// AppPreviewLocalizationUploadResult represents one localization in a version-scoped preview upload.
type AppPreviewLocalizationUploadResult struct {
	Locale                string                   `json:"locale"`
	VersionLocalizationID string                   `json:"versionLocalizationId"`
	SetID                 string                   `json:"setId"`
	PreviewType           string                   `json:"previewType"`
	DryRun                bool                     `json:"dryRun,omitempty"`
	Total                 int                      `json:"total,omitempty"`
	Uploaded              int                      `json:"uploaded,omitempty"`
	Skipped               int                      `json:"skipped,omitempty"`
	Failed                int                      `json:"failed,omitempty"`
	Error                 string                   `json:"error,omitempty"`
	Results               []AssetUploadResultItem  `json:"results"`
	Failures              []AssetUploadFailureItem `json:"failures,omitempty"`
}

// AppPreviewFanoutUploadResult represents an app/version-scoped preview upload fan-out.
type AppPreviewFanoutUploadResult struct {
	AppID                string                               `json:"appId"`
	Version              string                               `json:"version"`
	VersionID            string                               `json:"versionId"`
	Platform             string                               `json:"platform"`
	PreviewType          string                               `json:"previewType"`
	PreviewFrameTimeCode string                               `json:"previewFrameTimeCode,omitempty"`
	DryRun               bool                                 `json:"dryRun,omitempty"`
	Localizations        []AppPreviewLocalizationUploadResult `json:"localizations"`
}

// CustomProductPageScreenshotUploadResult represents custom product page screenshot upload output.
type CustomProductPageScreenshotUploadResult struct {
	CustomProductPageLocalizationID string                  `json:"customProductPageLocalizationId"`
	SetID                           string                  `json:"setId"`
	DisplayType                     string                  `json:"displayType"`
	Results                         []AssetUploadResultItem `json:"results"`
}

// ExperimentTreatmentLocalizationScreenshotUploadResult represents PPO treatment localization screenshot upload output.
type ExperimentTreatmentLocalizationScreenshotUploadResult struct {
	ExperimentTreatmentLocalizationID string                  `json:"experimentTreatmentLocalizationId"`
	SetID                             string                  `json:"setId"`
	DisplayType                       string                  `json:"displayType"`
	Results                           []AssetUploadResultItem `json:"results"`
}

// CustomProductPagePreviewUploadResult represents custom product page preview upload output.
type CustomProductPagePreviewUploadResult struct {
	CustomProductPageLocalizationID string                   `json:"customProductPageLocalizationId"`
	SetID                           string                   `json:"setId"`
	PreviewType                     string                   `json:"previewType"`
	Results                         []AssetUploadResultItem  `json:"results"`
	Failures                        []AssetUploadFailureItem `json:"failures,omitempty"`
}

// ExperimentTreatmentLocalizationPreviewUploadResult represents PPO treatment localization preview upload output.
type ExperimentTreatmentLocalizationPreviewUploadResult struct {
	ExperimentTreatmentLocalizationID string                   `json:"experimentTreatmentLocalizationId"`
	SetID                             string                   `json:"setId"`
	PreviewType                       string                   `json:"previewType"`
	Results                           []AssetUploadResultItem  `json:"results"`
	Failures                          []AssetUploadFailureItem `json:"failures,omitempty"`
}

// AssetDeleteResult represents deletion output for assets.
type AssetDeleteResult struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// ScreenshotDeleteResult is the screenshots delete --prune-library receipt.
type ScreenshotDeleteResult struct {
	ID           string                        `json:"id"`
	Deleted      bool                          `json:"deleted"`
	LibraryImage *ScreenshotLibraryImageResult `json:"libraryImage,omitempty"`
}

// ScreenshotsDeleteResult is the screenshots delete receipt for several IDs.
type ScreenshotsDeleteResult struct {
	Total   int                    `json:"total"`
	Deleted int                    `json:"deleted"`
	Failed  int                    `json:"failed"`
	Results []ScreenshotDeleteItem `json:"results"`
}

// ScreenshotDeleteItem is the outcome for one of several screenshot IDs. Error
// is set when the screenshot was not deleted.
type ScreenshotDeleteItem struct {
	ScreenshotDeleteResult
	Error string `json:"error,omitempty"`
}

// ScreenshotLibraryImageResult reports what happened to the Asset Library
// image that shares a deleted screenshot's ID: deleted, kept (another
// placement uses it), absent (no such image), checkFailed (kept because the
// placement check gave no clear answer), or deleteFailed (the image DELETE
// failed). Error carries the failure for the last two.
type ScreenshotLibraryImageResult struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

func appScreenshotSetsRows(resp *AppScreenshotSetsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Display Type"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			SanitizeTerminalText(item.Attributes.ScreenshotDisplayType),
		})
	}
	return headers, rows
}

func appScreenshotsRows(resp *AppScreenshotsResponse) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "State"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			SanitizeTerminalText(item.Attributes.FileName),
			attributeCell(item, "fileSize", item.Attributes.FileSize),
			SanitizeTerminalText(assetDeliveryStateValue(item.Attributes.AssetDeliveryState)),
		})
	}
	return headers, rows
}

func appPreviewSetsRows(resp *AppPreviewSetsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Preview Type"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			SanitizeTerminalText(item.Attributes.PreviewType),
		})
	}
	return headers, rows
}

func appPreviewsRows(resp *AppPreviewsResponse) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "Poster Frame", "State"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			SanitizeTerminalText(item.Attributes.FileName),
			attributeCell(item, "fileSize", item.Attributes.FileSize),
			SanitizeTerminalText(item.Attributes.PreviewFrameTimeCode),
			SanitizeTerminalText(appPreviewDeliveryStateValue(item.Attributes)),
		})
	}
	return headers, rows
}

func appScreenshotListResultRows(result *AppScreenshotListResult) ([]string, [][]string) {
	if len(result.Localizations) == 0 {
		return appScreenshotSetsWithScreenshotsRows(result.Sets)
	}
	return appScreenshotLocalizationListResultRows(result.Localizations)
}

func appScreenshotLocalizationListResultRows(localizations []AppScreenshotLocalizationListResult) ([]string, [][]string) {
	return localizedMediaRows(localizations, func(item AppScreenshotLocalizationListResult) (string, []AppScreenshotSetWithScreenshots) {
		return item.Locale, item.Sets
	}, appScreenshotSetsWithScreenshotsRows)
}

// localizedMediaRows puts a Locale column in front of each localization's set
// rows; a localization without sets keeps one row.
func localizedMediaRows[L, S any](localizations []L, split func(L) (string, []S), setsRows func([]S) ([]string, [][]string)) ([]string, [][]string) {
	setHeaders, _ := setsRows(nil)
	headers := append([]string{"Locale"}, setHeaders...)
	var rows [][]string
	for _, localization := range localizations {
		locale, sets := split(localization)
		locale = SanitizeTerminalText(locale)
		_, setRows := setsRows(sets)
		if len(setRows) == 0 {
			placeholder := make([]string, len(headers))
			placeholder[0] = locale
			rows = append(rows, placeholder)
			continue
		}
		for _, setRow := range setRows {
			rows = append(rows, append([]string{locale}, setRow...))
		}
	}
	return headers, rows
}

func appScreenshotSetListResultRows(result *AppScreenshotSetListResult) ([]string, [][]string) {
	return appScreenshotSetsWithScreenshotsRows(result.Sets)
}

func appScreenshotSetsWithScreenshotsRows(sets []AppScreenshotSetWithScreenshots) ([]string, [][]string) {
	headers := []string{"Set ID", "Display Type", "Screenshot ID", "File Name", "File Size", "State"}
	var rows [][]string
	for _, set := range sets {
		setID := SanitizeTerminalText(set.Set.ID)
		displayType := SanitizeTerminalText(set.Set.Attributes.ScreenshotDisplayType)
		if len(set.Screenshots) == 0 {
			rows = append(rows, []string{setID, displayType, "", "", "", ""})
			continue
		}
		for _, item := range set.Screenshots {
			rows = append(rows, []string{
				setID,
				displayType,
				SanitizeTerminalText(item.ID),
				SanitizeTerminalText(item.Attributes.FileName),
				attributeCell(item, "fileSize", item.Attributes.FileSize),
				SanitizeTerminalText(assetDeliveryStateValue(item.Attributes.AssetDeliveryState)),
			})
		}
	}
	return headers, rows
}

func appPreviewListResultRows(result *AppPreviewListResult) ([]string, [][]string) {
	if len(result.Localizations) == 0 {
		return appPreviewSetsWithPreviewsRows(result.Sets)
	}
	return localizedMediaRows(result.Localizations, func(item AppPreviewLocalizationListResult) (string, []AppPreviewSetWithPreviews) {
		return item.Locale, item.Sets
	}, appPreviewSetsWithPreviewsRows)
}

func appPreviewSetsWithPreviewsRows(sets []AppPreviewSetWithPreviews) ([]string, [][]string) {
	headers := []string{"Set ID", "Preview Type", "Preview ID", "File Name", "File Size", "Poster Frame", "State"}
	var rows [][]string
	for _, set := range sets {
		setID := SanitizeTerminalText(set.Set.ID)
		previewType := SanitizeTerminalText(set.Set.Attributes.PreviewType)
		if len(set.Previews) == 0 {
			rows = append(rows, []string{setID, previewType, "", "", "", "", ""})
			continue
		}
		for _, item := range set.Previews {
			rows = append(rows, []string{
				setID,
				previewType,
				SanitizeTerminalText(item.ID),
				SanitizeTerminalText(item.Attributes.FileName),
				attributeCell(item, "fileSize", item.Attributes.FileSize),
				SanitizeTerminalText(item.Attributes.PreviewFrameTimeCode),
				SanitizeTerminalText(appPreviewDeliveryStateValue(item.Attributes)),
			})
		}
	}
	return headers, rows
}

func appScreenshotUploadResultMainRows(result *AppScreenshotUploadResult) ([]string, [][]string) {
	headers := []string{"Localization ID", "Set ID", "Display Type", "Dry Run", "Resumed", "Total", "Uploaded", "Skipped", "Pending", "Failed", "Failure Artifact"}
	rows := [][]string{{
		SanitizeTerminalText(result.VersionLocalizationID),
		SanitizeTerminalText(result.SetID),
		SanitizeTerminalText(result.DisplayType),
		fmt.Sprintf("%t", result.DryRun),
		fmt.Sprintf("%t", result.Resumed),
		fmt.Sprintf("%d", result.Total),
		fmt.Sprintf("%d", result.Uploaded),
		fmt.Sprintf("%d", result.Skipped),
		fmt.Sprintf("%d", result.Pending),
		fmt.Sprintf("%d", result.Failed),
		SanitizeTerminalText(result.FailureArtifactPath),
	}}
	return headers, rows
}

func appScreenshotFanoutUploadResultMainRows(result *AppScreenshotFanoutUploadResult) ([]string, [][]string) {
	headers := []string{"App ID", "Version", "Version ID", "Platform", "Display Type", "Dry Run", "Localizations"}
	rows := [][]string{{
		SanitizeTerminalText(result.AppID),
		SanitizeTerminalText(result.Version),
		SanitizeTerminalText(result.VersionID),
		SanitizeTerminalText(result.Platform),
		SanitizeTerminalText(result.DisplayType),
		fmt.Sprintf("%t", result.DryRun),
		fmt.Sprintf("%d", len(result.Localizations)),
	}}
	return headers, rows
}

func appScreenshotFanoutUploadLocalizationRows(result *AppScreenshotFanoutUploadResult) ([]string, [][]string) {
	headers := []string{"Locale", "Localization ID", "Set ID", "Files", "Uploaded", "Skipped", "Pending", "Failed", "Failure Artifact", "States"}
	rows := make([][]string, 0, len(result.Localizations))
	for _, item := range result.Localizations {
		total := item.Total
		if total == 0 {
			total = len(item.Results) + item.Pending
		}
		rows = append(rows, []string{
			SanitizeTerminalText(item.Locale),
			SanitizeTerminalText(item.VersionLocalizationID),
			SanitizeTerminalText(item.SetID),
			fmt.Sprintf("%d", total),
			fmt.Sprintf("%d", item.Uploaded),
			fmt.Sprintf("%d", item.Skipped),
			fmt.Sprintf("%d", item.Pending),
			fmt.Sprintf("%d", item.Failed),
			SanitizeTerminalText(item.FailureArtifactPath),
			summarizeAssetUploadStates(item.Results),
		})
	}
	return headers, rows
}

func appScreenshotFanoutUploadResultItemRows(result *AppScreenshotFanoutUploadResult) ([]string, [][]string) {
	headers := []string{"Locale", "File Name", "Asset ID", "State"}
	rows := make([][]string, 0)
	for _, localization := range result.Localizations {
		locale := SanitizeTerminalText(localization.Locale)
		if len(localization.Results) == 0 {
			rows = append(rows, []string{locale, "", "", ""})
			continue
		}
		for _, item := range localization.Results {
			rows = append(rows, []string{
				locale,
				SanitizeTerminalText(item.FileName),
				SanitizeTerminalText(item.AssetID),
				SanitizeTerminalText(assetUploadItemState(item)),
			})
		}
	}
	return headers, rows
}

func appScreenshotFanoutUploadFailureRows(result *AppScreenshotFanoutUploadResult) ([]string, [][]string) {
	headers := []string{"Locale", "File Name", "File Path", "Error"}
	rows := make([][]string, 0)
	for _, localization := range result.Localizations {
		locale := SanitizeTerminalText(localization.Locale)
		for _, item := range localization.Failures {
			rows = append(rows, []string{
				locale,
				SanitizeTerminalText(item.FileName),
				SanitizeTerminalText(item.FilePath),
				SanitizeTerminalText(item.Error),
			})
		}
	}
	return headers, rows
}

func appPreviewUploadResultMainRows(result *AppPreviewUploadResult) ([]string, [][]string) {
	headers := []string{"Localization ID", "Set ID", "Preview Type", "Dry Run"}
	rows := [][]string{{
		SanitizeTerminalText(result.VersionLocalizationID),
		SanitizeTerminalText(result.SetID),
		SanitizeTerminalText(result.PreviewType),
		fmt.Sprintf("%t", result.DryRun),
	}}
	return headers, rows
}

func appPreviewFanoutUploadResultTables(result *AppPreviewFanoutUploadResult, render func([]string, [][]string)) error {
	render([]string{"App ID", "Version", "Version ID", "Platform", "Preview Type", "Dry Run", "Localizations"}, [][]string{{
		SanitizeTerminalText(result.AppID),
		SanitizeTerminalText(result.Version),
		SanitizeTerminalText(result.VersionID),
		SanitizeTerminalText(result.Platform),
		SanitizeTerminalText(result.PreviewType),
		fmt.Sprintf("%t", result.DryRun),
		fmt.Sprintf("%d", len(result.Localizations)),
	}})
	var languages, files, failures [][]string
	for _, item := range result.Localizations {
		locale := SanitizeTerminalText(item.Locale)
		languages = append(languages, []string{
			locale,
			SanitizeTerminalText(item.VersionLocalizationID),
			SanitizeTerminalText(item.SetID),
			fmt.Sprintf("%d", item.Total),
			fmt.Sprintf("%d", item.Uploaded),
			fmt.Sprintf("%d", item.Skipped),
			fmt.Sprintf("%d", item.Failed),
			SanitizeTerminalText(item.Error),
		})
		for _, file := range item.Results {
			files = append(files, []string{locale, SanitizeTerminalText(file.FileName), SanitizeTerminalText(file.AssetID), SanitizeTerminalText(assetUploadItemState(file))})
		}
		for _, failure := range item.Failures {
			failures = append(failures, []string{locale, SanitizeTerminalText(failure.FileName), SanitizeTerminalText(failure.FilePath), SanitizeTerminalText(failure.Error)})
		}
	}
	render([]string{"Locale", "Localization ID", "Set ID", "Files", "Uploaded", "Skipped", "Failed", "Error"}, languages)
	if len(files) > 0 {
		render([]string{"Locale", "File Name", "Asset ID", "State"}, files)
	}
	if len(failures) > 0 {
		render([]string{"Locale", "File Name", "File Path", "Error"}, failures)
	}
	return nil
}

func customProductPageScreenshotUploadResultMainRows(result *CustomProductPageScreenshotUploadResult) ([]string, [][]string) {
	headers := []string{"Localization ID", "Set ID", "Display Type"}
	rows := [][]string{{
		SanitizeTerminalText(result.CustomProductPageLocalizationID),
		SanitizeTerminalText(result.SetID),
		SanitizeTerminalText(result.DisplayType),
	}}
	return headers, rows
}

func experimentTreatmentLocalizationScreenshotUploadResultMainRows(result *ExperimentTreatmentLocalizationScreenshotUploadResult) ([]string, [][]string) {
	headers := []string{"Localization ID", "Set ID", "Display Type"}
	rows := [][]string{{
		SanitizeTerminalText(result.ExperimentTreatmentLocalizationID),
		SanitizeTerminalText(result.SetID),
		SanitizeTerminalText(result.DisplayType),
	}}
	return headers, rows
}

func customProductPagePreviewUploadResultMainRows(result *CustomProductPagePreviewUploadResult) ([]string, [][]string) {
	headers := []string{"Localization ID", "Set ID", "Preview Type"}
	rows := [][]string{{
		SanitizeTerminalText(result.CustomProductPageLocalizationID),
		SanitizeTerminalText(result.SetID),
		SanitizeTerminalText(result.PreviewType),
	}}
	return headers, rows
}

func experimentTreatmentLocalizationPreviewUploadResultMainRows(result *ExperimentTreatmentLocalizationPreviewUploadResult) ([]string, [][]string) {
	headers := []string{"Localization ID", "Set ID", "Preview Type"}
	rows := [][]string{{
		SanitizeTerminalText(result.ExperimentTreatmentLocalizationID),
		SanitizeTerminalText(result.SetID),
		SanitizeTerminalText(result.PreviewType),
	}}
	return headers, rows
}

func assetUploadResultItemRows(results []AssetUploadResultItem) ([]string, [][]string) {
	headers := []string{"File Name", "Asset ID", "State"}
	rows := make([][]string, 0, len(results))
	for _, item := range results {
		rows = append(rows, []string{
			SanitizeTerminalText(item.FileName),
			SanitizeTerminalText(item.AssetID),
			SanitizeTerminalText(assetUploadItemState(item)),
		})
	}
	return headers, rows
}

func assetDeliveryStateValue(state *AssetDeliveryState) string {
	if state == nil {
		return ""
	}
	return state.State
}

// appPreviewDeliveryStateValue shows a failure of either state first, then the
// video state. Video errors without a state count as a failure.
func appPreviewDeliveryStateValue(attrs AppPreviewAttributes) string {
	asset, video := assetDeliveryStateValue(attrs.AssetDeliveryState), ""
	if delivery := attrs.VideoDeliveryState; delivery != nil {
		if delivery.State != nil {
			video = strings.TrimSpace(*delivery.State)
		}
		if video == "" && len(delivery.Errors) > 0 {
			video = "FAILED"
		}
	}
	if video == "" || strings.EqualFold(strings.TrimSpace(asset), "FAILED") {
		return asset
	}
	return video
}

func assetUploadItemState(item AssetUploadResultItem) string {
	if item.State == "" && item.Skipped {
		return "skipped"
	}
	return item.State
}

func summarizeAssetUploadStates(results []AssetUploadResultItem) string {
	if len(results) == 0 {
		return "n/a"
	}

	counts := make(map[string]int)
	states := make([]string, 0, len(results))
	for _, item := range results {
		state := SanitizeTerminalText(assetUploadItemState(item))
		if state == "" {
			state = "uploaded"
		}
		if _, ok := counts[state]; !ok {
			states = append(states, state)
		}
		counts[state]++
	}

	sort.Strings(states)

	parts := make([]string, 0, len(states))
	for _, state := range states {
		parts = append(parts, fmt.Sprintf("%s=%d", state, counts[state]))
	}
	return strings.Join(parts, ", ")
}

func assetUploadFailureItemRows(results []AssetUploadFailureItem) ([]string, [][]string) {
	headers := []string{"File Name", "File Path", "Error"}
	rows := make([][]string, 0, len(results))
	for _, item := range results {
		rows = append(rows, []string{
			SanitizeTerminalText(item.FileName),
			SanitizeTerminalText(item.FilePath),
			SanitizeTerminalText(item.Error),
		})
	}
	return headers, rows
}

func screenshotSizesRows(result *ScreenshotSizesResult) ([]string, [][]string) {
	headers := []string{"Display Type", "Family", "Dimensions"}
	rows := make([][]string, 0, len(result.Sizes))
	for _, item := range result.Sizes {
		rows = append(rows, []string{
			SanitizeTerminalText(item.DisplayType),
			SanitizeTerminalText(item.Family),
			formatScreenshotDimensions(item.Dimensions),
		})
	}
	return headers, rows
}

func assetDeleteResultRows(result *AssetDeleteResult) ([]string, [][]string) {
	headers := []string{"ID", "Deleted"}
	rows := [][]string{{SanitizeTerminalText(result.ID), fmt.Sprintf("%t", result.Deleted)}}
	return headers, rows
}

func screenshotDeleteResultRows(result *ScreenshotDeleteResult) ([]string, [][]string) {
	headers := []string{"ID", "Deleted", "Library Image"}
	libraryImage := ""
	if result.LibraryImage != nil {
		libraryImage = result.LibraryImage.State
	}
	rows := [][]string{{SanitizeTerminalText(result.ID), fmt.Sprintf("%t", result.Deleted), SanitizeTerminalText(libraryImage)}}
	return headers, rows
}

func screenshotsDeleteResultRows(result *ScreenshotsDeleteResult) ([]string, [][]string) {
	headers, _ := screenshotDeleteResultRows(&ScreenshotDeleteResult{})
	rows := make([][]string, 0, len(result.Results))
	for _, item := range result.Results {
		_, itemRows := screenshotDeleteResultRows(&item.ScreenshotDeleteResult)
		rows = append(rows, append(itemRows[0], SanitizeTerminalText(item.Error)))
	}
	return append(headers, "Error"), rows
}

// AppScreenshotRows renders table rows for a raw appScreenshots collection.
func AppScreenshotRows(payload []byte) ([]string, [][]string, error) {
	var resp AppScreenshotsResponse
	if err := json.Unmarshal(payload, &resp); err != nil {
		return nil, nil, fmt.Errorf("invalid appScreenshots response: %w", err)
	}
	headers, rows := appScreenshotsRows(&resp)
	return headers, rows, nil
}
