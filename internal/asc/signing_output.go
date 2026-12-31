package asc

import (
	"encoding/json"
	"fmt"
	"strings"
)

// CertificateRevokeResult represents CLI output for certificate revocations.
type CertificateRevokeResult struct {
	ID      string `json:"id"`
	Revoked bool   `json:"revoked"`
}

// ProfileDownloadResult represents CLI output for profile downloads.
type ProfileDownloadResult struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	OutputPath string `json:"outputPath"`
}

// ProfilesDownloadAllResult represents CLI output for bulk profile downloads.
type ProfilesDownloadAllResult struct {
	OutputDir string                             `json:"outputDir"`
	Profiles  []ProfileDownloadAllItemResult     `json:"profiles"`
	Skipped   []ProfileDownloadSkippedItemResult `json:"skipped,omitempty"`
}

// ProfileDownloadAllItemResult describes one profile written by a bulk download.
type ProfileDownloadAllItemResult struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	UUID        string `json:"uuid"`
	ProfileType string `json:"profileType,omitempty"`
	OutputPath  string `json:"outputPath"`
}

func bundleIDsRows(resp *BundleIDsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Identifier", "Platform", "Seed ID"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, bundleIDRow(item))
	}
	return headers, rows
}

func bundleIDResponseRows(resp *BundleIDResponse) ([]string, [][]string) {
	item := resp.Data
	return []string{"ID", "Name", "Identifier", "Platform", "Seed ID"}, [][]string{bundleIDRow(Resource[BundleIDAttributes]{
		ID:         item.ID,
		Attributes: item.Attributes,
	})}
}

func bundleIDRow(item Resource[BundleIDAttributes]) []string {
	return []string{
		item.ID,
		compactWhitespace(item.Attributes.Name),
		item.Attributes.Identifier,
		string(item.Attributes.Platform),
		item.Attributes.SeedID,
	}
}

func bundleIDCapabilitiesRows(resp *BundleIDCapabilitiesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Capability", "Settings"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.CapabilityType,
			formatCapabilitySettings(item.Attributes.Settings),
		})
	}
	return headers, rows
}

func certificatesRows(resp *CertificatesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Type", "Expiration", "Serial"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(certificateDisplayName(item.Attributes)),
			item.Attributes.CertificateType,
			item.Attributes.ExpirationDate,
			item.Attributes.SerialNumber,
		})
	}
	return headers, rows
}

func certificateRevokeResultRows(result *CertificateRevokeResult) ([]string, [][]string) {
	headers := []string{"ID", "Revoked"}
	rows := [][]string{{result.ID, fmt.Sprintf("%t", result.Revoked)}}
	return headers, rows
}

func profilesRows(resp *ProfilesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Type", "State", "Expiration"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.Name),
			item.Attributes.ProfileType,
			string(item.Attributes.ProfileState),
			item.Attributes.ExpirationDate,
		})
	}
	return headers, rows
}

func profileDownloadResultRows(result *ProfileDownloadResult) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Output Path"}
	rows := [][]string{{
		result.ID,
		compactWhitespace(result.Name),
		result.OutputPath,
	}}
	return headers, rows
}

func profilesDownloadAllResultRows(result *ProfilesDownloadAllResult) ([]string, [][]string) {
	headers := []string{"ID", "Name", "UUID", "Profile Type", "Output Path"}
	if len(result.Skipped) > 0 {
		headers = append(headers, "Status", "Reason")
	}
	rows := make([][]string, 0, len(result.Profiles)+len(result.Skipped))
	for _, item := range result.Profiles {
		row := []string{item.ID, compactWhitespace(item.Name), item.UUID, item.ProfileType, item.OutputPath}
		if len(result.Skipped) > 0 {
			row = append(row, "downloaded", "")
		}
		rows = append(rows, row)
	}
	for _, item := range result.Skipped {
		rows = append(rows, []string{item.ID, "", "", "", "", "skipped", item.Reason})
	}
	return headers, rows
}

func joinSigningList(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return strings.Join(values, ", ")
}

func signingFetchResultRows(result *SigningFetchResult) ([]string, [][]string) {
	headers := []string{"Bundle ID", "Bundle ID Resource", "Profile Type", "Profile ID", "Profile File", "Certificate IDs", "Certificate Files", "Created"}
	rows := [][]string{{
		result.BundleID,
		result.BundleIDResource,
		result.ProfileType,
		result.ProfileID,
		result.ProfileFile,
		joinSigningList(result.CertificateIDs),
		joinSigningList(result.CertificateFiles),
		fmt.Sprintf("%t", result.Created),
	}}
	if stale := result.StaleProfiles; stale != nil {
		headers = append(headers, "Stale Dry Run", "Stale Planned", "Stale Deleted", "Stale Failed")
		failed := make([]string, 0, len(stale.Failed))
		for _, item := range stale.Failed {
			failed = append(failed, item.ID+": "+item.Error)
		}
		rows[0] = append(
			rows[0],
			fmt.Sprintf("%t", stale.DryRun),
			joinSigningList(signingStaleProfileIDs(stale.Planned)),
			joinSigningList(signingStaleProfileIDs(stale.Deleted)),
			joinSigningList(failed),
		)
	}
	if lifecycle := result.ProfileLifecycle; lifecycle != nil {
		headers = append(headers, "Dry Run", "Partial", "Device Refresh", "Replaced Profile", "Replaced Profile State", "Temporary Profile", "Devices Added", "Devices Removed")
		rows[0] = append(
			rows[0],
			fmt.Sprintf("%t", result.DryRun),
			fmt.Sprintf("%t", result.Partial),
			lifecycle.Action,
			lifecycle.ReplacedProfileID,
			lifecycle.ReplacedProfileState,
			lifecycle.TemporaryProfileID,
			joinSigningList(lifecycle.DevicesAdded),
			joinSigningList(lifecycle.DevicesRemoved),
		)
	}
	return headers, rows
}

func signingStaleProfileIDs(profiles []SigningStaleProfile) []string {
	ids := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		ids = append(ids, profile.ID)
	}
	return ids
}

func formatCapabilitySettings(settings []CapabilitySetting) string {
	if len(settings) == 0 {
		return ""
	}
	payload, err := json.Marshal(settings)
	if err != nil {
		return ""
	}
	return SanitizeTerminalText(string(payload))
}

func certificateDisplayName(attrs CertificateAttributes) string {
	if strings.TrimSpace(attrs.DisplayName) != "" {
		return attrs.DisplayName
	}
	return attrs.Name
}
