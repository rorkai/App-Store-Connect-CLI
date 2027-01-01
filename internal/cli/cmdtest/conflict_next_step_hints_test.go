package cmdtest

import (
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type conflictLookup struct {
	request asctest.Matcher
	body    string
}

func TestConflictNamesReadCommandForCurrentState(t *testing.T) {
	const conflictBody = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}]}`

	// Apple's code and title for an app name another developer's app uses,
	// observed live on PATCH /v1/appInfoLocalizations.
	const nameTakenBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.DIFFERENT_ACCOUNT","title":"The provided entity includes an attribute with a value that has already been used on a different account.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/name"}}]}`
	const nameTakenHint = "Hint: Another developer's app already uses this name, so App Store Connect kept the current one. Retry with a different --name."

	const reviewItemBody = `{"data":{"type":"reviewSubmissionItems","relationships":{"reviewSubmission":{"data":{"type":"reviewSubmissions","id":"sub-1"}},"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`

	// Apple's code and title when an in-app purchase or subscription already
	// has an in-flight version, observed live on POST /v1/inAppPurchaseVersions
	// and POST /v1/subscriptionVersions.
	const inflightVersionBody = `{"errors":[{"status":"409","code":"STATE_ERROR.ALREADY_EXISTS","title":"Version already exists.","detail":"Apple conflict detail."}]}`

	const noInstallableBuildsBody = `{"errors":[{"status":"409","code":"STATE_ERROR.TESTER_INVITE.NO_INSTALLABLE_BUILDS","title":"Tester invite cannot be sent","detail":"Apple conflict detail."}]}`
	buildsInBetaReview := asctest.GET("/v1/builds", "filter[app]=app-1", "filter[betaAppReviewSubmission.betaReviewState]=WAITING_FOR_REVIEW,IN_REVIEW", "filter[expired]=false", "limit=1")

	appInfoEditLookups := []conflictLookup{
		{asctest.GET("/v1/appStoreVersions/version-1"), `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}}`},
		{asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "filter[locale]=en-US", "limit=200"), `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`},
	}
	tests := []struct {
		args                []string
		lookupTester        bool
		lookupMissingTester bool
		// readsBack registers the read-back the command makes after the 409;
		// it answers 404 so only the generic hint is under test.
		readsBack asctest.Matcher
		// lookups answer the reads the command makes before the write.
		lookups  []conflictLookup
		request  asctest.Matcher
		body     string
		wantHint string
	}{
		{
			args:     []string{"product-pages", "experiments", "treatments", "localizations", "create", "--treatment-id", "treatment-1", "--locale", "en-US"},
			request:  asctest.POST("/v1/appStoreVersionExperimentTreatmentLocalizations").JSONBody(`{"data":{"type":"appStoreVersionExperimentTreatmentLocalizations","attributes":{"locale":"en-US"},"relationships":{"appStoreVersionExperimentTreatment":{"data":{"type":"appStoreVersionExperimentTreatments","id":"treatment-1"}}}}}`),
			wantHint: "Hint: Check which locales the treatment already has with `asc product-pages experiments treatments localizations list --treatment-id TREATMENT_ID` before creating another.",
		},
		{
			args:     []string{"app-events", "localizations", "create", "--event-id", "event-1", "--locale", "fr-FR", "--name", "Event"},
			request:  asctest.POST("/v1/appEventLocalizations"),
			body:     `{"errors":[{"status":"409","code":"STATE_ERROR.ADD_LOCALIZATION_NOT_ALLOWED","title":"Localization cannot be added.","detail":"Apple conflict detail."}]}`,
			wantHint: "Hint: Check the event's state with `asc app-events view --event-id EVENT_ID` and the languages it already has with `asc app-events localizations list --event-id EVENT_ID`. App Store Connect adds a language only while the event is editable.",
		},
		{
			args:     []string{"product-pages", "experiments", "create", "--version-id", "version-1", "--name", "Icon Test", "--traffic-proportion", "25"},
			request:  asctest.POST("/v1/appStoreVersionExperiments"),
			body:     `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}]}`,
			wantHint: "Hint: Check the experiments that already exist and their states with `asc product-pages experiments list --v2 --app APP_ID`, or `asc product-pages experiments list --version-id VERSION_ID` for a version.",
		},
		{
			args:     []string{"product-pages", "custom-pages", "localizations", "search-keywords", "add", "--localization-id", "loc-1", "--keywords", "alpha"},
			request:  asctest.POST("/v1/appCustomProductPageLocalizations/loc-1/relationships/searchKeywords").JSONBody(`{"data":[{"type":"appKeywords","id":"alpha"}]}`),
			wantHint: "Hint: Check which keywords the localization already has with `asc product-pages custom-pages localizations search-keywords list --localization-id LOCALIZATION_ID` before adding more.",
		},
		{
			args:     []string{"product-pages", "custom-pages", "localizations", "search-keywords", "add", "--localization-id", "loc-1", "--keywords", "alpha"},
			request:  asctest.POST("/v1/appCustomProductPageLocalizations/loc-1/relationships/searchKeywords").JSONBody(`{"data":[{"type":"appKeywords","id":"alpha"}]}`),
			body:     `{"errors":[{"status":"409","code":"STATE_ERROR.NO_RELEASED_LOCALIZATION","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}]}`,
			wantHint: "Hint: Apple accepts search keywords for a language only after a version with that language is released on the App Store. Check the app's versions and their states with `asc versions list --app APP_ID` and the released version's languages with `asc localizations list --version VERSION_ID`, and retry after a release that includes this language.",
		},
		{
			args:     []string{"product-pages", "custom-pages", "localizations", "search-keywords", "add", "--localization-id", "loc-1", "--keywords", "alpha"},
			request:  asctest.POST("/v1/appCustomProductPageLocalizations/loc-1/relationships/searchKeywords").JSONBody(`{"data":[{"type":"appKeywords","id":"alpha"}]}`),
			body:     `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"Apple conflict detail."}]}`,
			wantHint: "Hint: Apple accepts only keywords that the latest approved version has in this language. List them with `asc apps search-keywords list --app APP_ID --platform PLATFORM --locale LOCALE` and retry with those.",
		},
		{
			args:     []string{"iap", "versions", "create", "--iap-id", "iap-1"},
			request:  asctest.POST("/v1/inAppPurchaseVersions").JSONBody(`{"data":{"type":"inAppPurchaseVersions","relationships":{"inAppPurchase":{"data":{"type":"inAppPurchases","id":"iap-1"}}}}}`),
			body:     inflightVersionBody,
			wantHint: "Hint: An in-app purchase has one version in progress at a time. Inspect the version Apple names with `asc iap versions view --version-id VERSION_ID` and change that version instead of creating another.",
		},
		{
			args:     []string{"subscriptions", "versions", "create", "--subscription-id", "100000002"},
			request:  asctest.POST("/v1/subscriptionVersions").JSONBody(`{"data":{"type":"subscriptionVersions","relationships":{"subscription":{"data":{"type":"subscriptions","id":"100000002"}}}}}`),
			body:     inflightVersionBody,
			wantHint: "Hint: A subscription has one version in progress at a time. Inspect the version Apple names with `asc subscriptions versions view --id VERSION_ID` and change that version instead of creating another.",
		},
		{
			args:     []string{"subscriptions", "groups", "versions", "create", "--group-id", "100000003"},
			request:  asctest.POST("/v1/subscriptionGroupVersions").JSONBody(`{"data":{"type":"subscriptionGroupVersions","relationships":{"subscriptionGroup":{"data":{"type":"subscriptionGroups","id":"100000003"}}}}}`),
			body:     inflightVersionBody,
			wantHint: "Hint: A subscription group has one version in progress at a time. Inspect the version Apple names with `asc subscriptions groups versions view --version-id VERSION_ID` and change that version instead of creating another.",
		},
		{
			args:     []string{"review", "items", "add", "--submission", "sub-1", "--item-type", "appStoreVersions", "--item-id", "version-1"},
			request:  asctest.POST("/v1/reviewSubmissionItems").JSONBody(reviewItemBody),
			wantHint: "Hint: Check the submission's state and items with `asc review submissions-get --id SUBMISSION_ID --include items`. If the item is already on it, `--if-exists skip` accepts it.",
		},
		{
			args:     []string{"review", "items-add", "--submission", "sub-1", "--item-type", "appStoreVersions", "--item-id", "version-1"},
			request:  asctest.POST("/v1/reviewSubmissionItems").JSONBody(reviewItemBody),
			wantHint: "Hint: Check the submission's state and items with `asc review submissions-get --id SUBMISSION_ID --include items`. If the item is already on it, `--if-exists skip` accepts it.",
		},
		{
			args:     []string{"review", "items", "remove", "--id", "item-1", "--confirm"},
			request:  asctest.DELETE("/v1/reviewSubmissionItems/item-1"),
			wantHint: "Hint: Check the submission's state and items with `asc review submissions-get --id SUBMISSION_ID --include items` before changing the item again.",
		},
		{
			args:     []string{"review", "items", "update", "--id", "item-1", "--resolved", "true"},
			request:  asctest.PATCH("/v1/reviewSubmissionItems/item-1").JSONBody(`{"data":{"type":"reviewSubmissionItems","id":"item-1","attributes":{"resolved":true}}}`),
			wantHint: "Hint: Check the submission's state and items with `asc review submissions-get --id SUBMISSION_ID --include items` before changing the item again.",
		},
		{
			args:     []string{"review", "items-remove", "--id", "item-1", "--confirm"},
			request:  asctest.DELETE("/v1/reviewSubmissionItems/item-1"),
			wantHint: "Hint: Check the submission's state and items with `asc review submissions-get --id SUBMISSION_ID --include items` before changing the item again.",
		},
		{
			args:     []string{"review", "items-update", "--id", "item-1", "--resolved", "true"},
			request:  asctest.PATCH("/v1/reviewSubmissionItems/item-1").JSONBody(`{"data":{"type":"reviewSubmissionItems","id":"item-1","attributes":{"resolved":true}}}`),
			wantHint: "Hint: Check the submission's state and items with `asc review submissions-get --id SUBMISSION_ID --include items` before changing the item again.",
		},
		{
			args:      []string{"review", "submissions-submit", "--id", "sub-1", "--confirm"},
			readsBack: asctest.GET("/v1/reviewSubmissions/sub-1", "include=app"),
			request:   asctest.PATCH("/v1/reviewSubmissions/sub-1").JSONBody(`{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"submitted":true}}}`),
			wantHint:  "Hint: Check the submission's state and items with `asc review submissions-get --id SUBMISSION_ID --include items`, and what blocks review with `asc review doctor --app APP_ID`.",
		},
		{
			args:     []string{"age-rating", "edit", "--id", "decl-1", "--gambling", "false"},
			request:  asctest.PATCH("/v1/ageRatingDeclarations/decl-1").JSONBody(`{"data":{"type":"ageRatingDeclarations","id":"decl-1","attributes":{"gambling":false}}}`),
			wantHint: "Hint: App Store Connect changes the age rating only while its app info is editable, such as PREPARE_FOR_SUBMISSION. Check app info states with `asc apps info list --app APP_ID` and retry with --app-info-id APP_INFO_ID on an editable one, or create the next version with `asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM` first.",
		},
		{
			args:     []string{"age-rating", "edit", "--id", "decl-1", "--gambling", "false"},
			request:  asctest.PATCH("/v1/ageRatingDeclarations/decl-1").JSONBody(`{"data":{"type":"ageRatingDeclarations","id":"decl-1","attributes":{"gambling":false}}}`),
			body:     `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"The request entity is invalid.","detail":"Apple conflict detail."}]}`,
			wantHint: "Hint: Read the stored declaration with `asc age-rating view --app APP_ID` (or --app-info-id or --version-id), then retry with the rejected flag's prerequisites: --social-media true needs --user-generated-content true, and --social-media-age-restricted true needs --age-assurance, --social-media, and --user-generated-content true. Content levels take NONE, INFREQUENT, or FREQUENT.",
		},
		{
			args:     []string{"age-rating", "edit", "--id", "decl-1", "--gambling", "false"},
			request:  asctest.PATCH("/v1/ageRatingDeclarations/decl-1"),
			body:     `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.REQUIRED","title":"The provided entity is missing a required attribute","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/matureOrSuggestiveThemes"}}]}`,
			wantHint: "Hint: This declaration has no answer for --mature-suggestive yet, and App Store Connect needs one. Pass --mature-suggestive in the same command, or add --all-none to it, which also resets every answer you leave out.",
		},
		{
			args:     []string{"localizations", "create", "--version", "version-1", "--locale", "sr"},
			request:  asctest.POST("/v1/appStoreVersionLocalizations"),
			body:     `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/locale"}}]}`,
			wantHint: "Hint: App Store Connect does not offer this locale. List the accepted codes with `asc localizations supported-locales`.",
		},
		{
			args:     []string{"localizations", "create", "--version", "version-1", "--locale", "sk"},
			request:  asctest.POST("/v1/appStoreVersionLocalizations"),
			body:     `{"errors":[{"status":"409","code":"STATE_ERROR.DUPLICATE_NAME.DIFFERENT_ACCOUNT","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}]}`,
			wantHint: "Hint: App Store Connect gives a new locale the app's primary name, and another developer's app already uses that name there. Add the locale with its own name first, using `asc apps rename --app APP_ID --locale LOCALE --name NAME`, then set its texts with `asc localizations update`.",
		},
		{
			args:     []string{"versions", "update", "--version-id", "version-1", "--release-type", "MANUAL"},
			request:  asctest.PATCH("/v1/appStoreVersions/version-1"),
			body:     `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_STATE","title":"An attribute value is not acceptable for the current resource state.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/releaseType"}}]}`,
			wantHint: "Hint: App Store Connect changes this attribute only while the version is editable, such as PREPARE_FOR_SUBMISSION. Check its state with `asc versions view --version-id VERSION_ID`.",
		},
		{
			args:      []string{"apps", "info", "edit", "--version-id", "version-1", "--locale", "en-US", "--whats-new", "Fixes"},
			request:   asctest.PATCH("/v1/appStoreVersionLocalizations/loc-1"),
			lookups:   appInfoEditLookups,
			readsBack: asctest.GET("/v1/appStoreVersions/version-1", "include=app"),
			wantHint:  "Hint: App Store Connect changes these fields only while the version is editable. Find an editable version with `asc versions list --app APP_ID`, or create the next one with `asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM`.",
		},
		{
			args:      []string{"apps", "info", "edit", "--version-id", "version-1", "--locale", "en-US", "--whats-new", "First release"},
			request:   asctest.PATCH("/v1/appStoreVersionLocalizations/loc-1"),
			lookups:   appInfoEditLookups,
			readsBack: asctest.GET("/v1/appStoreVersions/version-1", "include=app"),
			body:      `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Attribute 'whatsNew' cannot be edited at this time. Apple conflict detail."}]}`,
			wantHint:  "Hint: App Store Connect takes no What's New on an app's first version; leave out --whats-new there. On a later version, check that it is still editable with `asc versions list --app APP_ID`.",
		},
		{
			args:     []string{"versions", "delete", "--version-id", "version-1", "--confirm"},
			request:  asctest.DELETE("/v1/appStoreVersions/version-1"),
			wantHint: "Hint: App Store Connect did not delete this version. It may delete only an editable version of a platform that never had a build. To use another version number instead, rename this one while it is editable: `asc versions update --version-id VERSION_ID --version VERSION`.",
		},
		{
			args:      []string{"localizations", "update", "--id", "loc-1", "--description", "Description"},
			readsBack: asctest.GET("/v1/appStoreVersionLocalizations/loc-1", "include=appStoreVersion", "fields[appStoreVersionLocalizations]=appStoreVersion"),
			request:   asctest.PATCH("/v1/appStoreVersionLocalizations/loc-1").JSONBody(`{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"description":"Description"}}}`),
			wantHint:  "Hint: Check the version's state with `asc versions view --version-id VERSION_ID`, or for app-info localizations `asc localizations list --app APP_ID --type app-info --app-info-fields state`.",
		},
		{
			args: []string{"apps", "rename", "--app", "100000001", "--app-info", "info-1", "--locale", "en-US", "--name", "New Name"},
			lookups: []conflictLookup{
				{asctest.GET("/v1/appInfos/info-1", "include=app"), `{"data":{"type":"appInfos","id":"info-1","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}},"included":[{"type":"apps","id":"100000001"}]}`},
				{asctest.GET("/v1/appInfos/info-1/appInfoLocalizations", "filter[locale]=en-US", "limit=200"), `{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"Old Name"}}]}`},
			},
			request:  asctest.PATCH("/v1/appInfoLocalizations/loc-1").JSONBody(`{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"New Name"}}}`),
			wantHint: "Hint: Check the locale's current name with `asc localizations list --app APP_ID --type app-info --locale LOCALE` before retrying the rename.",
		},
		{
			args: []string{"apps", "rename", "--app", "100000001", "--app-info", "info-1", "--locale", "en-US", "--name", "New Name"},
			lookups: []conflictLookup{
				{asctest.GET("/v1/appInfos/info-1", "include=app"), `{"data":{"type":"appInfos","id":"info-1","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}},"included":[{"type":"apps","id":"100000001"}]}`},
				{asctest.GET("/v1/appInfos/info-1/appInfoLocalizations", "filter[locale]=en-US", "limit=200"), `{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"Old Name"}}]}`},
			},
			request:  asctest.PATCH("/v1/appInfoLocalizations/loc-1").JSONBody(`{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"New Name"}}}`),
			body:     nameTakenBody,
			wantHint: nameTakenHint,
		},
		{
			args:     []string{"localizations", "update", "--type", "app-info", "--id", "loc-1", "--name", "New Name", "--subtitle", "New Subtitle"},
			request:  asctest.PATCH("/v1/appInfoLocalizations/loc-1").JSONBody(`{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"New Name","subtitle":"New Subtitle"}}}`),
			body:     nameTakenBody,
			wantHint: "Hint: Another developer's app already uses the name \"New Name\", so App Store Connect changed nothing in app-info localization \"loc-1\". Retry with a different --name, or without --name to change only the other fields.",
		},
		{
			args:     []string{"localizations", "update", "--type", "app-info", "--id", "loc-1", "--name", "New Name"},
			request:  asctest.PATCH("/v1/appInfoLocalizations/loc-1"),
			body:     strings.Replace(nameTakenBody, "DIFFERENT_ACCOUNT", "SAME_ACCOUNT", 1),
			wantHint: "Hint: Another app in your account already uses this name. Find it with `asc apps list --name NAME`, then retry with a different --name.",
		},
		{
			args:                []string{"testflight", "testers", "add", "--email", "tester@example.com", "--build-id", "build-1"},
			lookupMissingTester: true,
			request:             asctest.POST("/v1/betaTesters").JSONBody(`{"data":{"type":"betaTesters","attributes":{"email":"tester@example.com"},"relationships":{"builds":{"data":[{"type":"builds","id":"build-1"}]}}}}`),
			wantHint:            "Hint: Check the tester's current state with `asc testflight testers list --app APP_ID --email EMAIL`.",
		},
		{
			args:         []string{"testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com"},
			lookupTester: true,
			request:      asctest.POST("/v1/betaTesterInvitations").JSONBody(`{"data":{"type":"betaTesterInvitations","relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"betaTester":{"data":{"type":"betaTesters","id":"tester-1"}}}}}`),
			wantHint:     "Hint: Check the tester's current state with `asc testflight testers list --app APP_ID --email EMAIL`.",
		},
		{
			args:         []string{"testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com"},
			lookupTester: true,
			request:      asctest.POST("/v1/betaTesterInvitations").JSONBody(`{"data":{"type":"betaTesterInvitations","relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"betaTester":{"data":{"type":"betaTesters","id":"tester-1"}}}}}`),
			lookups:      []conflictLookup{{buildsInBetaReview, `{"data":[],"links":{"self":"/v1/builds"}}`}},
			body:         noInstallableBuildsBody,
			wantHint:     "Hint: TestFlight has no valid, non-expired build assigned to a group for this tester. Check recent builds with `asc builds list --app APP_ID` and add an active build to the tester's group with `asc builds add-groups --build-id BUILD_ID --group GROUP_ID` before inviting. An internal group with access to all builds gets new builds by itself, except Xcode Cloud builds, but a new build may not be installable yet: check internalBuildState with `asc builds info --build-id BUILD_ID --include buildBetaDetail --output json` and retry once it is IN_BETA_TESTING.",
		},
		{
			args:         []string{"testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com"},
			lookupTester: true,
			request:      asctest.POST("/v1/betaTesterInvitations").JSONBody(`{"data":{"type":"betaTesterInvitations","relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"betaTester":{"data":{"type":"betaTesters","id":"tester-1"}}}}}`),
			lookups:      []conflictLookup{{buildsInBetaReview, `{"data":[{"type":"builds","id":"build-9","attributes":{"version":"42","expired":false}}],"links":{"self":"/v1/builds"}}`}},
			body:         noInstallableBuildsBody,
			wantHint:     "Hint: Build build-9 of this app is waiting for or in Beta App Review, and TestFlight makes a build installable for external testers only after Apple approves it. If that build is in the tester's group, check its review with `asc testflight review submissions list --build-id build-9` and retry `asc testflight testers invite --app app-1 --email " + shared.ShellQuoteFlagValueOr("tester@example.com", "EMAIL") + "` once its betaReviewState is APPROVED. Otherwise, check recent builds with `asc builds list --app app-1` and add an active build to the tester's group with `asc builds add-groups --build-id BUILD_ID --group GROUP_ID` before inviting.",
		},
		{
			args:     []string{"analytics", "request", "--app", "app-1", "--access-type", "ONGOING"},
			request:  asctest.POST("/v1/analyticsReportRequests"),
			wantHint: "Hint: Check existing analytics report requests with `asc analytics requests list --app APP_ID`, or retry with `--reuse-existing` to reuse a matching active request.",
		},
		{
			args:     []string{"users", "invite", "--email", "user@example.com", "--first-name", "Jane", "--last-name", "Doe", "--roles", "ADMIN", "--all-apps", "--confirm"},
			request:  asctest.POST("/v1/userInvitations"),
			body:     `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"Duplicate user invitation","detail":"Apple conflict detail."}]}`,
			wantHint: "Hint: Check whether this email already belongs to a team member with `asc users list --email EMAIL` or has a pending invitation with `asc users invites list`.",
		},
		{
			args:      []string{"video-previews", "set-poster-frame", "--id", "preview-1", "--time-code", "00:00:05:00"},
			readsBack: asctest.GET("/v1/appPreviews/preview-1"),
			request:   asctest.PATCH("/v1/appPreviews/preview-1").JSONBody(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"previewFrameTimeCode":"00:00:05:00"}}}`),
			wantHint:  "Hint: Apple accepts a poster frame only after the preview's video finishes processing. Check its `videoDeliveryState` with `asc api GET /v1/appPreviews/PREVIEW_ID` and retry once it is COMPLETE.",
		},
		{
			args:     []string{"video-previews", "set-poster-frame", "--id", "preview-1", "--time-code", "00:00:45:00"},
			request:  asctest.PATCH("/v1/appPreviews/preview-1").JSONBody(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"previewFrameTimeCode":"00:00:45:00"}}}`),
			body:     `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/previewFrameTimeCode"}}]}`,
			wantHint: "Hint: App Store Connect refused this poster frame time code and will refuse the same one again. Choose a time inside the video's length, and with HH:MM:SS:FF keep FF below the video's frame rate. Poster frames can't change once the asset is approved. Check the preview's current frame and state with `asc video-previews list --version-localization VERSION_LOCALIZATION_ID`, then retry with a different --time-code.",
		},
	}

	for _, test := range tests {
		t.Run(strings.Join(test.args[:3], " "), func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			if test.lookupTester {
				reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=tester@example.com"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}],"links":{"self":"/v1/betaTesters"}}`))
			}
			if test.lookupMissingTester {
				reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
				for range 2 {
					reg.Register(asctest.GET("/v1/betaTesters", "filter[email]=tester@example.com", "filter[apps]=app-1", "fields[betaTesters]=email,state", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
				}
			}
			for _, lookup := range test.lookups {
				reg.Register(lookup.request, asctest.JSON(http.StatusOK, lookup.body))
			}
			body := conflictBody
			if test.body != "" {
				body = test.body
			}
			reg.Register(test.request, asctest.JSON(http.StatusConflict, body))
			if test.readsBack.String() != "" {
				reg.Register(test.readsBack, asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found","detail":"No such localization."}]}`))
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), test.args...)

			if code != cmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, "Apple conflict detail.") {
				t.Fatalf("stderr %q dropped Apple's detail", stderr)
			}
			if got := strings.Count(stderr, test.wantHint+"\n"); got != 1 {
				t.Fatalf("stderr has %d copies of %q, want 1:\n%s", got, test.wantHint, stderr)
			}
		})
	}
}

