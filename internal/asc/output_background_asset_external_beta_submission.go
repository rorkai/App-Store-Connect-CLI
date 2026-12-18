package asc

// BackgroundAssetExternalBetaSubmissionResult is the receipt for submitting
// the external beta release of a background asset version for TestFlight
// review. SubmissionID is set only when this run created a submission and
// App Store Connect returned it; Status is "submitted" or "unchanged" (the
// release was already submitted, in review, or ready for testing).
type BackgroundAssetExternalBetaSubmissionResult struct {
	VersionID             string `json:"versionId"`
	ExternalBetaReleaseID string `json:"externalBetaReleaseId"`
	SubmissionID          string `json:"submissionId,omitempty"`
	PreviousState         string `json:"previousState"`
	State                 string `json:"state"`
	Status                string `json:"status"`
}

func backgroundAssetExternalBetaSubmissionRows(result *BackgroundAssetExternalBetaSubmissionResult) ([]string, [][]string) {
	headers := []string{"Field", "Value"}
	if result == nil {
		return headers, nil
	}
	rows := [][]string{
		{"Version ID", result.VersionID},
		{"External Beta Release ID", result.ExternalBetaReleaseID},
	}
	if result.SubmissionID != "" {
		rows = append(rows, []string{"Submission ID", result.SubmissionID})
	}
	rows = append(rows,
		[]string{"Previous State", compactWhitespace(result.PreviousState)},
		[]string{"State", compactWhitespace(result.State)},
		[]string{"Status", result.Status},
	)
	return headers, rows
}
