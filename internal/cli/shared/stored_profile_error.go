package shared

import (
	"fmt"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

// StoredProfileLoginError explains a login that stored its credentials in the
// keychain but could not make them the default. group is the auth command
// group, such as "ads auth", and profileFlag the flag that selects one of its
// profiles.
func StoredProfileLoginError(stored *auth.DefaultProfileSaveError, group, profileFlag JSONHint) error {
	err := fmt.Errorf("%s login: %w", group, stored)
	hint := "Do not log in again. Pass " + profileFlag + " PROFILE to use the stored profile, or make it the default with asc " + group + " switch --name PROFILE once the config file can be written."
	if stored.ConfigEntryKept {
		hint = "Make the config file writable and log in again. Until then, " + profileFlag + " PROFILE can still select the older entry in the config file."
	}
	return WithRecoveryTemplate(err, hint, "PROFILE", ShellQuoteFlagValueOr(stored.Name, "PROFILE"))
}