// The version's state, not a first release, explains the refusal here, even
// though App Store Connect names only whatsNew.
func TestAppsInfoEditExplainsLockedVersion(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	const locked = `{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.0","appVersionState":"PENDING_DEVELOPER_RELEASE"},"relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}`
	for _, localeFlag := range []string{"--locale", "--locales"} {
		t.Run(localeFlag, func(t *testing.T) {
			_, stderr, _ := runWithDeps(t, stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appStoreVersions/version-1":
					if req.URL.Query().Get("include") != "app" {
						return jsonResponse(http.StatusOK, `{"data":`+strings.Replace(locked, "PENDING_DEVELOPER_RELEASE", "PREPARE_FOR_SUBMISSION", 1)+`}`)
					}
					return jsonResponse(http.StatusOK, `{"data":`+locked+`,"included":[{"type":"apps","id":"100000001"}]}`)
				case "GET /v1/apps/100000001/appStoreVersions":
					return jsonResponse(http.StatusOK, `{"data":[`+locked+`]}`)
				case "GET /v1/appStoreVersions/version-1/appStoreVersionLocalizations":
					return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`)
				case "PATCH /v1/appStoreVersionLocalizations/loc-1":
					return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Attribute 'whatsNew' cannot be edited at this time"}]}`)
				}
				return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
			})), "apps", "info", "edit", "--version-id", "version-1", localeFlag, "en-US", "--whats-new", "Fixes")

			for _, want := range []string{"Version 1.0 (IOS, id version-1) is PENDING_DEVELOPER_RELEASE.", `asc versions release --version-id "version-1" --confirm. To change or drop it instead, you may be able to choose Cancel This Release`} {
				if strings.Count(stderr, want) != 1 {
					t.Fatalf("stderr = %q, want %q once", stderr, want)
				}
			}
			if strings.Contains(stderr, "first version") {
				t.Fatalf("stderr = %q blames the first version", stderr)
			}
		})
	}
}

