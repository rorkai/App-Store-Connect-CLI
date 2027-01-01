package errfmt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestRejectedReadSelectorHints(t *testing.T) {
	const rejectedApp = "A parameter 'include' has an invalid value : ''app' does not exist.'"
	const rejectedAgeBand = "'kidsAgeBand' is not a valid field name"
	const singleFilter = "Too many filters for this type. Only 1 supported."
	for _, tc := range []struct {
		status             int
		path, detail, want string
	}{
		{400, "asc testflight crashes list", singleFilter, "--device-model and --os-version accept several"},
		{400, "asc testflight feedback list", singleFilter, "--device-model and --os-version accept several"},
		{400, "asc testflight crashes list", "Invalid value", ""},
		{400, "asc builds list", singleFilter, ""},
		{400, "asc apps view", rejectedAgeBand, "asc age-rating view --app APP_ID --app-info-id APP_INFO_ID"},
		{400, "asc age-rating view", rejectedAgeBand, ""},
		{400, "asc apps list", rejectedApp, ""},
	} {
		err := &asc.APIError{StatusCode: tc.status, Detail: tc.detail}
		if tc.status == 400 {
			err.Code = "PARAMETER_ERROR.INVALID"
		}
		hint := JSONRecoveryHint(tc.path, err)
		if (tc.want == "" && hint != "") || !strings.Contains(hint, tc.want) || strings.Contains(hint, tc.detail) {
			t.Errorf("%s: JSON hint = %q, want %q", tc.path, hint, tc.want)
		}
		if strings.HasPrefix(tc.path, "asc testflight") && tc.want != "" && !strings.Contains(FormatCommandStderr(tc.path, err), tc.want) {
			t.Errorf("%s: missing %q in stderr", tc.path, tc.want)
		}
	}
}

func TestClassify_MissingAuth(t *testing.T) {
	err := errors.New("wrapped")
	err = wrap(err, shared.ErrMissingAuth)
	ce := Classify(err)
	if ce.Hint == "" {
		t.Fatalf("expected hint, got empty")
	}
}

func TestKeychainApprovalNeededDoesNotSuggestCreatingAnAPIKey(t *testing.T) {
	for _, cause := range []error{auth.ErrKeychainInteractionNotAllowed, auth.ErrKeychainAccessDenied} {
		err := shared.UnreadableKeychainError(auth.WrapKeychainAccessError(cause, "asc auth status --validate", ""))

		stderr := FormatStderr(err)
		if strings.Contains(stderr, auth.APIKeysURL) || !strings.Contains(stderr, "asc auth status --validate") || !strings.Contains(stderr, "Hint: With no profile selected, ASC_KEY_ID") {
			t.Errorf("stderr = %q, want the approval command and environment credentials, and no advice to create an API key", stderr)
		}
		hint := JSONRecoveryHint("asc apps list", err)
		if strings.Contains(hint, auth.APIKeysURL) || !strings.Contains(hint, "asc auth status --validate") || !strings.Contains(hint, "ASC_PRIVATE_KEY_PATH") {
			t.Errorf("JSON hint = %q, want the approval command and environment credentials, and no advice to create an API key", hint)
		}
	}
}

func TestUnreadableKeychainNamesKeychainFreeCredentials(t *testing.T) {
	err := shared.UnreadableKeychainError(fmt.Errorf("keychain read failed; set ASC_BYPASS_KEYCHAIN=1 to bypass: %w", auth.ErrKeychainReadFailed))

	stderr := FormatStderr(err)
	if strings.Contains(stderr, auth.APIKeysURL) || !strings.Contains(stderr, "Hint: ") || !strings.Contains(stderr, "ASC_PRIVATE_KEY_PATH") {
		t.Fatalf("stderr = %q, want environment credentials and no advice to create an API key", stderr)
	}
	// The JSON envelope replaces the message, so its hint alone must name the
	// keychain bypass as well as the environment credentials.
	hint := JSONRecoveryHint("asc apps list", err)
	if strings.Contains(hint, auth.APIKeysURL) || !strings.Contains(hint, "ASC_BYPASS_KEYCHAIN=1") || !strings.Contains(hint, "ASC_PRIVATE_KEY_PATH") {
		t.Fatalf("JSON hint = %q, want the keychain bypass and environment credentials, and no advice to create an API key", hint)
	}
}

