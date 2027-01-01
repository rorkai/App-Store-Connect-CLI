package cmdtest

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Apple's live 422 for a build whose app has a beta app description but no
// feedback email or review contact (disposable app, 2026-11-22).
const betaReviewMissingDataBody = `{"errors":[{"id":"1ccd2628-6151-4418-88c8-6e125020b132","status":"422","code":"ENTITY_UNPROCESSABLE.MISSING_REQUIRED_DATA","title":"Missing required information to submit for external testing","detail":"Missing requied data."}]}`

// Apple's live 422 for a build that already has an approved beta app review
// submission (disposable app, 2026-12-02).
const betaReviewInvalidQCStateBody = `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.INVALID_QC_STATE","title":"The build is not in a valid processing state for this operation.","detail":"The build is not in a valid processing state for this operation."}]}`

// Apple's 422 for a build whose TestFlight information is complete, which
// names no reason.
const betaReviewNoReasonBody = `{"errors":[{"id":"6a1f0c3e-2b7d-4e59-9c1a-0f4b8d2e7a61","status":"422","code":"ENTITY_UNPROCESSABLE","title":"There was an error processing your request.","detail":"Please try again later."}]}`

// A 422 from the submission names one missing field at a time, or none
// ("Missing requied data.", "Please try again later."). The command reads the
// app's TestFlight information and the build's external beta state and lists
// every empty field external testing needs, with the command that sets it.
// When nothing is missing and Apple names no reason, it says so, so the
// caller does not keep editing fields or retrying. When another build of the
// same version is in beta app review, it names that build and the next step.
// When TestFlight App Review rejected the build, it says a new build is needed.
func TestTestFlightReviewSubmitExplainsMissingExternalTestingInfo(t *testing.T) {
	const (
		filledLocalization = `{"data":[{"type":"betaAppLocalizations","id":"loc-1","attributes":{"description":"A beta","feedbackEmail":"beta@example.com","locale":"en-US"}}],"links":{}}`
		filledDetail       = `{"data":[{"type":"betaAppReviewDetails","id":"app-1","attributes":{"contactEmail":"dev@example.com","contactFirstName":"Ada","contactLastName":"Lovelace","contactPhone":"+1 408 555 0100","demoAccountRequired":false}}],"links":{}}`
	)
	tests := []struct {
		name          string
		submitBody    string
		localizations string
		nextPage      string
		detail        string
		externalState string
		submission    string
		inReview      string
		primaryLocale string
		wantAdded     []string
		notAdded      []string
		wantJSONHint  string
	}{
		{
			name:          "feedback email and review contact missing",
			submitBody:    betaReviewMissingDataBody,
			localizations: `{"data":[{"type":"betaAppLocalizations","id":"loc-1","attributes":{"description":"A beta","feedbackEmail":null,"locale":"en-US"}}],"links":{}}`,
			detail:        `{"data":[{"type":"betaAppReviewDetails","id":"app-1","attributes":{"contactEmail":null,"contactFirstName":null,"contactLastName":null,"contactPhone":null,"demoAccountRequired":null}}],"links":{}}`,
			externalState: "READY_FOR_BETA_SUBMISSION",
			wantAdded: []string{
				"App Store Connect needs this TestFlight information before external testing:",
				"  - feedback email",
				"  - beta app review contact first name, last name, phone, email",
				`  asc testflight app-localizations update --id "loc-1" --feedback-email "EMAIL"`,
				`  asc testflight review edit --id "app-1" --contact-first-name "FIRST_NAME" --contact-last-name "LAST_NAME" --contact-phone "PHONE" --contact-email "EMAIL"`,
				`Then run again: asc testflight review submit --build-id "build-1" --confirm`,
			},
			wantJSONHint: "app-localizations update --id LOCALIZATION_ID --feedback-email EMAIL. Missing: ",
		},
		{
			name:          "no beta app localization and a required demo account",
			submitBody:    `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE","title":"betaAppLocalizations not found for this app.","detail":"betaAppLocalization must exist for an app"}]}`,
			localizations: `{"data":[],"links":{}}`,
			detail:        `{"data":[{"type":"betaAppReviewDetails","id":"app-1","attributes":{"contactEmail":"dev@example.com","contactFirstName":"Ada","contactLastName":"Lovelace","contactPhone":"+1 408 555 0100","demoAccountRequired":true}}],"links":{}}`,
			externalState: "READY_FOR_BETA_SUBMISSION",
			primaryLocale: "de-DE",
			wantAdded: []string{
				"  - beta app description",
				"  - feedback email",
				"  - demo account name, password (the demo account is marked required)",
				`  asc testflight app-localizations create --app "app-1" --locale "de-DE" --description "DESCRIPTION" --feedback-email "EMAIL"`,
				`  asc testflight review edit --id "app-1" --demo-account-name "NAME" --demo-account-password "PASSWORD"`,
			},
		},
		{
			name:          "beta app localization only in a locale other than the app's primary locale",
			submitBody:    `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE","title":"betaAppLocalizations not found for this app.","detail":"betaAppLocalization must exist for an app"}]}`,
			localizations: `{"data":[{"type":"betaAppLocalizations","id":"loc-1","attributes":{"description":"Una beta","feedbackEmail":"beta@example.com","locale":"es-ES"}}],"links":{}}`,
			detail:        filledDetail,
			externalState: "READY_FOR_BETA_SUBMISSION",
			primaryLocale: "en-US",
			wantAdded: []string{
				"  - beta app localization in the app's primary locale en-US",
				`  asc testflight app-localizations create --app "app-1" --locale "en-US" --description "DESCRIPTION" --feedback-email "EMAIL"`,
				`Then run again: asc testflight review submit --build-id "build-1" --confirm`,
			},
			wantJSONHint: "external testing. The app has no beta app localization in its primary locale. Create it with asc testflight app-localizations create --app APP_ID --locale PRIMARY_LOCALE --description DESCRIPTION --feedback-email EMAIL. Then run asc testflight review submit --build-id BUILD_ID --confirm.",
		},
		{
			name:          "beta app description only in a locale other than the app's primary locale",
			submitBody:    `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.MISSING_BETA_APP_DESCRIPTION","title":"The request entity is not processable.","detail":"A beta app description is required."}]}`,
			localizations: `{"data":[{"type":"betaAppLocalizations","id":"loc-1","attributes":{"description":"Una beta","feedbackEmail":"beta@example.com","locale":"es-ES"}},{"type":"betaAppLocalizations","id":"loc-2","attributes":{"description":null,"feedbackEmail":null,"locale":"fr-FR"}},{"type":"betaAppLocalizations","id":"loc-3","attributes":{"description":null,"feedbackEmail":"beta@example.com","locale":"en-US"}}],"links":{}}`,
			detail:        filledDetail,
			externalState: "READY_FOR_BETA_SUBMISSION",
			primaryLocale: "en-US",
			wantAdded: []string{
				"  - beta app description in en-US\n",
				`  asc testflight app-localizations update --id "loc-3" --description "DESCRIPTION"`,
				`Then run again: asc testflight review submit --build-id "build-1" --confirm`,
			},
			notAdded:     []string{"loc-2"},
			wantJSONHint: "app-localizations update --id LOCALIZATION_ID --description DESCRIPTION. Take the localization of the app's primaryLocale (asc apps view --id APP_ID --output json) when its description is blank, and otherwise each localization with a blank one. Then run asc testflight review submit",
		},
		{
			name:          "beta app localization in the primary locale on a later page",
			submitBody:    betaReviewMissingDataBody,
			localizations: `{"data":[{"type":"betaAppLocalizations","id":"loc-1","attributes":{"description":"Una beta","feedbackEmail":"beta@example.com","locale":"es-ES"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/betaAppLocalizations?cursor=Mg&filter%5Bapp%5D=app-1&limit=200"}}`,
			nextPage:      filledLocalization,
			detail:        `{"data":[{"type":"betaAppReviewDetails","id":"app-1","attributes":{"contactEmail":null,"contactFirstName":"Ada","contactLastName":"Lovelace","contactPhone":"+1 408 555 0100","demoAccountRequired":false}}],"links":{}}`,
			externalState: "READY_FOR_BETA_SUBMISSION",
			primaryLocale: "en-US",
			wantAdded:     []string{"  - beta app review contact email"},
			notAdded:      []string{"primary locale"},
			wantJSONHint:  "external testing. Missing: beta app review contact email. Find the detail ID with asc testflight review view --app APP_ID --output json, then set what is missing with asc testflight review edit --id DETAIL_ID --contact-email EMAIL. Then run asc testflight review submit",
		},
		{
			name:          "build missing export compliance",
			submitBody:    betaReviewMissingDataBody,
			localizations: filledLocalization,
			detail:        filledDetail,
			externalState: "MISSING_EXPORT_COMPLIANCE",
			wantAdded: []string{
				"  - export compliance for build build-1",
				`  asc builds update --build-id "build-1" --uses-non-exempt-encryption=false`,
				`Then run again: asc testflight review submit --build-id "build-1" --confirm`,
			},
			wantJSONHint: "external testing. TestFlight shows no export-compliance answer for the build. An answer that is already saved can take a few minutes to show",
		},
		{
			name:          "nothing missing and Apple names no reason",
			submitBody:    betaReviewNoReasonBody,
			localizations: filledLocalization,
			detail:        filledDetail,
			externalState: "READY_FOR_BETA_SUBMISSION",
			wantAdded: []string{
				"\nApp Store Connect gave no reason (ENTITY_UNPROCESSABLE). Nothing asc can set is missing:",
				"beta app description, feedback email and beta app review contact are set, and build build-1 is READY_FOR_BETA_SUBMISSION.",
				"Editing TestFlight information or retrying the same request does not change this answer.",
				"https://appstoreconnect.apple.com/agreements",
			},
		},
		{
			name:       "another build of the same version in beta app review",
			submitBody: `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW","title":"Another build in the same train is already in beta review."}]}`,
			inReview:   `{"data":[{"type":"builds","id":"build-0","attributes":{"version":"41"}}],"links":{}}`,
			wantAdded: []string{
				"\nThis submission is blocked: build build-0 (build number 41) of the same version is already waiting for or in beta app review, and App Store Connect accepts no other submission for that version while that review is open.",
				"The App Store Connect API cannot withdraw a beta app review submission, so wait for that review to finish.",
				`Check its review state with: asc testflight review submissions list --build-id "build-0"`,
				`Once it is reviewed, run again: asc testflight review submit --build-id "build-1" --confirm`,
				`Only if nobody needs the other build any more, you can expire it: asc builds expire --build-id "build-0" --confirm. This is permanent, and testers of that build lose it. Apple does not document that this unblocks the submission.`,
			},
			wantJSONHint: "Another build of the same version is already waiting for or in beta app review. The App Store Connect API cannot withdraw a beta app review submission, so wait for that review to finish. Check its state with asc testflight review submissions list --build-id OTHER_BUILD_ID, then retry asc testflight review submit --build-id BUILD_ID --confirm, or add --wait to let asc wait for that review. Only if nobody needs the other build any more, you can expire it: asc builds expire --build-id OTHER_BUILD_ID --confirm. This is permanent, and testers of that build lose it. Apple does not document that this unblocks the submission.",
		},
		{
			name:          "build rejected by TestFlight App Review",
			submitBody:    `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.BUILD_STATE_NOT_INTERNAL_TESTING","title":"The build is not in state for internal testing."}]}`,
			localizations: filledLocalization,
			detail:        filledDetail,
			externalState: "BETA_REJECTED",
			wantAdded: []string{
				"\nTestFlight App Review rejected build build-1 (externalBuildState BETA_REJECTED), and a rejected build can no longer be used for external testing, so resubmitting it or editing TestFlight information does not help.",
				"Read the rejection details in App Store Connect under App Review (they may also be in asc web review threads --app APP_ID, whose threads asc web review show --app APP_ID --thread-id THREAD_ID --plain-text prints), fix the cause, upload a new build with a higher build number, and submit that build: asc testflight review submit --build-id \"NEW_BUILD_ID\" --confirm",
			},
			wantJSONHint: "TestFlight App Review rejected this build, and a rejected build can no longer be used for external testing. Read the rejection details in App Store Connect under App Review (they may also be in asc web review threads --app APP_ID, whose threads asc web review show --app APP_ID --thread-id THREAD_ID --plain-text prints), fix the cause, upload a new build with a higher build number, and submit that build with asc testflight review submit --build-id NEW_BUILD_ID --confirm.",
		},
		{
			name:       "version closed for beta review",
			submitBody: `{"errors":[{"status":"422","title":"Cannot accept new beta review submission.","detail":"This version and prior versions are closed for beta review submission. Please create a new version to upload a build for external testing."}]}`,
			wantAdded: []string{
				"\nApp Store Connect no longer accepts beta app review submissions for this build's version number, so retrying or editing TestFlight information does not help.",
				`Raise the version number (CFBundleShortVersionString), upload a new build, and submit that build: asc testflight review submit --build-id "NEW_BUILD_ID" --confirm`,
			},
		},
		{
			name:       "daily submission limit reached",
			submitBody: `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.SUBMISSION_LIMIT_REACHED","title":"The request entity is not processable.","detail":"The beta submission limit is reached."}]}`,
			wantAdded: []string{
				"\nApple accepts at most six builds for TestFlight App Review within 24 hours, and this limit is reached.",
				`then run: asc testflight review submit --build-id "build-1" --confirm`,
				`asc testflight review submissions list --app "APP_ID" --paginate`,
			},
			wantJSONHint: "Apple accepts at most six builds for TestFlight App Review within 24 hours, and this limit is reached. Uploading again or editing TestFlight information does not help. Wait until the oldest of those submissions is more than 24 hours old, then run asc testflight review submit --build-id BUILD_ID --confirm. See the submissions with asc testflight review submissions list --app APP_ID --paginate.",
		},
		{
			name:       "build already submitted",
			submitBody: betaReviewInvalidQCStateBody,
			submission: `{"data":{"type":"betaAppReviewSubmissions","id":"sub-1","attributes":{"betaReviewState":"APPROVED"}}}`,
			wantAdded: []string{
				"\nBuild build-1 already has beta app review submission sub-1 (betaReviewState APPROVED), so there is nothing to submit again.",
				`asc testflight review submissions list --build-id "build-1"`,
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.POST("/v1/betaAppReviewSubmissions"), asctest.JSON(http.StatusUnprocessableEntity, test.submitBody))
			switch {
			case test.submission != "":
				reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"), asctest.JSON(http.StatusOK, test.submission))
			case test.inReview != "":
				registerAddGroupsVersionReviewReads(reg, test.inReview)
			case test.localizations == "":
			default:
				reg.Register(asctest.GET("/v1/builds/build-1/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1","attributes":{"name":"App","primaryLocale":"`+test.primaryLocale+`"}}}`))
				reg.Register(asctest.GET("/v1/betaAppLocalizations", "filter[app]=app-1", "limit=200"), asctest.JSON(http.StatusOK, test.localizations))
				if test.nextPage != "" {
					reg.Register(asctest.GET("/v1/betaAppLocalizations", "cursor=Mg", "filter[app]=app-1", "limit=200"), asctest.JSON(http.StatusOK, test.nextPage))
				}
				reg.Register(asctest.GET("/v1/betaAppReviewDetails", "filter[app]=app-1"), asctest.JSON(http.StatusOK, test.detail))
				reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"), asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"build-1","attributes":{"externalBuildState":"`+test.externalState+`"}}}`))
			}

			stdout, stderr, runErr := runCommand(t, []string{"testflight", "review", "submit", "--build-id", "build-1", "--confirm"})
			if runErr == nil {
				t.Fatal("expected the submission error")
			}
			var apiErr *asc.APIError
			if !errors.As(runErr, &apiErr) || apiErr.HTTPStatusCode() != http.StatusUnprocessableEntity {
				t.Fatalf("expected Apple's 422 to stay in the error chain, got %v", runErr)
			}
			message := runErr.Error()
			if !strings.HasPrefix(message, "testflight review submit: failed to submit: ") {
				t.Fatalf("expected Apple's error first, got %q", message)
			}
			for _, want := range test.wantAdded {
				if !strings.Contains(message, want) {
					t.Errorf("error is missing %q:\n%s", want, message)
				}
			}
			for _, unwanted := range test.notAdded {
				if strings.Contains(message, unwanted) {
					t.Errorf("error must not contain %q:\n%s", unwanted, message)
				}
			}
			if got := shared.JSONRecoveryHint(runErr); !strings.Contains(got, test.wantJSONHint) || (got != "") != (len(test.wantAdded) > 0) {
				t.Errorf("JSON recovery hint = %q, want it to contain %q", got, test.wantJSONHint)
			}
			if len(test.wantAdded) == 0 && strings.Contains(message, "\n") {
				t.Errorf("expected Apple's error alone, got:\n%s", message)
			}
			if diagnostic, _ := shared.DiagnosticFromError(runErr); (diagnostic.Code == shared.DiagnosticStateNotReady) != (test.inReview != "") {
				t.Errorf("diagnostic = %+v", diagnostic)
			}
			if stdout != "" || stderr != "" {
				t.Fatalf("expected no output, got stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}

func TestTestFlightReviewSubmitWaitsForTheOtherBuild(t *testing.T) {
	const blocked = `{"data":[{"type":"builds","id":"build-0","attributes":{"version":"41"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/builds"}}`
	for _, freed := range []bool{true, false} {
		t.Run(fmt.Sprintf("freed=%t", freed), func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			registerAddGroupsVersionReviewReads(reg, blocked)
			timeout := "30s"
			if freed {
				timeout = "2m"
				registerAddGroupsVersionReviewReads(reg, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/builds"}}`)
				reg.Register(asctest.POST("/v1/betaAppReviewSubmissions"), asctest.JSON(http.StatusCreated, `{"data":{"type":"betaAppReviewSubmissions","id":"sub-1","attributes":{"betaReviewState":"WAITING_FOR_REVIEW"}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/betaAppReviewSubmissions/sub-1"}}`))
			}
			client := stubClient(t, reg)
			synctest.Test(t, func(t *testing.T) {
				stdout, stderr, err := runRootWithDeps(t, client, "testflight", "review", "submit", "--build-id", "build-1", "--confirm", "--wait", "--poll-interval", "1m", "--timeout", timeout)
				if !strings.Contains(stderr, "Waiting up to "+timeout) || strings.Contains(stdout, `"id":"sub-1"`) != freed || (err == nil) != freed {
					t.Fatalf("stdout=%q stderr=%q err=%v", stdout, stderr, err)
				}
				if diagnostic, _ := shared.DiagnosticFromError(err); !freed && diagnostic.Code != shared.DiagnosticStateNotReady {
					t.Fatalf("err=%v diagnostic=%+v", err, diagnostic)
				}
			})
		})
	}
}