func TestAppsInfoEditBatchExplainsWhatsNewOnFirstVersion(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}},{"type":"appStoreVersionLocalizations","id":"loc-2","attributes":{"locale":"ja"}}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
	for _, id := range []string{"loc-1", "loc-2"} {
		reg.Register(asctest.PATCH("/v1/appStoreVersionLocalizations/"+id), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Attribute 'whatsNew' cannot be edited at this time"}]}`))
	}

	_, stderr, code := runWithDeps(t, stubClient(t, reg), "apps", "info", "edit", "--version-id", "version-1", "--locales", "en-US,ja", "--whats-new", "First release")

	if code != cmd.ExitError || strings.Count(stderr, "Hint: App Store Connect takes no What's New on an app's first version") != 1 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
}

func TestConflictNamesMetadataNextStep(t *testing.T) {
	const nameTakenBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.DIFFERENT_ACCOUNT","title":"The provided entity includes an attribute with a value that has already been used on a different account.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/name"}}]}`
	const relationshipInvalidBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"Apple conflict detail."}]}`
	const invalidCharactersBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_CHARACTERS","title":"The provided entity includes an attribute with invalid characters","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/name"}}]}`
	const nameTakenHint = "app-info/<locale>.json"
	const stateHint = "asc apps info list --app APP_ID --fields state"
	const invalidCharactersHint = "Emoji and other symbols"

	for _, test := range []struct{ command, body, wantHint string }{
		{"push", nameTakenBody, nameTakenHint},
		{"apply", nameTakenBody, nameTakenHint},
		{"push", relationshipInvalidBody, stateHint},
		{"apply", relationshipInvalidBody, stateHint},
		{"push", invalidCharactersBody, invalidCharactersHint},
		{"apply", invalidCharactersBody, invalidCharactersHint},
	} {
		command := test.command
		for _, mode := range []string{"text", "json"} {
			t.Run(command+"/"+test.wantHint+"/"+mode, func(t *testing.T) {
				t.Setenv("ASC_APP_ID", "")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

				dir := t.TempDir()
				if err := os.MkdirAll(filepath.Join(dir, "app-info"), 0o755); err != nil {
					t.Fatalf("mkdir app-info: %v", err)
				}
				if err := os.WriteFile(filepath.Join(dir, "app-info", "en-US.json"), []byte(`{"name":"Taken App Name"}`), 0o600); err != nil {
					t.Fatalf("write app-info file: %v", err)
				}

				reg := asctest.NewRegistry(t)
				reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`))
				reg.Register(asctest.GET("/v1/apps/100000001/appInfos"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`))
				for range 2 {
					reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"),
						asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"Existing Name"}}],"links":{"next":""}}`))
				}
				reg.Register(asctest.PATCH("/v1/appInfoLocalizations/loc-1").JSONBody(`{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"Taken App Name"}}}`),
					asctest.JSON(http.StatusConflict, test.body))

				args := []string{}
				if mode == "json" {
					args = append(args, "--error-format", "json")
				}
				args = append(args, "metadata", command, "--app", "100000001", "--version", "1.2.3", "--dir", dir, "--confirm")

				_, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
				if code != cmd.ExitConflict {
					t.Fatalf("exit code = %d, want %d (stderr=%q)", code, cmd.ExitConflict, stderr)
				}
				if strings.Contains(stderr, "--name") {
					t.Fatalf("metadata %s hint must not suggest nonexistent --name flag: %q", command, stderr)
				}
				if mode == "text" {
					wantHint := test.wantHint
					if test.body == nameTakenBody {
						wantHint = `already uses the name "Taken App Name" for en-US, so App Store Connect changed none of the app-info texts there; the actions on stdout show what else was changed. Change "name" in the language's own file in app-info/ under --dir and run the command again`
					}
					if !strings.Contains(stderr, "Hint:") || !strings.Contains(stderr, wantHint) {
						t.Fatalf("text stderr = %q, want hint containing %q", stderr, wantHint)
					}
					return
				}
				var envelope struct {
					Error struct {
						Type       string `json:"type"`
						ExitCode   int    `json:"exit_code"`
						HTTPStatus int    `json:"http_status"`
						Hint       string `json:"hint"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
					t.Fatalf("decode JSON stderr %q: %v", stderr, err)
				}
				if envelope.Error.HTTPStatus != http.StatusConflict || !strings.Contains(envelope.Error.Hint, test.wantHint) {
					t.Fatalf("unexpected JSON error %+v", envelope.Error)
				}
			})
		}
	}
}

func TestConflictHintOnSubscriptionVersionImagesUploadUnmodifiable(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	imagePath := filepath.Join(t.TempDir(), "promo.png")
	file, err := os.Create(imagePath)
	if err != nil {
		t.Fatalf("create image file: %v", err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		_ = file.Close()
		t.Fatalf("encode png: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close image file: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.POST("/v2/subscriptionImages"),
		asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR.SUBSCRIPTION_VERSION_UNMODIFIABLE","title":"The request cannot be fulfilled","detail":"Apple conflict detail."}]}`))

	_, stderr, code := runWithDeps(t, stubClient(t, reg), "subscriptions", "versions", "images", "upload", "--version-id", "ver-1", "--file", imagePath)
	if code != cmd.ExitConflict {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, cmd.ExitConflict, stderr)
	}
	want := "Hint: This subscription version can no longer be edited. List all versions with `asc subscriptions versions list --subscription-id SUBSCRIPTION_ID --paginate` and go by their state."
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, missing %q", stderr, want)
	}
}

