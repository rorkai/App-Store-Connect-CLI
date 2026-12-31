package asc

// ExtractedScreenshot is one file written by `screenshots extract`.
type ExtractedScreenshot struct {
	Test          string   `json:"test"`
	Arguments     []string `json:"arguments,omitempty"`
	Device        string   `json:"device"`
	Configuration string   `json:"configuration"`
	Locale        string   `json:"locale,omitempty"`
	Path          string   `json:"path"`
}

// ScreenshotsExtractSkipped counts the attachments `screenshots extract` left
// in the result bundle, by reason.
type ScreenshotsExtractSkipped struct {
	Automatic       int `json:"automatic"`
	Failure         int `json:"failure"`
	NotPNGOrJPEG    int `json:"notPngOrJpeg"`
	NameNotMatched  int `json:"nameNotMatched"`
	EarlierAttempts int `json:"earlierAttempts"`
}

// ScreenshotsExtractResult is the receipt for `screenshots extract`.
type ScreenshotsExtractResult struct {
	XCResult    string                    `json:"xcresult"`
	OutputDir   string                    `json:"outputDir"`
	Screenshots []ExtractedScreenshot     `json:"screenshots"`
	Skipped     ScreenshotsExtractSkipped `json:"skipped"`
}

func screenshotsExtractResultRows(result *ScreenshotsExtractResult) ([]string, [][]string) {
	rows := make([][]string, 0, len(result.Screenshots))
	for _, shot := range result.Screenshots {
		rows = append(rows, []string{
			compactWhitespace(shot.Test),
			compactWhitespace(shot.Device),
			compactWhitespace(shot.Configuration),
			shot.Locale,
			compactWhitespace(shot.Path),
		})
	}
	return []string{"Test", "Device", "Configuration", "Locale", "Path"}, rows
}