func TestClassify_MissingWebSessionUsesItsOwnHint(t *testing.T) {
	err := fmt.Errorf("web review show failed: %w", &shared.MissingWebSessionError{
		Message: "no Apple web session is cached",
		Hint:    "Sign in with 'asc web auth login' in a terminal.",
	})

	ce := Classify(err)
	if ce.Message != "web review show failed: no Apple web session is cached" {
		t.Fatalf("Message = %q", ce.Message)
	}
	if ce.Hint != "Sign in with 'asc web auth login' in a terminal." {
		t.Fatalf("Hint = %q, want the web session hint", ce.Hint)
	}
	if got, want := FormatStderr(err), "Error: web review show failed: no Apple web session is cached\nHint: Sign in with 'asc web auth login' in a terminal.\n"; got != want {
		t.Fatalf("FormatStderr = %q, want %q", got, want)
	}
}

func TestClassify_Forbidden(t *testing.T) {
	apiErr := &asc.APIError{Code: "FORBIDDEN", Title: "Forbidden", Detail: "Nope"}
	ce := Classify(apiErr)
	if ce.Hint == "" {
		t.Fatalf("expected hint, got empty")
	}
}

func TestClassify_AgreementForbiddenDoesNotAddPermissionHint(t *testing.T) {
	apiErr := &asc.APIError{
		Code:        "FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED",
		StatusCode:  403,
		Remediation: "An Account Holder must accept the agreement.",
	}

	classified := Classify(apiErr)
	if classified.Hint != "" {
		t.Fatalf("expected account remediation to suppress generic permission hint, got %q", classified.Hint)
	}
	if !strings.Contains(classified.Message, apiErr.Remediation) {
		t.Fatalf("expected remediation in classified message, got %q", classified.Message)
	}
}

func TestClassify_Timeout(t *testing.T) {
	ce := Classify(context.DeadlineExceeded)
	if ce.Hint != "Increase the request timeout (e.g. set `ASC_TIMEOUT=90s`)." {
		t.Fatalf("expected request timeout hint, got %q", ce.Hint)
	}
}

func TestClassify_TimeoutUploadOperation(t *testing.T) {
	err := fmt.Errorf("builds upload: upload failed: %w", asc.MarkUploadDeadline(fmt.Errorf("upload operation 3: %w", context.DeadlineExceeded)))

	ce := Classify(err)
	if ce.Hint != "Increase the upload timeout (e.g. set `ASC_UPLOAD_TIMEOUT=45m`)." {
		t.Fatalf("expected upload timeout hint, got %q", ce.Hint)
	}
}

