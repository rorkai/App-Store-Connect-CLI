package asc

import (
	"fmt"
	"strings"
)

// WebSignInKeyReceipt contains only non-secret key metadata and a local P8 path.
type WebSignInKeyReceipt struct {
	KeyID    string `json:"keyId"`
	Name     string `json:"name,omitempty"`
	BundleID string `json:"bundleId,omitempty"`
	// BundleIDs and Environment are the limits of a topic-specific APNs key.
	BundleIDs   []string `json:"bundleIds,omitempty"`
	Environment string   `json:"environment,omitempty"`
	P8Path      string   `json:"p8Path"`
}

func webSignInKeyReceiptRows(r *WebSignInKeyReceipt) ([]string, [][]string) {
	headers := []string{"Key ID", "Name", "Bundle ID", "P8 Path"}
	if r == nil {
		return headers, nil
	}
	if len(r.BundleIDs) > 0 {
		return []string{"Key ID", "Name", "Bundle IDs", "Environment", "P8 Path"}, [][]string{{r.KeyID, r.Name, strings.Join(r.BundleIDs, ", "), r.Environment, r.P8Path}}
	}
	if r.BundleID == "" {
		// Team-scoped APNs keys have no bundle; JSON omits bundleId, so the table drops it too.
		return []string{"Key ID", "Name", "P8 Path"}, [][]string{{r.KeyID, r.Name, r.P8Path}}
	}
	return headers, [][]string{{r.KeyID, r.Name, r.BundleID, r.P8Path}}
}

// WebDeveloperKeyRevokeResult confirms a Developer Portal key is no longer listed.
type WebDeveloperKeyRevokeResult struct {
	KeyID   string `json:"keyId"`
	Revoked bool   `json:"revoked"`
}

func webDeveloperKeyRevokeRows(r *WebDeveloperKeyRevokeResult) ([]string, [][]string) {
	headers := []string{"Key ID", "Revoked"}
	if r == nil {
		return headers, nil
	}
	return headers, [][]string{{r.KeyID, fmt.Sprintf("%t", r.Revoked)}}
}
