package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// VerbatimText is implemented by errors whose message holds literal text, such
// as Apple's own message and commands to run, that a command-tree rewrite must
// leave as is.
type VerbatimText interface {
	error
	VerbatimText()
}

// betaReviewReadinessClient reads the TestFlight information App Store
// Connect checks before it accepts a build for external testing.
type betaReviewReadinessClient interface {
	GetBuildApp(ctx context.Context, buildID string) (*asc.AppResponse, error)
	GetBetaAppLocalizations(ctx context.Context, opts ...asc.BetaAppLocalizationsOption) (*asc.BetaAppLocalizationsResponse, error)
	GetBetaAppReviewDetails(ctx context.Context, opts ...asc.BetaAppReviewDetailsOption) (*asc.BetaAppReviewDetailsResponse, error)
	GetBuildBuildBetaDetail(ctx context.Context, buildID string) (*asc.BuildBetaDetailResponse, error)
	GetBuilds(ctx context.Context, appID string, opts ...asc.BuildsOption) (*asc.BuildsResponse, error)
}

// ExplainBetaReviewSubmissionError adds to submitErr, Apple's 422 for a beta
// app review submission, every empty field external testing needs and the
// command that sets it. Apple names at most one field per attempt, and for the
// feedback email and review contact it says only "Missing requied data.".
// Live (2026-11-22), a build was accepted once the beta app description,
// feedback email and the four review contact fields were set. A build that
// still needs export compliance is listed too. Apple also refuses, with
// "betaAppLocalization must exist for an app", an app whose only beta app
// localizations are in other locales than its primary locale; adding one in
// the primary locale was accepted (live, 2026-12), so that is listed as well.
//
// Apple also answers some apps whose information is complete with
// "There was an error processing your request.: Please try again later." and
// no field. Then it says that nothing asc can set is missing and who can
// clear it, because callers otherwise keep editing fields and retrying.
//
// A build that already has a submission gets ENTITY_UNPROCESSABLE.INVALID_QC_STATE,
// "The build is not in a valid processing state for this operation." (live,
// 2026-12-02, on a build whose submission was APPROVED). Then it names that
// submission instead, since the build's processing is not the cause. For
// ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW it names the build of the same
// version whose review is still open; the API has no way to withdraw that
// submission (only GET and POST on /v1/betaAppReviewSubmissions), so the
// advice is to wait. A build
// TestFlight App Review rejected (externalBuildState BETA_REJECTED) is refused
// with ENTITY_UNPROCESSABLE.BUILD_STATE_NOT_INTERNAL_TESTING; Apple's build
// status reference says a rejected build "can no longer be used in TestFlight"
// and to upload a new build, so that is said instead.
//
// ENTITY_UNPROCESSABLE.SUBMISSION_LIMIT_REACHED is the limit of Apple's
// TestFlight help, "up to six builds for TestFlight App Review within a
// 24-hour period", so only waiting clears it.
//
// submitErr is returned unchanged when it is not a 422, when a read fails, or
// when nothing is missing and Apple named its own reason, so Apple's error is
// never replaced.
func ExplainBetaReviewSubmissionError(ctx context.Context, client buildBetaReviewSubmissionClient, buildID string, submitErr error) error {
	var apiErr *asc.APIError
	if !errors.As(submitErr, &apiErr) || apiErr.HTTPStatusCode() != http.StatusUnprocessableEntity {
		return submitErr
	}
	explanation, hint := describeExistingBetaReviewSubmission(ctx, client, buildID, apiErr)
	if explanation == "" {
		explanation, hint = describeAnotherBuildInBetaReview(ctx, client, buildID, apiErr)
	}
	if explanation == "" {
		explanation, hint = describeClosedBetaReviewVersion(apiErr), closedBetaReviewVersionJSONHint
	}
	if explanation == "" {
		explanation, hint = describeBetaReviewSubmissionLimit(buildID, apiErr)
	}
	if explanation == "" {
		explanation, hint = describeMissingBetaReviewInfo(ctx, client, buildID, apiErr)
	}
	explained := submitErr
	if explanation != "" {
		explained = WithJSONRecoveryHint(betaReviewSubmissionExplainedError{err: submitErr, explanation: explanation}, hint)
	}
	if isAnotherBuildInBetaReview(apiErr) {
		return WithDiagnostic(explained, DiagnosticStateNotReady, "")
	}
	return explained
}

