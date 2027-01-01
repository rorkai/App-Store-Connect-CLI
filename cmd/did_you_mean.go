package cmd

import (
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/suggest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// maxUnknownChildSuggestions caps the selected `Try:` tier for an unknown
// subcommand. Three lines answer the caller without turning the error into a
// second help page.
const maxUnknownChildSuggestions = 3

// unknownChildSynonyms maps a fully qualified command group to the verbs
// callers guess there that the group never had, and the full invocations each
// guess most likely meant. Telemetry records that roughly one in seven 5.x
// installs hits an unknown child under these groups but, by design, never the
// guessed token, so this table is seeded from realistic guesses rather than
// observed ones and ranks ahead of the nearest-name suggester.
//
// The table also maps the paths agents guess from older or sibling command
// shapes, such as spellings borrowed from a sibling group (`asc subscriptions
// review-screenshots`, after `asc iap review-screenshots`). A guess that means
// exactly one command is a command alias in command_aliases.go instead. The "asc" key covers root-level guesses, where the
// nearest-name suggester otherwise names an unrelated command (`asc app-info`
// is not `asc ipa-info`).
//
// Keys are trimmed lowercase tokens. Values are copy-paste valid invocations of
// real leaf commands, anywhere in the tree, using long-form flags that command
// defines and bare uppercase placeholders (APP_ID, VERSION_ID). A synonym may
// point outside its group when the task really lives elsewhere (`asc agreements
// accept` runs through `asc web agreements`). Tests in did_you_mean_test.go
// resolve every entry against the live command tree and reject a key that
// shadows a real subcommand, so keep the table in sync with the commands.
var unknownChildSynonyms = map[string]map[string][]string{
	"asc": {
		"app-availability": {
			"asc pricing availability view --app APP_ID",
			"asc pricing availability territory-availabilities --app APP_ID",
		},
		"app-privacy": {"asc web privacy pull --app APP_ID"},
		"privacy":     {"asc web privacy pull --app APP_ID"},
		"beta":        {"asc testflight groups list --app APP_ID", "asc testflight testers list --app APP_ID", "asc testflight review submissions list --app APP_ID"},
		"feedback":    {"asc testflight feedback list --app APP_ID"},
		"crashes":     {"asc testflight crashes list --app APP_ID --output json", "asc testflight crashes log --submission-id SUBMISSION_ID"},
		"assets": {
			"asc screenshots list --app APP_ID --version VERSION",
			"asc video-previews list --app APP_ID --version VERSION",
		},
		"phased-release": {"asc versions phased-release view --version-id VERSION_ID"},
		"offers": {
			"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions offers promotional list --subscription-id SUBSCRIPTION_ID",
			"asc iap offer-codes list --iap-id IAP_ID",
		},
		"app-info-localizations": {
			"asc localizations list --app APP_ID --type app-info",
			"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
		},
		"app-info-localization": {
			"asc localizations list --app APP_ID --type app-info",
			"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
		},
		"app-store-version-localizations": {
			"asc localizations list --version VERSION_ID",
			"asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION",
			"asc localizations screenshot-sets list --localization-id LOCALIZATION_ID",
		},
		"app-store-version-localization": {
			"asc localizations list --version VERSION_ID",
			"asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION",
			"asc localizations screenshot-sets list --localization-id LOCALIZATION_ID",
		},
		"app-store-versions":   {"asc versions list --app APP_ID", "asc versions view --version-id VERSION_ID"},
		"app-store-version":    {"asc versions list --app APP_ID", "asc versions view --version-id VERSION_ID"},
		"subscription-groups":  {"asc subscriptions groups list --app APP_ID"},
		"subscription-group":   {"asc subscriptions groups list --app APP_ID"},
		"beta-groups":          {"asc testflight groups list --app APP_ID"},
		"beta-group":           {"asc testflight groups list --app APP_ID"},
		"beta-testers":         {"asc testflight testers list --app APP_ID"},
		"beta-tester":          {"asc testflight testers list --app APP_ID"},
		"in-app-purchases":     {"asc iap list --app APP_ID"},
		"in-app-purchase":      {"asc iap list --app APP_ID"},
		"pre-release-versions": {"asc testflight pre-release list --app APP_ID", "asc builds list --app APP_ID"},
		"pre-release-version":  {"asc testflight pre-release list --app APP_ID", "asc builds list --app APP_ID"},
		"beta-reviews":         {"asc testflight review view --app APP_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
		"beta-review":          {"asc testflight review view --app APP_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},

		"beta-app-review-submissions": {"asc testflight review view --app APP_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
		"review-details":              {"asc review details-get --app APP_ID"},
		"app-review-details":          {"asc review details-get --app APP_ID"},
		"app-store-review-details":    {"asc review details-get --app APP_ID"},
		"review-information":          {"asc review details-get --app APP_ID"},
		"content-rights":              {"asc apps content-rights view --app APP_ID", "asc apps update --id APP_ID --content-rights DECLARATION"},
		"iaps":                        {"asc iap list --app APP_ID"},
		"products":                    {"asc iap list --app APP_ID", "asc subscriptions list --app APP_ID --paginate"},
		"prices":                      {"asc pricing current --app APP_ID", "asc iap pricing summary --app APP_ID"},
		"sales":                       {"asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"},
		"territories":                 {"asc pricing territories list"},
		"testers":                     {"asc testflight testers list --app APP_ID"},
		"whoami":                      {"asc auth status", "asc auth doctor"},
		"config":                      {"asc auth status", "asc auth login --name NAME --key-id KEY_ID --issuer-id ISSUER_ID --private-key KEY_PATH", "asc auth init"},
		"offer-codes":                 {"asc subscriptions offers offer-codes list --subscription-id SUBSCRIPTION_ID", "asc iap offer-codes list --iap-id IAP_ID"},
		"promotional-offers":          {"asc subscriptions offers promotional list --subscription-id SUBSCRIPTION_ID"},
		"introductory-offers":         {"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID"},
		"crash":                       {"asc testflight crashes list --app APP_ID --output json", "asc testflight crashes log --submission-id SUBMISSION_ID"},
		"crash-logs":                  {"asc testflight crashes list --app APP_ID --output json", "asc testflight crashes log --submission-id SUBMISSION_ID"},
		"whats-new":                   {"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --whats-new TEXT", "asc builds test-notes list --build-id BUILD_ID"},
		"export-compliance":           {"asc encryption declarations list --app APP_ID", "asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=TRUE_OR_FALSE"},
		"custom-product-pages":        {"asc product-pages custom-pages list --app APP_ID"},
		"in-app-events":               {"asc app-events list --app APP_ID"},
		"provisioning-profiles":       {"asc profiles list"},
		"identifiers":                 {"asc bundle-ids list"},
		"invitations":                 {"asc users invites list"},
		"revenue":                     {"asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"},

		"appinfo":           {"asc apps info view --app APP_ID", "asc localizations list --app APP_ID --type app-info"},
		"api-keys":          {"asc web api-keys list", "asc auth status"},
		"build-upload":      {"asc builds upload --app APP_ID --ipa IPA_PATH", "asc builds uploads list --app APP_ID"},
		"upload-build":      {"asc builds upload --app APP_ID --ipa IPA_PATH", "asc builds uploads list --app APP_ID"},
		"contracts":         {"asc web business agreements list --output json", "asc web agreements status"},
		"countries":         {"asc pricing territories list", "asc pricing availability territory-availabilities --app APP_ID"},
		"description":       {"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION"},
		"download":          {"asc search --output json download"},
		"downloads":         {"asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"},
		"entitlements":      {"asc bundle-ids capabilities list --bundle BUNDLE_RESOURCE_ID", "asc bundle-ids capabilities reconcile plan --bundle BUNDLE_RESOURCE_ID --entitlements PATH"},
		"groups":            {"asc testflight groups list --app APP_ID", "asc subscriptions groups list --app APP_ID"},
		"icons":             {"asc builds icons list --app APP_ID --latest"},
		"me":                {"asc auth status", "asc auth doctor"},
		"messages":          {"asc web review show --app APP_ID --apple-id EMAIL", "asc subscriptions retention-messages list --app APP_ID"},
		"payments":          {"asc finance reports --vendor VENDOR_NUMBER --report-type FINANCIAL --region ZZ --date YYYY-MM"},
		"privacy-labels":    {"asc web privacy pull --app APP_ID"},
		"privacy-policy":    {"asc localizations list --app APP_ID --type app-info", "asc localizations update --app APP_ID --type app-info --locale LOCALE --privacy-policy-url URL"},
		"provisioning":      {"asc profiles list", "asc signing fetch --bundle-id BUNDLE_ID --profile-type IOS_APP_STORE --output ./signing"},
		"rejections":        {"asc web review show --app APP_ID --apple-id EMAIL"},
		"resolution-center": {"asc web review show --app APP_ID --apple-id EMAIL", "asc web review threads --app APP_ID"},
		"submission":        {"asc review submissions list --app APP_ID", "asc review status --app APP_ID"},
		"tax-category":      {"asc web apps tax-category view --app APP_ID", "asc web iap tax-category view --iap IAP_ID"},
		"teams":             {"asc users list", "asc web teams list"},
		"trends":            {"asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"},

		"app-data-usages":           {"asc web privacy pull --app APP_ID"},
		"app-datausages":            {"asc web privacy pull --app APP_ID"},
		"app-privacy-declarations":  {"asc web privacy pull --app APP_ID"},
		"privacy-declarations":      {"asc web privacy pull --app APP_ID"},
		"appavailabilities":         {"asc pricing availability view --app APP_ID", "asc pricing availability territory-availabilities --app APP_ID"},
		"appstore-versions":         {"asc versions list --app APP_ID", "asc versions view --version-id VERSION_ID"},
		"compliance":                {"asc web apps compliance list --app APP_ID", "asc encryption declarations list --app APP_ID", "asc age-rating view --app APP_ID"},
		"integrations":              {"asc web api-keys list"},
		"keys":                      {"asc web api-keys list", "asc auth status"},
		"dsa":                       {"asc web business dsa status --output json"},
		"trader":                    {"asc web business dsa status --output json"},
		"review-submission-details": {"asc review details-get --app APP_ID"},

		"app-store-review-screenshots":   {"asc review attachments-list --app APP_ID --version VERSION", "asc screenshots list --app APP_ID --version VERSION"},
		"appstore-version-localizations": {"asc localizations list --version VERSION_ID"},
		"bank-accounts":                  {"asc web business agreements list --output json"},
		"beta-build-details":             {"asc builds build-beta-detail view --build-id BUILD_ID"},
		"tax-forms":                      {"asc web business agreements list --output json"},

		"aso":          {"asc optimize keywords score --keywords KEYWORDS"},
		"certs":        {"asc certificates list"},
		"configure":    {"asc auth status", "asc auth login --name NAME --key-id KEY_ID --issuer-id ISSUER_ID --private-key KEY_PATH", "asc auth init"},
		"conversion":   {"asc web analytics metrics --app APP_ID --start YYYY-MM-DD --end YYYY-MM-DD --measures conversionRate"},
		"demo-account": {"asc review details-get --app APP_ID"},
		"env":          {"asc auth status", "asc auth doctor"},
		"free-trial":   {"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID"},
		"impressions":  {"asc web analytics metrics --app APP_ID --start YYYY-MM-DD --end YYYY-MM-DD --measures impressionsTotal"},
		"install":      {"asc install-skills"},
		"installs":     {"asc analytics requests --app APP_ID", "asc analytics reports list --request-id REQUEST_ID --category APP_USAGE"},
		"intro-offers": {"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID"},
		"languages":    {"asc localizations supported-locales", "asc localizations list --version VERSION_ID"},
		"locales":      {"asc localizations supported-locales", "asc localizations list --version VERSION_ID"},
		"paid-apps":    {"asc web business agreements list --output json"},
		"preflight":    {"asc validate --app APP_ID --version VERSION --platform IOS"},
		"rank":         {"asc optimize keywords rank --app APP_ID --keywords KEYWORDS"},
		"refunds":      {"asc storekit refunds history --transaction-id TRANSACTION_ID --environment production --paginate"},
		"snapshots":    {"asc screenshots list --app APP_ID --version VERSION"},
		"transfer":     {"asc web apps transfer status --app APP_ID"},
		"translations": {"asc localizations list --version VERSION_ID", "asc localizations list --app APP_ID --type app-info"},
		"win-back":     {"asc subscriptions offers win-back list --subscription-id SUBSCRIPTION_ID"},
	},
	"asc ads": {
		"keywords": {
			"asc ads targeting-keywords find --file query.json --ad-account AD_ACCOUNT_ID",
			"asc ads negative-keywords find --file query.json --ad-account AD_ACCOUNT_ID",
			"asc ads suggestions keywords find --file query.json --ad-account AD_ACCOUNT_ID",
		},
	},
	"asc ads ad-accounts": {
		"list": {"asc ads auth discover --output json"},
	},
	"asc ads auth": {
		"list": {"asc ads auth status", "asc ads auth switch --name NAME"},
	},
	"asc age-rating": {
		"list":   {"asc age-rating view --app APP_ID", "asc age-rating view --app-info-id APP_INFO_ID"},
		"set":    {"asc age-rating edit --app APP_ID --kids-age-band KIDS_AGE_BAND", "asc age-rating view --app APP_ID"},
		"update": {"asc age-rating edit --app APP_ID --kids-age-band KIDS_AGE_BAND", "asc age-rating view --app APP_ID"},
	},
	"asc agreements": {
		"accept": {"asc web agreements accept --agreement-id AGREEMENT_ID --confirm", "asc web agreements status"},
		"status": {"asc web business agreements list --output json", "asc web agreements status", "asc agreements territories list --id EULA_ID"},
		"list":   {"asc web business agreements list --output json", "asc web agreements status", "asc agreements territories list --id EULA_ID"},
		"show":   {"asc web business agreements list --output json", "asc web agreements status", "asc agreements territories list --id EULA_ID"},
		"view":   {"asc web business agreements list --output json", "asc web agreements status", "asc agreements territories list --id EULA_ID"},
		"get":    {"asc web business agreements list --output json", "asc web agreements status", "asc agreements territories list --id EULA_ID"},
	},
	"asc analytics": {
		"create":        {"asc analytics request --app APP_ID --access-type ONGOING"},
		"status":        {"asc analytics requests --app APP_ID"},
		"list":          {"asc analytics requests --app APP_ID"},
		"revenue":       {"asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"},
		"units":         {"asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"},
		"subscriptions": {"asc analytics sales --vendor VENDOR_NUMBER --type SUBSCRIPTION --subtype SUMMARY --frequency DAILY"},
		"subscribers":   {"asc analytics sales --vendor VENDOR_NUMBER --type SUBSCRIBER --subtype DETAILED --frequency DAILY"},
	},
	"asc analytics instances": {
		"download": {"asc analytics download --request-id REQUEST_ID --instance-id INSTANCE_ID --all-segments --output-dir ./analytics-report"},
	},
	"asc analytics reports": {
		"download": {"asc analytics download --app APP_ID --report REPORT_ID --since 30d --output-dir ./analytics-report"},
	},
	"asc analytics requests": {
		"create": {"asc analytics request --app APP_ID --access-type ONGOING"},
		"add":    {"asc analytics request --app APP_ID --access-type ONGOING"},
		"new":    {"asc analytics request --app APP_ID --access-type ONGOING"},
		"status": {"asc analytics requests --app APP_ID"},
	},
	"asc app-events localizations screenshots": {
		"add":    {"asc app-events screenshots create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		"create": {"asc app-events screenshots create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		"delete": {"asc app-events screenshots delete --screenshot-id SHOT_ID --confirm"},
		"get":    {"asc app-events screenshots view --screenshot-id SHOT_ID", "asc app-events localizations screenshots list --localization-id LOCALIZATION_ID"},
		"show":   {"asc app-events screenshots view --screenshot-id SHOT_ID", "asc app-events localizations screenshots list --localization-id LOCALIZATION_ID"},
		"upload": {"asc app-events screenshots create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		"view":   {"asc app-events screenshots view --screenshot-id SHOT_ID", "asc app-events localizations screenshots list --localization-id LOCALIZATION_ID"},
	},
	"asc app-events localizations video-clips": {
		"add":              {"asc app-events video-clips create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		"create":           {"asc app-events video-clips create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		"delete":           {"asc app-events video-clips delete --clip-id CLIP_ID --confirm"},
		"get":              {"asc app-events video-clips view --clip-id CLIP_ID", "asc app-events localizations video-clips list --localization-id LOCALIZATION_ID"},
		"set-poster-frame": {"asc app-events video-clips set-poster-frame --clip-id CLIP_ID --time-code 00:00:05:00"},
		"show":             {"asc app-events video-clips view --clip-id CLIP_ID", "asc app-events localizations video-clips list --localization-id LOCALIZATION_ID"},
		"upload":           {"asc app-events video-clips create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
		"view":             {"asc app-events video-clips view --clip-id CLIP_ID", "asc app-events localizations video-clips list --localization-id LOCALIZATION_ID"},
	},
	"asc app-events screenshots": {
		"upload": {"asc app-events screenshots create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
	},
	"asc app-events video-clips": {
		"upload": {"asc app-events video-clips create --localization-id LOCALIZATION_ID --path FILE_PATH --asset-type EVENT_CARD"},
	},
	"asc app-setup categories": {
		"get": {"asc apps info relationships view --app APP_ID"},
	},
	"asc app-setup info": {
		"list": {"asc apps info list --app APP_ID", "asc apps info view --app APP_ID"},
		"get":  {"asc apps info view --app APP_ID --include app,appInfoLocalizations"},
	},
	"asc app-setup pricing": {
		"get": {"asc pricing current --app APP_ID"},
	},
	"asc apps": {
		"find":             {"asc apps list --name NAME", "asc apps list --bundle-id BUNDLE_ID"},
		"search":           {"asc apps list --name NAME", "asc apps list --bundle-id BUNDLE_ID"},
		"localizations":    {"asc localizations list --app APP_ID --type app-info"},
		"metadata":         {"asc metadata pull --app APP_ID --version VERSION --dir ./metadata", "asc apps info view --app APP_ID"},
		"privacy":          {"asc web privacy pull --app APP_ID"},
		"categories":       {"asc apps info relationships view --app APP_ID", "asc categories set --app APP_ID --primary CATEGORY_ID"},
		"pricing":          {"asc pricing current --app APP_ID", "asc pricing schedule view --app APP_ID"},
		"version":          {"asc versions list --app APP_ID"},
		"age-rating":       {"asc age-rating view --app APP_ID"},
		"review-detail":    {"asc review details-get --app APP_ID"},
		"add":              {"asc web apps create --name NAME --bundle-id BUNDLE_ID --sku SKU --apple-id EMAIL"},
		"new":              {"asc web apps create --name NAME --bundle-id BUNDLE_ID --sku SKU --apple-id EMAIL"},
		"register":         {"asc web apps create --name NAME --bundle-id BUNDLE_ID --sku SKU --apple-id EMAIL"},
		"delete":           {"asc web apps delete --app APP_ID --dry-run", "asc web apps delete --app APP_ID --confirm"},
		"remove":           {"asc web apps delete --app APP_ID --dry-run", "asc web apps delete --app APP_ID --confirm"},
		"status":           {"asc status --app APP_ID"},
		"testers":          {"asc testflight testers list --app APP_ID"},
		"groups":           {"asc testflight groups list --app APP_ID"},
		"beta-groups":      {"asc testflight groups list --app APP_ID"},
		"in-app-purchases": {"asc iap list --app APP_ID"},
		"prices":           {"asc pricing current --app APP_ID", "asc pricing schedule view --app APP_ID"},
		"review":           {"asc review status --app APP_ID", "asc review details-get --app APP_ID"},
		"submit":           {"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --confirm"},
		"territories":      {"asc pricing availability territory-availabilities --app APP_ID"},

		"privacy-data-usages": {"asc web privacy pull --app APP_ID"},
		"privacy-policy-urls": {"asc localizations list --app APP_ID --type app-info"},
	},
	"asc apps info": {
		"set": {
			"asc apps info edit --app APP_ID --locale LOCALE --whats-new TEXT",
			"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
		},
		"update": {
			"asc apps info edit --app APP_ID --locale LOCALE --whats-new TEXT",
			"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
		},
		"localizations": {
			"asc localizations list --app APP_ID --type app-info",
			"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
		},
		"categories":   {"asc apps info relationships view --app APP_ID", "asc categories set --app APP_ID --primary CATEGORY_ID"},
		"category":     {"asc apps info relationships view --app APP_ID", "asc categories set --app APP_ID --primary CATEGORY_ID"},
		"availability": {"asc pricing availability view --app APP_ID"},
	},
	"asc apps info relationships": {
		"set": {"asc categories set --app APP_ID --primary CATEGORY_ID"},
	},
	"asc asset-library": {
		"upload": {"asc asset-library images upload --app APP_ID --file FILE_PATH", "asc asset-library videos upload --app APP_ID --file FILE_PATH"},
		"list":   {"asc asset-library images list --app APP_ID", "asc asset-library videos list --app APP_ID"},
	},
	"asc asset-library placements": {
		"remove": {"asc asset-library placements delete --id PLACEMENT_ID --confirm"},
	},
	"asc asset-library videos": {
		"update": {
			"asc asset-library videos rename --id VIDEO_ID --name NAME",
			"asc asset-library videos set-poster-frame --id VIDEO_ID --time-code 00:00:05:00",
		},
	},
	"asc auth": {
		"whoami":    {"asc auth status", "asc auth doctor"},
		"me":        {"asc auth status", "asc auth doctor"},
		"current":   {"asc auth status", "asc auth doctor"},
		"show":      {"asc auth status", "asc auth doctor"},
		"list":      {"asc auth status", "asc auth switch --name PROFILE"},
		"check":     {"asc auth status --validate", "asc auth doctor"},
		"verify":    {"asc auth status --validate", "asc auth doctor"},
		"validate":  {"asc auth status --validate", "asc auth doctor"},
		"test":      {"asc auth status --validate", "asc auth doctor"},
		"add":       {"asc auth login --name NAME --key-id KEY_ID --issuer-id ISSUER_ID --private-key KEY_PATH", "asc auth init"},
		"setup":     {"asc auth login --name NAME --key-id KEY_ID --issuer-id ISSUER_ID --private-key KEY_PATH", "asc auth init"},
		"configure": {"asc auth login --name NAME --key-id KEY_ID --issuer-id ISSUER_ID --private-key KEY_PATH", "asc auth init"},
	},
	"asc builds": {
		"latest":              {"asc builds info --app APP_ID --latest", "asc builds list --app APP_ID --limit 1"},
		"current":             {"asc builds info --app APP_ID --latest", "asc builds list --app APP_ID --limit 1"},
		"status":              {"asc builds info --app APP_ID --latest", "asc builds wait --app APP_ID --latest"},
		"bundles":             {"asc build-bundles list --build-id BUILD_ID", "asc builds info --build-id BUILD_ID"},
		"build-bundles":       {"asc build-bundles list --build-id BUILD_ID", "asc builds info --build-id BUILD_ID"},
		"localizations":       {"asc builds test-notes list --build-id BUILD_ID", "asc build-localizations list --build-id BUILD_ID"},
		"build-localizations": {"asc builds test-notes list --build-id BUILD_ID", "asc build-localizations list --build-id BUILD_ID"},
		"notes":               {"asc builds test-notes list --build-id BUILD_ID", "asc builds test-notes view --build-id BUILD_ID --locale en-US"},
		"release-notes":       {"asc build-localizations list --build-id BUILD_ID", "asc builds test-notes list --build-id BUILD_ID"},
		"whats-new":           {"asc build-localizations list --build-id BUILD_ID", "asc builds test-notes list --build-id BUILD_ID"},
		"what-to-test":        {"asc builds test-notes list --build-id BUILD_ID", "asc builds test-notes view --build-id BUILD_ID --locale en-US"},
		"distribute":          {"asc publish testflight --app APP_ID --ipa PATH --group GROUP_ID", "asc builds add-groups --build-id BUILD_ID --group GROUP_ID"},
		"publish":             {"asc publish testflight --app APP_ID --ipa PATH --group GROUP_ID", "asc publish appstore --app APP_ID --ipa PATH --version VERSION"},
		"submit":              {"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --confirm", "asc publish appstore --app APP_ID --ipa PATH --version VERSION --submit --confirm"},
		"attach":              {"asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"link":                {"asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"delete":              {"asc builds expire --build-id BUILD_ID --confirm"},
		"remove":              {"asc builds expire --build-id BUILD_ID --confirm", "asc builds remove-groups --build-id BUILD_ID --group GROUP_ID --confirm"},
		"rm":                  {"asc builds expire --build-id BUILD_ID --confirm", "asc builds remove-groups --build-id BUILD_ID --group GROUP_ID --confirm"},
		"testers":             {"asc builds individual-testers list --build-id BUILD_ID", "asc builds individual-testers add --build-id BUILD_ID --tester TESTER_ID"},

		"beta-build-localizations": {"asc builds test-notes list --build-id BUILD_ID"},
		"beta-details":             {"asc builds info --build-id BUILD_ID --include buildBetaDetail", "asc testflight review view --app APP_ID"},
		"beta-detail":              {"asc builds info --build-id BUILD_ID --include buildBetaDetail", "asc testflight review view --app APP_ID"},
		"details":                  {"asc builds info --build-id BUILD_ID --include buildBetaDetail", "asc builds build-beta-detail view --build-id BUILD_ID"},
		"inspect":                  {"asc builds info --build-id BUILD_ID", "asc builds info --app APP_ID --latest"},
		"verify":                   {"asc builds info --build-id BUILD_ID", "asc builds wait --app APP_ID --latest"},
		"check":                    {"asc builds info --build-id BUILD_ID", "asc builds wait --app APP_ID --latest"},

		"builds":       {"asc builds list --app APP_ID", "asc builds info --app APP_ID --latest"},
		"encryption":   {"asc encryption declarations list --app APP_ID --build-id BUILD_ID"},
		"next":         {"asc builds next-build-number --app APP_ID"},
		"distribution": {"asc publish testflight --app APP_ID --ipa PATH --group GROUP_ID", "asc builds add-groups --build-id BUILD_ID --group GROUP_ID"},
		"testflight":   {"asc publish testflight --app APP_ID --ipa PATH --group GROUP_ID", "asc builds add-groups --build-id BUILD_ID --group GROUP_ID"},
		"pre-release":  {"asc builds pre-release-version view --app APP_ID --latest", "asc testflight pre-release list --app APP_ID"},

		"get-encryption-declaration": {"asc encryption declarations list --app APP_ID --build-id BUILD_ID"},
		"create":                     {"asc builds upload --app APP_ID --ipa IPA_PATH"},
		"compliance":                 {"asc builds info --build-id BUILD_ID", "asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=TRUE_OR_FALSE"},
		"export-compliance":          {"asc builds info --build-id BUILD_ID", "asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=TRUE_OR_FALSE"},
		"add-to-group":               {"asc builds add-groups --build-id BUILD_ID --group GROUP_ID"},
		"beta-review":                {"asc testflight review submissions list --build-id BUILD_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
		"crashes":                    {"asc testflight crashes list --app APP_ID --build-id BUILD_ID"},
		"feedback":                   {"asc testflight feedback list --app APP_ID --build-id BUILD_ID"},
		"submit-for-review":          {"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --confirm"},

		"assign":         {"asc builds add-groups --build-id BUILD_ID --group GROUP_ID --dry-run", "asc versions view --version-id VERSION_ID --include-build", "asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"find":           {"asc builds list --app APP_ID --build-number BUILD_NUMBER"},
		"search":         {"asc builds list --app APP_ID --build-number BUILD_NUMBER"},
		"next-number":    {"asc builds next-build-number --app APP_ID"},
		"release":        {"asc builds add-groups --build-id BUILD_ID --group GROUP_ID --dry-run", "asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --dry-run"},
		"set-encryption": {"asc builds info --build-id BUILD_ID", "asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=TRUE_OR_FALSE"},
		"file-sizes":     {"asc build-bundles list --build-id BUILD_ID", "asc build-bundles file-sizes list --id BUILD_BUNDLE_ID --paginate"},
		"sizes":          {"asc build-bundles list --build-id BUILD_ID", "asc build-bundles file-sizes list --id BUILD_BUNDLE_ID --paginate"},
	},
	"asc builds uploads": {
		"create": {"asc builds upload --app APP_ID --ipa IPA_PATH"},
	},
	"asc builds uploads files": {
		"create": {"asc builds upload --app APP_ID --ipa IPA_PATH"},
	},
	"asc builds test-notes": {
		"set": {
			"asc builds test-notes update --build-id BUILD_ID --locale LOCALE --whats-new TEXT",
			"asc builds test-notes create --build-id BUILD_ID --locale LOCALE --whats-new TEXT",
		},
	},
	"asc bundle-ids capabilities": {
		"enable": {"asc bundle-ids capabilities add --bundle BUNDLE_RESOURCE_ID --capability CAPABILITY_TYPE"},
		"view":   {"asc bundle-ids capabilities list --bundle BUNDLE_RESOURCE_ID"},
		"create": {"asc bundle-ids capabilities add --bundle BUNDLE_RESOURCE_ID --capability CAPABILITY_TYPE"},
	},
	"asc bundle-ids profiles": {
		"view": {"asc bundle-ids profiles list --id BUNDLE_ID", "asc profiles view --id PROFILE_ID"},
	},
	"asc certificates": {
		"download": {"asc certificates view --id CERT_ID", "asc signing fetch --bundle-id BUNDLE_ID --profile-type IOS_APP_STORE --output ./signing"},
	},
	"asc devices": {
		"disable": {"asc devices update --id DEVICE_ID --status DISABLED"},
		"enable":  {"asc devices update --id DEVICE_ID --status ENABLED"},
	},
	"asc docs": {
		"search": {"asc search --output json QUERY", "asc docs list"},
	},
	"asc encryption": {
		"list": {"asc encryption declarations list --app APP_ID"},
	},
	"asc finance": {
		"sales": {"asc analytics sales --vendor VENDOR_NUMBER --type SALES --subtype SUMMARY --frequency DAILY"},
	},
	"asc game-center achievements v2": {
		"create": {"asc game-center achievements create --app APP_ID --reference-name NAME --vendor-id VENDOR_ID --points POINTS --v2"},
	},
	"asc iap": {
		"add": {"asc iap create --app APP_ID --product-id PRODUCT_ID --ref-name NAME --type TYPE"},
		"images": {
			"asc iap versions list --iap-id IAP_ID",
			"asc iap versions images list --version-id VERSION_ID",
			"asc iap versions images create --version-id VERSION_ID --file FILE_PATH",
		},
		"localization": {
			"asc iap versions list --iap-id IAP_ID",
			"asc iap versions localizations list --version-id VERSION_ID",
			"asc iap versions localizations create --version-id VERSION_ID --locale LOCALE --name NAME",
		},
		"prices":       {"asc iap pricing summary --app APP_ID"},
		"price-points": {"asc iap pricing price-points list --iap-id IAP_ID"},
		"submit": {
			"asc review submissions-create --app APP_ID --platform IOS",
			"asc iap versions submit --version-id IAP_VERSION_ID --submission SUBMISSION_ID --confirm",
			"asc review submissions-submit --id SUBMISSION_ID --confirm",
		},
		"set-price":      {"asc iap pricing schedules view --iap-id IAP_ID --include manualPrices", "asc iap pricing schedules create --iap-id IAP_ID --base-territory TERRITORY --price PRICE"},
		"price-schedule": {"asc iap pricing schedules view --iap-id IAP_ID --include manualPrices"},
		"territories":    {"asc iap pricing availability view --iap-id IAP_ID", "asc iap pricing availabilities available-territories --iap-id IAP_ID --paginate"},

		"delete-localization": {"asc iap versions list --iap-id IAP_ID", "asc iap versions localizations list --version-id VERSION_ID", "asc iap versions localizations delete --localization-id LOCALIZATION_ID --confirm"},
		"offers":              {"asc iap offer-codes list --iap-id IAP_ID"},
		"products":            {"asc iap list --app APP_ID"},
		"publish":             {"asc review submissions-create --app APP_ID --platform IOS", "asc iap versions submit --version-id IAP_VERSION_ID --submission SUBMISSION_ID --confirm", "asc review submissions-submit --id SUBMISSION_ID --confirm"},
		"review-submit":       {"asc review submissions-create --app APP_ID --platform IOS", "asc iap versions submit --version-id IAP_VERSION_ID --submission SUBMISSION_ID --confirm", "asc review submissions-submit --id SUBMISSION_ID --confirm"},
		"status":              {"asc iap view --id IAP_ID", "asc iap versions list --iap-id IAP_ID"},
		"remove-from-sale":    {"asc iap pricing availability view --iap-id IAP_ID"},
	},
	"asc iap offer-codes": {
		"deactivate": {"asc iap offer-codes update --offer-code-id OFFER_CODE_ID --active false"},
	},
	"asc iap pricing": {
		"view": {
			"asc iap pricing summary --iap-id IAP_ID",
			"asc iap pricing schedules view --iap-id IAP_ID",
			"asc iap pricing price-points list --iap-id IAP_ID",
		},
		"list": {
			"asc iap pricing summary --iap-id IAP_ID",
			"asc iap pricing schedules view --iap-id IAP_ID",
			"asc iap pricing price-points list --iap-id IAP_ID",
		},
		"get": {
			"asc iap pricing summary --iap-id IAP_ID",
			"asc iap pricing schedules view --iap-id IAP_ID",
			"asc iap pricing price-points list --iap-id IAP_ID",
		},
		"show": {
			"asc iap pricing summary --iap-id IAP_ID",
			"asc iap pricing schedules view --iap-id IAP_ID",
			"asc iap pricing price-points list --iap-id IAP_ID",
		},
		"set": {
			"asc iap pricing schedules view --iap-id IAP_ID --include manualPrices",
			"asc iap pricing price-points list --iap-id IAP_ID",
			"asc iap pricing schedules create --iap-id IAP_ID --base-territory TERRITORY --price PRICE",
		},
		"update": {
			"asc iap pricing schedules view --iap-id IAP_ID --include manualPrices",
			"asc iap pricing price-points list --iap-id IAP_ID",
		},
		"schedule": {
			"asc iap pricing schedules view --iap-id IAP_ID",
			"asc iap pricing schedules create --iap-id IAP_ID --base-territory TERRITORY --price PRICE",
		},
	},
	"asc iap pricing availability": {
		"territory-availabilities": {
			"asc iap pricing availability view --iap-id IAP_ID",
			"asc iap pricing availabilities available-territories --id AVAILABILITY_ID",
		},
		"territories": {
			"asc iap pricing availability view --iap-id IAP_ID",
			"asc iap pricing availabilities available-territories --iap-id IAP_ID --paginate",
		},
	},
	"asc iap pricing schedules": {
		"set":    {"asc iap pricing schedules view --iap-id IAP_ID --include manualPrices", "asc iap pricing schedules create --iap-id IAP_ID --base-territory TERRITORY --price PRICE"},
		"edit":   {"asc iap pricing schedules view --iap-id IAP_ID --include manualPrices"},
		"update": {"asc iap pricing schedules view --iap-id IAP_ID --include manualPrices"},
	},
	"asc iap versions": {
		"update": {
			"asc iap versions localizations update --localization-id LOCALIZATION_ID --name NAME",
			"asc iap versions images create --version-id VERSION_ID --file FILE_PATH",
			"asc iap update --id IAP_ID --ref-name NAME",
		},
		"status": {"asc iap versions view --version-id VERSION_ID"},
		"delete": {"asc iap versions view --version-id VERSION_ID"},
	},
	"asc localizations": {
		"edit": {
			"asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION",
			"asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE",
		},
		"add":         {"asc localizations create --version VERSION_ID --locale LOCALE"},
		"remove":      {"asc localizations list --version VERSION_ID", "asc localizations delete --version VERSION_ID --locale LOCALE --dry-run"},
		"screenshots": {"asc localizations screenshot-sets list --localization-id LOCALIZATION_ID", "asc screenshots list --version-localization VERSION_LOCALIZATION_ID"},
		"version":     {"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION"},
		"pull":        {"asc localizations download --version VERSION_ID --path ./localizations", "asc localizations download --app APP_ID --type app-info --path ./localizations"},
		"export":      {"asc localizations download --version VERSION_ID --path ./localizations", "asc localizations download --app APP_ID --type app-info --path ./localizations"},
		"push":        {"asc localizations upload --version VERSION_ID --path ./localizations --dry-run", "asc localizations upload --version VERSION_ID --path ./localizations"},
		"import":      {"asc localizations upload --version VERSION_ID --path ./localizations --dry-run", "asc localizations upload --version VERSION_ID --path ./localizations"},
		"sync":        {"asc localizations upload --version VERSION_ID --path ./localizations --dry-run", "asc localizations upload --version VERSION_ID --path ./localizations"},
		"app-info":    {"asc localizations list --app APP_ID --type app-info"},
		"languages":   {"asc localizations supported-locales --version VERSION_ID"},
	},
	"asc metadata": {
		"diff":     {"asc metadata plan --app APP_ID --version VERSION --dir ./metadata"},
		"get":      {"asc metadata pull --app APP_ID --version VERSION --dir ./metadata", "asc apps info view --app APP_ID"},
		"fetch":    {"asc metadata pull --app APP_ID --version VERSION --dir ./metadata", "asc apps info view --app APP_ID"},
		"download": {"asc metadata pull --app APP_ID --version VERSION --dir ./metadata", "asc apps info view --app APP_ID"},
		"show":     {"asc metadata pull --app APP_ID --version VERSION --dir ./metadata", "asc apps info view --app APP_ID"},
		"view":     {"asc metadata pull --app APP_ID --version VERSION --dir ./metadata", "asc apps info view --app APP_ID"},
		"set":      {"asc metadata push --app APP_ID --version VERSION --dir ./metadata --confirm", "asc metadata validate --dir ./metadata"},
		"update":   {"asc metadata push --app APP_ID --version VERSION --dir ./metadata --confirm", "asc metadata validate --dir ./metadata"},
		"upload":   {"asc metadata push --app APP_ID --version VERSION --dir ./metadata --confirm", "asc metadata validate --dir ./metadata"},

		"localizations-for-version": {"asc localizations list --version VERSION_ID"},
		"export":                    {"asc metadata pull --app APP_ID --version VERSION --dir ./metadata"},
		"import":                    {"asc metadata plan --app APP_ID --version VERSION --dir ./metadata", "asc metadata push --app APP_ID --version VERSION --dir ./metadata --confirm"},
		"sync":                      {"asc metadata plan --app APP_ID --version VERSION --dir ./metadata", "asc metadata push --app APP_ID --version VERSION --dir ./metadata --confirm"},
		"check":                     {"asc metadata validate --dir ./metadata"},
		"lint":                      {"asc metadata validate --dir ./metadata"},
		"create":                    {"asc metadata init --dir ./metadata"},
		"generate":                  {"asc metadata init --dir ./metadata"},
		"description":               {"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION"},
		"subtitle":                  {"asc localizations list --app APP_ID --type app-info", "asc localizations update --app APP_ID --type app-info --locale LOCALE --subtitle SUBTITLE"},
	},
	"asc pricing": {
		"view": {"asc pricing current --app APP_ID", "asc pricing availability view --app APP_ID"},
		"list": {"asc pricing current --app APP_ID", "asc pricing schedule view --app APP_ID"},
		"edit": {"asc pricing schedule edit --app APP_ID --price-point PRICE_POINT_ID --start-date YYYY-MM-DD --confirm"},
		"set": {
			"asc pricing current --app APP_ID",
			"asc pricing schedule edit --app APP_ID --price-point PRICE_POINT_ID --start-date YYYY-MM-DD --confirm",
			"asc pricing schedule create --app APP_ID --free --base-territory TERRITORY",
		},
		"create": {"asc pricing current --app APP_ID", "asc pricing schedule create --app APP_ID --price-point PRICE_POINT_ID --base-territory TERRITORY"},
		"update": {"asc pricing current --app APP_ID", "asc pricing schedule edit --app APP_ID --price-point PRICE_POINT_ID --start-date YYYY-MM-DD --confirm"},
		"add":    {"asc pricing current --app APP_ID", "asc pricing schedule edit --app APP_ID --price-point PRICE_POINT_ID --start-date YYYY-MM-DD --confirm"},
		"change": {"asc pricing current --app APP_ID", "asc pricing schedule edit --app APP_ID --price-point PRICE_POINT_ID --start-date YYYY-MM-DD --confirm"},
		"free":   {"asc pricing current --app APP_ID", "asc pricing schedule create --app APP_ID --free --base-territory TERRITORY"},
	},
	"asc pricing availability": {
		"set": {
			"asc pricing availability edit --app APP_ID --territory TERRITORIES --available true",
			"asc pricing availability create --app APP_ID --territory TERRITORIES --available true --available-in-new-territories true",
		},
		"list": {
			"asc pricing availability view --app APP_ID",
			"asc pricing availability territory-availabilities --app APP_ID",
		},
		"enable":                {"asc pricing availability edit --app APP_ID --territory TERRITORIES --available true"},
		"add-territory":         {"asc pricing availability edit --app APP_ID --territory TERRITORIES --available true"},
		"disable":               {"asc pricing availability edit --app APP_ID --territory TERRITORIES --available false"},
		"remove-territory":      {"asc pricing availability edit --app APP_ID --territory TERRITORIES --available false"},
		"available-territories": {"asc pricing availability territory-availabilities --app APP_ID"},
	},
	"asc pricing price-points": {
		"list": {"asc pricing price-points --app APP_ID"},
	},
	"asc pricing schedule": {
		"list": {"asc pricing schedule view --app APP_ID", "asc pricing current --app APP_ID"},
	},
	"asc pricing territories": {
		"set":  {"asc pricing availability territory-availabilities --app APP_ID", "asc pricing availability edit --app APP_ID --territory TERRITORIES --available true"},
		"edit": {"asc pricing availability territory-availabilities --app APP_ID", "asc pricing availability edit --app APP_ID --territory TERRITORIES --available true"},
	},
	"asc product-pages": {
		"list": {"asc product-pages custom-pages list --app APP_ID", "asc product-pages experiments list --version-id VERSION_ID"},
	},
	"asc profiles local": {
		"delete": {"asc profiles local list", "asc profiles local clean --expired --dry-run"},
		"remove": {"asc profiles local list", "asc profiles local clean --expired --dry-run"},
		"rm":     {"asc profiles local list", "asc profiles local clean --expired --dry-run"},
	},
	"asc release": {
		"run": {"asc release stage --app APP_ID --version VERSION --build-id BUILD_ID --copy-metadata-from PREVIOUS_VERSION --dry-run", "asc publish appstore --app APP_ID --ipa PATH --version VERSION --submit --confirm"},
	},
	"asc review": {
		"cancel":             {"asc review submissions-cancel --id SUBMISSION_ID --confirm", "asc review submissions list --app APP_ID"},
		"get":                {"asc review status --app APP_ID", "asc review details-get --app APP_ID"},
		"info":               {"asc review status --app APP_ID", "asc review details-get --app APP_ID"},
		"view":               {"asc review status --app APP_ID", "asc review details-get --app APP_ID"},
		"age-rating":         {"asc age-rating view --app APP_ID"},
		"update":             {"asc review details-update --id DETAIL_ID --notes TEXT"},
		"submit-for-review":  {"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --confirm"},
		"state":              {"asc review status --app APP_ID", "asc review doctor --app APP_ID"},
		"check":              {"asc review status --app APP_ID", "asc review doctor --app APP_ID"},
		"list":               {"asc review history --app APP_ID", "asc review submissions list --app APP_ID"},
		"attachments":        {"asc review attachments-list --review-detail DETAIL_ID", "asc review attachments-get --id ATTACHMENT_ID", "asc review attachments-upload --review-detail DETAIL_ID --file FILE_PATH"},
		"details-show":       {"asc review details-get --app APP_ID"},
		"withdraw":           {"asc review submissions-cancel --id SUBMISSION_ID --confirm", "asc review submissions list --app APP_ID"},
		"cancel-submission":  {"asc review submissions-cancel --id SUBMISSION_ID --confirm", "asc review submissions list --app APP_ID"},
		"create-submission":  {"asc review submissions-create --app APP_ID --platform IOS"},
		"submission-items":   {"asc review items list --submission SUBMISSION_ID"},
		"notes":              {"asc review details-get --app APP_ID", "asc review details-update --version-id VERSION_ID --notes NOTES"},
		"contact":            {"asc review details-get --app APP_ID"},
		"demo-account":       {"asc review details-get --app APP_ID"},
		"information":        {"asc review details-get --app APP_ID"},
		"review-information": {"asc review details-get --app APP_ID"},
		"rejection":          {"asc web review show --app APP_ID --apple-id EMAIL"},
		"rejection-reasons":  {"asc web review show --app APP_ID --apple-id EMAIL"},
		"resolution-center":  {"asc web review show --app APP_ID --apple-id EMAIL"},

		"messages":   {"asc web review show --app APP_ID --apple-id EMAIL", "asc web review threads --app APP_ID"},
		"threads":    {"asc web review threads --app APP_ID"},
		"rejections": {"asc web review show --app APP_ID --apple-id EMAIL"},
		"resolution": {"asc web review show --app APP_ID --apple-id EMAIL"},
		"reply":      {"asc web review threads --app APP_ID", "asc web review reply --app APP_ID --thread-id THREAD_ID --message MESSAGE --confirm", "asc reviews list --app APP_ID --only-unresponded"},
		"show":       {"asc review status --app APP_ID", "asc review details-get --app APP_ID"},

		"details-plan":           {"asc review details plan --version-id VERSION_ID --file FILE_PATH"},
		"details-set":            {"asc review details plan --version-id VERSION_ID --file FILE_PATH", "asc review details set --version-id VERSION_ID --file FILE_PATH"},
		"details-view":           {"asc review details-get --app APP_ID", "asc review details-for-version --version-id VERSION_ID"},
		"submissions-items-list": {"asc review items list --submission SUBMISSION_ID"},
		"attach":                 {"asc review details-get --app APP_ID", "asc review attachments-upload --review-detail DETAIL_ID --file FILE_PATH"},
		"attachments-add":        {"asc review details-get --app APP_ID", "asc review attachments-upload --review-detail DETAIL_ID --file FILE_PATH"},
		"attachments-create":     {"asc review details-get --app APP_ID", "asc review attachments-upload --review-detail DETAIL_ID --file FILE_PATH"},
		"upload-attachment":      {"asc review details-get --app APP_ID", "asc review attachments-upload --review-detail DETAIL_ID --file FILE_PATH"},
		"details-info":           {"asc review details-get --app APP_ID"},
		"details-list":           {"asc review details-get --app APP_ID"},
		"submissions-show":       {"asc review submissions-get --id SUBMISSION_ID"},
		"submissions-view":       {"asc review submissions-get --id SUBMISSION_ID"},
		"set-details":            {"asc review details plan --version-id VERSION_ID --file FILE_PATH", "asc review details set --version-id VERSION_ID --file FILE_PATH"},
	},
	"asc review details": {
		"apply": {"asc review details set --version-id VERSION_ID --file FILE_PATH", "asc review details plan --version-id VERSION_ID --file FILE_PATH"},
		"list":  {"asc review details-get --app APP_ID", "asc review details-get --version-id VERSION_ID"},
	},
	"asc review items": {
		"get":  {"asc review items list --submission SUBMISSION_ID"},
		"show": {"asc review items list --submission SUBMISSION_ID"},
	},
	"asc review submissions": {
		"items":      {"asc review items list --submission SUBMISSION_ID"},
		"list-items": {"asc review items list --submission SUBMISSION_ID"},
	},
	"asc screenshots": {
		"add":    {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type IPHONE_65", "asc screenshots plan --app APP_ID --version VERSION"},
		"create": {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type IPHONE_65"},
		"push":   {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type IPHONE_65", "asc screenshots plan --app APP_ID --version VERSION"},
		"put":    {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type IPHONE_65", "asc screenshots plan --app APP_ID --version VERSION"},
		"get":    {"asc screenshots list --app APP_ID --version VERSION --locale LOCALE", "asc screenshots download --id SCREENSHOT_ID --output ./screenshot.png"},
		"show":   {"asc screenshots list --app APP_ID --version VERSION --locale LOCALE", "asc screenshots download --id SCREENSHOT_ID --output ./screenshot.png"},
		"view":   {"asc screenshots list --app APP_ID --version VERSION --locale LOCALE", "asc screenshots download --id SCREENSHOT_ID --output ./screenshot.png"},

		"check":        {"asc screenshots list --app APP_ID --version VERSION", "asc screenshots validate --path PATH --device-type IPHONE_65"},
		"sets":         {"asc screenshots list --version-localization VERSION_LOCALIZATION_ID"},
		"sync":         {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --dry-run", "asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --confirm"},
		"replace":      {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --dry-run", "asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --confirm"},
		"update":       {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --dry-run", "asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --confirm"},
		"diff":         {"asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --dry-run", "asc screenshots upload --app APP_ID --version VERSION --path DIR --device-type DEVICE_TYPE --replace --confirm"},
		"pull":         {"asc screenshots download --version-localization VERSION_LOCALIZATION_ID --output-dir ./screenshots"},
		"export":       {"asc screenshots download --version-localization VERSION_LOCALIZATION_ID --output-dir ./screenshots"},
		"device-types": {"asc screenshots sizes --all"},
	},
	"asc sandbox": {
		"delete": {"asc web sandbox delete --id SANDBOX_ACCOUNT_ID --confirm"},
		"testers": {
			"asc sandbox list",
			"asc sandbox view --id SANDBOX_TESTER_ID",
			"asc web sandbox create --first-name FIRST_NAME --last-name LAST_NAME --email EMAIL --password PASSWORD --territory USA",
		},
	},
	"asc signing": {
		"setup": {
			"asc signing fetch --bundle-id BUNDLE_ID --profile-type IOS_APP_STORE --create-missing --create-missing-certificate --identity-password-file PASSWORD_FILE",
			"asc signing sync push --bundle-id BUNDLE_ID --profile-type IOS_APP_STORE --repo REPO_URL --password-file PASSWORD_FILE",
		},
		"profiles": {"asc profiles list", "asc signing fetch --bundle-id BUNDLE_ID --profile-type IOS_APP_STORE --output ./signing"},
	},
	"asc storekit auth": {
		"list": {"asc storekit auth status"},
	},
	"asc storekit": {
		"keys": {"asc storekit auth status"},
	},
	"asc notarization": {
		"history": {"asc notarization list"},
		"info":    {"asc notarization status --id SUBMISSION_ID", "asc notarization log --id SUBMISSION_ID"},
	},
	"asc subscriptions": {
		"add": {
			"asc subscriptions create --group-id GROUP_ID --reference-name NAME --product-id PRODUCT_ID --subscription-period PERIOD",
		},
		"images": {
			"asc subscriptions versions list --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions versions images list --version-id VERSION_ID",
			"asc subscriptions versions images upload --version-id VERSION_ID --file FILE_PATH",
		},
		"submit": {
			"asc review submissions-create --app APP_ID --platform IOS",
			"asc review items add --submission SUBMISSION_ID --item-type subscriptionVersions --item-id SUBSCRIPTION_VERSION_ID",
			"asc review submissions-submit --id SUBMISSION_ID --confirm",
		},
		"set-price":         {"asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY", "asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
		"localization":      {"asc subscriptions versions list --subscription-id SUBSCRIPTION_ID", "asc subscriptions versions localizations list --version-id VERSION_ID"},
		"review-screenshot": {"asc subscriptions review screenshots view --subscription-id SUBSCRIPTION_ID", "asc subscriptions review screenshots create --subscription-id SUBSCRIPTION_ID --file FILE_PATH"},
		"screenshot":        {"asc subscriptions review screenshots view --subscription-id SUBSCRIPTION_ID", "asc subscriptions review screenshots create --subscription-id SUBSCRIPTION_ID --file FILE_PATH"},
		"territories":       {"asc subscriptions pricing availability available-territories --subscription-id SUBSCRIPTION_ID"},
		"submit-for-review": {"asc review submissions-create --app APP_ID --platform IOS", "asc review items add --submission SUBMISSION_ID --item-type subscriptionVersions --item-id SUBSCRIPTION_VERSION_ID", "asc review submissions-submit --id SUBMISSION_ID --confirm"},

		"remove-from-sale": {"asc subscriptions pricing plan-availability show --subscription-id SUBSCRIPTION_ID", "asc web subscriptions availability remove-from-sale --subscription-id SUBSCRIPTION_ID --confirm"},
		"validate":         {"asc validate subscriptions --app APP_ID"},
	},
	"asc subscriptions groups": {
		"add":           {"asc subscriptions groups create --app APP_ID --reference-name NAME", "asc subscriptions groups list --app APP_ID"},
		"new":           {"asc subscriptions groups create --app APP_ID --reference-name NAME", "asc subscriptions groups list --app APP_ID"},
		"create-group":  {"asc subscriptions groups create --app APP_ID --reference-name NAME", "asc subscriptions groups list --app APP_ID"},
		"submit":        {"asc review submissions-create --app APP_ID --platform IOS", "asc review items add --submission SUBMISSION_ID --item-type subscriptionGroupVersions --item-id GROUP_VERSION_ID", "asc review submissions-submit --id SUBMISSION_ID --confirm"},
		"subscriptions": {"asc subscriptions list --group-id GROUP_ID"},
	},
	"asc subscriptions offers": {
		"list": {
			"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions offers promotional list --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions offers offer-codes list --subscription-id SUBSCRIPTION_ID",
		},
		"get": {
			"asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions offers promotional list --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions offers offer-codes list --subscription-id SUBSCRIPTION_ID",
		},
	},
	"asc subscriptions pricing": {
		"view": {
			"asc subscriptions pricing summary --app APP_ID",
			"asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions pricing availability view --subscription-id SUBSCRIPTION_ID",
		},
		"list": {
			"asc subscriptions pricing summary --app APP_ID",
			"asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID",
		},
		"set":         {"asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY", "asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
		"update":      {"asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY", "asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
		"edit":        {"asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY", "asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
		"create":      {"asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY", "asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
		"set-price":   {"asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY", "asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
		"get":         {"asc subscriptions pricing summary --app APP_ID", "asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID"},
		"schedule":    {"asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID"},
		"schedules":   {"asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID", "asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY", "asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
		"territories": {"asc subscriptions pricing availability available-territories --subscription-id SUBSCRIPTION_ID"},
	},
	"asc subscriptions pricing availability": {
		"list": {
			"asc subscriptions pricing availability view --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions pricing availability available-territories --subscription-id SUBSCRIPTION_ID",
		},
		"territories": {"asc subscriptions pricing availability available-territories --subscription-id SUBSCRIPTION_ID"},
	},
	"asc subscriptions pricing plan-availability": {
		"view": {
			"asc subscriptions pricing plan-availability show --subscription-id SUBSCRIPTION_ID",
			"asc subscriptions pricing plan-availability available-territories --plan-availability-id PLAN_AVAILABILITY_ID --paginate",
		},
	},
	"asc subscriptions pricing prices": {
		"update":   {"asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --price PRICE --territory TERRITORY"},
		"equalize": {"asc subscriptions pricing equalize --subscription-id SUBSCRIPTION_ID --base-price PRICE --dry-run"},
	},
	"asc subscriptions review": {
		"submit": {
			"asc review submissions-create --app APP_ID --platform IOS",
			"asc review items add --submission SUBMISSION_ID --item-type subscriptionVersions --item-id SUBSCRIPTION_VERSION_ID",
			"asc review submissions-submit --id SUBMISSION_ID --confirm",
		},
		"submit-group": {
			"asc review submissions-create --app APP_ID --platform IOS",
			"asc review items add --submission SUBMISSION_ID --item-type subscriptionGroupVersions --item-id GROUP_VERSION_ID",
			"asc review submissions-submit --id SUBMISSION_ID --confirm",
		},
		"upload": {"asc subscriptions review screenshots create --subscription-id SUBSCRIPTION_ID --file FILE_PATH"},
		"create": {"asc subscriptions review screenshots create --subscription-id SUBSCRIPTION_ID --file FILE_PATH"},
		"add":    {"asc subscriptions review screenshots create --subscription-id SUBSCRIPTION_ID --file FILE_PATH"},
		"view":   {"asc subscriptions review screenshots view --subscription-id SUBSCRIPTION_ID"},
		"list":   {"asc subscriptions review screenshots view --subscription-id SUBSCRIPTION_ID"},
	},
	"asc subscriptions review screenshots": {
		"upload": {"asc subscriptions review screenshots create --subscription-id SUBSCRIPTION_ID --file FILE_PATH"},
		"add":    {"asc subscriptions review screenshots create --subscription-id SUBSCRIPTION_ID --file FILE_PATH"},
	},
	"asc subscriptions versions images": {
		"create": {"asc subscriptions versions images upload --version-id VERSION_ID --file FILE_PATH"},
	},
	"asc testflight": {
		"upload":     {"asc publish testflight --app APP_ID --ipa IPA_PATH --group GROUP_NAME", "asc builds upload --app APP_ID --ipa IPA_PATH"},
		"publish":    {"asc publish testflight --app APP_ID --ipa IPA_PATH --group GROUP_NAME", "asc builds upload --app APP_ID --ipa IPA_PATH"},
		"distribute": {"asc publish testflight --app APP_ID --ipa IPA_PATH --group GROUP_NAME", "asc builds upload --app APP_ID --ipa IPA_PATH"},
		"submit":     {"asc testflight review submit --build-id BUILD_ID --confirm"},
		"invite": {
			"asc testflight testers add --app APP_ID --email EMAIL --group GROUP_NAME",
			"asc testflight groups add-testers --group GROUP_ID --email EMAIL",
		},
		"build-localizations": {"asc builds test-notes list --build-id BUILD_ID"},
		"test-notes":          {"asc builds test-notes list --build-id BUILD_ID", "asc builds test-notes update --build-id BUILD_ID --locale LOCALE --whats-new TEXT", "asc builds test-notes create --build-id BUILD_ID --locale LOCALE --whats-new TEXT"},
		"whats-new":           {"asc builds test-notes list --build-id BUILD_ID", "asc builds test-notes update --build-id BUILD_ID --locale LOCALE --whats-new TEXT", "asc builds test-notes create --build-id BUILD_ID --locale LOCALE --whats-new TEXT"},
		"beta-review":         {"asc testflight review view --app APP_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
		"beta-app-review":     {"asc testflight review view --app APP_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
		"app-review":          {"asc testflight review view --app APP_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
		"test-info":           {"asc testflight app-localizations list --app APP_ID", "asc testflight review view --app APP_ID"},
		"test-information":    {"asc testflight app-localizations list --app APP_ID", "asc testflight review view --app APP_ID"},
		"license-agreement":   {"asc testflight agreements view --app APP_ID"},
		"public-link":         {"asc testflight groups list --app APP_ID", "asc testflight groups edit --id GROUP_ID --public-link-enabled", "asc testflight metrics public-link --group GROUP_ID"},
		"notify":              {"asc testflight notifications send --build-id BUILD_ID"},
		"screenshots":         {"asc testflight feedback list --app APP_ID --include-screenshots"},
		"add-tester":          {"asc testflight testers add --app APP_ID --email EMAIL --group GROUP_NAME", "asc testflight groups add-testers --group GROUP_ID --email EMAIL"},
		"localization":        {"asc testflight app-localizations list --app APP_ID"},
		"crash-logs":          {"asc testflight crashes list --app APP_ID --output json", "asc testflight crashes log --submission-id SUBMISSION_ID"},

		"add":    {"asc testflight groups list --app APP_ID", "asc testflight testers add --app APP_ID --email EMAIL --group GROUP_NAME", "asc builds add-groups --build-id BUILD_ID --group GROUP_ID --dry-run"},
		"list":   {"asc testflight groups list --app APP_ID", "asc testflight testers list --app APP_ID", "asc builds list --app APP_ID"},
		"notes":  {"asc builds test-notes list --build-id BUILD_ID", "asc builds test-notes update --build-id BUILD_ID --locale LOCALE --whats-new TEXT", "asc builds test-notes create --build-id BUILD_ID --locale LOCALE --whats-new TEXT"},
		"status": {"asc testflight review submissions list --app APP_ID", "asc builds info --app APP_ID --latest --include buildBetaDetail"},

		"review-submissions": {"asc testflight review submissions list --app APP_ID"},
		"reviews":            {"asc testflight review submissions list --app APP_ID"},
	},
	"asc testflight app-localizations": {
		"edit": {"asc testflight app-localizations update --id LOCALIZATION_ID --description DESCRIPTION", "asc testflight app-localizations list --app APP_ID"},
		"set":  {"asc testflight app-localizations list --app APP_ID", "asc testflight app-localizations update --id LOCALIZATION_ID --description DESCRIPTION"},
	},
	"asc testflight crashes": {
		"download": {"asc testflight crashes log --submission-id SUBMISSION_ID"},
	},
	"asc testflight feedback": {
		"crashes":     {"asc testflight crashes list --app APP_ID"},
		"screenshots": {"asc testflight feedback list --app APP_ID --include-screenshots"},
	},
	"asc testflight testers": {
		"create":            {"asc testflight testers add --app APP_ID --email EMAIL --group GROUP_NAME"},
		"new":               {"asc testflight testers add --app APP_ID --email EMAIL --group GROUP_NAME"},
		"find":              {"asc testflight testers list --app APP_ID --email EMAIL"},
		"search":            {"asc testflight testers list --app APP_ID --email EMAIL"},
		"add-to-group":      {"asc testflight testers add-groups --id TESTER_ID --group GROUP_ID"},
		"remove-from-group": {"asc testflight testers remove-groups --id TESTER_ID --group GROUP_ID --confirm"},
		"resend":            {"asc testflight testers invite --app APP_ID --email EMAIL"},
		"reinvite":          {"asc testflight testers invite --app APP_ID --email EMAIL"},
		"resend-invitation": {"asc testflight testers invite --app APP_ID --email EMAIL"},
		"resend-invite":     {"asc testflight testers invite --app APP_ID --email EMAIL"},
	},
	"asc testflight review": {
		"update":  {"asc testflight review edit --id DETAIL_ID --notes TEXT", "asc testflight review view --app APP_ID"},
		"details": {"asc testflight review view --app APP_ID", "asc builds info --build-id BUILD_ID --include betaAppReviewSubmission"},
		"list":    {"asc testflight review view --app APP_ID", "asc testflight review submissions list --build-id BUILD_ID"},
		"create":  {"asc testflight review submit --build-id BUILD_ID --confirm"},
		"status":  {"asc testflight review submissions list --app APP_ID", "asc testflight review submissions list --build-id BUILD_ID"},
	},
	"asc users invites": {
		"delete": {"asc users invites revoke --id INVITE_ID --confirm"},
		"create": {"asc users invites list", "asc users invite --email EMAIL --first-name FIRST_NAME --last-name LAST_NAME --roles ROLES --visible-app APP_ID --confirm"},
	},
	"asc testflight groups": {
		"add":          {"asc testflight groups create --app APP_ID --name NAME", "asc testflight groups add-testers --group GROUP_ID --email EMAIL"},
		"create-group": {"asc testflight groups create --app APP_ID --name NAME"},
		"new":          {"asc testflight groups create --app APP_ID --name NAME"},
		"update": {
			"asc testflight groups edit --id GROUP_ID --name NAME",
			"asc testflight groups edit --id GROUP_ID --feedback-enabled",
		},
		"invite": {
			"asc testflight groups add-testers --group GROUP_ID --email EMAIL",
			"asc testflight testers add --app APP_ID --email EMAIL --group GROUP_NAME",
		},
		"add-build":          {"asc builds add-groups --build-id BUILD_ID --group GROUP_ID"},
		"add-builds":         {"asc builds add-groups --build-id BUILD_ID --group GROUP_ID"},
		"assign-build":       {"asc builds add-groups --build-id BUILD_ID --group GROUP_ID"},
		"remove-build":       {"asc builds remove-groups --build-id BUILD_ID --group GROUP_ID --confirm"},
		"remove-builds":      {"asc builds remove-groups --build-id BUILD_ID --group GROUP_ID --confirm"},
		"public-link":        {"asc testflight groups view --id GROUP_ID", "asc testflight groups edit --id GROUP_ID --public-link-enabled"},
		"enable-public-link": {"asc testflight groups edit --id GROUP_ID --public-link-enabled"},
		"list-testers":       {"asc testflight groups testers list --group-id GROUP_ID"},
		"users":              {"asc testflight groups testers list --group-id GROUP_ID"},
		"members":            {"asc testflight groups testers list --group-id GROUP_ID"},

		"beta-testers": {"asc testflight groups testers list --group-id GROUP_ID"},
	},
	"asc versions": {
		"latest":              {"asc versions list --app APP_ID --latest", "asc versions view --version-id VERSION_ID"},
		"current":             {"asc versions list --app APP_ID --latest", "asc versions view --version-id VERSION_ID"},
		"details":             {"asc versions view --version-id VERSION_ID"},
		"status":              {"asc versions list --app APP_ID", "asc review status --app APP_ID"},
		"validate":            {"asc validate --app APP_ID --version VERSION --platform IOS", "asc validate --app APP_ID --version-id VERSION_ID"},
		"get-build":           {"asc versions view --version-id VERSION_ID --include-build", "asc builds info --build-id BUILD_ID"},
		"build":               {"asc versions view --version-id VERSION_ID --include-build", "asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"builds":              {"asc builds list --app APP_ID --version VERSION", "asc versions view --version-id VERSION_ID --include-build"},
		"edit":                {"asc versions update --version-id VERSION_ID --release-type MANUAL"},
		"publish":             {"asc publish appstore --app APP_ID --ipa PATH --version VERSION", "asc versions list --app APP_ID"},
		"review":              {"asc review status --app APP_ID", "asc review details-for-version --version-id VERSION_ID"},
		"review-details":      {"asc review details-for-version --version-id VERSION_ID"},
		"submit":              {"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --confirm"},
		"relationships":       {"asc versions links --version-id VERSION_ID --type RELATIONSHIP"},
		"release-notes":       {"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --whats-new TEXT"},
		"whats-new":           {"asc localizations list --version VERSION_ID", "asc localizations update --version VERSION_ID --locale LOCALE --whats-new TEXT"},
		"release-type":        {"asc versions view --version-id VERSION_ID --output json", "asc versions update --version-id VERSION_ID --release-type RELEASE_TYPE"},
		"release-date":        {"asc versions view --version-id VERSION_ID --output json", "asc versions update --version-id VERSION_ID --release-type SCHEDULED --earliest-release-date DATE"},
		"schedule":            {"asc versions update --version-id VERSION_ID --release-type SCHEDULED --earliest-release-date DATE"},
		"copyright":           {"asc versions view --version-id VERSION_ID --output json", "asc versions update --version-id VERSION_ID --copyright TEXT"},
		"add-build":           {"asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"set-build":           {"asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"select-build":        {"asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"localization":        {"asc localizations list --version VERSION_ID"},
		"create-localization": {"asc localizations create --version VERSION_ID --locale LOCALE"},
		"update-localization": {"asc localizations update --version VERSION_ID --locale LOCALE --description DESCRIPTION"},
		"submit-for-review":   {"asc review submit --app APP_ID --version VERSION --build-id BUILD_ID --confirm"},
		"cancel":              {"asc review status --app APP_ID --version-id VERSION_ID", "asc submit cancel --app APP_ID --version-id VERSION_ID --confirm"},
		"reject":              {"asc review status --app APP_ID --version-id VERSION_ID", "asc submit cancel --app APP_ID --version-id VERSION_ID --confirm"},
		"developer-reject":    {"asc review status --app APP_ID --version-id VERSION_ID", "asc submit cancel --app APP_ID --version-id VERSION_ID --confirm"},
		"pause":               {"asc versions phased-release view --version-id VERSION_ID", "asc versions phased-release update --id PHASED_ID --state PAUSED"},
		"resume":              {"asc versions phased-release view --version-id VERSION_ID", "asc versions phased-release update --id PHASED_ID --state ACTIVE"},

		"assign-builds": {"asc versions view --version-id VERSION_ID --include-build", "asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID"},
		"availability":  {"asc pricing availability view --app APP_ID", "asc pricing availability territory-availabilities --app APP_ID"},
		"countries":     {"asc pricing availability view --app APP_ID", "asc pricing availability territory-availabilities --app APP_ID"},
		"territories":   {"asc pricing availability view --app APP_ID", "asc pricing availability territory-availabilities --app APP_ID"},

		"cancel-release": {"asc versions view --version-id VERSION_ID"},
		"reject-release": {"asc versions view --version-id VERSION_ID"},
	},
	"asc versions phased-release": {
		"start":    {"asc versions phased-release create --version-id VERSION_ID --state ACTIVE"},
		"enable":   {"asc versions phased-release create --version-id VERSION_ID"},
		"status":   {"asc versions phased-release view --version-id VERSION_ID"},
		"pause":    {"asc versions phased-release view --version-id VERSION_ID", "asc versions phased-release update --id PHASED_ID --state PAUSED"},
		"resume":   {"asc versions phased-release view --version-id VERSION_ID", "asc versions phased-release update --id PHASED_ID --state ACTIVE"},
		"complete": {"asc versions phased-release view --version-id VERSION_ID", "asc versions phased-release update --id PHASED_ID --state COMPLETE --confirm"},
	},
	"asc web": {
		"account": {"asc web auth status", "asc web auth login --apple-id EMAIL"},
	},
	"asc web agreements": {
		"list": {"asc web agreements status"},
	},
	"asc web apps": {
		"list": {"asc apps list", "asc web removed-apps list --paginate"},
	},
	"asc web apps availability": {
		"edit": {"asc pricing availability edit --app APP_ID --territory TERRITORY --available true"},
	},
	"asc web bundle-ids": {
		"create": {"asc bundle-ids create --identifier BUNDLE_ID --name NAME --platform IOS"},
	},
	"asc web bundle-ids capabilities": {
		"add":    {"asc web bundle-ids capabilities enable --bundle-id BUNDLE_RESOURCE_ID --capability CAPABILITY_ID --confirm"},
		"set":    {"asc web bundle-ids capabilities enable --bundle-id BUNDLE_RESOURCE_ID --capability CAPABILITY_ID --confirm"},
		"delete": {"asc web bundle-ids capabilities disable --bundle-id BUNDLE_RESOURCE_ID --capability CAPABILITY_ID --confirm"},
		"remove": {"asc web bundle-ids capabilities disable --bundle-id BUNDLE_RESOURCE_ID --capability CAPABILITY_ID --confirm"},
	},
	"asc web business": {
		"status": {"asc web business agreements list --output json", "asc web business dsa status --output json"},
	},
	"asc web business agreements": {
		"status": {"asc web business agreements list --output json", "asc web agreements status"},
	},
	"asc web business dsa": {
		"view": {"asc web business dsa status --output json"},
	},
	"asc web privacy": {
		"view": {"asc web privacy pull --app APP_ID"},

		"list": {"asc web privacy pull --app APP_ID"},
		"show": {"asc web privacy pull --app APP_ID"},
		"push": {"asc web privacy plan --app APP_ID --file FILE_PATH", "asc web privacy apply --app APP_ID --file FILE_PATH", "asc web privacy publish --app APP_ID --confirm"},
	},
	"asc web sandbox": {
		"list": {"asc sandbox list"},
	},
	"asc web push-keys": {
		"list": {"asc web sign-in-keys list --output json"},
	},
	"asc xcode-cloud": {
		"builds": {
			"asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID",
			"asc xcode-cloud products build-runs --id PRODUCT_ID",
			"asc xcode-cloud build-runs builds --run-id BUILD_RUN_ID",
		},
	},
	"asc xcode-cloud build-runs": {
		"create":  {"asc xcode-cloud run --app APP_ID --workflow WORKFLOW_NAME --branch BRANCH", "asc xcode-cloud run --workflow-id WORKFLOW_ID --git-reference-id REF_ID"},
		"start":   {"asc xcode-cloud run --app APP_ID --workflow WORKFLOW_NAME --branch BRANCH", "asc xcode-cloud run --workflow-id WORKFLOW_ID --git-reference-id REF_ID"},
		"actions": {"asc xcode-cloud actions --run-id BUILD_RUN_ID"},
	},
	"asc xcode-cloud scm git-references": {
		"list": {"asc xcode-cloud scm repositories git-references --repo-id REPO_ID"},
	},
	"asc account": {
		"list": {"asc account status"},
		"show": {"asc account status"},
		"view": {"asc account status"},
	},
	"asc testflight review submissions": {
		"cancel":   {"asc testflight review submissions list --build-id BUILD_ID"},
		"delete":   {"asc testflight review submissions list --build-id BUILD_ID"},
		"withdraw": {"asc testflight review submissions list --build-id BUILD_ID"},
	},
	"asc web review": {
		"submissions": {"asc web review list --app APP_ID --apple-id EMAIL"},
		"attachments": {"asc web review show --app APP_ID --out DIR"},
	},
	"asc web review iaps": {
		"add":  {"asc web review iaps attach --app APP_ID --iap-id PRODUCT_ID --confirm"},
		"list": {"asc review items list --submission SUBMISSION_ID --include inAppPurchaseVersion", "asc iap list --app APP_ID"},
	},
	"asc web subscriptions availability": {
		"list": {"asc subscriptions pricing plan-availability show --subscription-id SUBSCRIPTION_ID"},
		"show": {"asc subscriptions pricing plan-availability show --subscription-id SUBSCRIPTION_ID"},
		"view": {"asc subscriptions pricing plan-availability show --subscription-id SUBSCRIPTION_ID"},
	},
	"asc builds beta-app-review-submission": {
		"create": {"asc testflight review submissions list --build-id BUILD_ID", "asc testflight review submit --build-id BUILD_ID --confirm"},
	},
	"asc subscriptions offers offer-codes": {
		"batches": {"asc subscriptions offers offer-codes one-time-codes list --offer-code-id OFFER_CODE_ID"},
	},
	"asc subscriptions offers offer-codes one-time-codes": {
		"values": {"asc subscriptions offers offer-codes values --batch-id BATCH_ID"},
	},
}

// genericChildAliases maps the verbs callers try in any group to the child
// names asc uses for the same task. An alias only fires when the group really
// has that visible child, so it needs no per-group curation and can never name
// a command that does not exist, which is what lets it cover the long tail of
// groups the curated table will never reach. It ranks below that table, whose
// entries also know which flags the target needs, and above the nearest-name
// matcher, which cannot bridge `get` to `view` on its own.
var genericChildAliases = map[string][]string{
	"get":     {"view", "list"},
	"show":    {"view", "list"},
	"fetch":   {"view", "list"},
	"read":    {"view", "list"},
	"ls":      {"list"},
	"list":    {"find"},
	"set":     {"edit", "update"},
	"update":  {"edit"},
	"modify":  {"edit", "update"},
	"change":  {"edit", "update"},
	"add":     {"create", "register", "set"},
	"create":  {"add", "set"},
	"new":     {"create"},
	"make":    {"create"},
	"remove":  {"delete", "revoke"},
	"rm":      {"delete", "revoke"},
	"delete":  {"revoke", "remove"},
	"del":     {"delete"},
	"destroy": {"delete"},
	"edit":    {"update", "set"},
	"view":    {"list"},
}

// isGenericChildVerb reports whether token is a verb genericChildAliases maps
// from or to. Many groups have children named after these verbs, so a nested
// child of that name says nothing about which task the caller meant: `asc iap
// versions delete` is not a request for `asc iap versions images delete`.
func isGenericChildVerb(token string) bool {
	for alias, children := range genericChildAliases {
		if token == alias || slices.Contains(children, token) {
			return true
		}
	}
	return false
}

// appIDOperandLeaf names, per command group, the leaf whose --app takes the App
// Store Connect app ID callers give the group as a bare operand (`asc versions
// 1234567890`). Groups whose operand could also be a build or version number
// are left out.
var appIDOperandLeaf = map[string]string{
	"asc apps info": "view",
	"asc review":    "status",
	"asc versions":  "list",
}

// appIDOperandPattern matches an App Store Connect app ID. App IDs have at
// least nine digits, so a short number, which could be a version or build
// number, never matches.
var appIDOperandPattern = &lazyregexp.Regexp{Expr: `^[1-9][0-9]{8,19}$`}

var buildUUIDOperandPattern = &lazyregexp.Regexp{Expr: `^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`}

func appIDOperandCommand(commandName, token string) (string, bool) {
	leaf, ok := appIDOperandLeaf[commandName]
	if !ok || !appIDOperandPattern.MatchString(token) {
		return "", false
	}
	return commandName + " " + leaf + " --app", true
}

func buildUUIDOperandCommand(commandName, token string) (string, bool) {
	if commandName != "asc builds" || !buildUUIDOperandPattern.MatchString(strings.TrimSpace(token)) {
		return "", false
	}
	return "asc builds info --build-id", true
}

// camelCaseBoundary matches the lower-to-upper boundary of a camelCase word,
// such as the `aG` in `betaGroups`.
var camelCaseBoundary = &lazyregexp.Regexp{Expr: `([a-z0-9])([A-Z])`}

// kebabToken spells a guessed token the way asc names commands: lowercase, with
// Apple's camelCase resource names (`inAppPurchases`) split into words.
func kebabToken(token string) string {
	return strings.ToLower(camelCaseBoundary.ReplaceAllString(strings.TrimSpace(token), "$1-$2"))
}

// synonymKeys spells a guess the ways the synonym tables key it: kebab, then as
// a plural (`tester`, `territory`), since the table keys carry one spelling of
// each resource, then plain lowercase for keys that are one word in camelCase
// (`TestFlight`, `whoAmI`). A verb is never pluralized: `set` is not `sets`.
func synonymKeys(token string) []string {
	kebab := kebabToken(token)
	keys := []string{kebab}
	if !isGenericChildVerb(kebab) {
		keys = append(keys, kebab+"s")
		if stem, ok := strings.CutSuffix(kebab, "y"); ok {
			keys = append(keys, stem+"ies")
		}
	}
	if lower := strings.ToLower(strings.TrimSpace(token)); lower != kebab {
		keys = append(keys, lower)
	}
	return keys
}

// betaReviewNoWithdrawalNote answers a guess at withdrawing a beta review.
const betaReviewNoWithdrawalNote = "The App Store Connect API cannot withdraw a beta app review submission; wait for that review to finish."

// cancelReleaseNote answers a guess at dropping an approved version.
const cancelReleaseNote = "asc cannot cancel the release of an approved version; you may be able to choose Cancel This Release on the version's page in App Store Connect."

// businessNote answers a guess at payment and tax details.
const businessNote = "asc cannot read bank accounts or tax forms; they are in App Store Connect under Business."

// unknownChildNotes explains guesses at something no command can do.
var unknownChildNotes = map[string]map[string]string{
	"asc": {
		"bank-accounts": businessNote,
		"tax-forms":     businessNote,
		"vendor-number": "asc cannot look up a vendor number; it may be shown in App Store Connect under Payments and Financial Reports. Pass it with --vendor, or set ASC_VENDOR_NUMBER.",
	},
	"asc testflight review submissions": {
		"cancel":   betaReviewNoWithdrawalNote,
		"delete":   betaReviewNoWithdrawalNote,
		"withdraw": betaReviewNoWithdrawalNote,
	},
	"asc versions": {
		"cancel-release": cancelReleaseNote,
		"reject-release": cancelReleaseNote,
	},
	"asc iap versions": {
		"delete": "The App Store Connect API cannot delete an in-app purchase version.",
	},
}

// unknownChildNote looks a guess up in unknownChildNotes under each of its
// synonymKeys spellings.
func unknownChildNote(commandName, token string) string {
	for _, key := range synonymKeys(token) {
		if note, ok := unknownChildNotes[commandName][key]; ok {
			return note
		}
	}
	return ""
}

// curatedChildSynonyms looks a guess up in unknownChildSynonyms under each of
// its synonymKeys spellings.
func curatedChildSynonyms(commandName, token string) ([]string, bool) {
	for _, key := range synonymKeys(token) {
		if invocations, ok := unknownChildSynonyms[commandName][key]; ok {
			return invocations, true
		}
	}
	return nil, false
}

// unknownChildSuggestions returns the strongest non-empty suggestion tier for
// an unknown subcommand of command (rendered as commandName): curated synonyms
// for the exact token, then generic verb aliases the group can satisfy, then
// nearest-name matches among the group's visible subcommands. Tiers are not
// mixed: weaker guesses do not pad an already useful answer. Generic and fuzzy
// matches point to command help because the matcher cannot know which required
// flags the caller intended; curated entries carry complete invocations.
func unknownChildSuggestions(command *ffcli.Command, commandName, token string) []string {
	suggestions := make([]string, 0, maxUnknownChildSuggestions)
	seen := make(map[string]struct{}, maxUnknownChildSuggestions)
	add := func(invocation string) {
		if _, ok := seen[invocation]; ok || len(suggestions) >= maxUnknownChildSuggestions {
			return
		}
		seen[invocation] = struct{}{}
		suggestions = append(suggestions, invocation)
	}

	if command, ok := appIDOperandCommand(commandName, token); ok {
		return []string{command + " " + token}
	}
	if command, ok := buildUUIDOperandCommand(commandName, token); ok {
		return []string{command + " " + strings.TrimSpace(token)}
	}

	normalized := strings.ToLower(strings.TrimSpace(token))
	if curated, ok := curatedChildSynonyms(commandName, token); ok {
		for _, invocation := range curated {
			add(invocation)
		}
		return suggestions
	}
	if kebab := kebabToken(token); kebab != normalized {
		if target, ok := commandPathAliases[commandName][kebab]; ok {
			return []string{"asc " + strings.Join(target, " ") + " --help"}
		}
	}

	if resources := restResourceSuggestions(commandName, token); len(resources) > 0 {
		return resources
	}

	visible := visibleSubcommandNames(command)
	for _, name := range genericChildAliases[normalized] {
		if !slices.Contains(visible, name) {
			continue
		}
		add(commandName + " " + name + " --help")
	}
	// A group without list or find reads only through view, so `list` means
	// view there. Groups that search with find keep that single answer.
	if len(suggestions) == 0 && normalized == "list" && slices.Contains(visible, "view") {
		add(commandName + " view --help")
	}
	if len(suggestions) > 0 {
		return suggestions
	}

	if !isGenericChildVerb(normalized) {
		for _, child := range command.Subcommands {
			if child == nil || isDeprecatedCommandHelp(child.ShortHelp) || !slices.Contains(visibleSubcommandNames(child), normalized) {
				continue
			}
			add(commandName + " " + child.Name + " " + normalized + " --help")
		}
		if len(suggestions) > 0 {
			return suggestions
		}
	}

	for _, name := range suggest.Commands(token, visible) {
		add(commandName + " " + shared.SanitizeTerminal(name) + " --help")
	}

	if len(suggestions) == 0 {
		return nil
	}
	return suggestions
}

// enclosingGroupSuggestions names the nearest enclosing group's child group
// spelled exactly like token, for a resource looked up one level too deep:
// `asc web apps privacy` is `asc web privacy`. Leaf commands are left out: a
// root leaf such as `version` says nothing about the resource the caller meant.
func enclosingGroupSuggestions(root *ffcli.Command, commandName, token string) []string {
	name := kebabToken(token)
	if isGenericChildVerb(name) {
		return nil
	}
	path := strings.Fields(commandName)[1:]
	// App Review commands and customer reviews differ by one letter.
	if sibling := map[string]string{"asc review": "reviews", "asc reviews": "review"}[commandName]; sibling != "" &&
		slices.Contains(visibleSubcommandNames(resolveCommandPath(root, []string{sibling})), name) {
		return []string{"asc " + sibling + " " + name + " --help"}
	}
	for depth := len(path) - 1; depth >= 0; depth-- {
		if path[depth] == name {
			continue
		}
		enclosing := resolveCommandPath(root, path[:depth])
		if !slices.Contains(visibleSubcommandNames(enclosing), name) {
			continue
		}
		if child := findDirectSubcommand(enclosing, name); child != nil && len(child.Subcommands) > 0 {
			return []string{strings.Join(append([]string{"asc"}, append(path[:depth:depth], name)...), " ") + " --help"}
		}
	}
	return nil
}

const oneArgumentAdvice = "Pass the words separately. In zsh, $VAR stays one argument: use an array, or ${=VAR} when no value has a space."

// commandWords returns the words of token before its first flag. What follows
// may be a secret, or cut apart at its spaces.
func commandWords(token string) []string {
	words := strings.Fields(token)
	if first := slices.IndexFunc(words, func(word string) bool { return strings.HasPrefix(word, "-") }); first >= 0 {
		return words[:first]
	}
	return words
}

// oneArgumentCommand recognizes a command and its words passed as one argument
// (`asc "apps list"`, or `asc $CMD` in zsh, which does not split $CMD) and
// returns the command's path. Flags and values are left out.
func oneArgumentCommand(root *ffcli.Command, commandName, token string) (string, bool) {
	words, _ := resolveCommandAliases(root, append(strings.Fields(commandName)[1:], commandWords(token)...), false)
	command, path := root, root.Name
	for _, word := range words {
		child := findDirectSubcommand(command, word)
		if child == nil {
			return path, path != commandName && len(command.Subcommands) == 0
		}
		command = child
		path += " " + child.Name
	}
	return path, path != commandName
}