func TestClassify_TimeoutReportDownloadNamesGoverningSetting(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "body copy uses the transfer budget",
			err:  fmt.Errorf("analytics download: %w", shared.MarkDownloadDeadline(fmt.Errorf("failed to write report: %w", context.DeadlineExceeded))),
			want: "Increase the download timeout, which `ASC_UPLOAD_TIMEOUT` sets (e.g. `ASC_UPLOAD_TIMEOUT=45m`).",
		},
		{
			name: "waiting for headers uses the request budget",
			err:  fmt.Errorf("analytics download: failed to download report: timed out after 30s awaiting response headers: %w", context.DeadlineExceeded),
			want: "Increase the request timeout (e.g. set `ASC_TIMEOUT=90s`).",
		},
		{
			name: "a command --timeout names its own flag",
			err:  shared.MarkTimeoutFlagDeadline(fmt.Errorf("timed out waiting for build run; check this run with a longer --timeout: %w", context.DeadlineExceeded)),
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Classify(tt.err).Hint; got != tt.want {
				t.Fatalf("hint = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClassify_TimeoutBuildsUploadsListKeepsRequestHint(t *testing.T) {
	err := fmt.Errorf("builds uploads list: failed to fetch: %w", context.DeadlineExceeded)

	ce := Classify(err)
	if ce.Hint != "Increase the request timeout (e.g. set `ASC_TIMEOUT=90s`)." {
		t.Fatalf("expected request timeout hint, got %q", ce.Hint)
	}
}

func TestClassify_ServerErrorSuggestsSystemStatus(t *testing.T) {
	err := fmt.Errorf("apps list: %w", &asc.APIError{Code: "INTERNAL_ERROR", Title: "Unavailable", StatusCode: 503})

	ce := Classify(err)
	if ce.Hint != "Check Apple's service health with `asc system-status --service \"App Store Connect\"`." {
		t.Fatalf("expected system-status hint, got %q", ce.Hint)
	}
}

func TestClassify_NetworkFailureSeparatesBlockedAccessFromFlakyConnections(t *testing.T) {
	dial := func(err error) error {
		return fmt.Errorf("versions list: %w", &url.Error{Op: "Get", URL: "https://api.appstoreconnect.apple.com/v1/apps", Err: &net.OpError{Op: "dial", Net: "tcp", Err: err}})
	}
	tests := []struct {
		name        string
		err         error
		wantBlocked bool
	}{
		{name: "sandbox denies connect", err: dial(os.NewSyscallError("connect", syscall.EPERM)), wantBlocked: true},
		{name: "host does not resolve", err: dial(&net.DNSError{Err: "no such host", Name: "api.appstoreconnect.apple.com", IsNotFound: true}), wantBlocked: true},
		{name: "proxy refuses the host", err: fmt.Errorf("versions list: %w", &url.Error{Op: "Get", URL: "https://api.appstoreconnect.apple.com/v1/apps", Err: &asc.ProxyRefusedError{Proxy: "127.0.0.1:3128", Target: "api.appstoreconnect.apple.com:443", StatusCode: 403, Status: "403 Forbidden"}}), wantBlocked: true},
		{name: "connection refused", err: dial(os.NewSyscallError("connect", syscall.ECONNREFUSED))},
		{name: "temporary DNS failure", err: dial(&net.DNSError{Err: "server misbehaving", Name: "api.appstoreconnect.apple.com", IsTemporary: true})},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			hint := Classify(test.err).Hint
			if got := strings.Contains(hint, "sandbox without network access"); got != test.wantBlocked {
				t.Fatalf("hint = %q, want blocked-access guidance %v", hint, test.wantBlocked)
			}
			if !strings.Contains(hint, "HTTPS_PROXY") {
				t.Fatalf("hint = %q, want proxy guidance", hint)
			}
		})
	}
}

func TestClassify_NonASCServerErrorsDoNotSuggestSystemStatus(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "Apple Ads", err: &appleads.APIError{StatusCode: 503}},
		{name: "StoreKit", err: &storekit.APIError{StatusCode: 503}},
		{name: "web session", err: &web.APIError{Status: 503}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if hint := Classify(test.err).Hint; hint != "" {
				t.Fatalf("unexpected cross-service hint: %q", hint)
			}
		})
	}
}

func TestClassify_PrivacyDataUsages(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		wantHit bool
	}{
		{
			name:    "associated error with appDataUsages path",
			err:     errors.New("submit create: failed to submit for review: Associated errors for /v1/appDataUsages/: missing required data"),
			wantHit: true,
		},
		{
			name:    "associated error with appDataUsagesPublications",
			err:     errors.New("submit create: /v1/appDataUsagesPublications/ not published"),
			wantHit: true,
		},
		{
			name:    "unrelated error",
			err:     errors.New("submit create: failed to attach build"),
			wantHit: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ce := Classify(tt.err)
			if tt.wantHit && ce.Hint == "" {
				t.Fatalf("expected privacy hint, got empty")
			}
			if tt.wantHit && !strings.Contains(ce.Hint, "App Store Connect web UI") {
				t.Fatalf("expected web UI hint, got: %s", ce.Hint)
			}
			if !tt.wantHit && ce.Hint != "" {
				t.Fatalf("did not expect hint for unrelated error, got: %s", ce.Hint)
			}
		})
	}
}