// isAnotherBuildInBetaReview reports whether Apple refused a submission only
// until the review of another build of the same version is finished.
func isAnotherBuildInBetaReview(apiErr *asc.APIError) bool {
	return slices.ContainsFunc(apiErr.AllCodes, func(code string) bool {
		return strings.EqualFold(strings.TrimSpace(code), "ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW")
	})
}

const (
	betaReviewNoWithdrawal = "The App Store Connect API cannot withdraw a beta app review submission, so wait for that review to finish."

	expireOtherBuildInBetaReviewJSONHint JSONHint = "Only if nobody needs the other build any more, you can expire it: asc builds expire --build-id OTHER_BUILD_ID --confirm. This is permanent, and testers of that build lose it. Apple does not document that this unblocks the submission."

	anotherBuildInBetaReviewJSONHint JSONHint = "Another build of the same version is already waiting for or in beta app review. " + betaReviewNoWithdrawal + " Check its state with asc testflight review submissions list --build-id OTHER_BUILD_ID, then retry asc testflight review submit --build-id BUILD_ID --confirm, or add --wait to let asc wait for that review. " + expireOtherBuildInBetaReviewJSONHint

	betaReviewSubmissionLimit = "Apple accepts at most six builds for TestFlight App Review within 24 hours, and this limit is reached. Uploading again or editing TestFlight information does not help."

	betaReviewSubmissionLimitJSONHint JSONHint = betaReviewSubmissionLimit + " Wait until the oldest of those submissions is more than 24 hours old, then run asc testflight review submit --build-id BUILD_ID --confirm. See the submissions with asc testflight review submissions list --app APP_ID --paginate."

	// RejectedBetaBuildNextStep says how to replace a build TestFlight App Review rejected.
	RejectedBetaBuildNextStep = "Read the rejection details in App Store Connect under App Review (they may also be in asc web review threads --app APP_ID, whose threads asc web review show --app APP_ID --thread-id THREAD_ID --plain-text prints), fix the cause, upload a new build with a higher build number, and submit that build"

	existingBetaReviewSubmissionJSONHint JSONHint = "The build already has a beta app review submission, so there is nothing to submit again. Check it with asc testflight review submissions list --build-id BUILD_ID."

	closedBetaReviewVersionJSONHint JSONHint = "App Store Connect no longer accepts beta app review submissions for this build's version number. Raise the version number (CFBundleShortVersionString), upload a new build, and submit it with asc testflight review submit --build-id NEW_BUILD_ID --confirm."

	unexplainedBetaReviewJSONHint JSONHint = "App Store Connect gave no reason, and nothing asc can set is missing. The Account Holder needs to accept any pending agreement at https://appstoreconnect.apple.com/agreements. Otherwise submit the build in App Store Connect under TestFlight, and contact Apple Developer Support if it fails there too."

	betaLocalizationCreateJSONHint JSONHint = " The app has no beta app localization in its primary locale. Create it with asc testflight app-localizations create --app APP_ID --locale PRIMARY_LOCALE --description DESCRIPTION --feedback-email EMAIL."

	betaLocalizationUpdateJSONHint JSONHint = " Find the beta app localization with asc testflight app-localizations list --app APP_ID --paginate --output json, then set only what is missing with asc testflight app-localizations update --id LOCALIZATION_ID"

	betaReviewDetailJSONHint JSONHint = " Find the detail ID with asc testflight review view --app APP_ID --output json, then set what is missing with asc testflight review edit --id DETAIL_ID "

	rejectedBetaBuildJSONHint JSONHint = "TestFlight App Review rejected this build, and a rejected build can no longer be used for external testing. " + RejectedBetaBuildNextStep + " with asc testflight review submit --build-id NEW_BUILD_ID --confirm."
)

// betaReviewSubmissionExplainedError is Apple's submission error followed by
// what external testing still needs. Its text is kept verbatim by command-tree
// rewrites, so the commands it names stay runnable.
type betaReviewSubmissionExplainedError struct {
	err         error
	explanation string
}

