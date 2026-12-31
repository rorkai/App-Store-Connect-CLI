package validation

import (
	"fmt"
	"strings"
)

// ValidateTestFlight runs TestFlight validation rules and returns a report.
func ValidateTestFlight(input TestFlightInput, strict bool) TestFlightReport {
	checks := make([]CheckResult, 0)
	checks = append(checks, testflightBuildChecks(input.BuildID, input.Build)...)
	appMismatch := testflightBuildAppChecks(input.AppID, input.BuildAppID, input.Build)
	checks = append(checks, appMismatch...)
	checks = append(checks, betaReviewDetailsChecks(input.BetaReviewDetails)...)
	checks = append(checks, betaAppInfoChecks(input.MissingBetaAppInfo, input.BetaAppInfoCommands)...)
	// Without a build of this app there are no notes to check, and a repair
	// command would edit the other app's build.
	if input.Build != nil && len(appMismatch) == 0 {
		if input.InternalBuildState != nil {
			checks = append(checks, testflightInternalStateChecks(input.Build, *input.InternalBuildState)...)
		}
		checks = append(checks, betaWhatsNewChecks(input.Build, input.AppPrimaryLocale, input.BetaBuildLocalizations)...)
	}
	attachFixCommands(input.AppID, "", checks)

	summary := summarize(checks, strict)

	buildVersion := ""
	if input.Build != nil {
		buildVersion = strings.TrimSpace(input.Build.Version)
	}

	return TestFlightReport{
		AppID:        input.AppID,
		BuildID:      input.BuildID,
		BuildVersion: buildVersion,
		Summary:      summary,
		Checks:       checks,
		Strict:       strict,
	}
}

func testflightBuildChecks(buildID string, build *Build) []CheckResult {
	buildID = strings.TrimSpace(buildID)
	if build == nil {
		message := "build not found"
		if buildID == "" {
			message = "build is missing"
		}
		return []CheckResult{
			{
				ID:           "testflight.build.missing",
				Severity:     SeverityError,
				ResourceType: "build",
				ResourceID:   buildID,
				Message:      message,
				Remediation:  "Pass a valid build ID with --build-id",
			},
		}
	}
	checks := buildChecks(build)
	if strings.TrimSpace(build.ProcessingState) == "" {
		checks = append(checks, CheckResult{
			ID:           "testflight.build.processing_state_unverified",
			Severity:     SeverityWarning,
			Field:        "processingState",
			ResourceType: "build",
			ResourceID:   strings.TrimSpace(build.ID),
			Message:      "App Store Connect did not return the build's processing state",
			Remediation:  "Check that the build has finished processing, then validate again",
		})
	}
	return checks
}

// testflightInternalStateChecks reports a processed build that TestFlight does
// not offer to testers. A state it does not know only warns.
func testflightInternalStateChecks(build *Build, internalState string) []CheckResult {
	state := strings.ToUpper(strings.TrimSpace(internalState))
	check := CheckResult{
		ID:           "testflight.build.internal_state",
		Severity:     SeverityError,
		Field:        "internalBuildState",
		ResourceType: "build",
		ResourceID:   strings.TrimSpace(build.ID),
		Message:      "the build's TestFlight state is " + state,
	}
	switch state {
	case "READY_FOR_BETA_TESTING", "IN_BETA_TESTING":
		return nil
	case "MISSING_EXPORT_COMPLIANCE":
		if checks := buildEncryptionChecks(build); len(checks) > 0 {
			return checks
		}
		check.Severity = SeverityWarning
		check.Remediation = "The build's encryption answer is already set; wait a few minutes, then validate again"
	case "IN_EXPORT_COMPLIANCE_REVIEW":
		check.Remediation = "Wait until Apple finishes the export compliance review, then validate again"
	case "PROCESSING_EXCEPTION":
		check.Remediation = "Choose another build or upload a new one, because App Store Connect failed to process this one"
	case "EXPIRED":
		check.Remediation = "Choose a build that has not expired or upload a new one"
	case "":
		check.Severity = SeverityWarning
		check.Message = "App Store Connect returned no TestFlight state for the build"
		check.Remediation = "Check the build in TestFlight, then validate again"
	default:
		check.Severity = SeverityWarning
		check.Remediation = "Wait until TestFlight offers the build to testers, then validate again"
	}
	return []CheckResult{check}
}

