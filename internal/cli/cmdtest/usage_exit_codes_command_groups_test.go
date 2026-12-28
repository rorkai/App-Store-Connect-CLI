package cmdtest

import (
	"path/filepath"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// TestCommandGroupInputValidationReturnsUsageExitCode locks the usage-error
// contract for pre-request flag validation across the app, build, content, and
// review command groups. Every case below rejects a flag value before any
// App Store Connect client is constructed, so each must print
// "Error: <message>" to stderr and exit with the documented usage code 2
// rather than the generic runtime failure code 1.
//
// The sibling analytics coverage in analytics_usage_exit_codes_test.go pins the
// same contract for `asc analytics`; this file extends it to the remaining
// groups tracked by issue #518.
func TestCommandGroupInputValidationReturnsUsageExitCode(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
		deps    bool // the command is built on shared.Deps: run it on test deps
	}{
		{
			name:    "accessibility list limit",
			args:    []string{"accessibility", "list", "--limit", "201"},
			wantErr: "accessibility list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "accessibility list next",
			args:    []string{"accessibility", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "accessibility list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "accessibility list invalid device family",
			args:    []string{"accessibility", "list", "--app", "APP_ID", "--device-family", "bad"},
			wantErr: "accessibility list: --device-family must be one of: IPHONE, IPAD, APPLE_TV, APPLE_WATCH, MAC, VISION",
			deps:    true,
		},
		{
			name:    "accessibility list separator-only state",
			args:    []string{"accessibility", "list", "--app", "APP_ID", "--state", ","},
			wantErr: "accessibility list: --state must not be empty",
			deps:    true,
		},
		{
			name:    "accessibility view invalid fields",
			args:    []string{"accessibility", "view", "--id", "DECLARATION_ID", "--fields", "bad"},
			wantErr: "accessibility view: --fields must be one of: deviceFamily, state, supportsAudioDescriptions, supportsCaptions, supportsDarkInterface, supportsDifferentiateWithoutColorAlone, supportsLargerText, supportsReducedMotion, supportsSufficientContrast, supportsVoiceControl, supportsVoiceover",
			deps:    true,
		},
		{
			name:    "accessibility create invalid device family",
			args:    []string{"accessibility", "create", "--app", "APP_ID", "--device-family", "bad"},
			wantErr: "accessibility create: --device-family must be one of: IPHONE, IPAD, APPLE_TV, APPLE_WATCH, MAC, VISION",
			deps:    true,
		},
		{
			name:    "accessibility create invalid bool",
			args:    []string{"accessibility", "create", "--app", "APP_ID", "--device-family", "IPHONE", "--supports-voiceover", "bad"},
			wantErr: "accessibility create: --supports-voiceover must be true or false",
			deps:    true,
		},
		{
			name:    "apps list next for builds",
			args:    []string{"apps", "list", "--next", "https://api.appstoreconnect.apple.com/v1/apps/app-1/builds?cursor=AQ"},
			wantErr: "apps: --next must point to /v1/apps",
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences list limit",
			args:    []string{"app-clips", "advanced-experiences", "list", "--limit", "201"},
			wantErr: "app-clips advanced-experiences list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences list next",
			args:    []string{"app-clips", "advanced-experiences", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-clips advanced-experiences list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences list invalid action",
			args:    []string{"app-clips", "advanced-experiences", "list", "--app-clip-id", "CLIP_ID", "--action", "bad"},
			wantErr: `app-clips advanced-experiences list: invalid action "BAD"`,
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences list separator-only action",
			args:    []string{"app-clips", "advanced-experiences", "list", "--app-clip-id", "CLIP_ID", "--action", ","},
			wantErr: "app-clips advanced-experiences list: --action must not be empty",
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences create invalid default language",
			args:    []string{"app-clips", "advanced-experiences", "create", "--link", "https://example.com", "--default-language", "bad"},
			wantErr: `app-clips advanced-experiences create: invalid default language "bad"`,
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences create invalid action",
			args:    []string{"app-clips", "advanced-experiences", "create", "--link", "https://example.com", "--default-language", "EN", "--is-powered-by", "--header-image-id", "IMAGE_ID", "--localization-id", "LOC_ID", "--action", "bad"},
			wantErr: `app-clips advanced-experiences create: invalid action "bad"`,
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences create invalid category",
			args:    []string{"app-clips", "advanced-experiences", "create", "--link", "https://example.com", "--default-language", "EN", "--is-powered-by", "--header-image-id", "IMAGE_ID", "--localization-id", "LOC_ID", "--category", "bad"},
			wantErr: `app-clips advanced-experiences create: invalid category "bad"`,
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences update invalid action",
			args:    []string{"app-clips", "advanced-experiences", "update", "--experience-id", "EXP_ID", "--action", "bad"},
			wantErr: `app-clips advanced-experiences update: invalid action "bad"`,
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences update invalid category",
			args:    []string{"app-clips", "advanced-experiences", "update", "--experience-id", "EXP_ID", "--category", "bad"},
			wantErr: `app-clips advanced-experiences update: invalid category "bad"`,
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences update invalid default language",
			args:    []string{"app-clips", "advanced-experiences", "update", "--experience-id", "EXP_ID", "--default-language", "bad"},
			wantErr: `app-clips advanced-experiences update: invalid default language "bad"`,
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences-links limit",
			args:    []string{"app-clips", "advanced-experiences-links", "--limit", "201"},
			wantErr: "app-clips advanced-experiences-links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences-links next",
			args:    []string{"app-clips", "advanced-experiences-links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-clips advanced-experiences-links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences list limit",
			args:    []string{"app-clips", "default-experiences", "list", "--limit", "201"},
			wantErr: "app-clips default-experiences list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences list next",
			args:    []string{"app-clips", "default-experiences", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-clips default-experiences list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences view invalid include",
			args:    []string{"app-clips", "default-experiences", "view", "--experience-id", "EXP_ID", "--include", "bad"},
			wantErr: "app-clips default-experiences view: --include must be one of: appClip, releaseWithAppStoreVersion, appClipDefaultExperienceLocalizations, appClipAppStoreReviewDetail",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences create empty template-id",
			args:    []string{"app-clips", "default-experiences", "create", "--app-clip-id", "CLIP_ID", "--template-id", " "},
			wantErr: "app-clips default-experiences create: --template-id must not be empty",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences create invalid action",
			args:    []string{"app-clips", "default-experiences", "create", "--app-clip-id", "CLIP_ID", "--action", "bad"},
			wantErr: "app-clips default-experiences create: invalid action \"bad\"",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences update invalid action",
			args:    []string{"app-clips", "default-experiences", "update", "--experience-id", "EXP_ID", "--action", "bad"},
			wantErr: "app-clips default-experiences update: invalid action \"bad\"",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences localizations list limit",
			args:    []string{"app-clips", "default-experiences", "localizations", "list", "--limit", "201"},
			wantErr: "app-clips default-experiences localizations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences localizations list next",
			args:    []string{"app-clips", "default-experiences", "localizations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-clips default-experiences localizations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences-links limit",
			args:    []string{"app-clips", "default-experiences-links", "--limit", "201"},
			wantErr: "app-clips default-experiences-links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences-links next",
			args:    []string{"app-clips", "default-experiences-links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-clips default-experiences-links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-clips invocations list limit",
			args:    []string{"app-clips", "invocations", "list", "--limit", "201"},
			wantErr: "app-clips invocations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips invocations list next",
			args:    []string{"app-clips", "invocations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-clips invocations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-clips invocations localizations list limit",
			args:    []string{"app-clips", "invocations", "localizations", "list", "--limit", "201"},
			wantErr: "app-clips invocations localizations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips list limit",
			args:    []string{"app-clips", "list", "--limit", "201"},
			wantErr: "app-clips list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-clips list next",
			args:    []string{"app-clips", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-clips list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events links limit",
			args:    []string{"app-events", "links", "--limit", "201"},
			wantErr: "app-events links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events links next",
			args:    []string{"app-events", "links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events list next",
			args:    []string{"app-events", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events submit invalid platform",
			args:    []string{"app-events", "submit", "--event-id", "EVENT_ID", "--app", "123456789", "--platform", "bad", "--confirm"},
			wantErr: "app-events submit: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
			deps:    true,
		},
		{
			name:    "app-events localizations list limit",
			args:    []string{"app-events", "localizations", "list", "--event-id", "E", "--limit", "201"},
			wantErr: "app-events localizations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events localizations list next",
			args:    []string{"app-events", "localizations", "list", "--event-id", "E", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events localizations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events localizations screenshots list limit",
			args:    []string{"app-events", "localizations", "screenshots", "list", "--limit", "201"},
			wantErr: "app-events localizations screenshots list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events localizations screenshots list next",
			args:    []string{"app-events", "localizations", "screenshots", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events localizations screenshots list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events localizations screenshots-links limit",
			args:    []string{"app-events", "localizations", "screenshots-links", "--limit", "201"},
			wantErr: "app-events localizations screenshots-links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events localizations screenshots-links next",
			args:    []string{"app-events", "localizations", "screenshots-links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events localizations screenshots-links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events localizations video-clips list limit",
			args:    []string{"app-events", "localizations", "video-clips", "list", "--limit", "201"},
			wantErr: "app-events localizations video-clips list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events localizations video-clips list next",
			args:    []string{"app-events", "localizations", "video-clips", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events localizations video-clips list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events localizations video-clips-links limit",
			args:    []string{"app-events", "localizations", "video-clips-links", "--limit", "201"},
			wantErr: "app-events localizations video-clips-links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events localizations video-clips-links next",
			args:    []string{"app-events", "localizations", "video-clips-links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events localizations video-clips-links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events screenshots links limit",
			args:    []string{"app-events", "screenshots", "links", "--limit", "201"},
			wantErr: "app-events screenshots links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events screenshots links next",
			args:    []string{"app-events", "screenshots", "links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events screenshots links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events screenshots list limit",
			args:    []string{"app-events", "screenshots", "list", "--limit", "201"},
			wantErr: "app-events screenshots list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events screenshots list next",
			args:    []string{"app-events", "screenshots", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events screenshots list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events video-clips links limit",
			args:    []string{"app-events", "video-clips", "links", "--limit", "201"},
			wantErr: "app-events video-clips links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events video-clips links next",
			args:    []string{"app-events", "video-clips", "links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events video-clips links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-events video-clips list limit",
			args:    []string{"app-events", "video-clips", "list", "--limit", "201"},
			wantErr: "app-events video-clips list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-events video-clips list next",
			args:    []string{"app-events", "video-clips", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-events video-clips list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-setup info set invalid locale",
			args:    []string{"app-setup", "info", "set", "--app", "APP_ID", "--locale", "!!!bad!!!", "--name", "Test"},
			wantErr: `app-setup info set: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
			deps:    true,
		},
		{
			name:    "app-setup info set invalid primary locale",
			args:    []string{"app-setup", "info", "set", "--app", "APP_ID", "--primary-locale", "!!!bad!!!"},
			wantErr: `app-setup info set: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
			deps:    true,
		},
		{
			name:    "app-setup localizations upload invalid type",
			args:    []string{"app-setup", "localizations", "upload", "--version", "VERSION_ID", "--path", ".", "--type", "bad"},
			wantErr: `app-setup localizations upload: --type must be "version" or "app-info"`,
			deps:    true,
		},
		{
			name:    "app-tags links limit",
			args:    []string{"app-tags", "links", "--limit", "201"},
			wantErr: "app-tags links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-tags links next",
			args:    []string{"app-tags", "links", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-tags links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-tags territories limit",
			args:    []string{"app-tags", "territories", "--id", "X", "--limit", "201"},
			wantErr: "app-tags territories: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-tags territories next",
			args:    []string{"app-tags", "territories", "--id", "X", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-tags territories: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-tags territories invalid fields",
			args:    []string{"app-tags", "territories", "--id", "TAG_ID", "--fields", "bad"},
			wantErr: "app-tags territories: --territory-fields must be one of: currency",
			deps:    true,
		},
		{
			name:    "app-tags territories-links limit",
			args:    []string{"app-tags", "territories-links", "--id", "X", "--limit", "201"},
			wantErr: "app-tags territories-links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "app-tags territories-links next",
			args:    []string{"app-tags", "territories-links", "--id", "X", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "app-tags territories-links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "app-tags view territory-limit",
			args:    []string{"app-tags", "view", "--app", "123456789", "--id", "X", "--territory-limit", "51"},
			wantErr: "app-tags view: --territory-limit must be between 1 and 50",
			deps:    true,
		},
		{
			name:    "app-tags view invalid fields",
			args:    []string{"app-tags", "view", "--app", "APP_ID", "--id", "TAG_ID", "--fields", "bad"},
			wantErr: "app-tags view: --fields must be one of: name, visibleInAppStore, territories",
			deps:    true,
		},
		{
			name:    "apps app-encryption-declarations list build-limit",
			args:    []string{"apps", "app-encryption-declarations", "list", "--id", "123456789", "--build-limit", "51"},
			wantErr: "apps app-encryption-declarations list: --build-limit must be between 1 and 50",
			deps:    true,
		},
		{
			name:    "apps app-encryption-declarations list limit",
			args:    []string{"apps", "app-encryption-declarations", "list", "--limit", "201"},
			wantErr: "apps app-encryption-declarations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "apps app-encryption-declarations list next",
			args:    []string{"apps", "app-encryption-declarations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "apps app-encryption-declarations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "apps app-encryption-declarations list invalid fields",
			args:    []string{"apps", "app-encryption-declarations", "list", "--id", "APP_ID", "--fields", "bad"},
			wantErr: "apps app-encryption-declarations list: --fields must be one of: appDescription, createdDate, usesEncryption, exempt, containsProprietaryCryptography, containsThirdPartyCryptography, availableOnFrenchStore, platform, uploadedDate, documentUrl, documentName, documentType, appEncryptionDeclarationState, codeValue, app, builds, appEncryptionDeclarationDocument",
			deps:    true,
		},
		{
			name:    "apps info territory-age-ratings list limit",
			args:    []string{"apps", "info", "territory-age-ratings", "list", "--limit", "201"},
			wantErr: "apps info territory-age-ratings list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "apps info territory-age-ratings list next",
			args:    []string{"apps", "info", "territory-age-ratings", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "apps info territory-age-ratings list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "apps info territory-age-ratings list invalid fields",
			args:    []string{"apps", "info", "territory-age-ratings", "list", "--info-id", "INFO_ID", "--fields", "bad"},
			wantErr: "apps info territory-age-ratings list: --fields must be one of: appStoreAgeRating, territory",
			deps:    true,
		},
		{
			name:    "apps search-keywords list limit",
			args:    []string{"apps", "search-keywords", "list", "--limit", "201"},
			wantErr: "apps search-keywords list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "apps search-keywords list next",
			args:    []string{"apps", "search-keywords", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "apps search-keywords list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "apps search-keywords list invalid locale",
			args:    []string{"apps", "search-keywords", "list", "--app", "APP_ID", "--locale", "!!!bad!!!"},
			wantErr: `apps search-keywords list: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
			deps:    true,
		},
		{
			name:    "apps search-keywords list missing platform",
			args:    []string{"apps", "search-keywords", "list", "--app", "APP_ID", "--locale", "en-US"},
			wantErr: "apps search-keywords list: --platform is required",
			deps:    true,
		},
		{
			name:    "apps search-keywords list missing locale",
			args:    []string{"apps", "search-keywords", "list", "--app", "APP_ID", "--platform", "IOS"},
			wantErr: "apps search-keywords list: --locale is required",
			deps:    true,
		},
		{
			name:    "apps search-keywords list several locales",
			args:    []string{"apps", "search-keywords", "list", "--app", "APP_ID", "--platform", "IOS", "--locale", "en-US,de-DE"},
			wantErr: "apps search-keywords list: --locale takes one value",
			deps:    true,
		},
		{
			name:    "apps search-keywords list invalid platform",
			args:    []string{"apps", "search-keywords", "list", "--app", "APP_ID", "--platform", "ANDROID"},
			wantErr: "apps search-keywords list: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
			deps:    true,
		},
		{
			name:    "build-bundles app-clip invocations list limit",
			args:    []string{"build-bundles", "app-clip", "invocations", "list", "--limit", "201"},
			wantErr: "build-bundles app-clip invocations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "build-bundles app-clip invocations list next",
			args:    []string{"build-bundles", "app-clip", "invocations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "build-bundles app-clip invocations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "build-bundles file-sizes list limit",
			args:    []string{"build-bundles", "file-sizes", "list", "--limit", "201"},
			wantErr: "build-bundles file-sizes list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "build-bundles file-sizes list next",
			args:    []string{"build-bundles", "file-sizes", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "build-bundles file-sizes list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "build-bundles list limit",
			args:    []string{"build-bundles", "list", "--limit", "201"},
			wantErr: "build-bundles list: --limit must be between 1 and 50",
			deps:    true,
		},
		{
			name:    "build-localizations list limit",
			args:    []string{"build-localizations", "list", "--limit", "201"},
			wantErr: "build-localizations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "build-localizations list next",
			args:    []string{"build-localizations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "build-localizations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "build-localizations list invalid locale",
			args:    []string{"build-localizations", "list", "--build-id", "BUILD_ID", "--locale", "!!!bad!!!"},
			wantErr: `build-localizations list: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
			deps:    true,
		},
		{
			name:    "build-localizations create invalid locale",
			args:    []string{"build-localizations", "create", "--build-id", "BUILD_ID", "--locale", "!!!bad!!!"},
			wantErr: `build-localizations create: invalid locale "!!!bad!!!": must match pattern like en or en-US`,
			deps:    true,
		},
		{
			name:    "builds expire-all keep-latest negative",
			args:    []string{"builds", "expire-all", "--app", "A", "--keep-latest", "-1", "--dry-run"},
			wantErr: "builds expire-all: --keep-latest must be greater than or equal to 0",
			deps:    true,
		},
		{
			name:    "builds expire-all older-than invalid",
			args:    []string{"builds", "expire-all", "--app", "A", "--older-than", "soon", "--dry-run"},
			wantErr: "builds expire-all: --older-than must be a duration like 90d, 2w, or 3m",
			deps:    true,
		},
		{
			name:    "builds icons list limit",
			args:    []string{"builds", "icons", "list", "--limit", "201"},
			wantErr: "builds icons list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "builds icons list next",
			args:    []string{"builds", "icons", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "builds icons list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "builds individual-testers list limit",
			args:    []string{"builds", "individual-testers", "list", "--limit", "201"},
			wantErr: "builds individual-testers list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "builds individual-testers list next",
			args:    []string{"builds", "individual-testers", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "builds individual-testers list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "builds links view limit",
			args:    []string{"builds", "links", "view", "--limit", "201"},
			wantErr: "builds links view: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "builds links view next",
			args:    []string{"builds", "links", "view", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "builds links view: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "builds metrics beta-usages next",
			args:    []string{"builds", "metrics", "beta-usages", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "builds metrics beta-usages: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "builds test-notes list limit",
			args:    []string{"builds", "test-notes", "list", "--limit", "201"},
			wantErr: "builds test-notes list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "builds test-notes list next",
			args:    []string{"builds", "test-notes", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "builds test-notes list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "builds uploads files list limit",
			args:    []string{"builds", "uploads", "files", "list", "--limit", "201"},
			wantErr: "builds uploads files list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "builds uploads files list next",
			args:    []string{"builds", "uploads", "files", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "builds uploads files list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "builds uploads list next",
			args:    []string{"builds", "uploads", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "builds uploads list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "builds uploads list invalid platform",
			args:    []string{"builds", "uploads", "list", "--app", "123456789", "--platform", "bad"},
			wantErr: "builds uploads list: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
			deps:    true,
		},
		{
			name:    "localizations download limit",
			args:    []string{"localizations", "download", "--limit", "201"},
			wantErr: "localizations download: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "localizations download next",
			args:    []string{"localizations", "download", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "localizations download: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "localizations update app info rejects version",
			args:    []string{"localizations", "update", "--type", "app-info", "--app", "app-a", "--version", "version-b", "--locale", "en-US", "--subtitle", "New"},
			wantErr: "--version requires --type version",
			deps:    true,
		},
		{
			name:    "localizations update version rejects app info",
			args:    []string{"localizations", "update", "--version", "version-a", "--app-info", "info-b", "--locale", "en-US", "--description", "New"},
			wantErr: "--app-info requires --type app-info",
			deps:    true,
		},
		{
			name:    "localizations list app info rejects version",
			args:    []string{"localizations", "list", "--type", "app-info", "--app", "app-a", "--version", "version-b"},
			wantErr: "--version requires --type version",
			deps:    true,
		},
		{
			name:    "localizations list version rejects app info",
			args:    []string{"localizations", "list", "--version", "version-a", "--app-info", "info-b"},
			wantErr: "--app-info requires --type app-info",
			deps:    true,
		},
		{
			name:    "localizations download version rejects app info",
			args:    []string{"localizations", "download", "--version", "version-a", "--app-info", "info-b", "--path", "localizations"},
			wantErr: "--app-info requires --type app-info",
			deps:    true,
		},
		{
			name:    "localizations upload version rejects app info",
			args:    []string{"localizations", "upload", "--version", "version-a", "--app-info", "info-b", "--path", "localizations"},
			wantErr: "--app-info requires --type app-info",
			deps:    true,
		},
		{
			name:    "localizations list limit",
			args:    []string{"localizations", "list", "--limit", "201"},
			wantErr: "localizations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "localizations list next",
			args:    []string{"localizations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "localizations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "localizations list invalid type",
			args:    []string{"localizations", "list", "--version", "VERSION_ID", "--type", "bad"},
			wantErr: "localizations list: --type must be \"version\" or \"app-info\"",
			deps:    true,
		},
		{
			name:    "localizations download invalid type",
			args:    []string{"localizations", "download", "--version", "VERSION_ID", "--type", "bad"},
			wantErr: "localizations download: --type must be \"version\" or \"app-info\"",
			deps:    true,
		},
		{
			name:    "localizations upload invalid type",
			args:    []string{"localizations", "upload", "--version", "VERSION_ID", "--type", "bad", "--path", "localizations"},
			wantErr: "localizations upload: --type must be \"version\" or \"app-info\"",
			deps:    true,
		},
		{
			name:    "localizations update invalid type",
			args:    []string{"localizations", "update", "--version", "VERSION_ID", "--type", "bad"},
			wantErr: "localizations update: --type must be \"version\" or \"app-info\"",
			deps:    true,
		},
		{
			name:    "performance diagnostics rejects unrelated cursor",
			args:    []string{"performance", "diagnostics", "list", "--build-id", "build-a", "--next", "https://api.appstoreconnect.apple.com/v1/apps/6759231657/appInfos?limit=1"},
			wantErr: "performance diagnostics list: --next must point to a build's diagnostic signatures",
			deps:    true,
		},
		{
			name:    "performance diagnostics rejects a cursor for another build",
			args:    []string{"performance", "diagnostics", "list", "--build-id", "build-a", "--next", "https://api.appstoreconnect.apple.com/v1/builds/build-b/diagnosticSignatures?cursor=AQ"},
			wantErr: "performance diagnostics list: --build-id must match the build in --next",
			deps:    true,
		},
		{
			name:    "performance diagnostics list limit",
			args:    []string{"performance", "diagnostics", "list", "--build-id", "B", "--limit", "201"},
			wantErr: "performance diagnostics list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "performance diagnostics view limit",
			args:    []string{"performance", "diagnostics", "view", "--id", "I", "--limit", "201"},
			wantErr: "performance diagnostics view: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "performance diagnostics list invalid diagnostic type",
			args:    []string{"performance", "diagnostics", "list", "--build-id", "BUILD_ID", "--diagnostic-type", "bad"},
			wantErr: "performance diagnostics list: --diagnostic-type must be one of: DISK_WRITES, HANGS, LAUNCHES",
			deps:    true,
		},
		{
			name:    "performance metrics list invalid metric type",
			args:    []string{"performance", "metrics", "list", "--app", "APP_ID", "--metric-type", "bad"},
			wantErr: "performance metrics list: --metric-type must be one of: ANIMATION, BATTERY, DISK, HANG, LAUNCH, MEMORY, STORAGE, TERMINATION",
			deps:    true,
		},
		{
			name:    "performance metrics view invalid metric type",
			args:    []string{"performance", "metrics", "view", "--build-id", "BUILD_ID", "--metric-type", "bad"},
			wantErr: "performance metrics view: --metric-type must be one of: ANIMATION, BATTERY, DISK, HANG, LAUNCH, MEMORY, STORAGE, TERMINATION",
			deps:    true,
		},
		{
			name:    "performance metrics list invalid platform",
			args:    []string{"performance", "metrics", "list", "--app", "APP_ID", "--platform", "bad"},
			wantErr: "performance metrics list: --platform must be one of: IOS",
			deps:    true,
		},
		{
			name:    "performance metrics view invalid platform",
			args:    []string{"performance", "metrics", "view", "--build-id", "BUILD_ID", "--platform", "bad"},
			wantErr: "performance metrics view: --platform must be one of: IOS",
			deps:    true,
		},
		{
			name:    "pre-orders enable invalid release date",
			args:    []string{"pre-orders", "enable", "--app", "APP_ID", "--territory", "USA", "--release-date", "01/02/2026"},
			wantErr: "pre-orders enable: --release-date must be in YYYY-MM-DD format",
			deps:    true,
		},
		{
			name:    "pre-orders update invalid release date",
			args:    []string{"pre-orders", "update", "--territory-availability", "TA_ID", "--release-date", "01/02/2026"},
			wantErr: "pre-orders update: --release-date must be in YYYY-MM-DD format",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages list limit",
			args:    []string{"product-pages", "custom-pages", "list", "--limit", "201"},
			wantErr: "product-pages custom-pages list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages list next",
			args:    []string{"product-pages", "custom-pages", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages custom-pages list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages localizations list limit",
			args:    []string{"product-pages", "custom-pages", "localizations", "list", "--limit", "201"},
			wantErr: "product-pages custom-pages localizations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages localizations list next",
			args:    []string{"product-pages", "custom-pages", "localizations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages custom-pages localizations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages localizations preview-sets list limit",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "list", "--localization-id", "L", "--limit", "201"},
			wantErr: "product-pages custom-pages localizations preview-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages localizations preview-sets list next",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages custom-pages localizations preview-sets list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages localizations screenshot-sets list limit",
			args:    []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list", "--localization-id", "L", "--limit", "201"},
			wantErr: "product-pages custom-pages localizations screenshot-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages localizations screenshot-sets list next",
			args:    []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages custom-pages localizations screenshot-sets list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages versions list limit",
			args:    []string{"product-pages", "custom-pages", "versions", "list", "--limit", "201"},
			wantErr: "product-pages custom-pages versions list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages versions list next",
			args:    []string{"product-pages", "custom-pages", "versions", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages custom-pages versions list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages experiments list limit",
			args:    []string{"product-pages", "experiments", "list", "--limit", "201"},
			wantErr: "product-pages experiments list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages experiments list next",
			args:    []string{"product-pages", "experiments", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages experiments list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments list limit",
			args:    []string{"product-pages", "experiments", "treatments", "list", "--limit", "201"},
			wantErr: "product-pages experiments treatments list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments list next",
			args:    []string{"product-pages", "experiments", "treatments", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages experiments treatments list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments localizations list limit",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "list", "--limit", "201"},
			wantErr: "product-pages experiments treatments localizations list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments localizations list next",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages experiments treatments localizations list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments localizations preview-sets list limit",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "list", "--localization-id", "L", "--limit", "201"},
			wantErr: "product-pages experiments treatments localizations preview-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments localizations preview-sets list next",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages experiments treatments localizations preview-sets list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments localizations screenshot-sets list limit",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "screenshot-sets", "list", "--localization-id", "L", "--limit", "201"},
			wantErr: "product-pages experiments treatments localizations screenshot-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments localizations screenshot-sets list next",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "screenshot-sets", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "product-pages experiments treatments localizations screenshot-sets list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "review attachments-list limit",
			args:    []string{"review", "attachments-list", "--limit", "201"},
			deps:    true,
			wantErr: "review attachments-list: --limit must be between 1 and 200",
		},
		{
			name:    "review attachments-list next",
			args:    []string{"review", "attachments-list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			deps:    true,
			wantErr: "review attachments-list: --next must be an App Store Connect URL",
		},
		{
			name:    "review attachments-list invalid fields",
			args:    []string{"review", "attachments-list", "--review-detail", "DETAIL_ID", "--fields", "bad"},
			deps:    true,
			wantErr: "review attachments-list: --fields must be one of: fileSize, fileName, sourceFileChecksum, uploadOperations, assetDeliveryState, appStoreReviewDetail",
		},
		{
			name:    "review attachments-get invalid include",
			args:    []string{"review", "attachments-get", "--id", "ATTACHMENT_ID", "--include", "bad"},
			deps:    true,
			wantErr: "review attachments-get: --include must be one of: appStoreReviewDetail",
		},
		{
			name:    "review submissions-items-ids next",
			args:    []string{"review", "submissions-items-ids", "--id", "X", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			deps:    true,
			wantErr: "review submissions-items-ids: --next must be an App Store Connect URL",
		},
		{
			name:    "review items list next",
			args:    []string{"review", "items", "list", "--submission", "SUBMISSION_ID", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			deps:    true,
			wantErr: "review items list: --next must be an App Store Connect URL",
		},
		{
			name:    "review items rejects a cursor for another resource",
			args:    []string{"review", "items", "list", "--next", "https://api.appstoreconnect.apple.com/v1/apps/6759231657/appInfos?limit=1"},
			deps:    true,
			wantErr: "review items list: pagination URL must point to a review submission's items",
		},
		{
			name:    "review items-list next",
			args:    []string{"review", "items-list", "--submission", "SUBMISSION_ID", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			deps:    true,
			wantErr: "review items-list: --next must be an App Store Connect URL",
		},
		{
			name:    "reviews limit",
			args:    []string{"reviews", "--app", "123456789", "--limit", "201"},
			deps:    true,
			wantErr: "reviews: --limit must be between 1 and 200",
		},
		{
			name:    "reviews next",
			args:    []string{"reviews", "--app", "123456789", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			deps:    true,
			wantErr: "reviews: --next must be an App Store Connect URL",
		},
		{
			name:    "reviews invalid sort",
			args:    []string{"reviews", "--app", "123456789", "--sort", "bad"},
			deps:    true,
			wantErr: "--sort must be one of: rating, -rating, createdDate, -createdDate",
		},
		{
			name:    "reviews list limit",
			args:    []string{"reviews", "list", "--app", "123456789", "--limit", "201"},
			deps:    true,
			wantErr: "reviews list: --limit must be between 1 and 200",
		},
		{
			name:    "reviews list next",
			args:    []string{"reviews", "list", "--app", "123456789", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			deps:    true,
			wantErr: "reviews list: --next must be an App Store Connect URL",
		},
		{
			name:    "reviews list invalid sort",
			args:    []string{"reviews", "list", "--app", "123456789", "--sort", "bad"},
			deps:    true,
			wantErr: "--sort must be one of: rating, -rating, createdDate, -createdDate",
		},
		{
			name:    "reviews summarizations limit",
			args:    []string{"reviews", "summarizations", "--app", "123456789", "--limit", "201"},
			deps:    true,
			wantErr: "reviews summarizations: --limit must be between 1 and 200",
		},
		{
			name:    "reviews summarizations next",
			args:    []string{"reviews", "summarizations", "--app", "123456789", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			deps:    true,
			wantErr: "reviews summarizations: --next must be an App Store Connect URL",
		},
		{
			name:    "reviews summarizations invalid fields",
			args:    []string{"reviews", "summarizations", "--app", "123456789", "--fields", "bad"},
			deps:    true,
			wantErr: "--fields must be a comma-separated list of: createdDate,locale,platform,text,territory",
		},
		{
			name:    "versions create invalid platform",
			args:    []string{"versions", "create", "--app", "APP_ID", "--version", "1.0", "--platform", "ANDROID"},
			wantErr: "versions create: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
			deps:    true,
		},
		{
			name:    "versions customer-reviews list limit",
			args:    []string{"versions", "customer-reviews", "list", "--limit", "201"},
			wantErr: "versions customer-reviews list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "versions customer-reviews list next",
			args:    []string{"versions", "customer-reviews", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "versions customer-reviews list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "versions experiments-v2 list limit",
			args:    []string{"versions", "experiments-v2", "list", "--limit", "201"},
			wantErr: "versions experiments-v2 list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "versions experiments-v2 list next",
			args:    []string{"versions", "experiments-v2", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "versions experiments-v2 list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "versions links limit",
			args:    []string{"versions", "links", "--version-id", "V", "--limit", "201"},
			wantErr: "versions links: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "versions links next",
			args:    []string{"versions", "links", "--version-id", "V", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "versions links: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "versions list limit",
			args:    []string{"versions", "list", "--limit", "201"},
			wantErr: "versions list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "versions list next",
			args:    []string{"versions", "list", "--next", "http://api.appstoreconnect.apple.com/v1/apps"},
			wantErr: "versions list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "versions list invalid platform",
			args:    []string{"versions", "list", "--app", "123456789", "--platform", "bad"},
			wantErr: "versions list: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
			deps:    true,
		},
		{
			name:    "versions list mixed state filters",
			args:    []string{"versions", "list", "--app", "123456789", "--state", "READY_FOR_DISTRIBUTION,READY_FOR_SALE"},
			wantErr: "versions list: --state cannot mix appVersionState-only values with appStoreState-only values (READY_FOR_SALE); run separate commands for those states",
			deps:    true,
		},
		{
			name:    "validate invalid platform",
			args:    []string{"validate", "--app", "123456789", "--version", "1.0", "--platform", "bad"},
			deps:    true,
			wantErr: "validate: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
		},
		{
			name:    "web apps compatibility view without app",
			args:    []string{"web", "apps", "compatibility", "view"},
			wantErr: "--app is required (or set ASC_APP_ID)",
			deps:    true,
		},
		{
			name:    "web apps tax-category view without app",
			args:    []string{"web", "apps", "tax-category", "view"},
			wantErr: "--app is required (or set ASC_APP_ID)",
			deps:    true,
		},
		{
			name:    "web service-ids view without service-id",
			args:    []string{"web", "service-ids", "view"},
			wantErr: "--service-id is required",
			deps:    true,
		},
		{
			name:    "web sign-in-keys view without key-id",
			args:    []string{"web", "sign-in-keys", "view"},
			wantErr: "--key-id is required",
			deps:    true,
		},
		{
			name:    "web push-keys create without name",
			args:    []string{"web", "push-keys", "create", "--output-dir", "keys", "--confirm"},
			wantErr: "--name is required",
			deps:    true,
		},
		{
			name:    "web push-keys revoke without key-id",
			args:    []string{"web", "push-keys", "revoke", "--confirm"},
			wantErr: "--key-id is required",
			deps:    true,
		},
		{
			name:    "web subscriptions pricing adjusted-equalizations view without price-point-id",
			args:    []string{"web", "subscriptions", "pricing", "adjusted-equalizations", "view"},
			wantErr: "--price-point-id is required",
		},
		{
			name:    "web xcode-cloud settings next-build-number set zero value",
			args:    []string{"web", "xcode-cloud", "settings", "next-build-number", "set", "--product-id", "PRODUCT_ID", "--value", "0"},
			wantErr: "--value must be greater than 0",
			deps:    true,
		},
		{
			name:    "web xcode-cloud settings version-aliases create without type",
			args:    []string{"web", "xcode-cloud", "settings", "version-aliases", "create", "--product-id", "PRODUCT_ID", "--name", "Stable", "--build", "BUILD_ID"},
			wantErr: "--type type is required",
			deps:    true,
		},
		{
			name:    "web xcode-cloud settings version-aliases create invalid type",
			args:    []string{"web", "xcode-cloud", "settings", "version-aliases", "create", "--product-id", "PRODUCT_ID", "--name", "Stable", "--build", "BUILD_ID", "--type", "bad"},
			wantErr: "--type type must be macos_version or xcode_version",
			deps:    true,
		},
		{
			name:    "web xcode-cloud settings version-aliases update without fields",
			args:    []string{"web", "xcode-cloud", "settings", "version-aliases", "update", "--product-id", "PRODUCT_ID", "--id", "ALIAS_ID"},
			wantErr: "at least one of --name, --type, --build, or --locked is required",
			deps:    true,
		},
		{
			name:    "web xcode-cloud settings version-aliases update invalid type",
			args:    []string{"web", "xcode-cloud", "settings", "version-aliases", "update", "--product-id", "PRODUCT_ID", "--id", "ALIAS_ID", "--type", "bad"},
			wantErr: "--type type must be macos_version or xcode_version",
			deps:    true,
		},
		{
			name:    "web xcode-cloud settings version-aliases view without product-id",
			args:    []string{"web", "xcode-cloud", "settings", "version-aliases", "view"},
			wantErr: "--product-id is required",
			deps:    true,
		},
		{
			name:    "reviews view without id",
			args:    []string{"reviews", "view"},
			deps:    true,
			wantErr: "--id is required",
		},
		{
			name:    "apps ci-product view without id",
			args:    []string{"apps", "ci-product", "view"},
			wantErr: "--id is required",
			deps:    true,
		},
		{
			name:    "apps content-rights view without app",
			args:    []string{"apps", "content-rights", "view"},
			wantErr: "--app is required (or set ASC_APP_ID)",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences view without experience-id",
			args:    []string{"app-clips", "default-experiences", "view"},
			wantErr: "--experience-id is required",
			deps:    true,
		},
		{
			name:    "app-clips default-experiences localizations view without localization-id",
			args:    []string{"app-clips", "default-experiences", "localizations", "view"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences view without experience-id",
			args:    []string{"app-clips", "advanced-experiences", "view"},
			wantErr: "--experience-id is required",
			deps:    true,
		},
		{
			name:    "app-clips advanced-experiences images view without id",
			args:    []string{"app-clips", "advanced-experiences", "images", "view"},
			wantErr: "--id is required",
			deps:    true,
		},
		{
			name:    "app-clips header-images view without id",
			args:    []string{"app-clips", "header-images", "view"},
			wantErr: "--id is required",
			deps:    true,
		},
		{
			name:    "app-clips invocations view without invocation-id",
			args:    []string{"app-clips", "invocations", "view"},
			wantErr: "--invocation-id is required",
			deps:    true,
		},
		{
			name:    "app-clips review-details view without id",
			args:    []string{"app-clips", "review-details", "view"},
			wantErr: "--id is required",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages view without custom-page-id",
			args:    []string{"product-pages", "custom-pages", "view"},
			wantErr: "--custom-page-id is required",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages versions view without custom-page-version-id",
			args:    []string{"product-pages", "custom-pages", "versions", "view"},
			wantErr: "--custom-page-version-id is required",
			deps:    true,
		},
		{
			name:    "product-pages custom-pages localizations view without localization-id",
			args:    []string{"product-pages", "custom-pages", "localizations", "view"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "product-pages experiments view without experiment-id",
			args:    []string{"product-pages", "experiments", "view"},
			wantErr: "--experiment-id is required",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments view without treatment-id",
			args:    []string{"product-pages", "experiments", "treatments", "view"},
			wantErr: "--treatment-id is required",
			deps:    true,
		},
		{
			name:    "product-pages experiments treatments localizations view without localization-id",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "view"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "build-localizations view without id",
			args:    []string{"build-localizations", "view"},
			wantErr: "--id is required",
			deps:    true,
		},
		{
			name:    "app-events view without event-id",
			args:    []string{"app-events", "view"},
			wantErr: "--event-id is required",
			deps:    true,
		},
		{
			name:    "app-events localizations view without localization-id",
			args:    []string{"app-events", "localizations", "view"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "app-events screenshots view without screenshot-id",
			args:    []string{"app-events", "screenshots", "view"},
			wantErr: "--screenshot-id is required",
			deps:    true,
		},
		{
			name:    "app-events video-clips view without clip-id",
			args:    []string{"app-events", "video-clips", "view"},
			wantErr: "--clip-id is required",
			deps:    true,
		},
		{
			name:    "performance download output given a format alias",
			args:    []string{"performance", "download", "--output", "md"},
			wantErr: "--output takes a path in this command, not an output format; use --output-format markdown to choose the format, or --output ./md to write to a path named md",
			deps:    true,
		},
		{
			name:    "screenshots download output given a format",
			args:    []string{"screenshots", "download", "--output", "json"},
			wantErr: "--output takes a path in this command, not an output format; use --format json to choose the format, or --output ./json to write to a path named json",
			deps:    true,
		},
		{
			name:    "video-previews download output given a format",
			args:    []string{"video-previews", "download", "--output", "table"},
			wantErr: "--output takes a path in this command, not an output format; use --format table to choose the format, or --output ./table to write to a path named table",
			deps:    true,
		},
		{
			name:    "eula update separator-only territory",
			args:    []string{"eula", "update", "--id", "EULA_ID", "--agreement-text", "Terms", "--territory", ","},
			wantErr: "--territory must not be empty",
			deps:    true,
		},
		{
			name:    "iap price-points separator-only territory",
			args:    []string{"iap", "pricing", "price-points", "list", "--iap-id", "IAP_ID", "--territory", ","},
			wantErr: "--territory must not be empty",
			deps:    true,
		},
		{
			name:    "pricing price-points equalizations separator-only include",
			args:    []string{"pricing", "price-points", "equalizations", "--price-point", "PRICE_POINT_ID", "--include", ","},
			wantErr: "--include must not be empty",
			deps:    true,
		},
		{
			name:    "pricing price-points separator-only territory",
			args:    []string{"pricing", "price-points", "--app", "APP_ID", "--territory", ","},
			wantErr: "--territory must not be empty",
			deps:    true,
		},
		{
			name:    "subscriptions retention prices separator-only territory",
			args:    []string{"subscriptions", "offers", "retention", "prices", "list", "--id", "OFFER_ID", "--territory", ","},
			wantErr: "subscriptions offers retention prices list: --territory must not be empty",
			deps:    true,
		},
		{
			name:    "subscriptions setup separator-only territories",
			args:    []string{"subscriptions", "setup", "--app", "APP_ID", "--group-reference-name", "Pro", "--reference-name", "Pro Monthly", "--product-id", "com.example.pro", "--subscription-period", "ONE_MONTH", "--price-territory", "USA", "--territories", ","},
			wantErr: "--territories must not be empty",
			deps:    true,
		},
		{
			name:    "subscriptions win-back prices separator-only territory",
			args:    []string{"subscriptions", "offers", "win-back", "prices", "--id", "OFFER_ID", "--territory", ","},
			wantErr: "--territory must not be empty",
			deps:    true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr string
			var runErr error
			if test.deps {
				stdout, stderr, runErr = runRootWithDeps(t, nil, test.args...)
			} else {
				stdout, stderr, runErr = runCommand(t, test.args)
			}

			if runErr == nil {
				t.Fatal("expected error, got nil")
			}
			if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitUsage, runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			assertUsageErrorStderr(t, stderr, test.wantErr)
		})
	}
}