func TestClassify_PrivacyDataUsages_TakesPrecedenceOverForbidden(t *testing.T) {
	err := &asc.APIError{
		Code:   "FORBIDDEN",
		Title:  "Forbidden",
		Detail: "Associated resources failed validation",
		AssociatedErrors: map[string][]asc.APIAssociatedError{
			"/v1/appDataUsages/": {
				{
					Code:   "ENTITY_ERROR.ATTRIBUTE.REQUIRED",
					Detail: "Missing required privacy answers",
				},
			},
		},
	}

	ce := Classify(err)
	if !strings.Contains(ce.Hint, "App Store Connect web UI") {
		t.Fatalf("expected privacy hint to take precedence, got: %s", ce.Hint)
	}
	if strings.Contains(ce.Hint, "role/permissions") {
		t.Fatalf("expected privacy hint, got permissions hint: %s", ce.Hint)
	}
}

// wrap creates an error that Is() matches target without altering the base string.
type isWrapper struct {
	target error
}

func (e isWrapper) Error() string { return "x" }
func (e isWrapper) Is(t error) bool {
	return t == e.target
}

func wrap(base error, target error) error {
	_ = base
	return isWrapper{target: target}
}

func TestClassify_AppNotFoundByBundleIDHintsNumericAppID(t *testing.T) {
	tests := []struct {
		name     string
		id       string
		wantHint string
	}{
		{
			name:     "bundle ID",
			id:       "com.example.app",
			wantHint: "App IDs are numeric. Find this app's ID with `asc apps list --bundle-id \"com.example.app\"` and pass that instead.",
		},
		{
			name:     "numeric app ID",
			id:       "123456789",
			wantHint: "No app with this ID is visible to this API key. Check --app, ASC_APP_ID, or app_id in your asc config, and that the key belongs to the app's team; find app IDs with `asc apps list`.",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id '` + test.id + `'"}]}`
			err := fmt.Errorf("versions list: %w", asc.ParseErrorWithStatus([]byte(body), 404))

			if got := Classify(err).Hint; got != test.wantHint {
				t.Fatalf("Hint = %q, want %q", got, test.wantHint)
			}
		})
	}
}

func TestFormatCommandStderrSanitizesTerminalSequencesWhilePreservingNewlines(t *testing.T) {
	err := &shared.MissingWebSessionError{
		Message: "bad\x1b]52;c;ZmlsZQ==\x07\U000E0001\nline2",
		Hint:    "Run \u202ehint",
	}
	got := FormatStderr(err)
	for _, forbidden := range []string{"\x1b", "\x07", "\U000E0001", "\u202e"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("FormatStderr left unsafe sequence %q in %q", forbidden, got)
		}
	}
	if !strings.Contains(got, "bad]52;c;ZmlsZQ==\nline2") || !strings.Contains(got, "\nHint: Run hint\n") {
		t.Fatalf("FormatStderr = %q", got)
	}
}