func (e betaReviewSubmissionExplainedError) Error() string {
	return e.err.Error() + "\n" + e.explanation
}

func (e betaReviewSubmissionExplainedError) Unwrap() error { return e.err }

// VerbatimText marks the error text as literal: Apple's message and commands.
func (betaReviewSubmissionExplainedError) VerbatimText() {}

func describeExistingBetaReviewSubmission(ctx context.Context, client buildBetaReviewSubmissionClient, buildID string, apiErr *asc.APIError) (string, JSONHint) {
	if !slices.ContainsFunc(apiErr.AllCodes, func(code string) bool {
		return strings.EqualFold(strings.TrimSpace(code), "ENTITY_UNPROCESSABLE.INVALID_QC_STATE")
	}) {
		return "", ""
	}
	submission, err := client.GetBuildBetaAppReviewSubmission(ctx, buildID)
	if err != nil || submission == nil || strings.TrimSpace(submission.Data.ID) == "" {
		return "", ""
	}
	state := ""
	if value := strings.TrimSpace(submission.Data.Attributes.BetaReviewState); value != "" {
		state = fmt.Sprintf(" (betaReviewState %s)", SanitizeTerminal(value))
	}
	return fmt.Sprintf(
		"Build %s already has beta app review submission %s%s, so there is nothing to submit again. Check it with: asc testflight review submissions list --build-id %q",
		SanitizeTerminal(buildID), SanitizeTerminal(strings.TrimSpace(submission.Data.ID)), state, buildID,
	), existingBetaReviewSubmissionJSONHint
}

// describeAnotherBuildInBetaReview names the build that blocks a submission
// Apple refused with ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW: another
// build of the same version whose beta app review is still open.
func describeAnotherBuildInBetaReview(ctx context.Context, client buildBetaReviewSubmissionClient, buildID string, apiErr *asc.APIError) (string, JSONHint) {
	if !isAnotherBuildInBetaReview(apiErr) {
		return "", ""
	}
	other, err := FindOtherBuildInBetaReview(ctx, client, buildID)
	if err != nil || other == nil {
		return "", ""
	}
	return fmt.Sprintf(
		"This submission is blocked: %s.\n"+
			betaReviewNoWithdrawal+"\n"+
			"Check its review state with: asc testflight review submissions list --build-id %q\n"+
			"Once it is reviewed, run again: asc testflight review submit --build-id %q --confirm (add --wait to let asc wait for that review)\n%s",
		SanitizeTerminal(OtherBuildInBetaReviewSummary(*other)), strings.TrimSpace(other.ID), buildID, ExpireOtherBuildInBetaReviewAdvice(other.ID),
	), anotherBuildInBetaReviewJSONHint
}

// describeBetaReviewSubmissionLimit explains Apple's 422 for a submission over
// the number of builds it reviews in a day.
func describeBetaReviewSubmissionLimit(buildID string, apiErr *asc.APIError) (string, JSONHint) {
	if !slices.ContainsFunc(apiErr.AllCodes, func(code string) bool {
		return strings.HasSuffix(strings.ToUpper(strings.TrimSpace(code)), "SUBMISSION_LIMIT_REACHED")
	}) {
		return "", ""
	}
	return fmt.Sprintf(
		betaReviewSubmissionLimit+"\n"+
			"Wait until the oldest of those submissions is more than 24 hours old, then run: asc testflight review submit --build-id %q --confirm\n"+
			"See the submissions with: asc testflight review submissions list --app \"APP_ID\" --paginate",
		buildID,
	), betaReviewSubmissionLimitJSONHint
}

func describeRejectedBetaBuild(buildID string) string {
	return fmt.Sprintf(
		"TestFlight App Review rejected build %s (externalBuildState %s), and a rejected build can no longer be used for external testing, so resubmitting it or editing TestFlight information does not help.\n"+
			RejectedBetaBuildNextStep+": asc testflight review submit --build-id \"NEW_BUILD_ID\" --confirm",
		SanitizeTerminal(buildID), externalBetaStateBetaRejected,
	)
}

