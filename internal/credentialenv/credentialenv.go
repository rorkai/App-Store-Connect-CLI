// Package credentialenv identifies environment variables that carry asc
// credentials so child processes started by asc do not inherit them.
package credentialenv

import "strings"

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
