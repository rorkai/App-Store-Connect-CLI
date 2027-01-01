package asc

import "fmt"

// AvailabilityNotConfiguredResult is what the availability views print with
// --allow-missing for an app or in-app purchase that has no availability yet.
type AvailabilityNotConfiguredResult struct {
	AppID      string `json:"appId,omitempty"`
	IAPID      string `json:"iapId,omitempty"`
	Configured bool   `json:"configured"`
}

func availabilityNotConfiguredRows(result *AvailabilityNotConfiguredResult) ([]string, [][]string) {
	header, id := "App ID", result.AppID
	if result.IAPID != "" {
		header, id = "In-App Purchase ID", result.IAPID
	}
	return []string{header, "Configured"}, [][]string{{SanitizeTerminalText(id), fmt.Sprintf("%t", result.Configured)}}
}