// describeClosedBetaReviewVersion explains Apple's 422 "This version and
// prior versions are closed for beta review submission.", which no retry or
// TestFlight edit clears: only a build of a new version number can be
// submitted.
func describeClosedBetaReviewVersion(apiErr *asc.APIError) string {
	if !slices.ContainsFunc(append([]string{apiErr.Title, apiErr.Detail}, apiErr.AllDetails...), func(text string) bool {
		return strings.Contains(strings.ToLower(text), "closed for beta review submission")
	}) {
		return ""
	}
	return "App Store Connect no longer accepts beta app review submissions for this build's version number, so retrying or editing TestFlight information does not help.\n" +
		"Raise the version number (CFBundleShortVersionString), upload a new build, and submit that build: asc testflight review submit --build-id \"NEW_BUILD_ID\" --confirm"
}

func describeMissingBetaReviewInfo(ctx context.Context, client buildBetaReviewSubmissionClient, buildID string, apiErr *asc.APIError) (string, JSONHint) {
	appResp, err := client.GetBuildApp(ctx, buildID)
	if err != nil || appResp == nil || strings.TrimSpace(appResp.Data.ID) == "" {
		return "", ""
	}
	appID := strings.TrimSpace(appResp.Data.ID)
	localizations, err := listBetaReviewLocalizations(ctx, client, appID, asc.Limit[asc.BetaAppLocalizationsOption](200))
	if err != nil {
		return "", ""
	}
	details, err := client.GetBetaAppReviewDetails(ctx, asc.WithBetaAppReviewDetailsAppID(appID))
	if err != nil || details == nil {
		return "", ""
	}

	// The external beta state is extra evidence: when it cannot be read, the
	// TestFlight information above is still reported.
	externalState := ""
	if detail, err := client.GetBuildBuildBetaDetail(ctx, buildID); err == nil && detail != nil {
		externalState = strings.ToUpper(strings.TrimSpace(detail.Data.Attributes.ExternalBuildState))
	}
	if externalState == externalBetaStateBetaRejected {
		return describeRejectedBetaBuild(buildID), rejectedBetaBuildJSONHint
	}

	primaryLocale := strings.TrimSpace(appResp.Data.Attributes.PrimaryLocale)
	var missing, fixes []string
	var hint JSONHint = "App Store Connect needs more TestFlight information before external testing."
	missing, fixes = appendMissingBetaLocalizationInfo(missing, fixes, appID, primaryLocale, localizations.Data)
	if IsMissingBetaAppDescription(apiErr) && !slices.Contains(missing, "beta app description") {
		missing, fixes = appendBlankBetaDescription(missing, fixes, primaryLocale, localizations.Data)
	}
	if len(localizations.Data) == 0 {
		hint += betaLocalizationCreateJSONHint
	} else if len(missing) > 0 {
		hint += betaLocalizationUpdateJSONHint
		if slices.ContainsFunc(missing, func(item string) bool { return strings.HasPrefix(item, "beta app description") }) {
			hint += " --description DESCRIPTION"
		}
		if slices.Contains(missing, "feedback email") {
			hint += " --feedback-email EMAIL"
		}
		hint += "."
	}
	if slices.ContainsFunc(missing, func(item string) bool { return strings.HasPrefix(item, "beta app description in ") }) {
		hint += " Take the localization of the app's primaryLocale (asc apps view --id APP_ID --output json) when its description is blank, and otherwise each localization with a blank one."
	}
	before := len(missing)
	if missing, fixes = appendMissingPrimaryBetaLocalization(missing, fixes, appID, primaryLocale, localizations.Data); len(missing) > before {
		hint += betaLocalizationCreateJSONHint
	}
	if len(details.Data) > 0 {
		before = len(missing)
		var flags string
		missing, fixes, flags = appendMissingBetaReviewDetailInfo(missing, fixes, details.Data[0])
		if flags != "" {
			hint += JSONHint(" Missing: "+strings.Join(missing[before:], "; ")+".") + betaReviewDetailJSONHint + JSONHint(strings.ReplaceAll(flags, `"`, "")+".")
		}
	}
	if externalState == externalBetaStateMissingExportCompliance {
		missing = append(missing, "export compliance for build "+buildID)
		exempt, nonExempt := betaReviewExportComplianceCommands(buildID)
		fixes = append(fixes, exempt, "(or, if the app uses non-exempt encryption: "+nonExempt+")")
		hint += " " + complianceJSONHint
	}
	if len(missing) == 0 {
		if externalState == externalBetaStateReadyForBetaSubmission && len(details.Data) > 0 && betaReviewErrorNamesNoReason(apiErr) {
			return describeUnexplainedBetaReviewRejection(buildID, apiErr), unexplainedBetaReviewJSONHint
		}
		return "", ""
	}

	var b strings.Builder
	b.WriteString("App Store Connect needs this TestFlight information before external testing:\n")
	for _, item := range missing {
		fmt.Fprintf(&b, "  - %s\n", item)
	}
	b.WriteString("Set it with:\n")
	for _, fix := range fixes {
		fmt.Fprintf(&b, "  %s\n", fix)
	}
	fmt.Fprintf(&b, "Then run again: asc testflight review submit --build-id %q --confirm", buildID)
	return b.String(), hint + " Then run asc testflight review submit --build-id BUILD_ID --confirm."
}