func TestConflictCodeNextSteps_MetadataAndIAPReviewScreenshot(t *testing.T) {
	nameTakenBody := `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.DIFFERENT_ACCOUNT","title":"Duplicate app name","detail":"Apple conflict detail."}]}`
	nameTakenErr := fmt.Errorf("metadata mutation failed: %w", asc.ParseErrorWithStatus([]byte(nameTakenBody), 409))

	for _, commandPath := range []string{"asc metadata push", "asc metadata apply"} {
		t.Run(commandPath, func(t *testing.T) {
			stderr := FormatCommandStderr(commandPath, nameTakenErr)
			if strings.Contains(stderr, "--name") {
				t.Fatalf("%s must not suggest nonexistent --name flag: %q", commandPath, stderr)
			}
			for _, want := range []string{"Hint:", "app-info/<locale>.json", "--dir"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("FormatCommandStderr(%q) = %q, missing %q", commandPath, stderr, want)
				}
			}
			jsonHint := JSONRecoveryHint(commandPath, nameTakenErr)
			if strings.Contains(jsonHint, "--name") {
				t.Fatalf("JSONRecoveryHint(%q) must not suggest nonexistent --name flag: %q", commandPath, jsonHint)
			}
			if !strings.Contains(jsonHint, "app-info/<locale>.json") {
				t.Fatalf("JSONRecoveryHint(%q) = %q, missing metadata file guidance", commandPath, jsonHint)
			}
		})
	}

	mediaBlockedBody := `{"errors":[{"status":"409","code":"ENTITY_ERROR.MEDIA_ASSET_CREATION_NOT_ALLOWED","title":"Resource Creation Not Allowed","detail":"Creation of In-App Purchase App Store Review Screenshot is not allowed."}]}`
	mediaBlockedErr := fmt.Errorf("iap review-screenshots create: failed to create: %w", asc.ParseErrorWithStatus([]byte(mediaBlockedBody), 409))
	stderr := FormatCommandStderr("asc iap review-screenshots create", mediaBlockedErr)
	for _, want := range []string{
		"Hint:",
		"asc iap review-screenshots view --iap-id IAP_ID",
		"asc iap review-screenshots delete --screenshot-id SCREENSHOT_ID --confirm",
		"asc iap view --iap-id IAP_ID",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("FormatCommandStderr = %q, missing %q", stderr, want)
		}
	}
	jsonHint := JSONRecoveryHint("asc iap review-screenshots create", mediaBlockedErr)
	if !strings.Contains(jsonHint, "asc iap review-screenshots delete --screenshot-id SCREENSHOT_ID --confirm") {
		t.Fatalf("JSONRecoveryHint = %q", jsonHint)
	}
}

