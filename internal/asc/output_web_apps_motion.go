package asc

import "fmt"

// WebAppMotionResult is the receipt for one verified App Motion Information
// answer on a visionOS App Store version. PreviousHasHighMotionLabel is null
// when the question had not been answered before.
type WebAppMotionResult struct {
	VersionID                  string `json:"versionId"`
	Platform                   string `json:"platform"`
	HasHighMotionLabel         bool   `json:"hasHighMotionLabel"`
	PreviousHasHighMotionLabel *bool  `json:"previousHasHighMotionLabel"`
	Changed                    bool   `json:"changed"`
	Status                     string `json:"status"`
}

// WebAppMotionLabelText renders a stored App Motion Information answer the
// way App Store Connect's version page reads it.
func WebAppMotionLabelText(hasHighMotionLabel *bool) string {
	switch {
	case hasHighMotionLabel == nil:
		return "Not set"
	case *hasHighMotionLabel:
		return "Yes"
	default:
		return "No"
	}
}

func webAppMotionResultRows(result *WebAppMotionResult) ([]string, [][]string) {
	headers := []string{"Field", "Value"}
	if result == nil {
		return headers, nil
	}
	current := result.HasHighMotionLabel
	rows := [][]string{
		{"Version ID", result.VersionID},
		{"Platform", result.Platform},
		{"High Motion", WebAppMotionLabelText(&current)},
		{"Previous High Motion", WebAppMotionLabelText(result.PreviousHasHighMotionLabel)},
		{"Changed", fmt.Sprintf("%t", result.Changed)},
		{"Status", result.Status},
	}
	return headers, rows
}