// betaReviewErrorNamesNoReason reports whether every entry of Apple's 422 is
// the bare ENTITY_UNPROCESSABLE or MISSING_REQUIRED_DATA code, which name no
// cause, as opposed to a specific one such as another build in review.
func betaReviewErrorNamesNoReason(apiErr *asc.APIError) bool {
	if len(apiErr.AllCodes) == 0 {
		return false
	}
	for _, code := range apiErr.AllCodes {
		switch strings.ToUpper(strings.TrimSpace(code)) {
		case "ENTITY_UNPROCESSABLE", "ENTITY_UNPROCESSABLE.MISSING_REQUIRED_DATA":
		default:
			return false
		}
	}
	return true
}

func describeUnexplainedBetaReviewRejection(buildID string, apiErr *asc.APIError) string {
	var b strings.Builder
	fmt.Fprintf(&b, "App Store Connect gave no reason (%s). Nothing asc can set is missing: ", SanitizeTerminal(apiErr.AllCodes[0]))
	fmt.Fprintf(&b, "the beta app description, feedback email and beta app review contact are set, and build %s is %s.\n", SanitizeTerminal(buildID), externalBetaStateReadyForBetaSubmission)
	b.WriteString("Editing TestFlight information or retrying the same request does not change this answer. Someone with App Store Connect access needs to:\n")
	b.WriteString("  - accept any pending agreement (Account Holder): https://appstoreconnect.apple.com/agreements\n")
	b.WriteString("  - or submit the build in App Store Connect > TestFlight, and contact Apple Developer Support (https://developer.apple.com/contact/) if it fails there too")
	return b.String()
}

// appendMissingBetaLocalizationInfo names the beta app description and
// feedback email still missing. locale is the app's primary locale, which a
// new localization is created in; "" falls back to en-US.
func appendMissingBetaLocalizationInfo(missing, fixes []string, appID, locale string, localizations []asc.Resource[asc.BetaAppLocalizationAttributes]) ([]string, []string) {
	if len(localizations) == 0 {
		if locale == "" {
			locale = "en-US"
		}
		missing = append(missing, "beta app description", "feedback email")
		fixes = append(fixes, betaAppLocalizationCreateCommand(appID, locale))
		return missing, fixes
	}
	hasDescription, hasFeedbackEmail := false, false
	for _, localization := range localizations {
		hasDescription = hasDescription || strings.TrimSpace(localization.Attributes.Description) != ""
		hasFeedbackEmail = hasFeedbackEmail || strings.TrimSpace(localization.Attributes.FeedbackEmail) != ""
	}
	var flags []string
	if !hasDescription {
		missing = append(missing, "beta app description")
		flags = append(flags, `--description "DESCRIPTION"`)
	}
	if !hasFeedbackEmail {
		missing = append(missing, "feedback email")
		flags = append(flags, `--feedback-email "EMAIL"`)
	}
	if len(flags) > 0 {
		fixes = append(fixes, fmt.Sprintf("asc testflight app-localizations update --id %q %s", localizations[0].ID, strings.Join(flags, " ")))
	}
	return missing, fixes
}

