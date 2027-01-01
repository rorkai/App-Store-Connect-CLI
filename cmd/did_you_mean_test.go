package cmd

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRun_UnknownChildOffersSynonymSuggestions(t *testing.T) {
	resetReportFlags(t)

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name: "app-privacy points at web privacy pull",
			args: []string{"app-privacy"},
			wantStderr: "Error: unknown command `asc app-privacy`\n" +
				"Try:\n" +
				"  asc web privacy pull --app APP_ID\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "versions latest maps to the canonical list and view forms",
			args: []string{"versions", "latest"},
			wantStderr: "Error: unknown command `asc versions latest`\n" +
				"Try:\n" +
				"  asc versions list --app APP_ID --latest\n" +
				"  asc versions view --version-id VERSION_ID\n" +
				"For help:\n" +
				"  asc versions --help\n",
		},
		{
			name: "versions validate points at asc validate",
			args: []string{"versions", "validate"},
			wantStderr: "Error: unknown command `asc versions validate`\n" +
				"Try:\n" +
				"  asc validate --app APP_ID --version VERSION --platform IOS\n" +
				"  asc validate --app APP_ID --version-id VERSION_ID\n" +
				"For help:\n" +
				"  asc versions --help\n",
		},
		{
			name: "review details list points at review details-get",
			args: []string{"review", "details", "list"},
			wantStderr: "Error: unknown command `asc review details list`\n" +
				"Try:\n" +
				"  asc review details-get --app APP_ID\n" +
				"  asc review details-get --version-id VERSION_ID\n" +
				"For help:\n" +
				"  asc review details --help\n",
		},
		{
			name: "testflight review details points at testflight review view and builds info",
			args: []string{"testflight", "review", "details"},
			wantStderr: "Error: unknown command `asc testflight review details`\n" +
				"Try:\n" +
				"  asc testflight review view --app APP_ID\n" +
				"  asc builds info --build-id BUILD_ID --include betaAppReviewSubmission\n" +
				"For help:\n" +
				"  asc testflight review --help\n",
		},
		{
			name: "age-rating set no longer dumps the group usage",
			args: []string{"age-rating", "set"},
			wantStderr: "Error: unknown command `asc age-rating set`\n" +
				"Try:\n" +
				"  asc age-rating edit --app APP_ID --kids-age-band KIDS_AGE_BAND\n" +
				"  asc age-rating view --app APP_ID\n" +
				"For help:\n" +
				"  asc age-rating --help\n",
		},
		{
			name: "auth whoami",
			args: []string{"auth", "whoami"},
			wantStderr: "Error: unknown command `asc auth whoami`\n" +
				"Try:\n" +
				"  asc auth status\n" +
				"  asc auth doctor\n" +
				"For help:\n" +
				"  asc auth --help\n",
		},
		{
			name: "auth list points at the stored credential status",
			args: []string{"auth", "list"},
			wantStderr: "Error: unknown command `asc auth list`\n" +
				"Try:\n" +
				"  asc auth status\n" +
				"  asc auth switch --name PROFILE\n" +
				"For help:\n" +
				"  asc auth --help\n",
		},
		{
			name: "root whoami points at auth status",
			args: []string{"whoami"},
			wantStderr: "Error: unknown command `asc whoami`\n" +
				"Try:\n" +
				"  asc auth status\n" +
				"  asc auth doctor\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "camelCase resource name maps like its kebab spelling",
			args: []string{"inAppPurchases"},
			wantStderr: "Error: unknown command `asc inAppPurchases`\n" +
				"Try:\n" +
				"  asc iap list --app APP_ID\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "camelCase command path alias points at its command help",
			args: []string{"reviewSubmissions"},
			wantStderr: "Error: unknown command `asc reviewSubmissions`\n" +
				"Try:\n" +
				"  asc review submissions --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "singular resource name maps like its plural",
			args: []string{"territory"},
			wantStderr: "Error: unknown command `asc territory`\n" +
				"Try:\n" +
				"  asc pricing territories list\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "builds distribute points at publish testflight and builds add-groups",
			args: []string{"builds", "distribute"},
			wantStderr: "Error: unknown command `asc builds distribute`\n" +
				"Try:\n" +
				"  asc publish testflight --app APP_ID --ipa PATH --group GROUP_ID\n" +
				"  asc builds add-groups --build-id BUILD_ID --group GROUP_ID\n" +
				"For help:\n" +
				"  asc builds --help\n",
		},
		{
			name: "builds notes points at builds test-notes",
			args: []string{"builds", "notes"},
			wantStderr: "Error: unknown command `asc builds notes`\n" +
				"Try:\n" +
				"  asc builds test-notes list --build-id BUILD_ID\n" +
				"  asc builds test-notes view --build-id BUILD_ID --locale en-US\n" +
				"For help:\n" +
				"  asc builds --help\n",
		},
		{
			name: "builds delete points at builds expire",
			args: []string{"builds", "delete"},
			wantStderr: "Error: unknown command `asc builds delete`\n" +
				"Try:\n" +
				"  asc builds expire --build-id BUILD_ID --confirm\n" +
				"For help:\n" +
				"  asc builds --help\n",
		},
		{
			name: "users invites delete points at users invites revoke",
			args: []string{"users", "invites", "delete"},
			wantStderr: "Error: unknown command `asc users invites delete`\n" +
				"Try:\n" +
				"  asc users invites revoke --id INVITE_ID --confirm\n" +
				"For help:\n" +
				"  asc users invites --help\n",
		},
		{
			name: "agreements accept points at the web session command",
			args: []string{"agreements", "accept"},
			wantStderr: "Error: unknown command `asc agreements accept`\n" +
				"Try:\n" +
				"  asc web agreements accept --agreement-id AGREEMENT_ID --confirm\n" +
				"  asc web agreements status\n" +
				"For help:\n" +
				"  asc agreements --help\n",
		},
		{
			name: "metadata diff points at metadata plan",
			args: []string{"metadata", "diff"},
			wantStderr: "Error: unknown command `asc metadata diff`\n" +
				"Try:\n" +
				"  asc metadata plan --app APP_ID --version VERSION --dir ./metadata\n" +
				"For help:\n" +
				"  asc metadata --help\n",
		},
		{
			name: "iap pricing schedule points at iap pricing schedules",
			args: []string{"iap", "pricing", "schedule"},
			wantStderr: "Error: unknown command `asc iap pricing schedule`\n" +
				"Try:\n" +
				"  asc iap pricing schedules view --iap-id IAP_ID\n" +
				"  asc iap pricing schedules create --iap-id IAP_ID --base-territory TERRITORY --price PRICE\n" +
				"For help:\n" +
				"  asc iap pricing --help\n",
		},
		{
			name: "web apps availability edit points at pricing availability edit",
			args: []string{"web", "apps", "availability", "edit"},
			wantStderr: "Error: unknown command `asc web apps availability edit`\n" +
				"Try:\n" +
				"  asc pricing availability edit --app APP_ID --territory TERRITORY --available true\n" +
				"For help:\n" +
				"  asc web apps availability --help\n",
		},
		{
			name: "xcode-cloud scm git-references list points at repositories git-references",
			args: []string{"xcode-cloud", "scm", "git-references", "list"},
			wantStderr: "Error: unknown command `asc xcode-cloud scm git-references list`\n" +
				"Try:\n" +
				"  asc xcode-cloud scm repositories git-references --repo-id REPO_ID\n" +
				"For help:\n" +
				"  asc xcode-cloud scm git-references --help\n",
		},
		{
			name: "curated synonyms do not mix in a weaker fuzzy tier",
			args: []string{"apps", "search"},
			wantStderr: "Error: unknown command `asc apps search`\n" +
				"Try:\n" +
				"  asc apps list --name NAME\n" +
				"  asc apps list --bundle-id BUNDLE_ID\n" +
				"For help:\n" +
				"  asc apps --help\n",
		},
		{
			name: "a near match already covered by a synonym is not repeated",
			args: []string{"review", "submit-for-review"},
			wantStderr: "Error: unknown command `asc review submit-for-review`\n" +
				"Try:\n" +
				"  asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --confirm\n" +
				"For help:\n" +
				"  asc review --help\n",
		},
		{
			name: "synonym lookup ignores case and surrounding whitespace",
			args: []string{"versions", " Latest "},
			wantStderr: "Error: unknown command `asc versions  Latest `\n" +
				"Try:\n" +
				"  asc versions list --app APP_ID --latest\n" +
				"  asc versions view --version-id VERSION_ID\n" +
				"For help:\n" +
				"  asc versions --help\n",
		},
		{
			name: "substring matches recover a partially remembered name",
			args: []string{"versions", "phased"},
			wantStderr: "Error: unknown command `asc versions phased`\n" +
				"Try:\n" +
				"  asc versions phased-release --help\n" +
				"For help:\n" +
				"  asc versions --help\n",
		},
		{
			name: "API resource name points to the command that manages it",
			args: []string{"customer-review-responses"},
			wantStderr: "Error: unknown command `asc customer-review-responses`\n" +
				"Try:\n" +
				"  asc reviews respond --help\n" +
				"  asc reviews response --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "camelCase singular API resource name points to its command",
			args: []string{"subscriptionPrice"},
			wantStderr: "Error: unknown command `asc subscriptionPrice`\n" +
				"Try:\n" +
				"  asc subscriptions pricing prices --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "camelCase token whose curated key is one word",
			args: []string{"builds", "TestFlight"},
			wantStderr: "Error: unknown command `asc builds TestFlight`\n" +
				"Try:\n" +
				"  asc publish testflight --app APP_ID --ipa PATH --group GROUP_ID\n" +
				"  asc builds add-groups --build-id BUILD_ID --group GROUP_ID\n" +
				"For help:\n" +
				"  asc builds --help\n",
		},
		{
			name: "camelCase whoami",
			args: []string{"whoAmI"},
			wantStderr: "Error: unknown command `asc whoAmI`\n" +
				"Try:\n" +
				"  asc auth status\n" +
				"  asc auth doctor\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "whole command as one argument",
			args: []string{"apps list"},
			wantStderr: "Error: asc got `asc apps list` as one argument, not as separate words\n" +
				oneArgumentAdvice + "\n" +
				"For help:\n" +
				"  asc apps list --help\n",
		},
		{
			name: "words and flags as one argument inside a group",
			args: []string{"builds", "list --app 123456789", "--limit", "5"},
			wantStderr: "Error: asc got `asc builds list` as one argument, not as separate words\n" +
				oneArgumentAdvice + "\n" +
				"For help:\n" +
				"  asc builds list --help\n",
		},
		{
			name: "fuzzy typo points to runnable command help",
			args: []string{"builds", "lsit"},
			wantStderr: "Error: unknown command `asc builds lsit`\n" +
				"Try:\n" +
				"  asc builds list --help\n" +
				"For help:\n" +
				"  asc builds --help\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
		})
	}
}