func TestConflictNextSteps_AnalyticsUsersTestersAndSubscriptionImages(t *testing.T) {
	tests := []struct {
		name        string
		commandPath string
		body        string
		wantSubstr  []string
		notWant     []string
	}{
		{
			name:        "localization invalid characters",
			commandPath: "asc localizations update",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_CHARACTERS","title":"Invalid attribute","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "Emoji and other symbols", "remove them from that field"},
			notWant:     []string{"asc versions view"},
		},
		{
			name:        "localization too long",
			commandPath: "asc localizations update",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.TOO_LONG","title":"Invalid attribute","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "Shorten"},
			notWant:     []string{"asc versions view"},
		},
		{
			name:        "localization too short",
			commandPath: "asc localizations update",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.TOO_SHORT","title":"Invalid attribute","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "Expand"},
			notWant:     []string{"asc versions view"},
		},
		{
			name:        "testflight testers invite already accepted",
			commandPath: "asc testflight testers invite",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR.TESTER_INVITE.ALREADY_ACCEPTED","title":"Tester invite cannot be sent","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "already accepted", "asc testflight testers list --app APP_ID --email EMAIL"},
		},
		{
			name:        "testflight testers invite no installable builds",
			commandPath: "asc testflight testers invite",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR.TESTER_INVITE.NO_INSTALLABLE_BUILDS","title":"Tester invite cannot be sent","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc builds list --app APP_ID", "asc builds add-groups --build-id BUILD_ID --group GROUP_ID", "asc builds info --build-id BUILD_ID --include buildBetaDetail"},
			notWant:     []string{"asc testflight testers list"},
		},
		{
			name:        "signing fetch certificate limit reached",
			commandPath: "asc signing fetch",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"There is a problem with the request entity","detail":"You already have a current Distribution certificate or a pending certificate request."}]}`,
			wantSubstr:  []string{"Hint:", "asc certificates list --certificate-type TYPE", "asc certificates revoke --id CERT_ID --confirm"},
		},
		{
			name:        "bundle ids create identifier unavailable",
			commandPath: "asc bundle-ids create",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc bundle-ids list --identifier IDENTIFIER", "--name"},
		},
		{
			name:        "analytics request state conflict",
			commandPath: "asc analytics request",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Conflict","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc analytics requests list --app APP_ID", "--reuse-existing"},
		},
		{
			name:        "users invite duplicate",
			commandPath: "asc users invite",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"Duplicate invitation","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc users list --email EMAIL", "asc users invites list"},
			notWant:     []string{"asc users invites list --email"},
		},
		{
			name:        "accessibility declaration for an unavailable device family",
			commandPath: "asc accessibility update",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR.CANNOT_PUBLISH_APP_MUST_BE_AVAILABLE_ON_APP_STORE_WITH_IPHONE_DEVICE_FAMILY","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc versions list --app APP_ID"},
		},
		{
			name:        "asset library image reference name taken",
			commandPath: "asc asset-library images upload",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"Duplicate","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/referenceName"}}]}`,
			wantSubstr:  []string{"Hint:", "asc asset-library images list --library-id LIBRARY_ID --reference-name NAME", "--reference-name"},
		},
		{
			name:        "asset library video reference name taken",
			commandPath: "asc asset-library videos upload",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"Duplicate","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/referenceName"}}]}`,
			wantSubstr:  []string{"Hint:", "asc asset-library videos list --library-id LIBRARY_ID --reference-name NAME"},
		},
		{
			name:        "subscriptions versions images upload unmodifiable",
			commandPath: "asc subscriptions versions images upload",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR.SUBSCRIPTION_VERSION_UNMODIFIABLE","title":"Version unmodifiable","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc subscriptions versions list --subscription-id SUBSCRIPTION_ID", "asc subscriptions versions create --subscription-id SUBSCRIPTION_ID"},
		},
		{
			name:        "iap versions images create image exists",
			commandPath: "asc iap versions images create",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR.ALREADY_EXISTS","title":"Resource already exists.","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc iap versions images list --version-id VERSION_ID", "asc iap versions images delete --image-id IMAGE_ID --confirm"},
		},
		{
			name:        "offer codes generate expiration past six months",
			commandPath: "asc subscriptions offers offer-codes generate",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"The given expiration date is invalid","detail":"Please select an expiration date no more than 6 months in the future.","source":{"pointer":"/data/attributes/expirationDate"}}]}`,
			wantSubstr:  []string{"Hint:", "at most six months ahead", "--expiration-date YYYY-MM-DD"},
			notWant:     []string{"one-time-codes list"},
		},
		{
			name:        "offer codes generate rejected quantity",
			commandPath: "asc subscriptions offers offer-codes generate",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"Invalid number of codes","detail":"The given number of codes 25 is invalid","source":{"pointer":"/data/attributes/numberOfCodes"}}]}`,
			wantSubstr:  []string{"Hint:", "500–25,000", "--quantity 500"},
		},
		{
			name:        "offer codes generate rejected quantity by pointer",
			commandPath: "asc subscriptions offers offer-codes generate",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/numberOfCodes"}}]}`,
			wantSubstr:  []string{"Hint:", "--quantity 500"},
			notWant:     []string{"one-time-codes list"},
		},
		{
			name:        "offer codes generate for an app that is not live",
			commandPath: "asc subscriptions offers offer-codes generate",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"Invalid state","detail":"The parent App is not active."}]}`,
			wantSubstr:  []string{"Hint:", "Production codes need a live app and an approved subscription", "--environment SANDBOX --quantity 10"},
			notWant:     []string{"one-time-codes list"},
		},
		{
			name:        "product ID of a product that may be deleted",
			commandPath: "asc subscriptions setup",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"Duplicate value","detail":"This product ID has already been used.","source":{"pointer":"/data/attributes/productId"}}]}`,
			wantSubstr:  []string{"Hint:", "asc iap list --app APP_ID --paginate", "it may belong to a deleted product"},
		},
		{
			name:        "offer codes generate unknown conflict",
			commandPath: "asc subscriptions offers offer-codes generate",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc subscriptions offers offer-codes one-time-codes list --offer-code-id OFFER_CODE_ID"},
		},
		{
			name:        "custom codes create rejected quantity",
			commandPath: "asc subscriptions offers offer-codes custom-codes create",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"Invalid number of codes","detail":"The given number of codes 100 is invalid","source":{"pointer":"/data/attributes/numberOfCodes"}}]}`,
			wantSubstr:  []string{"Hint:", "--code CODE --quantity 500"},
			notWant:     []string{"custom-codes list"},
		},
		{
			name:        "custom codes create unknown conflict",
			commandPath: "asc subscriptions offers offer-codes custom-codes create",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc subscriptions offers offer-codes custom-codes list --offer-code-id OFFER_CODE_ID"},
		},
		{
			name:        "iap offer code name taken",
			commandPath: "asc iap offer-codes create",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"An attribute value is invalid.","detail":"The attribute 'referenceName' is already used."}]}`,
			wantSubstr:  []string{"Hint:", "asc iap offer-codes list --iap-id IAP_ID", "different --name"},
		},
		{
			name:        "subscription offer code name taken",
			commandPath: "asc subscriptions offers offer-codes create",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"The provided entity includes an attribute with a value that has already been used","detail":"Name is not unique among all existing offers"}]}`,
			wantSubstr:  []string{"Hint:", "asc subscriptions offers offer-codes list --subscription-id SUB_ID", "different --name"},
		},
		{
			name:        "prices set start date too early",
			commandPath: "asc subscriptions pricing prices set",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"Invalid startDate=2026-12-15, a future date is expected, and must be on or after 2026-12-16"}]}`,
			wantSubstr:  []string{"Hint:", "--start-date YYYY-MM-DD"},
			notWant:     []string{"2026-12-16`", "price-points list"},
		},
		{
			name:        "prices set second scheduled price",
			commandPath: "asc subscriptions pricing prices set",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"You cannot create more than one future prices for territory = USA."}]}`,
			wantSubstr:  []string{"Hint:", "asc subscriptions pricing prices list --subscription-id SUB_ID --territory TERRITORY --plan-type PLAN_TYPE", "asc subscriptions pricing prices delete --price-id PRICE_ID --confirm"},
			notWant:     []string{"prices delete --subscription-id"},
		},
		{
			name:        "prices set unknown conflict",
			commandPath: "asc subscriptions pricing prices set",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc subscriptions pricing price-points list --subscription-id SUB_ID --territory TERRITORY"},
			notWant:     []string{"prices delete"},
		},
		{
			name:        "testflight app localization language exists",
			commandPath: "asc testflight app-localizations create",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"The provided entity includes an attribute with an invalid value","detail":"There is an entity with same 'locale'","source":{"pointer":"/data/attributes/locale"}}]}`,
			wantSubstr:  []string{"Hint:", "asc testflight app-localizations list --app APP_ID --locale LOCALE", "asc testflight app-localizations update --id LOCALIZATION_ID"},
		},
		{
			name:        "testflight app localization description too short",
			commandPath: "asc testflight app-localizations create",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.TOO_SHORT","title":"An attribute value has text that is too short.","detail":"Text for description is too short.","source":{"pointer":"/data/attributes/description"}}]}`,
			notWant:     []string{"asc testflight app-localizations list"},
		},
		{
			name:        "screenshots upload version not editable",
			commandPath: "asc screenshots upload",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Conflict","detail":"Apple conflict detail."}]}`,
			wantSubstr:  []string{"Hint:", "asc versions view --version-id VERSION_ID", "asc screenshots list --version-localization VERSION_LOCALIZATION_ID"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := fmt.Errorf("command failed: %w", asc.ParseErrorWithStatus([]byte(test.body), 409))
			stderr := FormatCommandStderr(test.commandPath, err)
			jsonHint := JSONRecoveryHint(test.commandPath, err)

			for _, want := range test.wantSubstr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("FormatCommandStderr(%q) = %q, missing %q", test.commandPath, stderr, want)
				}
				if want != "Hint:" && !strings.Contains(jsonHint, want) {
					t.Fatalf("JSONRecoveryHint(%q) = %q, missing %q", test.commandPath, jsonHint, want)
				}
			}
			for _, unwanted := range test.notWant {
				if strings.Contains(stderr, unwanted) || strings.Contains(jsonHint, unwanted) {
					t.Fatalf("unexpected %q in stderr=%q / jsonHint=%q", unwanted, stderr, jsonHint)
				}
			}
		})
	}
}