// appendBlankBetaDescription names the localizations without a description for
// Apple's refusal of an app that has one in another locale: the primary
// locale's when it is blank, otherwise every blank one.
func appendBlankBetaDescription(missing, fixes []string, primaryLocale string, localizations []asc.Resource[asc.BetaAppLocalizationAttributes]) ([]string, []string) {
	var blank []asc.Resource[asc.BetaAppLocalizationAttributes]
	for _, localization := range localizations {
		if strings.TrimSpace(localization.Attributes.Description) != "" {
			continue
		}
		if primaryLocale != "" && strings.EqualFold(strings.TrimSpace(localization.Attributes.Locale), primaryLocale) {
			blank = []asc.Resource[asc.BetaAppLocalizationAttributes]{localization}
			break
		}
		blank = append(blank, localization)
	}
	for _, localization := range blank {
		missing = append(missing, "beta app description in "+SanitizeTerminal(localization.Attributes.Locale))
		fixes = append(fixes, fmt.Sprintf(`asc testflight app-localizations update --id %q --description "DESCRIPTION"`, localization.ID))
	}
	return missing, fixes
}

// appendMissingPrimaryBetaLocalization names the beta app localization in the
// app's primary locale when the app only has others, which Apple refuses.
func appendMissingPrimaryBetaLocalization(missing, fixes []string, appID, primaryLocale string, localizations []asc.Resource[asc.BetaAppLocalizationAttributes]) ([]string, []string) {
	if primaryLocale == "" || len(localizations) == 0 || slices.ContainsFunc(localizations, func(localization asc.Resource[asc.BetaAppLocalizationAttributes]) bool {
		return strings.EqualFold(strings.TrimSpace(localization.Attributes.Locale), primaryLocale)
	}) {
		return missing, fixes
	}
	return append(missing, fmt.Sprintf("beta app localization in the app's primary locale %s", SanitizeTerminal(primaryLocale))),
		append(fixes, betaAppLocalizationCreateCommand(appID, primaryLocale))
}

// MissingBetaAppInformation reads the beta app localizations of appID and names
// what external testing still needs from them, with the commands that set it.
func MissingBetaAppInformation(ctx context.Context, client buildBetaReviewSubmissionClient, appID, primaryLocale string) (missing, fixes []string, err error) {
	localizations, err := listBetaReviewLocalizations(ctx, client, appID)
	if err != nil {
		return nil, nil, err
	}
	primaryLocale = strings.TrimSpace(primaryLocale)
	missing, fixes = appendMissingBetaLocalizationInfo(nil, nil, appID, primaryLocale, localizations.Data)
	missing, primaryFixes := appendMissingPrimaryBetaLocalization(missing, nil, appID, primaryLocale, localizations.Data)
	if len(primaryFixes) > 0 {
		// Creating the primary localization sets the other fields too.
		fixes = primaryFixes
	}
	return missing, fixes, nil
}

func betaAppLocalizationCreateCommand(appID, locale string) string {
	return fmt.Sprintf("asc testflight app-localizations create --app %q --locale %q --description \"DESCRIPTION\" --feedback-email \"EMAIL\"", appID, locale)
}

func appendMissingBetaReviewDetailInfo(missing, fixes []string, detail asc.Resource[asc.BetaAppReviewDetailAttributes]) ([]string, []string, string) {
	attrs := detail.Attributes
	var flags []string
	var contact []string
	for _, field := range []struct{ label, value, flag string }{
		{"first name", attrs.ContactFirstName, `--contact-first-name "FIRST_NAME"`},
		{"last name", attrs.ContactLastName, `--contact-last-name "LAST_NAME"`},
		{"phone", attrs.ContactPhone, `--contact-phone "PHONE"`},
		{"email", attrs.ContactEmail, `--contact-email "EMAIL"`},
	} {
		if strings.TrimSpace(field.value) == "" {
			contact = append(contact, field.label)
			flags = append(flags, field.flag)
		}
	}
	if len(contact) > 0 {
		missing = append(missing, "beta app review contact "+strings.Join(contact, ", "))
	}
	if attrs.DemoAccountRequired {
		var demo []string
		if strings.TrimSpace(attrs.DemoAccountName) == "" {
			demo = append(demo, "name")
			flags = append(flags, `--demo-account-name "NAME"`)
		}
		if strings.TrimSpace(attrs.DemoAccountPassword) == "" {
			demo = append(demo, "password")
			flags = append(flags, `--demo-account-password "PASSWORD"`)
		}
		if len(demo) > 0 {
			missing = append(missing, "demo account "+strings.Join(demo, ", ")+" (the demo account is marked required)")
		}
	}
	if len(flags) > 0 {
		fixes = append(fixes, fmt.Sprintf("asc testflight review edit --id %q %s", detail.ID, strings.Join(flags, " ")))
	}
	return missing, fixes, strings.Join(flags, " ")
}

