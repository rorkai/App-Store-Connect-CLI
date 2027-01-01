// Package credentialenv identifies environment variables that carry asc
// credentials so child processes started by asc do not inherit them.
package credentialenv

import (
	"slices"
	"strings"
)

var exactKeys = map[string]struct{}{
	"ASC_KEY_ID":                {},
	"ASC_ISSUER_ID":             {},
	"ASC_WORKFLOW_KEY_ID":       {},
	"ASC_SIGNING_SYNC_PASSWORD": {},
	"ASC_ENCRYPTION_KEY":        {},
	"ASC_DEMO_ACCOUNT_PASSWORD": {},
	"CLOUDKIT_MANAGEMENT_TOKEN": {},
	"CLOUDKIT_USER_TOKEN":       {},
	"ASC_CLOUDKIT_KEY_ID":       {},
	// Incoming-webhook URLs carry their own secret token.
	"ASC_SLACK_WEBHOOK":   {},
	"ASC_DISCORD_WEBHOOK": {},
	"ASC_TEAMS_WEBHOOK":   {},
	"ASC_NOTIFY_WEBHOOK":  {},
}

var prefixes = []string{
	"ASC_PRIVATE_KEY",
	"ASC_CLOUDKIT_PRIVATE_KEY",
	"ASC_BEARER_TOKEN",
	"ASC_WEB_",
	"ASC_STOREKIT_",
	"ASC_ADS_",
	"ASC_S3_",
}

// IsSensitive reports whether name holds an asc credential. Matching ignores
// case so Windows spellings are caught too.
func IsSensitive(name string) bool {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if _, ok := exactKeys[upper]; ok {
		return true
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

var (
	secretSuffixes = []string{"_KEY", "_KEY_B64", "_TOKEN", "_PASSWORD", "_SECRET", "_PIN", "_SESSION", "_CSRF", "_WEBHOOK"}
	// Secrets that asc reads and that child processes may need as well.
	sharedSecrets = []string{"ASC_WEBHOOK_SECRET", "GITHUB_TOKEN", "GH_TOKEN", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"}
)

// IsSecret reports whether the value of a variable that asc reads is a secret
// itself, unlike a key ID, a file path, a command, or a setting.
func IsSecret(name string) bool {
	return slices.Contains(sharedSecrets, name) ||
		IsSensitive(name) && name != "ASC_WEB_DONT_STORE_PASSWORD" &&
			slices.ContainsFunc(secretSuffixes, func(suffix string) bool { return strings.HasSuffix(name, suffix) })
}