func TestConflictNextSteps_UnmodifiableVersionPointsAtANewVersion(t *testing.T) {
	families := []struct {
		code  string
		group string
		want  []string
		leafs []string
	}{
		{
			"STATE_ERROR.IAP_VERSION_UNMODIFIABLE", "asc iap versions",
			[]string{"asc iap versions list --iap-id IAP_ID", "asc iap versions create --iap-id IAP_ID", "asc review items list --submission SUBMISSION_ID --include inAppPurchaseVersion", "asc review items remove --id ID --confirm"},
			[]string{"localizations create", "localizations update", "localizations delete", "images create", "images update", "images delete"},
		},
		{
			"STATE_ERROR.SUBSCRIPTION_VERSION_UNMODIFIABLE", "asc subscriptions versions",
			[]string{"asc subscriptions versions list --subscription-id SUBSCRIPTION_ID", "asc subscriptions versions create --subscription-id SUBSCRIPTION_ID", "asc review items list --submission SUBMISSION_ID --include subscriptionVersion"},
			[]string{"localizations create", "localizations update", "localizations delete", "images update", "images delete"},
		},
		{
			"STATE_ERROR.SUBSCRIPTION_GROUP_VERSION_UNMODIFIABLE", "asc subscriptions groups versions",
			[]string{"asc subscriptions groups versions list --group-id GROUP_ID", "asc subscriptions groups versions create --group-id GROUP_ID", "asc review items list --submission SUBMISSION_ID --include subscriptionGroupVersion"},
			[]string{"localizations create", "localizations update", "localizations delete"},
		},
	}
	for _, family := range families {
		body := fmt.Sprintf(`{"errors":[{"status":"409","code":%q,"title":"Version unmodifiable","detail":"Apple conflict detail."}]}`, family.code)
		err := fmt.Errorf("command failed: %w", asc.ParseErrorWithStatus([]byte(body), 409))
		for _, leaf := range family.leafs {
			path := family.group + " " + leaf
			stderr, jsonHint := FormatCommandStderr(path, err), JSONRecoveryHint(path, err)
			for _, want := range family.want {
				if !strings.Contains(stderr, want) || !strings.Contains(jsonHint, want) {
					t.Errorf("%s: stderr = %q, JSON hint = %q, both must name %q", path, stderr, jsonHint, want)
				}
			}
		}
	}
}

