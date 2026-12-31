package asc

import "fmt"

// DeleteResult is the output of a delete command that reports the deleted
// resource's ID.
type DeleteResult struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// LocalizationDeleteResult is the receipt of asc localizations delete.
type LocalizationDeleteResult struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Locale    string `json:"locale,omitempty"`
	VersionID string `json:"versionId,omitempty"`
	AppInfoID string `json:"appInfoId,omitempty"`
	DryRun    bool   `json:"dryRun,omitempty"`
	Deleted   bool   `json:"deleted"`
}

func localizationDeleteResultRows(result *LocalizationDeleteResult) ([]string, [][]string) {
	headers := []string{"ID", "Type", "Locale", "Dry Run", "Deleted"}
	return headers, [][]string{{result.ID, result.Type, result.Locale, fmt.Sprintf("%t", result.DryRun), fmt.Sprintf("%t", result.Deleted)}}
}

func deleteResultRows(result *DeleteResult) ([]string, [][]string) {
	headers := []string{"ID", "Deleted"}
	rows := [][]string{{result.ID, fmt.Sprintf("%t", result.Deleted)}}
	return headers, rows
}