// TestGameCenterImageUploadExistsNamesExistingImage covers Apple's 409 for a
// localization that already holds its one image: the hint names the image the
// localization has and the commands that view and delete it, and falls back to
// the command that shows the localization's image when that read fails.
func TestGameCenterImageUploadExistsNamesExistingImage(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	imagePath := filepath.Join(t.TempDir(), "badge.png")
	file, err := os.Create(imagePath)
	if err != nil {
		t.Fatalf("create image file: %v", err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		_ = file.Close()
		t.Fatalf("encode png: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close image file: %v", err)
	}

	const imageExists = `{"errors":[{"status":"409","code":"ENTITY_ERROR.IMAGE_ALREADY_EXISTS","title":"Image already exists","detail":"Apple conflict detail."}]}`
	for _, tc := range []struct {
		name     string
		command  string
		postPath string
		readPath string
		readCode int
		readBody string
		wantHint string
	}{
		{
			name:     "achievements",
			command:  "achievements images",
			postPath: "/v1/gameCenterAchievementImages",
			readPath: "/v1/gameCenterAchievementLocalizations/loc-1/gameCenterAchievementImage",
			readBody: `{"data":{"type":"gameCenterAchievementImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center achievements images view --id img-9`; to replace it, delete it with `asc game-center achievements images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "achievements v2",
			command:  "achievements v2 images",
			postPath: "/v2/gameCenterAchievementImages",
			readPath: "/v2/gameCenterAchievementLocalizations/loc-1/image",
			readBody: `{"data":{"type":"gameCenterAchievementImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center achievements v2 images view --id img-9`; to replace it, delete it with `asc game-center achievements v2 images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "leaderboards",
			command:  "leaderboards images",
			postPath: "/v1/gameCenterLeaderboardImages",
			readPath: "/v1/gameCenterLeaderboardLocalizations/loc-1/gameCenterLeaderboardImage",
			readBody: `{"data":{"type":"gameCenterLeaderboardImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center leaderboards localizations image view --id loc-1`; to replace it, delete it with `asc game-center leaderboards images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "leaderboards v2",
			command:  "leaderboards v2 images",
			postPath: "/v2/gameCenterLeaderboardImages",
			readPath: "/v2/gameCenterLeaderboardLocalizations/loc-1/image",
			readBody: `{"data":{"type":"gameCenterLeaderboardImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center leaderboards v2 images view --id img-9`; to replace it, delete it with `asc game-center leaderboards v2 images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "leaderboard sets",
			command:  "leaderboard-sets images",
			postPath: "/v1/gameCenterLeaderboardSetImages",
			readPath: "/v1/gameCenterLeaderboardSetLocalizations/loc-1/gameCenterLeaderboardSetImage",
			readBody: `{"data":{"type":"gameCenterLeaderboardSetImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center leaderboard-sets localizations image view --id loc-1`; to replace it, delete it with `asc game-center leaderboard-sets images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "leaderboard sets v2",
			command:  "leaderboard-sets v2 images",
			postPath: "/v2/gameCenterLeaderboardSetImages",
			readPath: "/v2/gameCenterLeaderboardSetLocalizations/loc-1/image",
			readBody: `{"data":{"type":"gameCenterLeaderboardSetImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center leaderboard-sets v2 images view --id img-9`; to replace it, delete it with `asc game-center leaderboard-sets v2 images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "challenges",
			command:  "challenges images",
			postPath: "/v1/gameCenterChallengeImages",
			readPath: "/v1/gameCenterChallengeLocalizations/loc-1/image",
			readBody: `{"data":{"type":"gameCenterChallengeImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center challenges images view --id img-9`; to replace it, delete it with `asc game-center challenges images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "activities",
			command:  "activities images",
			postPath: "/v1/gameCenterActivityImages",
			readPath: "/v1/gameCenterActivityLocalizations/loc-1/image",
			readBody: `{"data":{"type":"gameCenterActivityImages","id":"img-9","attributes":{"fileName":"badge.png","fileSize":1}}}`,
			wantHint: "Hint: Localization loc-1 already has image img-9, and a localization holds one image. View it with `asc game-center activities images view --id img-9`; to replace it, delete it with `asc game-center activities images delete --id img-9 --confirm` and rerun the upload.",
		},
		{
			name:     "achievements image read fails",
			command:  "achievements images",
			postPath: "/v1/gameCenterAchievementImages",
			readPath: "/v1/gameCenterAchievementLocalizations/loc-1/gameCenterAchievementImage",
			readCode: http.StatusForbidden,
			readBody: `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons","detail":"Apple forbidden detail."}]}`,
			wantHint: "Hint: Localization loc-1 already has an image, and a localization holds one image. Show it with `asc game-center achievements localizations image view --id loc-1`; to replace it, delete it with `asc game-center achievements images delete --id IMAGE_ID --confirm` and rerun the upload.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readCode := tc.readCode
			if readCode == 0 {
				readCode = http.StatusOK
			}
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.POST(tc.postPath), asctest.JSON(http.StatusConflict, imageExists))
			reg.Register(asctest.GET(tc.readPath), asctest.JSON(readCode, tc.readBody))

			args := append([]string{"game-center"}, strings.Fields(tc.command)...)
			args = append(args, "upload", "--localization-id", "loc-1", "--file", imagePath)
			_, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != cmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (stderr=%q)", code, cmd.ExitConflict, stderr)
			}
			if !strings.Contains(stderr, "Apple conflict detail.") {
				t.Fatalf("stderr = %q, missing Apple's conflict", stderr)
			}
			if !strings.Contains(stderr, tc.wantHint) {
				t.Fatalf("stderr = %q, missing %q", stderr, tc.wantHint)
			}
		})
	}
}