// Agents most often guess command paths that predate the versions model or
// mirror a sibling group's spelling (`asc iap review-screenshots` against
// `asc subscriptions review screenshots`). Nearest-name matching cannot bridge
// those, and at the root it named an unrelated command (`asc app-info` offered
// `asc ipa-info`), so each observed guess maps to the current commands.
func TestRun_UnknownChildMapsLegacyAndAsymmetricPaths(t *testing.T) {
	resetReportFlags(t)

	tests := []struct {
		args  []string
		group string
		note  string
		want  []string
	}{
		{
			args:  []string{"review", "items", "get"},
			group: "asc review items",
			want:  []string{"asc review items list --submission SUBMISSION_ID"},
		},
		{
			args:  []string{"subscriptions", "pricing", "availability", "territories"},
			group: "asc subscriptions pricing availability",
			want:  []string{"asc subscriptions pricing availability available-territories --subscription-id SUBSCRIPTION_ID"},
		},
		{
			args:  []string{"screenshots", "sync"},
			group: "asc screenshots",
			want: []string{
				"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --dry-run",
				"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --confirm",
			},
		},
		{
			args:  []string{"metadata", "import"},
			group: "asc metadata",
			want:  []string{"asc metadata plan --app APP_ID --version VERSION --dir ./metadata", "asc metadata push --app APP_ID --version VERSION --dir ./metadata --confirm"},
		},
		{
			args:  []string{"bundle-ids", "capabilities", "view"},
			group: "asc bundle-ids capabilities",
			want:  []string{"asc bundle-ids capabilities list --bundle BUNDLE_RESOURCE_ID"},
		},
		{
			args:  []string{"bundle-ids", "profiles", "view"},
			group: "asc bundle-ids profiles",
			want:  []string{"asc bundle-ids profiles list --id BUNDLE_ID", "asc profiles view --id PROFILE_ID"},
		},
		{
			args:  []string{"builds", "release-notes"},
			group: "asc builds",
			want:  []string{"asc build-localizations list --build-id BUILD_ID", "asc builds test-notes list --build-id BUILD_ID"},
		},
		{
			args:  []string{"builds", "whats-new"},
			group: "asc builds",
			want:  []string{"asc build-localizations list --build-id BUILD_ID", "asc builds test-notes list --build-id BUILD_ID"},
		},
		{
			args:  []string{"app-availability"},
			group: "asc",
			want: []string{
				"asc pricing availability view --app APP_ID",
				"asc pricing availability territory-availabilities --app APP_ID",
			},
		},
		{
			args:  []string{"privacy"},
			group: "asc",
			want:  []string{"asc web privacy pull --app APP_ID"},
		},
		{
			args:  []string{"crashes"},
			group: "asc",
			want:  []string{"asc testflight crashes list --app APP_ID --output json", "asc testflight crashes log --submission-id SUBMISSION_ID"},
		},
		{
			args:  []string{"assets"},
			group: "asc",
			want: []string{
				"asc screenshots list --app APP_ID --version VERSION",
				"asc video-previews list --app APP_ID --version VERSION",
			},
		},
		{
			args:  []string{"phased-release"},
			group: "asc",
			want:  []string{"asc versions phased-release view --version-id VERSION_ID"},
		},
		{
			args:  []string{"subscriptions", "submit"},
			group: "asc subscriptions",
			want: []string{
				"asc review submissions-create --app APP_ID --platform IOS",
				"asc review items add --submission SUBMISSION_ID --item-type subscriptionVersions --item-id SUBSCRIPTION_VERSION_ID",
				"asc review submissions-submit --id SUBMISSION_ID --confirm",
			},
		},
		{
			args:  []string{"testflight", "feedback", "crashes"},
			group: "asc testflight feedback",
			want:  []string{"asc testflight crashes list --app APP_ID"},
		},
		{
			args:  []string{"builds", "uploads", "create"},
			group: "asc builds uploads",
			want:  []string{"asc builds upload --app APP_ID --ipa IPA_PATH"},
		},
		{
			args:  []string{"app-store-review-details", "update"},
			group: "asc",
			want:  []string{"asc review details-get --app APP_ID"},
		},
		{
			args:  []string{"offers"},
			group: "asc",
			want: []string{
				"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions offers promotional list --subscription-id SUBSCRIPTION_ID",
				"asc iap offer-codes list --iap-id IAP_ID",
			},
		},
		{
			args:  []string{"web", "sandbox", "list"},
			group: "asc web sandbox",
			want:  []string{"asc sandbox list"},
		},
		{
			args:  []string{"app-info-localizations"},
			group: "asc",
			want: []string{
				"asc localizations list --app APP_ID --type app-info",
				"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
			},
		},
		{
			args:  []string{"app-store-version-localizations"},
			group: "asc",
			want: []string{
				"asc localizations list --version VERSION_ID",
				"asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION",
				"asc localizations screenshot-sets list --localization-id LOCALIZATION_ID",
			},
		},
		{
			args:  []string{"subscription-groups"},
			group: "asc",
			want:  []string{"asc subscriptions groups list --app APP_ID"},
		},
		{
			args:  []string{"beta-groups"},
			group: "asc",
			want:  []string{"asc testflight groups list --app APP_ID"},
		},
		{
			args:  []string{"beta"},
			group: "asc",
			want:  []string{"asc testflight groups list --app APP_ID", "asc testflight testers list --app APP_ID", "asc testflight review submissions list --app APP_ID"},
		},
		{
			args:  []string{"feedback", "--help"},
			group: "asc",
			want:  []string{"asc testflight feedback list --app APP_ID"},
		},
		{
			args:  []string{"versions", "build"},
			group: "asc versions",
			want: []string{
				"asc versions view --version-id VERSION_ID --include-build",
				"asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID",
			},
		},
		{
			args:  []string{"subscriptions", "images"},
			group: "asc subscriptions",
			want: []string{
				"asc subscriptions versions list --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions versions images list --version-id VERSION_ID",
				"asc subscriptions versions images upload --version-id VERSION_ID --file FILE_PATH",
			},
		},
		{
			args:  []string{"iap", "images"},
			group: "asc iap",
			want: []string{
				"asc iap versions list --iap-id IAP_ID",
				"asc iap versions images list --version-id VERSION_ID",
				"asc iap versions images create --version-id VERSION_ID --file FILE_PATH",
			},
		},
		{
			args:  []string{"versions", "get-build"},
			group: "asc versions",
			want: []string{
				"asc versions view --version-id VERSION_ID --include-build",
				"asc builds info --build-id BUILD_ID",
			},
		},
		{
			args:  []string{"pricing", "view"},
			group: "asc pricing",
			want:  []string{"asc pricing current --app APP_ID", "asc pricing availability view --app APP_ID"},
		},
		{
			args:  []string{"pricing", "set"},
			group: "asc pricing",
			want: []string{
				"asc pricing current --app APP_ID",
				"asc pricing schedule edit --app APP_ID --price-point PRICE_POINT_ID --start-date YYYY-MM-DD --confirm",
				"asc pricing schedule create --app APP_ID --free --base-territory TERRITORY",
			},
		},
		{
			args:  []string{"pricing", "create"},
			group: "asc pricing",
			want: []string{
				"asc pricing current --app APP_ID",
				"asc pricing schedule create --app APP_ID --price-point PRICE_POINT_ID --base-territory TERRITORY",
			},
		},
		{
			args:  []string{"apps", "localizations"},
			group: "asc apps",
			want:  []string{"asc localizations list --app APP_ID --type app-info"},
		},
		{
			args:  []string{"apps", "age-rating"},
			group: "asc apps",
			want:  []string{"asc age-rating view --app APP_ID"},
		},
		{
			args:  []string{"versions", "details"},
			group: "asc versions",
			want:  []string{"asc versions view --version-id VERSION_ID"},
		},
		{
			args:  []string{"localizations", "version"},
			group: "asc localizations",
			want:  []string{"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION"},
		},
		{
			args:  []string{"localizations", "screenshots"},
			group: "asc localizations",
			want:  []string{"asc localizations screenshot-sets list --localization-id LOCALIZATION_ID", "asc screenshots list --version-localization VERSION_LOCALIZATION_ID"},
		},
		{
			args:  []string{"localizations", "remove"},
			group: "asc localizations",
			want:  []string{"asc localizations list --version VERSION_ID", "asc localizations delete --version VERSION_ID --locale LOCALE --dry-run"},
		},
		{
			args:  []string{"testflight", "submit"},
			group: "asc testflight",
			want:  []string{"asc testflight review submit --build-id BUILD_ID --confirm"},
		},
		{
			args:  []string{"pricing", "edit"},
			group: "asc pricing",
			want:  []string{"asc pricing schedule edit --app APP_ID --price-point PRICE_POINT_ID --start-date YYYY-MM-DD --confirm"},
		},
		{
			args:  []string{"apps", "privacy"},
			group: "asc apps",
			want:  []string{"asc web privacy pull --app APP_ID"},
		},
		{
			args:  []string{"apps", "review-detail"},
			group: "asc apps",
			want:  []string{"asc review details-get --app APP_ID"},
		},
		{
			args:  []string{"review", "details-show"},
			group: "asc review",
			want:  []string{"asc review details-get --app APP_ID"},
		},
		{
			args:  []string{"review", "submissions", "items"},
			group: "asc review submissions",
			want:  []string{"asc review items list --submission SUBMISSION_ID"},
		},
		{
			args:  []string{"versions", "relationships"},
			group: "asc versions",
			want:  []string{"asc versions links --version-id VERSION_ID --type RELATIONSHIP"},
		},
		{
			args:  []string{"builds", "beta-build-localizations"},
			group: "asc builds",
			want:  []string{"asc builds test-notes list --build-id BUILD_ID"},
		},
		{
			args:  []string{"asset-library", "upload", "--file", "header.png"},
			group: "asc asset-library",
			want:  []string{"asc asset-library images upload --app APP_ID --file FILE_PATH", "asc asset-library videos upload --app APP_ID --file FILE_PATH"},
		},
		{
			args:  []string{"asset-library", "list", "--app", "APP_ID"},
			group: "asc asset-library",
			want:  []string{"asc asset-library images list --app APP_ID", "asc asset-library videos list --app APP_ID"},
		},
		{
			args:  []string{"iap", "prices"},
			group: "asc iap",
			want:  []string{"asc iap pricing summary --app APP_ID"},
		},
		{
			args:  []string{"iap", "price-points", "list"},
			group: "asc iap",
			want:  []string{"asc iap pricing price-points list --iap-id IAP_ID"},
		},
		{
			args:  []string{"pre-release-versions", "list"},
			group: "asc",
			want:  []string{"asc testflight pre-release list --app APP_ID", "asc builds list --app APP_ID"},
		},
		{
			args:  []string{"beta-reviews"},
			group: "asc",
			want:  []string{"asc testflight review view --app APP_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
		},
		{
			args:  []string{"agreements", "list"},
			group: "asc agreements",
			want: []string{
				"asc web business agreements list --output json",
				"asc web agreements status",
				"asc agreements territories list --id EULA_ID",
			},
		},
		{
			args:  []string{"apps", "metadata"},
			group: "asc apps",
			want:  []string{"asc metadata pull --app APP_ID --version VERSION --dir ./metadata", "asc apps info view --app APP_ID"},
		},
		{
			args:  []string{"builds", "beta-details"},
			group: "asc builds",
			want:  []string{"asc builds info --build-id BUILD_ID --include buildBetaDetail", "asc testflight review view --app APP_ID"},
		},
		{
			args:  []string{"builds", "test-notes", "set"},
			group: "asc builds test-notes",
			want: []string{
				"asc builds test-notes update --build-id BUILD_ID --locale LOCALE --whats-new TEXT",
				"asc builds test-notes create --build-id BUILD_ID --locale LOCALE --whats-new TEXT",
			},
		},
		{
			args:  []string{"review", "attachments"},
			group: "asc review",
			want:  []string{"asc review attachments-list --review-detail DETAIL_ID", "asc review attachments-get --id ATTACHMENT_ID", "asc review attachments-upload --review-detail DETAIL_ID --file FILE_PATH"},
		},
		{
			args:  []string{"web", "business", "status"},
			group: "asc web business",
			want: []string{
				"asc web business agreements list --output json",
				"asc web business dsa status --output json",
			},
		},
		{
			args:  []string{"review-details", "plan"},
			group: "asc",
			want: []string{
				"asc review details-get --app APP_ID",
			},
		},
		{
			args:  []string{"me"},
			group: "asc",
			want: []string{
				"asc auth status",
				"asc auth doctor",
			},
		},
		{
			args:  []string{"api-keys"},
			group: "asc",
			want: []string{
				"asc web api-keys list",
				"asc auth status",
			},
		},
		{
			args:  []string{"download"},
			group: "asc",
			want: []string{
				"asc search --output json download",
			},
		},
		{
			args:  []string{"group"},
			group: "asc",
			want: []string{
				"asc testflight groups list --app APP_ID",
				"asc subscriptions groups list --app APP_ID",
			},
		},
		{
			args:  []string{"builds", "release"},
			group: "asc builds",
			want: []string{
				"asc builds add-groups --build-id BUILD_ID --group GROUP_ID --dry-run",
				"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --dry-run",
			},
		},
		{
			args:  []string{"iap", "delete-localization"},
			group: "asc iap",
			want: []string{
				"asc iap versions list --iap-id IAP_ID",
				"asc iap versions localizations list --version-id VERSION_ID",
				"asc iap versions localizations delete --localization-id LOCALIZATION_ID --confirm",
			},
		},
		{
			args:  []string{"iap", "publish"},
			group: "asc iap",
			want: []string{
				"asc review submissions-create --app APP_ID --platform IOS",
				"asc iap versions submit --version-id IAP_VERSION_ID --submission SUBMISSION_ID --confirm",
				"asc review submissions-submit --id SUBMISSION_ID --confirm",
			},
		},
		{
			args:  []string{"review", "reply"},
			group: "asc review",
			want: []string{
				"asc web review threads --app APP_ID",
				"asc web review reply --app APP_ID --thread-id THREAD_ID --message MESSAGE --confirm",
				"asc reviews list --app APP_ID --only-unresponded",
			},
		},
		{
			args:  []string{"iaps", "list"},
			group: "asc",
			want:  []string{"asc iap list --app APP_ID"},
		},
		{
			args:  []string{"screenshots", "check"},
			group: "asc screenshots",
			want: []string{
				"asc screenshots list --app APP_ID --version VERSION",
				"asc screenshots validate --path PATH --device-type IPHONE_65",
			},
		},
		{
			args:  []string{"builds", "get-encryption-declaration"},
			group: "asc builds",
			want:  []string{"asc encryption declarations list --app APP_ID --build-id BUILD_ID"},
		},
		{
			args:  []string{"pricing", "schedule", "list"},
			group: "asc pricing schedule",
			want:  []string{"asc pricing schedule view --app APP_ID", "asc pricing current --app APP_ID"},
		},
		{
			args:  []string{"web", "push-keys", "list"},
			group: "asc web push-keys",
			want:  []string{"asc web sign-in-keys list --output json"},
		},
		{
			args:  []string{"iap", "pricing", "availability", "territories"},
			group: "asc iap pricing availability",
			want: []string{
				"asc iap pricing availability view --iap-id IAP_ID",
				"asc iap pricing availabilities available-territories --iap-id IAP_ID --paginate",
			},
		},
		{
			args:  []string{"pricing", "availability", "list"},
			group: "asc pricing availability",
			want: []string{
				"asc pricing availability view --app APP_ID",
				"asc pricing availability territory-availabilities --app APP_ID",
			},
		},
		{
			args:  []string{"subscriptions", "pricing", "availability", "list"},
			group: "asc subscriptions pricing availability",
			want: []string{
				"asc subscriptions pricing availability view --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions pricing availability available-territories --subscription-id SUBSCRIPTION_ID",
			},
		},
		{
			args:  []string{"subscriptions", "offers", "list"},
			group: "asc subscriptions offers",
			want: []string{
				"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions offers promotional list --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions offers offer-codes list --subscription-id SUBSCRIPTION_ID",
			},
		},
		{
			args:  []string{"subscriptions", "offers", "get"},
			group: "asc subscriptions offers",
			want: []string{
				"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions offers promotional list --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions offers offer-codes list --subscription-id SUBSCRIPTION_ID",
			},
		},
		{
			args:  []string{"app-setup", "info", "get"},
			group: "asc app-setup info",
			want:  []string{"asc apps info view --app APP_ID --include app,appInfoLocalizations"},
		},
		{
			args:  []string{"app-setup", "pricing", "get"},
			group: "asc app-setup pricing",
			want:  []string{"asc pricing current --app APP_ID"},
		},
		{
			args:  []string{"app-setup", "categories", "get"},
			group: "asc app-setup categories",
			want:  []string{"asc apps info relationships view --app APP_ID"},
		},
		{
			args:  []string{"apps", "info", "availability"},
			group: "asc apps info",
			want:  []string{"asc pricing availability view --app APP_ID"},
		},
		{
			args:  []string{"iap", "pricing", "view"},
			group: "asc iap pricing",
			want: []string{
				"asc iap pricing summary --iap-id IAP_ID",
				"asc iap pricing schedules view --iap-id IAP_ID",
				"asc iap pricing price-points list --iap-id IAP_ID",
			},
		},
		{
			args:  []string{"subscriptions", "pricing", "view"},
			group: "asc subscriptions pricing",
			want: []string{
				"asc subscriptions pricing summary --app APP_ID",
				"asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID",
				"asc subscriptions pricing availability view --subscription-id SUBSCRIPTION_ID",
			},
		},
		{
			args:  []string{"web", "account"},
			group: "asc web",
			want: []string{
				"asc web auth status",
				"asc web auth login --apple-id EMAIL",
			},
		},
		{
			args:  []string{"screenshots", "create"},
			group: "asc screenshots",
			want:  []string{"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type IPHONE_65"},
		},
		{
			args:  []string{"subscriptions", "versions", "images", "create"},
			group: "asc subscriptions versions images",
			want:  []string{"asc subscriptions versions images upload --version-id VERSION_ID --file FILE_PATH"},
		},
		{
			args:  []string{"age-rating", "list"},
			group: "asc age-rating",
			want:  []string{"asc age-rating view --app APP_ID", "asc age-rating view --app-info-id APP_INFO_ID"},
		},
		{
			args:  []string{"profiles", "local", "remove"},
			group: "asc profiles local",
			want:  []string{"asc profiles local list", "asc profiles local clean --expired --dry-run"},
		},
		{
			args:  []string{"testflight", "groups", "update"},
			group: "asc testflight groups",
			want:  []string{"asc testflight groups edit --id GROUP_ID --name NAME", "asc testflight groups edit --id GROUP_ID --feedback-enabled"},
		},
		{
			args:  []string{"apps", "info", "localizations"},
			group: "asc apps info",
			want: []string{
				"asc localizations list --app APP_ID --type app-info",
				"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
			},
		},
		{
			args:  []string{"certificates", "download"},
			group: "asc certificates",
			want:  []string{"asc certificates view --id CERT_ID", "asc signing fetch --bundle-id BUNDLE_ID --profile-type IOS_APP_STORE --output ./signing"},
		},
		{
			args:  []string{"encryption", "list"},
			group: "asc encryption",
			want:  []string{"asc encryption declarations list --app APP_ID"},
		},
		{
			args:  []string{"pricing", "price-points", "list"},
			group: "asc pricing price-points",
			want:  []string{"asc pricing price-points --app APP_ID"},
		},
		{
			args:  []string{"product-pages", "list"},
			group: "asc product-pages",
			want:  []string{"asc product-pages custom-pages list --app APP_ID", "asc product-pages experiments list --version-id VERSION_ID"},
		},
		{
			args:  []string{"testflight", "review", "list"},
			group: "asc testflight review",
			want:  []string{"asc testflight review view --app APP_ID", "asc testflight review submissions list --build-id BUILD_ID"},
		},
		{
			args:  []string{"xcode-cloud", "build-runs", "actions"},
			group: "asc xcode-cloud build-runs",
			want:  []string{"asc xcode-cloud actions --run-id BUILD_RUN_ID"},
		},
		{
			args:  []string{"sandbox", "testers"},
			group: "asc sandbox",
			want: []string{
				"asc sandbox list",
				"asc sandbox view --id SANDBOX_TESTER_ID",
				"asc web sandbox create --first-name FIRST_NAME --last-name LAST_NAME --email EMAIL --password PASSWORD --territory USA",
			},
		},
		{
			args:  []string{"app-events", "localizations", "screenshots", "create"},
			group: "asc app-events localizations screenshots",
			want:  []string{"asc app-events screenshots create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		},
		{
			args:  []string{"app-events", "localizations", "video-clips", "create"},
			group: "asc app-events localizations video-clips",
			want:  []string{"asc app-events video-clips create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		},
		{
			args:  []string{"app-events", "localizations", "video-clips", "set-poster-frame"},
			group: "asc app-events localizations video-clips",
			want:  []string{"asc app-events video-clips set-poster-frame --clip-id CLIP_ID --time-code 00:00:05:00"},
		},
		{
			args:  []string{"signing", "profiles"},
			group: "asc signing",
			want:  []string{"asc profiles list", "asc signing fetch --bundle-id BUNDLE_ID --profile-type IOS_APP_STORE --output ./signing"},
		},
		{
			args:  []string{"web", "apps", "list"},
			group: "asc web apps",
			want:  []string{"asc apps list", "asc web removed-apps list --paginate"},
		},
		{
			args:  []string{"web", "business", "agreements", "status"},
			group: "asc web business agreements",
			want:  []string{"asc web business agreements list --output json", "asc web agreements status"},
		},
		{
			args:  []string{"versions", "release-notes"},
			group: "asc versions",
			want:  []string{"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --whats-new TEXT"},
		},
		{
			args:  []string{"apps", "testers"},
			group: "asc apps",
			want:  []string{"asc testflight testers list --app APP_ID"},
		},
		{
			args:  []string{"testflight", "testers", "remove-from-group"},
			group: "asc testflight testers",
			want:  []string{"asc testflight testers remove-groups --id TESTER_ID --group GROUP_ID --confirm"},
		},
		{
			args:  []string{"versions", "cancel"},
			group: "asc versions",
			want:  []string{"asc review status --app APP_ID --version-id VERSION_ID", "asc submit cancel --app APP_ID --version-id VERSION_ID --confirm"},
		},
		{
			args:  []string{"config"},
			group: "asc",
			want:  []string{"asc auth status", "asc auth login --name NAME --key-id KEY_ID --issuer-id ISSUER_ID --private-key KEY_PATH", "asc auth init"},
		},
		{
			args:  []string{"app-privacy-declarations"},
			group: "asc",
			want: []string{
				"asc web privacy pull --app APP_ID",
			},
		},
		{
			args:  []string{"compliance"},
			group: "asc",
			want: []string{
				"asc web apps compliance list --app APP_ID",
				"asc encryption declarations list --app APP_ID",
				"asc age-rating view --app APP_ID",
			},
		},
		{
			args:  []string{"keys"},
			group: "asc",
			want: []string{
				"asc web api-keys list",
				"asc auth status",
			},
		},
		{
			args:  []string{"trader"},
			group: "asc",
			want: []string{
				"asc web business dsa status --output json",
			},
		},
		{
			args:  []string{"review", "attachments-create"},
			group: "asc review",
			want: []string{
				"asc review details-get --app APP_ID",
				"asc review attachments-upload --review-detail DETAIL_ID --file FILE_PATH",
			},
		},
		{
			args:  []string{"review", "submissions-view"},
			group: "asc review",
			want: []string{
				"asc review submissions-get --id SUBMISSION_ID",
			},
		},
		{
			args:  []string{"reviews", "details-for-version"},
			group: "asc reviews",
			want: []string{
				"asc review details-for-version --help",
			},
		},
		{
			args:  []string{"review", "digest"},
			group: "asc review",
			want: []string{
				"asc reviews digest --help",
			},
		},
		{
			args:  []string{"subscriptions", "remove-from-sale"},
			group: "asc subscriptions",
			want: []string{
				"asc subscriptions pricing plan-availability show --subscription-id SUBSCRIPTION_ID",
				"asc web subscriptions availability remove-from-sale --subscription-id SUBSCRIPTION_ID --confirm",
			},
		},
		{
			args:  []string{"versions", "assign-build"},
			group: "asc versions",
			want: []string{
				"asc versions view --version-id VERSION_ID --include-build",
				"asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID",
			},
		},
		{
			args:  []string{"web", "privacy", "push"},
			group: "asc web privacy",
			want: []string{
				"asc web privacy plan --app APP_ID --file FILE_PATH",
				"asc web privacy apply --app APP_ID --file FILE_PATH",
				"asc web privacy publish --app APP_ID --confirm",
			},
		},
		{
			args:  []string{"versions", "territories"},
			group: "asc versions",
			want: []string{
				"asc pricing availability view --app APP_ID",
				"asc pricing availability territory-availabilities --app APP_ID",
			},
		},
		{
			args:  []string{"versions", "cancel-release"},
			group: "asc versions",
			note:  "asc cannot cancel the release of an approved version; you may be able to choose Cancel This Release on the version's page in App Store Connect.\n",
			want:  []string{"asc versions view --version-id VERSION_ID"},
		},
		{
			args:  []string{"bank-account"},
			group: "asc",
			note:  "asc cannot read bank accounts or tax forms; they are in App Store Connect under Business.\n",
			want:  []string{"asc web business agreements list --output json"},
		},
		{
			args:  []string{"testflight", "review", "submissions", "cancel"},
			group: "asc testflight review submissions",
			note:  "The App Store Connect API cannot withdraw a beta app review submission; wait for that review to finish.\n",
			want:  []string{"asc testflight review submissions list --build-id BUILD_ID"},
		},
	}

	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			guess := test.args[len(strings.Fields(test.group))-1]
			want := "Error: unknown command `" + test.group + " " + guess + "`\n" + test.note + "Try:\n"
			for _, suggestion := range test.want {
				want += "  " + suggestion + "\n"
			}
			want += "For help:\n  " + test.group + " --help\n"
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestUnknownChildSynonymsCoverTheTelemetryGroups(t *testing.T) {
	wantGroups := []string{
		"asc",
		"asc ads",
		"asc ads ad-accounts",
		"asc ads auth",
		"asc age-rating",
		"asc agreements",
		"asc analytics",
		"asc analytics instances",
		"asc analytics reports",
		"asc analytics requests",
		"asc app-events localizations screenshots",
		"asc app-events localizations video-clips",
		"asc app-events screenshots",
		"asc app-events video-clips",
		"asc app-setup categories",
		"asc app-setup info",
		"asc app-setup pricing",
		"asc apps",
		"asc apps info",
		"asc apps info relationships",
		"asc asset-library",
		"asc asset-library placements",
		"asc asset-library videos",
		"asc auth",
		"asc builds",
		"asc builds uploads",
		"asc builds uploads files",
		"asc builds test-notes",
		"asc bundle-ids capabilities",
		"asc bundle-ids profiles",
		"asc certificates",
		"asc devices",
		"asc docs",
		"asc encryption",
		"asc finance",
		"asc game-center achievements v2",
		"asc iap",
		"asc iap offer-codes",
		"asc iap pricing",
		"asc iap pricing availability",
		"asc iap pricing schedules",
		"asc iap versions",
		"asc localizations",
		"asc metadata",
		"asc pricing",
		"asc pricing availability",
		"asc pricing price-points",
		"asc pricing schedule",
		"asc pricing territories",
		"asc product-pages",
		"asc profiles local",
		"asc release",
		"asc review",
		"asc review details",
		"asc review items",
		"asc review submissions",
		"asc sandbox",
		"asc screenshots",
		"asc signing",
		"asc storekit auth",
		"asc subscriptions",
		"asc subscriptions groups",
		"asc subscriptions offers",
		"asc subscriptions pricing",
		"asc subscriptions pricing availability",
		"asc subscriptions pricing plan-availability",
		"asc subscriptions pricing prices",
		"asc subscriptions review",
		"asc subscriptions review screenshots",
		"asc subscriptions versions images",
		"asc testflight",
		"asc testflight app-localizations",
		"asc testflight crashes",
		"asc testflight feedback",
		"asc testflight groups",
		"asc testflight review",
		"asc testflight testers",
		"asc users invites",
		"asc versions",
		"asc versions phased-release",
		"asc web",
		"asc web agreements",
		"asc web apps",
		"asc web apps availability",
		"asc web business",
		"asc web business agreements",
		"asc web business dsa",
		"asc web bundle-ids",
		"asc web bundle-ids capabilities",
		"asc web privacy",
		"asc web push-keys",
		"asc web sandbox",
		"asc xcode-cloud",
		"asc xcode-cloud build-runs",
		"asc xcode-cloud scm git-references",
		"asc account",
		"asc builds beta-app-review-submission",
		"asc subscriptions offers offer-codes",
		"asc subscriptions offers offer-codes one-time-codes",
		"asc testflight review submissions",
		"asc notarization",
		"asc storekit",
		"asc web review",
		"asc web review iaps",
		"asc web subscriptions availability",
	}

	if len(unknownChildSynonyms) != len(wantGroups) {
		t.Fatalf("synonym groups = %d, want %d", len(unknownChildSynonyms), len(wantGroups))
	}
	for _, group := range wantGroups {
		synonyms, ok := unknownChildSynonyms[group]
		if !ok {
			t.Fatalf("missing synonyms for %q", group)
		}
		if len(synonyms) == 0 {
			t.Fatalf("%q has no synonyms", group)
		}
		for token, invocations := range synonyms {
			if token != strings.ToLower(strings.TrimSpace(token)) || token == "" {
				t.Fatalf("%q synonym key %q must be a trimmed lowercase token", group, token)
			}
			if len(invocations) == 0 || len(invocations) > maxUnknownChildSuggestions {
				t.Fatalf("%q synonym %q has %d invocations, want 1..%d", group, token, len(invocations), maxUnknownChildSuggestions)
			}
		}
	}
}

// A synonym must never name a child the group actually has: the real command
// wins the dispatch and the synonym would be dead. Every target must also be a
// copy-paste valid invocation of a real leaf command anywhere in the tree,
// using only long-form flags that command defines.
func TestUnknownChildSynonymsResolveToRealCommands(t *testing.T) {
	root := RootCommand("1.0.0")

	for group, synonyms := range unknownChildSynonyms {
		groupPath := strings.Fields(group)
		if len(groupPath) == 0 || groupPath[0] != "asc" {
			t.Fatalf("synonym key %q must be `asc` or a full `asc ...` group path", group)
		}
		groupCommand := resolveCommandPath(root, groupPath[1:])
		if groupCommand == nil {
			t.Fatalf("synonym group %q does not resolve to a command", group)
		}
		for token, invocations := range synonyms {
			if findDirectSubcommand(groupCommand, token) != nil {
				t.Fatalf("%q synonym %q shadows a real subcommand", group, token)
			}
			if target := commandAliasTarget(group, groupCommand, token); target != "" {
				t.Fatalf("%q synonym %q is unreachable: the command alias runs %q", group, token, target)
			}
			if parts := strings.Fields(strings.TrimPrefix(group, "asc")); len(parts) > 0 {
				if target := compoundChild(resolveCommandPath(root, parts[:len(parts)-1]), parts[len(parts)-1], token); target != nil {
					t.Fatalf("%q synonym %q is unreachable: the command alias runs %q", group, token, target.Name)
				}
			}
			for _, invocation := range invocations {
				assertHintInvocationResolves(t, root, group+" "+token, invocation)
			}
		}
	}
}

// Every API resource suggestion must name a live, non-deprecated command, and
// its key must be reachable: not a root command, a command alias, or a curated
// root synonym, which all win.
func TestRESTResourceCommandsResolve(t *testing.T) {
	root := RootCommand("1.0.0")
	resourceTypes := apiResourceTypes(t)

	for resource, paths := range restResourceCommands {
		if !resourceTypes[resource] {
			t.Fatalf("resource %q is not an API resource type in docs/openapi/paths.txt", resource)
		}
		if findDirectSubcommand(root, resource) != nil || commandAliasTarget("asc", root, resource) != "" {
			t.Fatalf("resource %q is unreachable: a root command or alias handles it", resource)
		}
		if _, ok := curatedChildSynonyms("asc", resource); ok {
			t.Fatalf("resource %q is unreachable: a curated root synonym handles it", resource)
		}
		if len(paths) == 0 || len(paths) > maxUnknownChildSuggestions {
			t.Fatalf("resource %q has %d commands, want 1..%d", resource, len(paths), maxUnknownChildSuggestions)
		}
		for _, path := range paths {
			command := resolveCommandPath(root, strings.Fields(path))
			if command == nil || isDeprecatedCommandHelp(command.ShortHelp) {
				t.Fatalf("resource %q names `asc %s`, which is not a live command", resource, path)
			}
		}
	}
}

// apiResourceTypes returns the kebab spelling of every first /v1/ or /v2/ path
// segment in the offline OpenAPI endpoint index.
func apiResourceTypes(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile("../docs/openapi/paths.txt")
	if err != nil {
		t.Fatalf("read endpoint index: %v", err)
	}
	types := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		_, path, _ := strings.Cut(line, " ")
		segments := strings.Split(path, "/")
		if len(segments) > 2 && (segments[1] == "v1" || segments[1] == "v2") {
			types[kebabToken(segments[2])] = true
		}
	}
	return types
}

func TestRun_UnknownChildTelemetryNeverCarriesThePositionalToken(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	tests := []struct {
		name        string
		args        []string
		token       string
		wantCommand string
		wantChild   string
	}{
		{name: "synonym", args: []string{"versions", "latest"}, token: "latest", wantCommand: "asc versions", wantChild: "other"},
		{name: "former legacy child", args: []string{"auth", "whoami"}, token: "whoami", wantCommand: "asc auth", wantChild: "other"},
		{name: "near match", args: []string{"builds", "lsit"}, token: "lsit", wantCommand: "asc builds", wantChild: "other"},
		{name: "no suggestion", args: []string{"builds", "qqqqq"}, token: "qqqqq", wantCommand: "asc builds", wantChild: "other"},
		{name: "allowlisted child", args: []string{"apps", "status"}, wantCommand: "asc apps", wantChild: "status"},
		{name: "flag value is skipped", args: []string{"--profile", "list", "apps", "status"}, wantCommand: "asc apps", wantChild: "status"},
		{name: "inline flag value is skipped", args: []string{"--profile=list", "apps", "status"}, wantCommand: "asc apps", wantChild: "status"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var calls int
			var gotCommand string
			var gotContext telemetry.EventContext
			emitTelemetry = func(command, _ string, _ time.Duration, _ int, context telemetry.EventContext) {
				calls++
				gotCommand = command
				gotContext = context
			}

			_, _ = captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if calls != 1 || gotCommand != test.wantCommand {
				t.Fatalf("telemetry calls=%d command=%q, want 1 call for %q", calls, gotCommand, test.wantCommand)
			}
			if gotContext.InvocationShape != telemetry.InvocationShapeUnknownChild || gotContext.FailureParameter != "" {
				t.Fatalf("unexpected telemetry context: %+v", gotContext)
			}
			if gotContext.AttemptedChild != test.wantChild {
				t.Fatalf("AttemptedChild = %q, want %q", gotContext.AttemptedChild, test.wantChild)
			}
			if rendered := fmt.Sprintf("%+v", gotContext); test.token != "" && strings.Contains(rendered, test.token) {
				t.Fatalf("telemetry context leaks the positional token %q: %s", test.token, rendered)
			}
		})
	}
}

func TestRun_UnknownChildGenericAliasesReachUncuratedGroups(t *testing.T) {
	resetReportFlags(t)

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name: "fetch reaches view and list in a group the curated table never mentions",
			args: []string{"accessibility", "fetch"},
			wantStderr: "Error: unknown command `asc accessibility fetch`\n" +
				"Try:\n" +
				"  asc accessibility view --help\n" +
				"  asc accessibility list --help\n" +
				"For help:\n" +
				"  asc accessibility --help\n",
		},
		{
			name: "set falls through to update in a group without an edit child",
			args: []string{"accessibility", "set"},
			wantStderr: "Error: unknown command `asc accessibility set`\n" +
				"Try:\n" +
				"  asc accessibility update --help\n" +
				"For help:\n" +
				"  asc accessibility --help\n",
		},
		{
			name: "add reaches register where that is the group's spelling",
			args: []string{"devices", "add"},
			wantStderr: "Error: unknown command `asc devices add`\n" +
				"Try:\n" +
				"  asc devices register --help\n" +
				"For help:\n" +
				"  asc devices --help\n",
		},
		{
			name: "disable a device",
			args: []string{"devices", "disable"},
			wantStderr: "Error: unknown command `asc devices disable`\n" +
				"Try:\n" +
				"  asc devices update --id DEVICE_ID --status DISABLED\n" +
				"For help:\n" +
				"  asc devices --help\n",
		},
		{
			name: "rm reaches revoke for certificates",
			args: []string{"certificates", "rm"},
			wantStderr: "Error: unknown command `asc certificates rm`\n" +
				"Try:\n" +
				"  asc certificates revoke --help\n" +
				"For help:\n" +
				"  asc certificates --help\n",
		},
		{
			name: "delete reaches revoke for certificates",
			args: []string{"certificates", "delete"},
			wantStderr: "Error: unknown command `asc certificates delete`\n" +
				"Try:\n" +
				"  asc certificates revoke --help\n" +
				"For help:\n" +
				"  asc certificates --help\n",
		},
		{
			name: "rm reaches delete for profiles",
			args: []string{"profiles", "rm"},
			wantStderr: "Error: unknown command `asc profiles rm`\n" +
				"Try:\n" +
				"  asc profiles delete --help\n" +
				"For help:\n" +
				"  asc profiles --help\n",
		},
		{
			name: "add reaches set where the group writes with set",
			args: []string{"subscriptions", "pricing", "prices", "add"},
			wantStderr: "Error: unknown command `asc subscriptions pricing prices add`\n" +
				"Try:\n" +
				"  asc subscriptions pricing prices set --help\n" +
				"For help:\n" +
				"  asc subscriptions pricing prices --help\n",
		},
		{
			name: "view reaches list in a group without a view child",
			args: []string{"builds", "groups", "view"},
			wantStderr: "Error: unknown command `asc builds groups view`\n" +
				"Try:\n" +
				"  asc builds groups list --help\n" +
				"For help:\n" +
				"  asc builds groups --help\n",
		},
		{
			name: "list reaches view in a group whose only read is view",
			args: []string{"builds", "app-encryption-declaration", "list"},
			wantStderr: "Error: unknown command `asc builds app-encryption-declaration list`\n" +
				"Try:\n" +
				"  asc builds app-encryption-declaration view --help\n" +
				"For help:\n" +
				"  asc builds app-encryption-declaration --help\n",
		},
		{
			name: "set reaches update without fuzzy top-ups",
			args: []string{"versions", "set"},
			wantStderr: "Error: unknown command `asc versions set`\n" +
				"Try:\n" +
				"  asc versions update --help\n" +
				"For help:\n" +
				"  asc versions --help\n",
		},
		{
			name: "set reaches the subscription update help",
			args: []string{"subscriptions", "set"},
			wantStderr: "Error: unknown command `asc subscriptions set`\n" +
				"Try:\n" +
				"  asc subscriptions update --help\n" +
				"For help:\n" +
				"  asc subscriptions --help\n",
		},
		{
			name: "edit reaches update in a group without an edit child",
			args: []string{"iap", "edit"},
			wantStderr: "Error: unknown command `asc iap edit`\n" +
				"Try:\n" +
				"  asc iap update --help\n" +
				"For help:\n" +
				"  asc iap --help\n",
		},
		{
			name: "a child of a child names the nested command",
			args: []string{"iap", "schedules"},
			wantStderr: "Error: unknown command `asc iap schedules`\n" +
				"Try:\n" +
				"  asc iap pricing schedules --help\n" +
				"For help:\n" +
				"  asc iap --help\n",
		},
		{
			name: "a root token that names a nested group finds it",
			args: []string{"diagnostics"},
			wantStderr: "Error: unknown command `asc diagnostics`\n" +
				"Try:\n" +
				"  asc performance diagnostics --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "a group that belongs to the enclosing group names it there",
			args: []string{"web", "apps", "privacy"},
			wantStderr: "Error: unknown command `asc web apps privacy`\n" +
				"Try:\n" +
				"  asc web privacy --help\n" +
				"For help:\n" +
				"  asc web apps --help\n",
		},
		{
			name: "a top-level group guessed inside another group names it",
			args: []string{"signing", "certificates"},
			wantStderr: "Error: unknown command `asc signing certificates`\n" +
				"Try:\n" +
				"  asc certificates --help\n" +
				"For help:\n" +
				"  asc signing --help\n",
		},
		{
			name: "a nested child named after a generic verb is not offered",
			args: []string{"subscriptions", "versions", "delete"},
			wantStderr: "Error: unknown command `asc subscriptions versions delete`\n" +
				"For help:\n" +
				"  asc subscriptions versions --help\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
		})
	}
}

// A generic alias must stay a verb no group registers as the target it names:
// a real child wins the dispatch, and a target no command is named would make
// the alias dead weight.
func TestGenericChildAliasesStayCleanAndReachable(t *testing.T) {
	root := RootCommand("1.0.0")
	registered := map[string]struct{}{}
	var walk func(command *ffcli.Command)
	walk = func(command *ffcli.Command) {
		for _, subcommand := range command.Subcommands {
			if subcommand == nil {
				continue
			}
			registered[subcommand.Name] = struct{}{}
			walk(subcommand)
		}
	}
	walk(root)

	for alias, children := range genericChildAliases {
		if alias == "" || alias != strings.ToLower(strings.TrimSpace(alias)) {
			t.Fatalf("alias %q must be a trimmed lowercase token", alias)
		}
		if len(children) == 0 || len(children) > maxUnknownChildSuggestions {
			t.Fatalf("alias %q has %d targets, want 1..%d", alias, len(children), maxUnknownChildSuggestions)
		}
		for _, child := range children {
			if child == alias {
				t.Fatalf("alias %q names itself", alias)
			}
			if _, ok := registered[child]; !ok {
				t.Fatalf("alias %q targets %q, which no registered command is named", alias, child)
			}
		}
	}
}

// The curated table answers a token it knows on its own: a generic alias must
// not append a flagless spelling of a target the curated entry already covers.
func TestUnknownChildCuratedSynonymsOutrankGenericAliases(t *testing.T) {
	root := RootCommand("1.0.0")
	ageRating := resolveCommandPath(root, []string{"age-rating"})
	if ageRating == nil {
		t.Fatal("age-rating group does not resolve")
	}

	got := unknownChildSuggestions(ageRating, "asc age-rating", "set")
	want := unknownChildSynonyms["asc age-rating"]["set"]
	if !slices.Equal(got, want) {
		t.Fatalf("unknownChildSuggestions() = %v, want the curated entries %v", got, want)
	}
}

func TestUnknownChildGeneratedSuggestionsOpenRunnableHelp(t *testing.T) {
	root := RootCommand("1.0.0")
	tests := []struct {
		group []string
		token string
	}{
		{group: []string{"versions"}, token: "set"},
		{group: []string{"subscriptions"}, token: "set"},
		{group: []string{"devices"}, token: "add"},
		{group: []string{"certificates"}, token: "rm"},
		{group: []string{"builds"}, token: "lsit"},
		{group: []string{"iap"}, token: "localizations"},
	}

	for _, test := range tests {
		name := strings.Join(append(append([]string{}, test.group...), test.token), " ")
		t.Run(name, func(t *testing.T) {
			command := resolveCommandPath(root, test.group)
			if command == nil {
				t.Fatalf("group %q does not resolve", strings.Join(test.group, " "))
			}
			commandName := "asc " + strings.Join(test.group, " ")
			suggestions := unknownChildSuggestions(command, commandName, test.token)
			if len(suggestions) == 0 {
				t.Fatal("expected a suggestion")
			}
			for _, suggestion := range suggestions {
				if !strings.HasSuffix(suggestion, " --help") {
					t.Fatalf("generated suggestion %q does not open help", suggestion)
				}
				args := strings.Fields(strings.TrimPrefix(suggestion, "asc "))
				stdout, stderr := captureCommandOutput(t, func() {
					if code := Run(args, "1.0.0"); code != ExitSuccess {
						t.Fatalf("Run(%q) exit code = %d, want %d", args, code, ExitSuccess)
					}
				})
				if stderr != "" || strings.TrimSpace(stdout) == "" {
					t.Fatalf("Run(%q) stdout=%q stderr=%q, want non-empty help on stdout", args, stdout, stderr)
				}
			}
		})
	}
}

// invocationParts splits an `asc ...` invocation into its command path and the
// long-form flag names it passes. Values are ignored: a curated suggestion is
// checked for shape, not for plausible placeholders.
func invocationParts(invocation string) (path []string, flags []string) {
	for _, token := range strings.Fields(invocation) {
		if token == "asc" && len(path) == 0 && len(flags) == 0 {
			continue
		}
		if strings.HasPrefix(token, "--") {
			name, _, _ := strings.Cut(strings.TrimPrefix(token, "--"), "=")
			flags = append(flags, name)
			continue
		}
		if strings.HasPrefix(token, "-") || len(flags) > 0 {
			continue
		}
		path = append(path, token)
	}
	return path, flags
}

// documentedExamples collects the `asc <path> ...` example lines for path from
// the help text of the command itself and of its ancestors, which is where
// several groups document their leaves.
func documentedExamples(root *ffcli.Command, path []string) []string {
	examples := []string{}
	for depth := 0; depth <= len(path); depth++ {
		command := resolveCommandPath(root, path[:depth])
		if command == nil {
			continue
		}
		for _, line := range strings.Split(command.LongHelp, "\n") {
			line = strings.TrimSpace(strings.ReplaceAll(line, `"`, ""))
			if !strings.HasPrefix(line, "asc ") {
				continue
			}
			examplePath, _ := invocationParts(line)
			if slices.Equal(examplePath, path) {
				examples = append(examples, line)
			}
		}
	}
	return examples
}

// synonymsVerifiedAgainstValidation lists the curated suggestions whose
// runnability was confirmed by reading the target command's own validation
// rather than its examples, because every documented example of that command
// also passes flags it does not require. Each entry records what was checked.
var synonymsVerifiedAgainstValidation = map[string]string{
	// age_rating.go: edit requires only a selector (--id or --app), so a single
	// declaration flag is enough; every example sets two or more.
	"asc age-rating edit --app APP_ID --kids-age-band KIDS_AGE_BAND": "edit requires only a selector",
	// pricing.go: schedule create sets StartDateDefaultToday, so --start-date is
	// optional; the only --free example still passes it.
	"asc pricing schedule create --app APP_ID --free --base-territory TERRITORY": "start date defaults to today",
	// localizations.go: update requires a selector and one field; no example sets
	// --whats-new alone.
	"asc localizations update --version VERSION_ID --locale LOCALE --whats-new TEXT": "update requires only a selector and one field",
	// beta_groups.go: edit requires --id and one field; no example enables the
	// public link alone.
	"asc testflight groups edit --id GROUP_ID --public-link-enabled": "edit requires only --id and one field",
	// web_sign_in_keys.go: list takes no required flags.
	"asc web sign-in-keys list --output json": "list takes no required flags",
	// iap/version_images.go: list requires only --version-id and has no
	// documented example.
	"asc iap versions images list --version-id VERSION_ID": "list requires only --version-id",
	// assetlibrary/lifecycle.go: both take --id and one value, and have no
	// documented example.
	"asc asset-library videos rename --id VIDEO_ID --name NAME":                       "rename requires --id and --name",
	"asc asset-library videos set-poster-frame --id VIDEO_ID --time-code 00:00:05:00": "set-poster-frame requires --id and --time-code",
	// localizations.go: update requires a selector and one field; no example sets
	// --privacy-policy-url alone.
	"asc localizations update --app APP_ID --type app-info --locale LOCALE --privacy-policy-url URL": "update requires only a selector and one field",
	"asc localizations delete --version VERSION_ID --locale LOCALE --dry-run":                        "delete.go: a version ID needs no --app, and --dry-run replaces --confirm; the --dry-run example passes --app",
	// web and iap commands without a documented example: each takes every flag
	// its own validation requires.
	"asc web apps tax-category view --app APP_ID":                           "view requires only --app",
	"asc web iap tax-category view --iap IAP_ID":                            "view requires only --iap",
	"asc web review threads --app APP_ID":                                   "threads requires only --app",
	"asc web review show --app APP_ID --out DIR":                            "show requires only --app",
	"asc web review iaps attach --app APP_ID --iap-id PRODUCT_ID --confirm": "attach requires --app, --iap-id and --confirm",
	// review_submit.go: --dry-run replaces --confirm; the --dry-run examples pass
	// --version-id or extra items.
	"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --dry-run":    "submit takes --version or --version-id, and --dry-run or --confirm",
	"asc iap versions localizations delete --localization-id LOCALIZATION_ID --confirm": "delete requires --localization-id and --confirm",
}

// A curated suggestion must carry every flag some documented example of the
// same command carries, so it can never drop a flag that command requires. The
// `--app APP_ID` form of `asc localizations list`, for one, exits 2 asking for
// `--type app-info`, and only the command's own examples record that.
func TestUnknownChildSynonymsMirrorDocumentedExamples(t *testing.T) {
	root := RootCommand("1.0.0")
	unusedExceptions := map[string]struct{}{}
	for invocation := range synonymsVerifiedAgainstValidation {
		unusedExceptions[invocation] = struct{}{}
	}

	for group, synonyms := range unknownChildSynonyms {
		for token, invocations := range synonyms {
			for _, invocation := range invocations {
				if _, ok := synonymsVerifiedAgainstValidation[invocation]; ok {
					delete(unusedExceptions, invocation)
					continue
				}
				path, flags := invocationParts(invocation)
				examples := documentedExamples(root, path)
				if len(examples) == 0 {
					t.Errorf("%q synonym %q suggests %q, which no help text documents", group, token, invocation)
					continue
				}
				matched := false
				for _, example := range examples {
					_, exampleFlags := invocationParts(example)
					covered := true
					for _, flag := range exampleFlags {
						if !slices.Contains(flags, flag) {
							covered = false
							break
						}
					}
					if covered {
						matched = true
						break
					}
				}
				if !matched {
					t.Errorf("%q synonym %q suggests %q, which carries fewer flags than every documented example: %v", group, token, invocation, examples)
				}
			}
		}
	}

	for invocation := range unusedExceptions {
		t.Errorf("synonymsVerifiedAgainstValidation lists %q, which the table no longer suggests", invocation)
	}
}

// TestRun_UnknownChildAppIDNamesTheAppFlag covers an App Store Connect app ID
// given where a group expects a subcommand (`asc versions 1234567890`): the
// error names the command and the `--app` flag that take it. A short number
// can be a version or build number, so it gets no such line.
func TestRun_UnknownChildAppIDNamesTheAppFlag(t *testing.T) {
	root := RootCommand("1.0.0")
	for group, leaf := range appIDOperandLeaf {
		command := resolveCommandPath(root, append(strings.Fields(strings.TrimPrefix(group, "asc")), leaf))
		if command == nil || command.FlagSet == nil || command.FlagSet.Lookup("app") == nil {
			t.Fatalf("%s %s does not resolve to a command with --app", group, leaf)
		}
	}

	tests := []struct {
		args    []string
		group   string
		wantTry string
	}{
		{args: []string{"versions", "1234567890", "--platform", "IOS"}, group: "asc versions", wantTry: "asc versions list --app 1234567890"},
		{args: []string{"apps", "info", "1234567890"}, group: "asc apps info", wantTry: "asc apps info view --app 1234567890"},
		{args: []string{"review", "123456789"}, group: "asc review", wantTry: "asc review status --app 123456789"},
		{args: []string{"versions", "2"}, group: "asc versions"},
		{args: []string{"versions", "12345678901234567890123"}, group: "asc versions"},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			resetReportFlags(t)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			prefix := "Error: unknown command `" + test.group + " " + test.args[len(strings.Fields(test.group))-1] + "`\n"
			if test.wantTry == "" {
				if !strings.HasPrefix(stderr, prefix) || strings.Contains(stderr, "--app "+test.args[len(test.args)-1]) {
					t.Fatalf("stderr = %q, want the unknown command without an --app line", stderr)
				}
				return
			}
			want := prefix + "Try:\n  " + test.wantTry + "\nFor help:\n  " + test.group + " --help\n"
			if stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestRun_UnknownChildBuildUUIDAndSynonyms(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("DO_NOT_TRACK", "1")
	const buildUUID = "550e8400-e29b-41d4-a716-446655440000"

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"builds", buildUUID}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	wantText := "Error: unknown command `asc builds " + buildUUID + "`\nTry:\n  asc builds info --build-id " + buildUUID + "\nFor help:\n  asc builds --help\n"
	if stderr != wantText {
		t.Fatalf("stderr = %q, want %q", stderr, wantText)
	}

	_, jsonStderr := captureCommandOutput(t, func() {
		if code := Run([]string{"--error-format", "json", "builds", buildUUID}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run(json) exit code = %d, want %d", code, ExitUsage)
		}
	})
	if strings.Contains(jsonStderr, buildUUID) {
		t.Fatalf("json stderr must not echo build UUID: %q", jsonStderr)
	}
	if !strings.Contains(jsonStderr, "asc builds info --build-id BUILD_ID") {
		t.Fatalf("json stderr = %q, missing build-id suggestion", jsonStderr)
	}

	for _, child := range []string{"inspect", "details", "check", "verify"} {
		_, childStderr := captureCommandOutput(t, func() {
			if code := Run([]string{"builds", child}, "1.0.0"); code != ExitUsage {
				t.Fatalf("Run(builds %s) exit code = %d, want %d", child, code, ExitUsage)
			}
		})
		if !strings.Contains(childStderr, "Try:\n") {
			t.Fatalf("builds %s stderr = %q, expected Try suggestion", child, childStderr)
		}
	}
}

func TestRun_UnknownChildSalesPointsToAnalyticsSales(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("DO_NOT_TRACK", "1")
	const wantTry = "asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"sales"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})
	if stdout != "" || !strings.Contains(stderr, wantTry) {
		t.Fatalf("stdout=%q stderr=%q, want %q", stdout, stderr, wantTry)
	}
}
