package xcode

import (
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

var (
	exportFailureLine  = &lazyregexp.Regexp{Expr: `(?m)(?:^|failed(?: \([^)]*\))?: )error: exportArchive:? (.+)$`}
	exportFailureHints = []struct {
		pattern *lazyregexp.Regexp
		hint    shared.JSONHint
	}{
		{
			&lazyregexp.Regexp{Expr: `^No profiles for '([A-Za-z0-9.-]+)' were found`},
			"`asc profiles local list` shows the profiles installed on this Mac. To download the profile of an app, run `asc signing fetch --bundle-id BUNDLE_ID --profile-type PROFILE_TYPE --output ./signing`, and install the file with `asc profiles local install --path FILE`.",
		},
		{
			&lazyregexp.Regexp{Expr: `^No ".+" profiles for team '.+' matching '.+' are installed`},
			"The export options name a profile that is not installed on this Mac. Find it with `asc profiles list --name PROFILE_NAME`, or by the uuid field of `asc profiles list --paginate`, and install it with `asc profiles local install --id PROFILE_ID`, or name an installed profile from `asc profiles local list` in the export options.",
		},
		{
			&lazyregexp.Regexp{Expr: `^".+" requires a provisioning profile`},
			"With manual signing, provisioningProfiles in the export options must map each bundle ID of the app and its extensions to a profile. `asc profiles local list` shows the profiles installed on this Mac.",
		},
		{
			&lazyregexp.Regexp{Expr: `^No signing certificate ".+" found|^Signing certificate ".+" is not valid for code signing|^Provisioning profile ".+" doesn't include any certificate for which`},
			"The certificate must be valid and be in a keychain of this Mac together with its private key. `asc certificates list` shows the certificates of the team. For an iOS App Store or ad hoc export with a .p12 file and its profile, `asc signing run` makes them available to one command; see `asc signing run --help`.",
		},
		{
			&lazyregexp.Regexp{Expr: `^Provisioning profile ".+" (?:belongs to team|has app ID|expired on)`},
			"`asc profiles local list` shows the bundle ID, team, and expiration date of the profiles installed on this Mac. To download the current profile of an app, run `asc signing fetch --bundle-id BUNDLE_ID --profile-type PROFILE_TYPE --output ./signing`, and install the file with `asc profiles local install --path FILE`.",
		},
		{
			&lazyregexp.Regexp{Expr: `^exportOptionsPlist error for key`},
			"Correct that key in the export options file, or let `asc xcode export-options generate --archive-path ARCHIVE_PATH` write a new file.",
		},
	}
)

// withExportFailureHint repeats the line in which xcodebuild -exportArchive
// names a signing or options problem, which its log otherwise buries, and adds
// the next command. Other failures are returned unchanged.
func withExportFailureHint(err error) error {
	for _, line := range exportFailureLine.FindAllStringSubmatch(err.Error(), -1) {
		cause := strings.TrimSpace(line[1])
		for _, known := range exportFailureHints {
			match := known.pattern.FindStringSubmatch(cause)
			if match == nil {
				continue
			}
			hint := string(known.hint)
			if len(match) > 1 && match[1] != "" {
				hint = strings.ReplaceAll(hint, "BUNDLE_ID", match[1])
			}
			return shared.WithRecoveryHints(err, strings.TrimSuffix(cause, ".")+". "+hint, known.hint)
		}
	}
	return err
}