func testflightBuildAppChecks(appID string, buildAppID string, build *Build) []CheckResult {
	appID = strings.TrimSpace(appID)
	buildAppID = strings.TrimSpace(buildAppID)
	if build == nil || appID == "" || buildAppID == "" {
		return nil
	}
	if strings.EqualFold(appID, buildAppID) {
		return nil
	}

	return []CheckResult{
		{
			ID:           "testflight.build.app_mismatch",
			Severity:     SeverityError,
			Field:        "app",
			ResourceType: "build",
			ResourceID:   strings.TrimSpace(build.ID),
			Message:      fmt.Sprintf("build belongs to app %s (expected %s)", buildAppID, appID),
			Remediation:  "Use the correct --app for this build (or select a build for the given app)",
		},
	}
}

func betaReviewDetailsChecks(details *BetaReviewDetails) []CheckResult {
	if details == nil {
		return []CheckResult{
			{
				ID:           "testflight.review_details.missing",
				Severity:     SeverityError,
				ResourceType: "betaAppReviewDetail",
				Message:      "beta app review details are missing",
				Remediation:  "Complete TestFlight beta app review details in App Store Connect",
			},
		}
	}

	var checks []CheckResult
	resourceID := strings.TrimSpace(details.ID)

	if strings.TrimSpace(details.ContactFirstName) == "" {
		checks = append(checks, missingBetaReviewDetailsField("contactFirstName", resourceID))
	}
	if strings.TrimSpace(details.ContactLastName) == "" {
		checks = append(checks, missingBetaReviewDetailsField("contactLastName", resourceID))
	}
	if strings.TrimSpace(details.ContactEmail) == "" {
		checks = append(checks, missingBetaReviewDetailsField("contactEmail", resourceID))
	}
	if strings.TrimSpace(details.ContactPhone) == "" {
		checks = append(checks, missingBetaReviewDetailsField("contactPhone", resourceID))
	}

	if details.DemoAccountRequired {
		if strings.TrimSpace(details.DemoAccountName) == "" {
			checks = append(checks, missingBetaReviewDetailsField("demoAccountName", resourceID))
		}
		if strings.TrimSpace(details.DemoAccountPassword) == "" {
			checks = append(checks, missingBetaReviewDetailsField("demoAccountPassword", resourceID))
		}
	}

	return checks
}

func betaAppInfoChecks(missing, commands []string) []CheckResult {
	if len(missing) == 0 {
		return nil
	}
	return []CheckResult{{
		ID:           "testflight.beta_app_information.missing",
		Severity:     SeverityError,
		ResourceType: "betaAppLocalization",
		Message:      "external testing needs: " + strings.Join(missing, ", "),
		Remediation:  "Set it with " + strings.Join(commands, ". Then run ") + " (replace each UPPERCASE placeholder with the developer's answer)",
		Resolution: &Resolution{
			Fixability:     FixabilityAPIFixable,
			Commands:       commands,
			NeedsUserInput: true,
		},
	}}
}

func missingBetaReviewDetailsField(field string, resourceID string) CheckResult {
	return CheckResult{
		ID:           "testflight.review_details.missing_field",
		Severity:     SeverityError,
		Field:        field,
		ResourceType: "betaAppReviewDetail",
		ResourceID:   resourceID,
		Message:      "beta app review detail field is missing",
		Remediation:  "Complete TestFlight beta app review details",
	}
}

func betaWhatsNewChecks(build *Build, primaryLocale string, localizations []BetaBuildLocalization) []CheckResult {
	primaryLocale = strings.TrimSpace(primaryLocale)

	// Conservative requiredness: ensure at least one localization has "What to Test"
	// populated. We avoid enforcing per-locale completeness, since some apps only
	// ship TestFlight notes in a single language.
	for _, loc := range localizations {
		if strings.TrimSpace(loc.WhatsNew) != "" {
			return nil
		}
	}

	message := `"What to Test" is missing`
	if primaryLocale != "" {
		message = fmt.Sprintf(`"What to Test" is missing (expected at least one localization, e.g. %s)`, primaryLocale)
	}

	check := CheckResult{
		ID:          "testflight.whats_new.missing",
		Severity:    SeverityError,
		Field:       "whatsNew",
		Locale:      primaryLocale,
		Message:     message,
		Remediation: `Add "What to Test" notes for the build`,
	}
	if build != nil {
		check.ResourceType = "build"
		check.ResourceID = strings.TrimSpace(build.ID)
	}
	for _, loc := range localizations {
		if check.Locale == "" || strings.EqualFold(loc.Locale, check.Locale) {
			check.Locale = loc.Locale
			check.whatsNewLocalizationExists = true
			break
		}
	}
	return []CheckResult{check}
}
