package asc

import "strings"

// Signing check states of a target.
const (
	SigningCheckOK                  = "ok"
	SigningCheckExpiring            = "expiring"
	SigningCheckExpired             = "expired"
	SigningCheckUntrusted           = "untrusted"
	SigningCheckInvalid             = "invalid"
	SigningCheckNotFound            = "not-found"
	SigningCheckCertificateMismatch = "certificate-mismatch"
	SigningCheckBundleIDMismatch    = "bundle-id-mismatch"
	SigningCheckCertificateMissing  = "certificate-missing"
	SigningCheckOtherTeam           = "other-team"
)

// What App Store Connect says about a signing check target.
const (
	SigningCheckAppleActive     = "active"
	SigningCheckAppleInactive   = "inactive"
	SigningCheckAppleInvalid    = "invalid"
	SigningCheckAppleNotFound   = "not-found"
	SigningCheckAppleNotChecked = "not-checked"
)

// SigningCheckResult reports whether stored signing files still work. OK is
// false when a target that is not Unused has any state but ok.
type SigningCheckResult struct {
	OK                  bool                 `json:"ok"`
	Offline             bool                 `json:"offline"`
	RepoURL             string               `json:"repoUrl,omitempty"`
	SourceFormat        string               `json:"sourceFormat,omitempty"`
	Storage             *SigningSyncStorage  `json:"storage,omitempty"`
	MinimumValidityDays int                  `json:"minimumValidityDays"`
	Targets             []SigningCheckTarget `json:"targets"`
	NotChecked          []SigningCheckGap    `json:"notChecked"`
}

// SigningCheckTarget is the verdict for one signing identity or provisioning
// profile. State is the first problem found, and Detail names every one.
type SigningCheckTarget struct {
	Kind              string `json:"kind"`
	Path              string `json:"path"`
	Name              string `json:"name"`
	TeamID            string `json:"teamId,omitempty"`
	BundleID          string `json:"bundleId,omitempty"`
	ProfileType       string `json:"profileType,omitempty"`
	ProfileUUID       string `json:"profileUuid,omitempty"`
	CertificateSHA256 string `json:"certificateSha256,omitempty"`
	// AppleID is the App Store Connect resource ID.
	AppleID        string `json:"appleId,omitempty"`
	ExpirationDate string `json:"expirationDate"`
	DaysRemaining  int    `json:"daysRemaining"`
	State          string `json:"state"`
	AppleState     string `json:"appleState"`
	// Unused marks a stored file that another stored file replaces.
	Unused      bool     `json:"unused,omitempty"`
	Detail      string   `json:"detail,omitempty"`
	FixCommands []string `json:"fixCommands,omitempty"`
}

// SigningCheckGap names something the check cannot tell. Path is empty when it
// applies to every target.
type SigningCheckGap struct {
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason"`
}

func signingCheckTables(result *SigningCheckResult, render func([]string, [][]string)) error {
	rows := make([][]string, 0, len(result.Targets))
	for _, target := range result.Targets {
		state := target.State
		if target.Unused {
			state += " (unused)"
		}
		rows = append(rows, []string{
			target.Kind, target.Path, target.BundleID, target.ProfileType, target.ExpirationDate,
			state, target.AppleState, target.Detail, strings.Join(target.FixCommands, "; "),
		})
	}
	render([]string{"Kind", "Path", "Bundle ID", "Type", "Expires", "State", "At Apple", "Detail", "Fix"}, rows)
	gaps := make([][]string, 0, len(result.NotChecked))
	for _, gap := range result.NotChecked {
		gaps = append(gaps, []string{gap.Path, gap.Reason})
	}
	render([]string{"Not Checked", "Reason"}, gaps)
	return nil
}