// CheckBuildAppOwnership verifies the selected app before acting on an existing
// build, and returns the app's primary locale.
func CheckBuildAppOwnership(ctx context.Context, client betaReviewReadinessClient, appID, buildID string) (string, error) {
	app, err := client.GetBuildApp(ctx, buildID)
	if err != nil {
		return "", fmt.Errorf("read build app: %w", err)
	}
	if app == nil || app.Data.Type != "apps" || app.Data.ID == "" {
		return "", fmt.Errorf("build %s does not belong to app %s", buildID, appID)
	}
	if app.Data.ID != appID {
		return "", fmt.Errorf("build %s does not belong to app %s; pass --app %s to use the app that owns it", buildID, appID, app.Data.ID)
	}
	return strings.TrimSpace(app.Data.Attributes.PrimaryLocale), nil
}

// BuildBetaReviewReadinessOptions controls how CheckBuildBetaReviewReadiness
// waits for the external beta state of the build to settle.
type BuildBetaReviewReadinessOptions struct {
	// PrimaryLocale is the app's primary locale, "" when unknown.
	PrimaryLocale string
	// UsesNonExemptEncryption is the value the build reports, nil when it has none.
	UsesNonExemptEncryption *bool
	// PollInterval is how often a settling state is read again; zero uses the default.
	PollInterval time.Duration
	Stderr       io.Writer
}

// CheckBuildBetaReviewReadiness checks external testing requirements before
// mutations. It waits for a limited time while TestFlight still prepares the build.
func CheckBuildBetaReviewReadiness(ctx context.Context, client buildBetaReviewSubmissionClient, appID, buildID string, opts BuildBetaReviewReadinessOptions) error {
	submission, err := client.GetBuildBetaAppReviewSubmission(ctx, buildID)
	if err == nil {
		if submission == nil || submission.Data.Type != "betaAppReviewSubmissions" || strings.TrimSpace(submission.Data.ID) == "" {
			return fmt.Errorf("beta review submission response is missing its ID")
		}
		return checkBetaReviewSubmissionState(buildID, submission.Data.Attributes.BetaReviewState)
	}
	if !asc.IsNotFound(err) {
		return fmt.Errorf("read beta review submission: %w", err)
	}
	localizations, err := listBetaReviewLocalizations(ctx, client, appID)
	if err != nil {
		return err
	}
	details, err := client.GetBetaAppReviewDetails(ctx, asc.WithBetaAppReviewDetailsAppID(appID))
	if err != nil {
		return fmt.Errorf("read beta review details: %w", err)
	}
	beta, err := WaitForSettledExternalBuildState(ctx, opts.Stderr, client, buildID, opts.UsesNonExemptEncryption, opts.PollInterval)
	if err != nil {
		return fmt.Errorf("read beta build details: %w", err)
	}
	if beta == nil || beta.Data.Type != "buildBetaDetails" || strings.TrimSpace(beta.Data.ID) == "" {
		return fmt.Errorf("invalid build beta details response")
	}
	switch state := strings.ToUpper(strings.TrimSpace(beta.Data.Attributes.ExternalBuildState)); state {
	case externalBetaStateExpired, externalBetaStateNotApplicable:
		err := fmt.Errorf("build %q cannot be distributed to external beta groups (externalBuildState %s)", buildID, state)
		return WithDiagnostic(NewValidationError(err), DiagnosticStateNotReady, "")
	case externalBetaStateProcessingException:
		err := fmt.Errorf("build %q hit a processing exception for external testing (externalBuildState %s). %s", buildID, state, replacementBuildGuidance())
		return WithDiagnostic(NewValidationError(err), DiagnosticStateNotReady, "")
	default:
		if externalStateSettling(state, opts.UsesNonExemptEncryption) {
			err := fmt.Errorf("TestFlight is still preparing build %q (externalBuildState %s), so it cannot be submitted for beta review yet. Wait a few minutes, then retry with --build-id %q instead of uploading again. Watch externalBuildState with: asc builds build-beta-detail view --build-id %q", buildID, state, buildID, buildID)
			return WithDiagnostic(NewValidationError(err), DiagnosticStateNotReady, "")
		}
	}
	if details != nil {
		for _, detail := range details.Data {
			if detail.Type != "betaAppReviewDetails" || strings.TrimSpace(detail.ID) == "" {
				return fmt.Errorf("invalid beta app review details resource")
			}
		}
	}
	missing, fixes := appendMissingBetaLocalizationInfo(nil, nil, appID, opts.PrimaryLocale, localizations.Data)
	missing, fixes = appendMissingPrimaryBetaLocalization(missing, fixes, appID, opts.PrimaryLocale, localizations.Data)
	if details == nil || len(details.Data) == 0 {
		missing = append(missing, "beta app review details")
	} else {
		missing, fixes, _ = appendMissingBetaReviewDetailInfo(missing, fixes, details.Data[0])
	}
	if beta != nil && strings.EqualFold(strings.TrimSpace(beta.Data.Attributes.ExternalBuildState), externalBetaStateMissingExportCompliance) {
		missing = append(missing, "export compliance")
		exempt, nonExempt := betaReviewExportComplianceCommands(buildID)
		fixes = append(fixes, exempt+" or, if the app uses non-exempt encryption, "+nonExempt)
	}
	if len(missing) > 0 {
		message := fmt.Sprintf("external testing requires %s before groups can be assigned or testers notified", strings.Join(missing, ", "))
		if len(fixes) > 0 {
			message += ". Set the missing values with " + strings.Join(fixes, ". Then run ")
		}
		return WithDiagnostic(NewValidationError(errors.New(message)), DiagnosticStateNotReady, "")
	}
	return nil
}