func TestForbiddenRoleHintsAndSalesBadRequest(t *testing.T) {
	forbidden := fmt.Errorf("command failed: %w", asc.ParseErrorWithStatus([]byte(`{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden","detail":"Resource forbidden"}]}`), 403))
	salesBadReq := fmt.Errorf("analytics sales: %w", &asc.APIError{StatusCode: 400, Code: "PARAMETER_ERROR.INVALID", Detail: "Invalid value for filter[reportDate]."})
	for _, tc := range []struct {
		path string
		err  error
		want []string
	}{
		{path: "asc certificates list", err: forbidden, want: []string{"likely", "Access to Certificates, Identifiers & Profiles", "asc auth status"}},
		{path: "asc signing fetch", err: forbidden, want: []string{"likely", "Access to Certificates, Identifiers & Profiles", "asc auth status"}},
		{path: "asc analytics sales", err: forbidden, want: []string{"likely", "Admin, Finance, or Sales role", "asc auth status"}},
		{path: "asc analytics sales", err: salesBadReq, want: []string{"--vendor, --type, --subtype, --frequency, and --date", "If --type is INSTALLS"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			stderr, jsonHint := FormatCommandStderr(tc.path, tc.err), JSONRecoveryHint(tc.path, tc.err)
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) || !strings.Contains(jsonHint, want) {
					t.Fatalf("stderr=%q jsonHint=%q, missing %q", stderr, jsonHint, want)
				}
			}
		})
	}
	if stderr, jsonHint := FormatCommandStderr("asc analytics instances view", forbidden), JSONRecoveryHint("asc analytics instances view", forbidden); !strings.Contains(stderr, genericForbiddenHint) || jsonHint != "" {
		t.Fatalf("stderr=%q jsonHint=%q, want generic fallback", stderr, jsonHint)
	}
}
