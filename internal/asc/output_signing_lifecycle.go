package asc

// Signing sync profile lifecycle actions reported by push.
const (
	SigningSyncLifecycleUnchanged        = "unchanged"
	SigningSyncLifecycleRenewed          = "renewed"
	SigningSyncLifecycleDevicesRefreshed = "devices-refreshed"
	// SigningSyncLifecycleCertificateReplaced is reported when a profile was
	// replaced because it lacked the newest matching certificate.
	SigningSyncLifecycleCertificateReplaced = "certificate-replaced"
	// SigningFetchLifecycleCreated is reported by signing fetch when no
	// profile existed.
	SigningFetchLifecycleCreated = "created"
)

// Replaced profile states reported by push when a profile is recreated.
const (
	SigningSyncReplacedProfileDeleted = "deleted"
	SigningSyncReplacedProfileUnknown = "unknown"
)

// SigningSyncProfileLifecycle reports how signing sync push treated an
// existing profile when --renew-expired, --force-for-new-devices, or
// --force-for-new-certificate is set.
//
// Action is unchanged when the existing profile was reused, renewed when an
// expired profile was replaced, devices-refreshed when a profile was
// replaced because its devices differed from the requested device set, or
// certificate-replaced when it lacked the newest matching certificate.
// ReplacedProfileState is deleted after Apple confirmed the deletion of the
// replaced profile and unknown when the deletion request failed.
// TemporaryProfileID and TemporaryProfileName are set while a copy that push
// made for the replacement is, or may be, still in App Store Connect.
type SigningSyncProfileLifecycle struct {
	Action                 string   `json:"action"`
	ProfileID              string   `json:"profileId,omitempty"`
	ReplacedProfileID      string   `json:"replacedProfileId,omitempty"`
	ReplacedProfileName    string   `json:"replacedProfileName,omitempty"`
	ReplacedExpirationDate string   `json:"replacedExpirationDate,omitempty"`
	ReplacedProfileState   string   `json:"replacedProfileState,omitempty"`
	TemporaryProfileID     string   `json:"temporaryProfileId,omitempty"`
	TemporaryProfileName   string   `json:"temporaryProfileName,omitempty"`
	DevicesAdded           []string `json:"devicesAdded,omitempty"`
	DevicesRemoved         []string `json:"devicesRemoved,omitempty"`
}