func betaReviewExportComplianceCommands(buildID string) (exempt, nonExempt string) {
	return fmt.Sprintf("asc builds update --build-id %q --uses-non-exempt-encryption=false", buildID),
		fmt.Sprintf("asc encryption declarations assign-builds --id \"DECLARATION_ID\" --build-id %q", buildID)
}

// listBetaReviewLocalizations reads every beta app localization of appID.
func listBetaReviewLocalizations(ctx context.Context, client buildBetaReviewSubmissionClient, appID string, opts ...asc.BetaAppLocalizationsOption) (*asc.BetaAppLocalizationsResponse, error) {
	first, err := client.GetBetaAppLocalizations(ctx, append([]asc.BetaAppLocalizationsOption{asc.WithBetaAppLocalizationAppIDs([]string{appID})}, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("read beta app localizations: %w", err)
	}
	if err := validateBetaReviewLocalizationPage(first); err != nil {
		return nil, err
	}
	all, err := asc.PaginateAll(ctx, first, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
		boundNext, err := BindCollectionNextURL(ctx, client, next, "/v1/betaAppLocalizations", url.Values{"filter[app]": {appID}})
		if err != nil {
			return nil, err
		}
		page, err := client.GetBetaAppLocalizations(ctx, asc.NextURL[asc.BetaAppLocalizationsOption](boundNext))
		if err == nil {
			err = validateBetaReviewLocalizationPage(page)
		}
		return page, err
	})
	if err != nil {
		return nil, err
	}
	localizations, ok := all.(*asc.BetaAppLocalizationsResponse)
	if !ok || localizations == nil {
		return nil, fmt.Errorf("invalid beta app localizations response")
	}
	return localizations, nil
}

func validateBetaReviewLocalizationPage(page *asc.BetaAppLocalizationsResponse) error {
	if page == nil || page.Data == nil {
		return fmt.Errorf("missing beta app localizations response data")
	}
	for _, localization := range page.Data {
		if localization.Type != "betaAppLocalizations" || strings.TrimSpace(localization.ID) == "" {
			return fmt.Errorf("invalid beta app localization resource")
		}
	}
	return nil
}
