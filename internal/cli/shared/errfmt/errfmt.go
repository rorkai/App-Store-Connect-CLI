package errfmt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

type ClassifiedError struct {
	Message string
	Hint    string
}

const (
	requestTimeoutHint = "Increase the request timeout (e.g. set `ASC_TIMEOUT=90s`)."
	uploadTimeoutHint  = "Increase the upload timeout (e.g. set `ASC_UPLOAD_TIMEOUT=45m`)."
	systemStatusHint   = "Check Apple's service health with `asc system-status --service \"App Store Connect\"`."
	bearerTokenHint    = "Set ASC_BEARER_TOKEN to a new token from the service that holds your private key, set ASC_BEARER_TOKEN_COMMAND to a command that prints one, or unset both to use your configured credentials."
	missingAuthHint    = "Run `asc auth status` to see configured credentials. To add an API key, create one at " + auth.APIKeysURL +
		" and run `" + auth.LoginCommandExample + "` (or set ASC_KEY_ID/ASC_ISSUER_ID/ASC_PRIVATE_KEY_PATH)."
	keychainEnvCredentialsHint = "With no profile selected, ASC_KEY_ID, ASC_ISSUER_ID (or ASC_KEY_TYPE=individual for an individual key) and ASC_PRIVATE_KEY_PATH supply the key without the keychain."
	keychainApprovalHint       = "A stored API key needs keychain approval, which a run without a terminal cannot ask for. Run `asc auth status --validate` once in Terminal and choose Always Allow. " + keychainEnvCredentialsHint
	keychainDeniedHint         = "The keychain refused access to a stored API key. Run `asc auth status --validate` once in Terminal and choose Always Allow. " + keychainEnvCredentialsHint
	keychainUnreachableHint    = "With no profile selected, ASC_KEY_ID, ASC_ISSUER_ID (or ASC_KEY_TYPE=individual for an individual key) and ASC_PRIVATE_KEY_PATH or ASC_PRIVATE_KEY supply the key without the keychain, or store a config-file profile with `asc auth login --bypass-keychain`."
	keychainReadFailedHint     = "This process cannot read the system keychain. Set ASC_BYPASS_KEYCHAIN=1 to use credentials from the config file instead. " + keychainEnvCredentialsHint
	unauthorizedHint           = "App Store Connect rejected the API key: it may have been revoked, its key ID or issuer ID may not match the private key, or this computer's clock may be wrong. " +
		"Test stored keys with `asc auth status --validate`, and replace a revoked key with a new one from " + auth.APIKeysURL + " using `asc auth login`."
	storeKitUnauthorizedHint = "Apple rejected the StoreKit key in use. These commands need an In-App Purchase key (App Store Connect > Users and Access > Integrations > In-App Purchase), not an App Store Connect API key. " +
		"Check that the key is active and that its key ID, issuer ID, private key and bundle ID belong together. They come from a StoreKit profile (--storekit-profile) or the ASC_STOREKIT_* variables, and --bundle-id replaces the bundle ID."
	downloadTimeoutHint  = "Increase the download timeout, which `ASC_UPLOAD_TIMEOUT` sets (e.g. `ASC_UPLOAD_TIMEOUT=45m`)."
	networkHint          = "Check your network connection and proxy settings (HTTPS_PROXY), then retry."
	malformedHint        = "The answer was cut short or was not in the expected format. A proxy, VPN or network sign-in page can answer in the server's place. Verify the outcome of any write before repeating it."
	unansweredWriteHint  = "App Store Connect did not answer this change, so it may already be applied. Check the current state before retrying."
	unreadableWriteHint  = "App Store Connect accepted this change but its reply could not be read, so the change may already be applied. Check the current state before retrying."
	symlinkedConfigHint  = "Replace the symlink with the real file, or set ASC_CONFIG_PATH to the absolute path of a config file whose path contains no symlinks."
	genericForbiddenHint = "Check that your API key has the right role/permissions for this operation in App Store Connect."
	appNotFoundHint      = "No app with this ID is visible to this API key. Check --app, ASC_APP_ID, or app_id in your asc config, and that the key belongs to the app's team; find app IDs with `asc apps list`."
	appIDNotFoundHint    = "No app with this ID is visible to this API key. Check the ID and that the key belongs to the app's team; find app IDs with `asc apps list`."

	ciProductNotFoundHint = "Either this app has no Xcode Cloud product yet, or no app with this ID is visible to this API key; App Store Connect sends the same answer for both. If `asc apps view --id APP_ID` finds the app, Xcode Cloud is not set up for it."
)

// AppIDNotFoundHint is the unknown-app hint for a command without --app,
// where the app ID came from another flag rather than the app defaults.
func AppIDNotFoundHint(err error) string {
	apiErr, _ := errors.AsType[*asc.APIError](err)
	if _, ok := appNotFoundID(apiErr); !ok || appNotFoundBundleID(apiErr) != "" {
		return ""
	}
	return missingAppHint(apiErr, appIDNotFoundHint)
}

// missingAppHint returns unknownApp unless the request read the app's Xcode
// Cloud product. There Apple sends the same 404 for an unknown app and for a
// visible app without Xcode Cloud, so the hint must not pick one.
func missingAppHint(apiErr *asc.APIError, unknownApp string) string {
	if _, path := apiErr.RejectedRequest(); strings.HasSuffix(path, "/ciProduct") {
		return ciProductNotFoundHint
	}
	return unknownApp
}

// BlockedNetworkHint covers a connection the local system or a proxy refused,
// or a host name that did not resolve: retrying unchanged fails the same way.
const BlockedNetworkHint = "The request never reached the server: the connection was blocked, a proxy refused it, or the host name did not resolve. If asc runs in a sandbox without network access (for example an AI agent's), allow network access for asc to the host named in the error and run it again; otherwise check your connection, firewall, VPN, and proxy settings (HTTPS_PROXY)."

func forbiddenRoleHint(path string, err error) string {
	if hint := accountHolderCertificateHint(err); hint != "" {
		return hint
	}
	if hint := analyticsForbiddenHint(err); hint != "" {
		return hint
	}
	if hint := purchaseWriteForbiddenHint(err); hint != "" {
		return hint
	}
	switch {
	case path == "asc analytics sales":
		return "The API key likely lacks Sales and Trends access, which needs a Team API key with the Admin, Finance, or Sales role; Individual API keys cannot access Sales and Trends. Run asc auth status to inspect your active profile."
	case isProvisioningCommandPath(path):
		return "The API key likely lacks provisioning access, which needs a Team API key with Access to Certificates, Identifiers & Profiles (Admin, or an authorized App Manager or Developer role); Individual API keys cannot access provisioning endpoints. Run asc auth status to inspect your active profile."
	default:
		return ""
	}
}

// purchaseWriteForbiddenHint names the roles Apple lists for changing in-app
// purchases and subscriptions. Creating one takes fewer rights than editing,
// pricing or submitting it, so the rejected request decides, not the command.
func purchaseWriteForbiddenHint(err error) string {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr == nil {
		return ""
	}
	method, requestPath := apiErr.RejectedRequest()
	segments := strings.Split(strings.Trim(requestPath, "/"), "/")
	if method == "" || method == http.MethodGet || len(segments) < 2 {
		return ""
	}
	resource := segments[1]
	if !strings.HasPrefix(resource, "inAppPurchase") && !strings.HasPrefix(resource, "subscription") {
		return ""
	}
	if method == http.MethodPost && len(segments) == 2 {
		switch resource {
		case "inAppPurchases", "subscriptions", "subscriptionGroups":
			return "The API key likely lacks a role that can create in-app purchases and subscriptions: Admin, App Manager, Developer, or Marketing. Run asc auth status to inspect your active profile."
		case "inAppPurchaseOfferCodes", "subscriptionOfferCodes", "subscriptionIntroductoryOffers", "subscriptionPromotionalOffers":
			return "The API key likely lacks a role that can set up offers: Admin, App Manager, or Marketing. Run asc auth status to inspect your active profile."
		}
	}
	return "The API key likely lacks the Admin or App Manager role, which editing, pricing and submitting in-app purchases and subscriptions need. Run asc auth status to inspect your active profile."
}

// accountHolderCertificateHint covers certificates only the Account Holder can
// create, such as Developer ID. Team API keys cannot have the Account Holder
// role and Individual keys cannot access provisioning endpoints, so advice to
// change the key would mislead.
func accountHolderCertificateHint(err error) string {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr == nil {
		return ""
	}
	method, requestPath := apiErr.RejectedRequest()
	if method != http.MethodPost || requestPath != "/v1/certificates" || !slices.ContainsFunc(apiErr.AllDetails, func(detail string) bool {
		return strings.Contains(strings.ToLower(detail), "only be performed by the account holder")
	}) {
		return ""
	}
	return "Apple lets only the Account Holder create this certificate, and no API key can do it. Have the Account Holder create it at https://developer.apple.com/account/resources/certificates/add."
}

var provisioningCommandGroups = []string{
	"asc certificates",
	"asc bundle-ids",
	"asc profiles",
	"asc devices",
	"asc pass-type-ids",
	"asc merchant-ids",
	"asc signing",
}

// analyticsForbiddenHint names the role a rejected Analytics Reports request
// needs, from the request path, so `asc api` and the analytics commands get
// the same answer. Apple documents that only Admin manages report requests,
// and that Admin, Finance, and Sales and Reports read their reports.
func analyticsForbiddenHint(err error) string {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr == nil {
		return ""
	}
	_, requestPath := apiErr.RejectedRequest()
	segments := strings.Split(strings.Trim(requestPath, "/"), "/")
	if len(segments) < 2 {
		return ""
	}
	switch {
	case segments[len(segments)-1] == "analyticsReportRequests",
		len(segments) == 3 && segments[1] == "analyticsReportRequests":
		return "The API key likely lacks the Admin role: Apple lets only Admin keys manage analytics report requests, while Finance and Sales and Reports keys can only read the reports of a request an Admin created. Run asc auth status to inspect your active profile."
	case segments[1] == "analyticsReportRequests", segments[1] == "analyticsReports", segments[1] == "analyticsReportInstances", segments[1] == "analyticsReportSegments":
		return "The API key likely lacks access to analytics reports, which needs a Team API key with the Admin, Finance, or Sales and Reports role. Run asc auth status to inspect your active profile."
	}
	return ""
}

const vendorNumberLocation = "the vendor number is below the legal entity name in the Reports section of App Store Connect, and the API cannot look it up"

// reportVendorHint covers a report request that Apple refused over its vendor
// number. For a well-formed number of another team, /v1/salesReports answers
// HTTP 500 instead of an error about the parameter (live, 2026-12-28).
func reportVendorHint(apiErr *asc.APIError) string {
	_, requestPath := apiErr.RejectedRequest()
	switch status := apiErr.HTTPStatusCode(); {
	case requestPath == "/v1/salesReports" && status == http.StatusInternalServerError:
		return "App Store Connect also answers this way when --vendor is not a vendor number of this API key's team. Check it first: " + vendorNumberLocation + ". If it is right, check Apple's service health with `asc system-status --service \"App Store Connect\"`."
	case status != http.StatusBadRequest || !strings.Contains(apiErr.Detail, "Invalid vendor number"):
		return ""
	case requestPath == "/v1/salesReports":
		return "Check --vendor: " + vendorNumberLocation + ". Apple also answers this way for a report type that this vendor does not have, such as NEWSSTAND."
	case requestPath == "/v1/financeReports":
		return "Check --vendor: " + vendorNumberLocation + "."
	}
	return ""
}

func isProvisioningCommandPath(path string) bool {
	for _, group := range provisioningCommandGroups {
		if path == group || strings.HasPrefix(path, group+" ") {
			return true
		}
	}
	return false
}

func Classify(err error) ClassifiedError {
	return classify("", err)
}

func classify(path string, err error) ClassifiedError {
	if err == nil {
		return ClassifiedError{}
	}

	// A read-only refusal is a policy decision, not a command failure: render
	// the refusal itself so the line stays stable regardless of which command
	// wrapped it, and add no hint because the message already names the cause.
	if refused, ok := errors.AsType[*readonly.RefusedError](err); ok {
		return ClassifiedError{Message: refused.Error()}
	}

	// A missing Apple web session carries its own next step; the App Store
	// Connect API credential hint below would send the caller to the wrong
	// sign-in.
	if missing, ok := errors.AsType[*shared.MissingWebSessionError](err); ok {
		return ClassifiedError{Message: err.Error(), Hint: missing.Hint}
	}

	// The broker answered, or was never asked, so this is not a network failure
	// even though it reaches the caller through the HTTP client as a transport
	// error; its message already names the next step. A command that wrapped
	// the refusal in its own next step keeps that hint.
	if _, ok := errors.AsType[*web.BrokerError](err); ok || errors.Is(err, web.ErrWebBrokerRequest) {
		if hinted, ok := errors.AsType[*shared.HintedError](err); ok && hinted.Hint != "" {
			return ClassifiedError{Message: err.Error(), Hint: hinted.Hint}
		}
		return ClassifiedError{Message: err.Error()}
	}

	if hinted, ok := errors.AsType[*shared.HintedError](err); ok {
		return ClassifiedError{Message: err.Error(), Hint: hinted.Hint}
	}

	// The stored-key hint below does not help a caller whose token was signed
	// elsewhere; only the service that holds the key can mint a new one.
	if errors.Is(err, asc.ErrBearerTokenExpired) || errors.Is(err, asc.ErrInvalidBearerToken) || errors.Is(err, asc.ErrBearerTokenRenewal) {
		return ClassifiedError{Message: err.Error(), Hint: bearerTokenHint}
	}

	if errors.Is(err, config.ErrSymlinkedConfig) {
		return ClassifiedError{Message: err.Error(), Hint: symlinkedConfigHint}
	}

	// The key exists and the message names the approval command, so the
	// stored-key hint would send the caller to create a key they already have.
	if errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
		if errors.Is(err, shared.ErrMissingAuth) {
			return ClassifiedError{Message: err.Error(), Hint: keychainEnvCredentialsHint}
		}
		return ClassifiedError{Message: err.Error()}
	}

	if errors.Is(err, shared.ErrMissingAuth) && errors.Is(err, auth.ErrKeychainUnreachable) {
		return ClassifiedError{Message: err.Error(), Hint: keychainUnreachableHint}
	}

	// The message already names what to do about the keychain, and the unread keychain
	// may hold the key, so advice to create a new key would mislead.
	if errors.Is(err, shared.ErrMissingAuth) && (errors.Is(err, auth.ErrKeychainReadFailed) || errors.Is(err, auth.ErrKeychainAccessDenied)) {
		return ClassifiedError{Message: err.Error(), Hint: keychainEnvCredentialsHint}
	}

	if errors.Is(err, shared.ErrMissingAuth) {
		return ClassifiedError{
			Message: err.Error(),
			Hint:    missingAuthHint,
		}
	}

	// Losing the reply can look like a network failure, whose hint says to retry.
	if asc.IsUnreadableWriteResponse(err) {
		return ClassifiedError{Message: err.Error(), Hint: unreadableWriteHint}
	}
	if asc.IsUnansweredWrite(err) {
		hint := unansweredWriteHint
		if errors.Is(err, context.DeadlineExceeded) {
			hint = strings.TrimSpace(hint + " " + TimeoutHint(err))
		}
		return ClassifiedError{Message: err.Error(), Hint: hint}
	}

	if IsNetworkFailure(err) {
		if IsNetworkAccessBlocked(err) {
			return ClassifiedError{Message: err.Error(), Hint: BlockedNetworkHint}
		}
		return ClassifiedError{Message: err.Error(), Hint: networkHint}
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return ClassifiedError{Message: err.Error(), Hint: TimeoutHint(err)}
	}

	var apiErr *asc.APIError
	if errors.As(err, &apiErr) && apiErr.HTTPStatusCode() >= 500 {
		if hint := reportVendorHint(apiErr); hint != "" {
			return ClassifiedError{Message: err.Error(), Hint: hint}
		}
		return ClassifiedError{
			Message: err.Error(),
			Hint:    systemStatusHint,
		}
	}

	if bundleID := appNotFoundBundleID(apiErr); bundleID != "" {
		return ClassifiedError{
			Message: err.Error(),
			Hint:    fmt.Sprintf("App IDs are numeric. Find this app's ID with `asc apps list --bundle-id %q` and pass that instead.", bundleID),
		}
	}
	if _, ok := appNotFoundID(apiErr); ok {
		return ClassifiedError{Message: err.Error(), Hint: missingAppHint(apiErr, appNotFoundHint)}
	}

	if containsPrivacyError(err) {
		return ClassifiedError{
			Message: err.Error(),
			Hint:    "App privacy declarations (data usages) are not available via the public API. Use `asc web privacy pull|plan|apply|publish` or complete App Privacy in the App Store Connect web UI: https://appstoreconnect.apple.com",
		}
	}

	// API-level remediation is already part of the rendered error. Do not add
	// the generic permission hint as well: agreement-blocked 403s are account
	// state, not an API-key role problem, and the two messages conflict.
	var remediationErr *asc.APIError
	if errors.As(err, &remediationErr) && strings.TrimSpace(remediationErr.Remediation) != "" {
		return ClassifiedError{Message: err.Error()}
	}

	if errors.Is(err, asc.ErrForbidden) {
		hint := forbiddenRoleHint(path, err)
		if hint == "" {
			hint = genericForbiddenHint
		}
		return ClassifiedError{
			Message: err.Error(),
			Hint:    hint,
		}
	}

	if errors.Is(err, asc.ErrUnauthorized) {
		return ClassifiedError{
			Message: err.Error(),
			Hint:    unauthorizedHint,
		}
	}

	if IsMalformedResponse(err) {
		return ClassifiedError{Message: err.Error(), Hint: malformedHint}
	}

	if isStoreKitKeyRefused(err) {
		return ClassifiedError{Message: err.Error(), Hint: storeKitUnauthorizedHint}
	}

	return ClassifiedError{
		Message: err.Error(),
		Hint:    "",
	}
}

// IsMalformedResponse reports whether a server answered with a body that could
// not be read or decoded.
func IsMalformedResponse(err error) bool {
	var malformed interface{ MalformedUpstreamResponse() bool }
	return errors.As(err, &malformed) && malformed.MalformedUpstreamResponse()
}

// isStoreKitKeyRefused matches storekit.APIError without importing its package,
// which would make this shared package depend on it.
func isStoreKitKeyRefused(err error) bool {
	var refused interface{ StoreKitKeyRefused() bool }
	return errors.As(err, &refused) && refused.StoreKitKeyRefused()
}

// IsNetworkFailure reports whether err is a failure to reach a server (dial,
// DNS, TLS, proxy, or a dropped connection) rather than a server response or
// local work. It matches the transport error types, never a bare io.EOF, so a
// truncated local file is not mistaken for a network problem.
//
// A transport error caused by the caller's context (a request timeout or
// cancellation) is not a network failure. A retry that its deadline stopped
// after connection failures still is one: its cause is the connection. A
// retry the user cancelled is not.
func IsNetworkFailure(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	transportErr := urlsanitize.TransportCause(err)
	return transportErr != nil && !errors.Is(transportErr, context.DeadlineExceeded)
}

// TimeoutHint names the setting that bounds the deadline err exceeded, or
// returns "" when err is nil or already names its --timeout flag. For a wait
// that its token ended, it says how to get a new token instead.
func TimeoutHint(err error) string {
	if _, ok := errors.AsType[*shared.WaitTokenEndError](err); ok {
		return bearerTokenHint
	}
	switch {
	case err == nil, errors.Is(err, shared.ErrTimeoutFlagDeadline):
		return ""
	case errors.Is(err, asc.ErrUploadDeadline):
		return uploadTimeoutHint
	case errors.Is(err, shared.ErrDownloadDeadline):
		return downloadTimeoutHint
	default:
		return requestTimeoutHint
	}
}

// IsNetworkAccessBlocked reports whether a dial failed before any request was
// sent: the operating system or an HTTPS proxy denied the connection, as a
// network-less or allowlisting sandbox does, or the host name did not resolve.
func IsNetworkAccessBlocked(err error) bool {
	if _, ok := errors.AsType[*asc.ProxyRefusedError](err); ok {
		return true
	}
	opErr, ok := errors.AsType[*net.OpError](err)
	if !ok || opErr.Op != "dial" {
		return false
	}
	if dnsErr, ok := errors.AsType[*net.DNSError](err); ok {
		return dnsErr.IsNotFound
	}
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

// appNotFoundIDPattern matches Apple's 404 detail for an unknown app, such as
// "There is no resource of type 'apps' with id 'com.example.app'". Many
// commands put --app straight into /v1/apps/{id}, so a bundle ID there ends
// in this error instead of a lookup.
var (
	appNotFoundIDPattern = &lazyregexp.Regexp{Expr: `no resource of type 'apps' with id '([^']*)'`}
	bundleIDPattern      = &lazyregexp.Regexp{Expr: `^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`}
)

func appNotFoundID(apiErr *asc.APIError) (string, bool) {
	if apiErr == nil || apiErr.HTTPStatusCode() != http.StatusNotFound {
		return "", false
	}
	match := appNotFoundIDPattern.FindStringSubmatch(apiErr.Detail)
	if match == nil {
		return "", false
	}
	return match[1], true
}

func appNotFoundBundleID(apiErr *asc.APIError) string {
	id, ok := appNotFoundID(apiErr)
	if !ok || !bundleIDPattern.MatchString(id) {
		return ""
	}
	return id
}

// containsPrivacyError checks whether the error references app data usage /
// privacy declaration resources that are not manageable via the API.
func containsPrivacyError(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "appdatausages") || strings.Contains(msg, "appdatausagespublications")
}

const submissionStateRead = "`asc review submissions-get --id SUBMISSION_ID --include items`"

// conflictNextSteps names, per command path, the read command that shows the
// state an App Store Connect 409 conflicted with, so a caller inspects that
// state instead of repeating the same request.
var conflictNextSteps = map[string]string{
	"asc product-pages experiments treatments localizations create":    "Check which locales the treatment already has with `asc product-pages experiments treatments localizations list --treatment-id TREATMENT_ID` before creating another.",
	"asc product-pages custom-pages localizations search-keywords add": "Check which keywords the localization already has with `asc product-pages custom-pages localizations search-keywords list --localization-id LOCALIZATION_ID` before adding more.",
	"asc review items add":                                     "Check the submission's state and items with " + submissionStateRead + ". If the item is already on it, `--if-exists skip` accepts it.",
	"asc review items-add":                                     "Check the submission's state and items with " + submissionStateRead + ". If the item is already on it, `--if-exists skip` accepts it.",
	"asc review items remove":                                  "Check the submission's state and items with " + submissionStateRead + " before changing the item again.",
	"asc review items update":                                  "Check the submission's state and items with " + submissionStateRead + " before changing the item again.",
	"asc review items-remove":                                  "Check the submission's state and items with " + submissionStateRead + " before changing the item again.",
	"asc review items-update":                                  "Check the submission's state and items with " + submissionStateRead + " before changing the item again.",
	"asc review submissions-submit":                            "Check the submission's state and items with " + submissionStateRead + ", and what blocks review with `asc review doctor --app APP_ID`.",
	"asc review submit":                                        "Check the app's review state and blockers with `asc review status --app APP_ID` and `asc review doctor --app APP_ID`.",
	"asc age-rating edit":                                      "Read the stored declaration with `asc age-rating view --app APP_ID` (or --app-info-id or --version-id), then retry with the rejected flag's prerequisites: --social-media true needs --user-generated-content true, and --social-media-age-restricted true needs --age-assurance, --social-media, and --user-generated-content true. Content levels take NONE, INFREQUENT, or FREQUENT.",
	"asc apps rename":                                          "Check the locale's current name with `asc localizations list --app APP_ID --type app-info --locale LOCALE` before retrying the rename.",
	"asc metadata push":                                        metadataConflictNextStep,
	"asc metadata apply":                                       metadataConflictNextStep,
	"asc versions delete":                                      "App Store Connect did not delete this version. It may delete only an editable version of a platform that never had a build. To use another version number instead, rename this one while it is editable: `asc versions update --version-id VERSION_ID --version VERSION`.",
	"asc localizations update":                                 "Check the version's state with `asc versions view --version-id VERSION_ID`, or for app-info localizations `asc localizations list --app APP_ID --type app-info --app-info-fields state`.",
	"asc testflight testers add":                               "Check the tester's current state with `asc testflight testers list --app APP_ID --email EMAIL`.",
	"asc testflight testers invite":                            "Check the tester's current state with `asc testflight testers list --app APP_ID --email EMAIL`.",
	"asc analytics request":                                    "Check existing analytics report requests with `asc analytics requests list --app APP_ID`, or retry with `--reuse-existing` to reuse a matching active request.",
	"asc app-clips default-experiences create":                 "Each App Store version releases one App Clip default experience, and only an editable version accepts one. Check the existing ones with `asc app-clips default-experiences list --app-clip-id APP_CLIP_ID` and change that experience with `asc app-clips default-experiences update --experience-id EXPERIENCE_ID --action ACTION` (or --release-version-id VERSION_ID).",
	"asc app-clips header-images create":                       "A localization holds one header image, and it changes only while the App Store version of its experience is editable. Check the current image with `asc app-clips default-experiences header-image view --localization-id LOCALIZATION_ID`. To replace it, delete it first with `asc app-clips header-images delete --id IMAGE_ID --confirm`.",
	"asc bundle-ids create":                                    "If your team already registered this identifier, find it with `asc bundle-ids list --identifier IDENTIFIER` and use that bundle ID instead of creating another; an identifier another team registered cannot be reused, so choose a different --identifier. Apple also rejects a --name with non-ASCII letters or special characters such as @ & * ' \"; use letters, digits and spaces.",
	"asc subscriptions offers offer-codes generate":            "Check the offer code and its existing batches with `asc subscriptions offers offer-codes view --offer-code-id OFFER_CODE_ID` and `asc subscriptions offers offer-codes one-time-codes list --offer-code-id OFFER_CODE_ID`.",
	"asc subscriptions offers offer-codes custom-codes create": "Check the offer code's existing custom codes with `asc subscriptions offers offer-codes custom-codes list --offer-code-id OFFER_CODE_ID` and the offer code with `asc subscriptions offers offer-codes view --offer-code-id OFFER_CODE_ID`.",
	"asc subscriptions pricing prices set":                     "Check the subscription's current and scheduled prices with `asc subscriptions pricing prices list --subscription-id SUB_ID --territory TERRITORY`, and pick a price point listed for that subscription and territory with `asc subscriptions pricing price-points list --subscription-id SUB_ID --territory TERRITORY`.",
	"asc accessibility create":                                 "An app has one draft declaration per device family. Find it with `asc accessibility list --app APP_ID --device-family FAMILY --state DRAFT` and change it with `asc accessibility update --id DECLARATION_ID` and the same --supports flags.",
	"asc accessibility update":                                 "Check the declaration with `asc accessibility view --id DECLARATION_ID`. Apple publishes it only when a version of the app for its device family is available on the App Store; see `asc versions list --app APP_ID`, and keep the declaration a draft until then.",
	"asc users invite":                                         "Check whether this email already belongs to a team member with `asc users list --email EMAIL` or has a pending invitation with `asc users invites list`.",

	"asc app-events localizations create":                                           "Check the event's state with `asc app-events view --event-id EVENT_ID` and the languages it already has with `asc app-events localizations list --event-id EVENT_ID`. App Store Connect adds a language only while the event is editable.",
	"asc app-events screenshots create":                                             "Check the localization's current screenshots with `asc app-events screenshots list --localization-id LOC_ID`. To replace one, delete it first with `asc app-events screenshots delete --screenshot-id SCREENSHOT_ID --confirm`.",
	"asc app-events video-clips create":                                             "Check the localization's current clips with `asc app-events video-clips list --localization-id LOC_ID`. To replace one, delete it first with `asc app-events video-clips delete --clip-id CLIP_ID --confirm`.",
	"asc product-pages experiments create":                                          "Check the experiments that already exist and their states with `asc product-pages experiments list --v2 --app APP_ID`, or `asc product-pages experiments list --version-id VERSION_ID` for a version.",
	"asc product-pages custom-pages localizations screenshot-sets upload":           customPageMediaConflictHint,
	"asc product-pages experiments treatments localizations screenshot-sets upload": treatmentMediaConflictHint,
	"asc product-pages custom-pages localizations screenshot-sets sync":             customPageMediaConflictHint,
	"asc product-pages experiments treatments localizations screenshot-sets sync":   treatmentMediaConflictHint,
	"asc product-pages custom-pages localizations preview-sets upload":              customPageMediaConflictHint,
	"asc product-pages experiments treatments localizations preview-sets upload":    treatmentMediaConflictHint,
	"asc product-pages custom-pages localizations preview-sets sync":                customPageMediaConflictHint,

	"asc screenshots delete":                        "App Store Connect changes screenshots only while their App Store version is editable. A version created with --copy-metadata-from has its own localizations and screenshots with different IDs. Find the editable version with `asc versions list --app APP_ID`, then list its screenshots with `asc screenshots list --version VERSION_ID` and delete those.",
	"asc screenshots upload":                        "Apple changes screenshots only while the App Store version is editable. Check the version's state with `asc versions view --version-id VERSION_ID`, and inspect the current sets with `asc screenshots list --version-localization VERSION_LOCALIZATION_ID` before retrying.",
	"asc video-previews set-poster-frame":           "Apple accepts a poster frame only after the preview's video finishes processing. Check its `videoDeliveryState` with `asc api GET /v1/appPreviews/PREVIEW_ID` and retry once it is COMPLETE.",
	"asc iap review-screenshots create":             iapReviewScreenshotCreateConflictHint,
	"asc subscriptions versions images upload":      "Check the subscription version's state with `asc subscriptions versions view --id VERSION_ID` and existing images with `asc subscriptions versions images list --version-id VERSION_ID`.",
	"asc game-center achievements images upload":    gameCenterAchievementImageExistsConflictHint,
	"asc game-center achievements v2 images upload": gameCenterAchievementV2ImageExistsConflictHint,
}

const (
	duplicateValueCode                             = "ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE"
	nameTakenCode                                  = shared.AppNameTakenCode
	nameTakenNextStep                              = "Another developer's app already uses this name, so App Store Connect kept the current one. Retry with a different --name."
	nameTakenBySameAccountCode                     = "ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.SAME_ACCOUNT"
	nameTakenBySameAccountNextStep                 = "Another app in your account already uses this name. Find it with `asc apps list --name NAME`, then retry with a different --name."
	newLocaleNameTakenCode                         = "STATE_ERROR.DUPLICATE_NAME.DIFFERENT_ACCOUNT"
	localeNotOfferedNextStep                       = "App Store Connect does not offer this locale. List the accepted codes with `asc localizations supported-locales`."
	appInfoEditStateNextStep                       = "App Store Connect changes these fields only while the version is editable. Find an editable version with `asc versions list --app APP_ID`, or create the next one with `asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM`."
	newLocaleNameTakenNextStep                     = "App Store Connect gives a new locale the app's primary name, and another developer's app already uses that name there. Add the locale with its own name first, using `asc apps rename --app APP_ID --locale LOCALE --name NAME`, then set its texts with `asc localizations update`."
	metadataNewLocaleNameTakenNextStep             = "App Store Connect gives a new locale the app's primary name, and another developer's app already uses that name there. Add app-info/<locale>.json with a `name` for that locale under --dir and run this command again. If --dir has no app-info folder, add the locale with its name first, using `asc apps rename --app APP_ID --locale LOCALE --name NAME`."
	metadataConflictNextStep                       = "The failed action's error on stdout names what App Store Connect rejected. Check the states of the app info and version this targets with `asc apps info list --app APP_ID --fields state` and `asc versions view --app APP_ID --version VERSION`, and pass --app-info APP_INFO_ID to target a different app info."
	metadataNameTakenNextStep                      = "Another developer's app already uses this name, so App Store Connect kept the current one. Change the app-info `name` in app-info/<locale>.json under --dir and retry."
	metadataInvalidCharactersNextStep              = "Apple rejected characters it doesn't accept in the localization field its error names. Emoji and other symbols are the likely cause, followed by pasted formatting or control characters; remove them from that field in its localization file under --dir and retry."
	certificateLimitNextStep                       = "If Apple refused a new certificate because the team already has the maximum for this type, list them with `asc certificates list --certificate-type TYPE` and revoke one no longer used with `asc certificates revoke --id CERT_ID --confirm`."
	iapReviewScreenshotCreateConflictHint          = "An in-app purchase can have only one review screenshot and only accepts uploads in an editable state. Inspect any existing screenshot with `asc iap review-screenshots view --iap-id IAP_ID`, delete it with `asc iap review-screenshots delete --screenshot-id SCREENSHOT_ID --confirm` if replacing it, or check the in-app purchase state with `asc iap view --iap-id IAP_ID`."
	customPageMediaConflictHint                    = "App Store Connect changes this media only while the custom product page version is editable. Check its state with `asc product-pages custom-pages versions list --custom-page-id PAGE_ID`; to change an approved page, create a new version with `asc product-pages custom-pages versions create --custom-page-id PAGE_ID`."
	treatmentMediaConflictHint                     = "App Store Connect changes this media only while the experiment is editable. Check its state with `asc product-pages experiments view --experiment-id EXPERIMENT_ID` (add `--v2` for an experiment created with it)."
	gameCenterAchievementImageExistsConflictHint   = "Each Game Center achievement localization can have only one image. Inspect the existing image with `asc game-center achievements localizations image view --id LOC_ID`, delete it with `asc game-center achievements images delete --id IMAGE_ID --confirm` if replacing it, then retry the upload."
	gameCenterAchievementV2ImageExistsConflictHint = "Each Game Center achievement localization can have only one image. Inspect the existing image with `asc game-center achievements v2 images view --localization-id LOC_ID`, delete it with `asc game-center achievements v2 images delete --id IMAGE_ID --confirm` if replacing it, then retry the upload."
)

// Apple's 409 codes for an in-app purchase or subscription version that has
// left its editable state.
const (
	subscriptionVersionUnmodifiableCode      = "STATE_ERROR.SUBSCRIPTION_VERSION_UNMODIFIABLE"
	iapVersionUnmodifiableCode               = "STATE_ERROR.IAP_VERSION_UNMODIFIABLE"
	subscriptionGroupVersionUnmodifiableCode = "STATE_ERROR.SUBSCRIPTION_GROUP_VERSION_UNMODIFIABLE"
)

var (
	subscriptionVersionUnmodifiableNextStep      = versionUnmodifiableNextStep("subscription", "asc subscriptions versions", "--subscription-id SUBSCRIPTION_ID", "subscriptionVersion", "It may become editable once that item is removed.")
	iapVersionUnmodifiableNextStep               = versionUnmodifiableNextStep("in-app purchase", "asc iap versions", "--iap-id IAP_ID", "inAppPurchaseVersion", "Match the version by Item ID, remove that item by its own ID with `asc review items remove --id ID --confirm`, edit the version, then add it again.")
	subscriptionGroupVersionUnmodifiableNextStep = versionUnmodifiableNextStep("subscription group", "asc subscriptions groups versions", "--group-id GROUP_ID", "subscriptionGroupVersion", "It may become editable once that item is removed.")
)

// versionUnmodifiableNextStep covers every state, because Apple's code does not
// say which one the version is in. A product has one version in progress at a
// time, so creating another is right only when none is. That removing the review
// item unlocks the version is proven for in-app purchases only.
func versionUnmodifiableNextStep(product, versions, owner, item, removeItem string) string {
	return "This " + product + " version can no longer be edited. List all versions with `" + versions + " list " + owner + " --paginate` and go by their state. " +
		"PREPARE_FOR_SUBMISSION: edit that version. " +
		"READY_FOR_REVIEW: it is in a review submission; find it with `asc review submissions-list --app APP_ID --paginate` and `asc review items list --submission SUBMISSION_ID --include " + item + " --paginate`. " + removeItem + " " +
		"WAITING_FOR_REVIEW or IN_REVIEW: wait for the review. " +
		"If none is in progress, create the next version with `" + versions + " create " + owner + "`."
}

// conflictCodeNextSteps replaces a command's conflictNextSteps entry when
// Apple's 409 carries an error code whose recovery differs from the usual one.
var conflictCodeNextSteps = map[string]map[string]string{
	"asc iap offer-codes create":                  {duplicateValueCode: "Another offer in the app already uses this name. Pass a different --name; `asc iap offer-codes list --iap-id IAP_ID` lists the names of one in-app purchase."},
	"asc subscriptions offers offer-codes create": {duplicateValueCode: "Another offer already uses this name. Pass a different --name; `asc subscriptions offers offer-codes list --subscription-id SUB_ID` lists the names of one subscription."},
	"asc apps rename":                             {nameTakenCode: nameTakenNextStep, nameTakenBySameAccountCode: nameTakenBySameAccountNextStep},
	"asc app-setup info set":                      {nameTakenCode: nameTakenNextStep, nameTakenBySameAccountCode: nameTakenBySameAccountNextStep},
	"asc apps info edit": {
		newLocaleNameTakenCode: newLocaleNameTakenNextStep,
		duplicateValueCode:     "The version got this locale in the meantime. Check it with `asc localizations list --version VERSION_ID`, then retry.",
		"STATE_ERROR":          appInfoEditStateNextStep,
		"ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_STATE": appInfoEditStateNextStep,
	},
	"asc migrate import": {
		nameTakenCode:          "Another developer's app already uses this name. Change the locale's name.txt, or default/name.txt if the locale has none, in the metadata directory the import read, and import again.",
		newLocaleNameTakenCode: newLocaleNameTakenNextStep,
	},
	"asc versions update": {"ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_STATE": "App Store Connect changes this attribute only while the version is editable, such as PREPARE_FOR_SUBMISSION. Check its state with `asc versions view --version-id VERSION_ID`."},
	"asc localizations create": {
		newLocaleNameTakenCode: newLocaleNameTakenNextStep,
		duplicateValueCode:     "Check which locales the version already has with `asc localizations list --version VERSION_ID`, and change an existing one with `asc localizations update`.",
	},
	"asc localizations update": {
		nameTakenCode:              nameTakenNextStep,
		nameTakenBySameAccountCode: nameTakenBySameAccountNextStep,
		"ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_CHARACTERS": "Apple rejected characters it doesn't accept in the localization field its error names. Emoji and other symbols are the likely cause, followed by pasted formatting or control characters; remove them from that field and retry.",
		"ENTITY_ERROR.ATTRIBUTE.INVALID.TOO_LONG":           "Shorten the rejected localization field before retrying. Check its character limit for the selected locale.",
		"ENTITY_ERROR.ATTRIBUTE.INVALID.TOO_SHORT":          "Expand the rejected localization field before retrying. To remove a value, check asc localizations update --help for a supported --clear-* flag.",
	},
	"asc certificates create": {"ENTITY_ERROR": certificateLimitNextStep},
	"asc signing fetch": {
		"ENTITY_ERROR": certificateLimitNextStep + " To keep using a certificate whose private key you hold, rerun without --create-missing-certificate or with a smaller --minimum-validity-days.",
	},
	"asc metadata push":  {nameTakenCode: metadataNameTakenNextStep, newLocaleNameTakenCode: metadataNewLocaleNameTakenNextStep, "ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_CHARACTERS": metadataInvalidCharactersNextStep},
	"asc metadata apply": {nameTakenCode: metadataNameTakenNextStep, newLocaleNameTakenCode: metadataNewLocaleNameTakenNextStep + " With --review-dir, make and approve a new plan before you apply it.", "ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_CHARACTERS": metadataInvalidCharactersNextStep},
	"asc iap review-screenshots create": {
		"ENTITY_ERROR.MEDIA_ASSET_CREATION_NOT_ALLOWED": iapReviewScreenshotCreateConflictHint,
	},
	"asc product-pages custom-pages localizations search-keywords add": {
		"STATE_ERROR.NO_RELEASED_LOCALIZATION": "Apple accepts search keywords for a language only after a version with that language is released on the App Store. Check the app's versions and their states with `asc versions list --app APP_ID` and the released version's languages with `asc localizations list --version VERSION_ID`, and retry after a release that includes this language.",
		"ENTITY_ERROR.RELATIONSHIP.INVALID":    "Apple accepts only keywords that the latest approved version has in this language. List them with `asc apps search-keywords list --app APP_ID --platform PLATFORM --locale LOCALE` and retry with those.",
	},
	"asc asset-library images upload": {
		"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE": "Another image in this Asset Library already uses this reference name, which Apple derives from the file name when --reference-name is omitted. Find it with `asc asset-library images list --library-id LIBRARY_ID --reference-name NAME` and reuse it, or retry with a different --reference-name.",
	},
	"asc asset-library videos upload": {
		"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE": "Another video in this Asset Library already uses this reference name, which Apple derives from the file name when --reference-name is omitted. Find it with `asc asset-library videos list --library-id LIBRARY_ID --reference-name NAME` and reuse it, or retry with a different --reference-name.",
	},
	"asc iap versions create": {
		"STATE_ERROR.ALREADY_EXISTS": "An in-app purchase has one version in progress at a time. Inspect the version Apple names with `asc iap versions view --version-id VERSION_ID` and change that version instead of creating another.",
	},
	"asc subscriptions versions create": {
		"STATE_ERROR.ALREADY_EXISTS": "A subscription has one version in progress at a time. Inspect the version Apple names with `asc subscriptions versions view --id VERSION_ID` and change that version instead of creating another.",
	},
	"asc subscriptions groups versions create": {
		"STATE_ERROR.ALREADY_EXISTS": "A subscription group has one version in progress at a time. Inspect the version Apple names with `asc subscriptions groups versions view --version-id VERSION_ID` and change that version instead of creating another.",
	},
	"asc iap versions images create": {
		iapVersionUnmodifiableCode:   iapVersionUnmodifiableNextStep,
		"STATE_ERROR.ALREADY_EXISTS": "This in-app purchase version already has an image. Inspect it with `asc iap versions images list --version-id VERSION_ID`, delete it with `asc iap versions images delete --image-id IMAGE_ID --confirm` if replacing it, then retry.",
	},
	"asc subscriptions versions images upload":               {subscriptionVersionUnmodifiableCode: subscriptionVersionUnmodifiableNextStep},
	"asc subscriptions versions images update":               {subscriptionVersionUnmodifiableCode: subscriptionVersionUnmodifiableNextStep},
	"asc subscriptions versions images delete":               {subscriptionVersionUnmodifiableCode: subscriptionVersionUnmodifiableNextStep},
	"asc subscriptions versions localizations create":        {subscriptionVersionUnmodifiableCode: subscriptionVersionUnmodifiableNextStep},
	"asc subscriptions versions localizations update":        {subscriptionVersionUnmodifiableCode: subscriptionVersionUnmodifiableNextStep},
	"asc subscriptions versions localizations delete":        {subscriptionVersionUnmodifiableCode: subscriptionVersionUnmodifiableNextStep},
	"asc subscriptions versions localizations import":        {subscriptionVersionUnmodifiableCode: subscriptionVersionUnmodifiableNextStep},
	"asc iap versions images update":                         {iapVersionUnmodifiableCode: iapVersionUnmodifiableNextStep},
	"asc iap versions images delete":                         {iapVersionUnmodifiableCode: iapVersionUnmodifiableNextStep},
	"asc iap versions localizations create":                  {iapVersionUnmodifiableCode: iapVersionUnmodifiableNextStep},
	"asc iap versions localizations update":                  {iapVersionUnmodifiableCode: iapVersionUnmodifiableNextStep},
	"asc iap versions localizations delete":                  {iapVersionUnmodifiableCode: iapVersionUnmodifiableNextStep},
	"asc iap versions localizations import":                  {iapVersionUnmodifiableCode: iapVersionUnmodifiableNextStep},
	"asc subscriptions groups versions localizations create": {subscriptionGroupVersionUnmodifiableCode: subscriptionGroupVersionUnmodifiableNextStep},
	"asc subscriptions groups versions localizations update": {subscriptionGroupVersionUnmodifiableCode: subscriptionGroupVersionUnmodifiableNextStep},
	"asc subscriptions groups versions localizations delete": {subscriptionGroupVersionUnmodifiableCode: subscriptionGroupVersionUnmodifiableNextStep},
	"asc subscriptions groups versions localizations import": {subscriptionGroupVersionUnmodifiableCode: subscriptionGroupVersionUnmodifiableNextStep},
	"asc testflight testers invite": {
		"STATE_ERROR.TESTER_INVITE.ALREADY_ACCEPTED":      "This tester has already accepted TestFlight, so no resend is needed. Check their current state with `asc testflight testers list --app APP_ID --email EMAIL`.",
		"STATE_ERROR.TESTER_INVITE.NO_INSTALLABLE_BUILDS": "TestFlight has no valid, non-expired build assigned to a group for this tester. Check recent builds with `asc builds list --app APP_ID` and add an active build to the tester's group with `asc builds add-groups --build-id BUILD_ID --group GROUP_ID` before inviting. An internal group with access to all builds gets new builds by itself, except Xcode Cloud builds, but a new build may not be installable yet: check internalBuildState with `asc builds info --build-id BUILD_ID --include buildBetaDetail --output json` and retry once it is IN_BETA_TESTING.",
	},
}

// conflictPointerNextSteps replaces a command's conflictNextSteps entry when
// Apple's 409 points at the attribute it rejected, which its generic error
// code, such as ENTITY_ERROR.ATTRIBUTE.INVALID, does not name.
var conflictPointerNextSteps = map[string]map[string]string{
	"asc subscriptions offers offer-codes generate": {
		"/data/attributes/numberOfCodes":  "App Store Connect rejected the --quantity. Production batches take 500–25,000 codes and SANDBOX batches 10–10,000: `asc subscriptions offers offer-codes generate --offer-code-id OFFER_CODE_ID --quantity 500 --expiration-date YYYY-MM-DD`.",
		"/data/attributes/expirationDate": "App Store Connect accepts an expiration date at most six months ahead. Retry with an earlier date: `asc subscriptions offers offer-codes generate --offer-code-id OFFER_CODE_ID --quantity QUANTITY --expiration-date YYYY-MM-DD`.",
	},
	"asc subscriptions offers offer-codes custom-codes create": {
		"/data/attributes/numberOfCodes": "App Store Connect rejected the --quantity for this custom code. Retry with 500 or more: `asc subscriptions offers offer-codes custom-codes create --offer-code-id OFFER_CODE_ID --code CODE --quantity 500`.",
	},
	"asc apps info edit":       {"/data/attributes/locale": localeNotOfferedNextStep},
	"asc localizations create": {"/data/attributes/locale": localeNotOfferedNextStep},
	"asc video-previews set-poster-frame": {
		posterFramePointer: posterFrameRefusedHint + " Check the preview's current frame and state with `asc video-previews list --version-localization VERSION_LOCALIZATION_ID`, then retry with a different --time-code.",
	},
	"asc video-previews upload": {
		posterFramePointer: posterFrameRefusedHint + " The uploaded preview was kept: find it with `asc video-previews list --version-localization VERSION_LOCALIZATION_ID` and set a different frame with `asc video-previews set-poster-frame --id PREVIEW_ID --time-code TIMECODE`.",
	},
	"asc asset-library videos set-poster-frame": {
		posterFramePointer: posterFrameRefusedHint + " Check the video's current frame and state with `asc asset-library videos view --id ASSET_ID`, then retry with a different --time-code.",
	},
	"asc asset-library videos upload": {
		posterFramePointer: posterFrameRefusedHint + " Retry with a different --time-code, or omit it and set the frame later with `asc asset-library videos set-poster-frame --id ASSET_ID --time-code TIMECODE`.",
	},
	"asc asset-library manifest apply": {
		posterFramePointer: posterFrameRefusedHint + " Change the entry's previewFrameTimeCode in the --manifest file, and check any video the error names with `asc asset-library videos view --id ASSET_ID`.",
	},
}

var reviewDetailFlags = map[string]string{
	"contactFirstName":    "--contact-first-name",
	"contactLastName":     "--contact-last-name",
	"contactPhone":        "--contact-phone",
	"contactEmail":        "--contact-email",
	"demoAccountName":     "--demo-account-name",
	"demoAccountPassword": "--demo-account-password",
	"demoAccountRequired": "--demo-account-required",
	"notes":               "--notes",
}

// refusedAttributeInputs names, per command path, where the caller sets the
// attribute that Apple's 409 points at.
var refusedAttributeInputs = map[string]map[string]string{
	"asc testflight review edit": reviewDetailFlags,
	"asc review details-create":  reviewDetailFlags,
	"asc review details-update":  reviewDetailFlags,
	"asc review details set": {
		"contactFirstName":    "contactFirstName in the --file JSON",
		"contactLastName":     "contactLastName in the --file JSON",
		"contactPhone":        "contactPhone in the --file JSON",
		"contactEmail":        "contactEmail in the --file JSON",
		"demoAccountName":     "demoAccountName in the --file JSON",
		"demoAccountPassword": "demoAccountPassword in the --file JSON",
		"demoAccountRequired": "demoAccountRequired in the --file JSON",
		"notes":               "notes in the --file JSON",
	},
	"asc iap create": {"reviewNote": "--review-note"},
	"asc iap update": {"reviewNote": "--review-note"},
	"asc iap setup":  {"reviewNote": "--review-note"},
}

// refusedAttributeNextStep names the inputs App Store Connect asked for or
// refused. Every other error code, and every attribute the command does not
// set, gets "".
func refusedAttributeNextStep(path string, entries []asc.APIErrorEntry) string {
	var steps []string
	for _, entry := range entries {
		attribute, found := strings.CutPrefix(entry.Pointer, "/data/attributes/")
		input := refusedAttributeInputs[path][attribute]
		if !found || input == "" {
			continue
		}
		step := ""
		switch entry.Code {
		case "ENTITY_ERROR.ATTRIBUTE.REQUIRED":
			step = "App Store Connect needs a value for " + input + ": add it and run the command again."
		case "ENTITY_ERROR.ATTRIBUTE.INVALID":
			step = "App Store Connect did not accept the value of " + input + ": correct it and run the command again."
			if attribute == "contactPhone" {
				step += " Write the phone number with a plus sign and country code, for example +1 408 555 0100."
			}
		case "ENTITY_ERROR.ATTRIBUTE.NOT_ALLOWED":
			step = "App Store Connect does not allow " + input + " in this request and saved nothing from it. If the command makes other changes and does not require it, run it again without it."
		}
		if step != "" && !slices.Contains(steps, step) {
			steps = append(steps, step)
		}
	}
	return strings.Join(steps, " ")
}

// posterFramePointer is where Apple's 409 points when it refuses a
// well-formed poster frame time code with ENTITY_ERROR.ATTRIBUTE.INVALID.
const (
	posterFramePointer     = "/data/attributes/previewFrameTimeCode"
	posterFrameRefusedHint = "App Store Connect refused this poster frame time code and will refuse the same one again. Choose a time inside the video's length, and with HH:MM:SS:FF keep FF below the video's frame rate. Poster frames can't change once the asset is approved."
)

// PosterFrameRefused reports whether err is Apple's 409 refusing a poster frame
// time code, which retrying with the same time code repeats.
func PosterFrameRefused(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.HTTPStatusCode() != http.StatusConflict {
		return false
	}
	for _, entry := range apiErr.Entries {
		if entry.Pointer == posterFramePointer {
			return true
		}
	}
	return false
}

// conflictDetail pairs lower-case text from Apple's 409 detail with its next
// step, for rejections that carry no source.pointer.
type conflictDetail struct {
	contains string
	nextStep string
}

// conflictDetailNextSteps is consulted after conflictPointerNextSteps.
var conflictDetailNextSteps = map[string][]conflictDetail{
	"asc subscriptions pricing prices set": {
		{"a future date is expected", "App Store Connect only accepts a --start-date on or after the date its error names. Retry with that date: `asc subscriptions pricing prices set --subscription-id SUB_ID --price PRICE --territory TERRITORY --start-date YYYY-MM-DD`."},
		secondScheduledPrice,
	},
	"asc subscriptions pricing prices import": {secondScheduledPrice},
	"asc subscriptions offers offer-codes generate": {
		{"parent app is not active", productionOfferCodesNextStep},
		{"parent subscription is not approved", productionOfferCodesNextStep},
	},
	"asc subscriptions create": {productIDUsed},
	"asc subscriptions setup":  {productIDUsed},
	"asc iap create":           {productIDUsed},
	"asc iap setup":            {productIDUsed},

	"asc testflight app-localizations create":                      {languageExists("app", "asc testflight app-localizations list --app APP_ID --locale LOCALE", "asc testflight app-localizations update --id LOCALIZATION_ID")},
	"asc build-localizations create":                               {languageExists("build's App Store version", "asc build-localizations list --build-id BUILD_ID --locale LOCALE", "asc build-localizations update --id LOCALIZATION_ID")},
	"asc subscriptions groups versions localizations create":       {languageExists("group version", "asc subscriptions groups versions localizations list --version-id VERSION_ID", "asc subscriptions groups versions localizations update --id LOCALIZATION_ID")},
	"asc subscriptions retention-messages localizations create":    {languageExists("message version", "asc subscriptions retention-messages localizations list --version-id VERSION_ID", "asc subscriptions retention-messages localizations update --id LOCALIZATION_ID")},
	"asc app-clips default-experiences localizations create":       {languageExists("experience", "asc app-clips default-experiences localizations list --experience-id EXPERIENCE_ID --locale LOCALE", "asc app-clips default-experiences localizations update --localization-id LOCALIZATION_ID")},
	"asc app-clips invocations localizations create":               {languageExists("invocation", "asc app-clips invocations localizations list --invocation-id INVOCATION_ID", "asc app-clips invocations localizations update --localization-id LOCALIZATION_ID")},
	"asc product-pages custom-pages localizations create":          {languageExists("page version", "asc product-pages custom-pages localizations list --custom-page-version-id VERSION_ID", "asc product-pages custom-pages localizations update --localization-id LOCALIZATION_ID")},
	"asc game-center achievements localizations create":            {languageExists("achievement", "asc game-center achievements localizations list --achievement-id ACHIEVEMENT_ID", "asc game-center achievements localizations update --id LOCALIZATION_ID")},
	"asc game-center achievements v2 localizations create":         {languageExists("achievement version", "asc game-center achievements v2 localizations list --version-id VERSION_ID", "asc game-center achievements v2 localizations update --id LOCALIZATION_ID")},
	"asc game-center activities localizations create":              {languageExists("activity version", "asc game-center activities localizations list --version-id VERSION_ID", "asc game-center activities localizations update --id LOCALIZATION_ID")},
	"asc game-center challenges localizations create":              {languageExists("challenge version", "asc game-center challenges localizations list --version-id VERSION_ID", "asc game-center challenges localizations update --id LOCALIZATION_ID")},
	"asc game-center leaderboards localizations create":            {languageExists("leaderboard", "asc game-center leaderboards localizations list --leaderboard-id LEADERBOARD_ID", "asc game-center leaderboards localizations update --id LOCALIZATION_ID")},
	"asc game-center leaderboards v2 localizations create":         {languageExists("leaderboard version", "asc game-center leaderboards v2 localizations list --version-id VERSION_ID", "asc game-center leaderboards v2 localizations update --id LOCALIZATION_ID")},
	"asc game-center leaderboard-sets localizations create":        {languageExists("leaderboard set", "asc game-center leaderboard-sets localizations list --set-id SET_ID", "asc game-center leaderboard-sets localizations update --id LOCALIZATION_ID")},
	"asc game-center leaderboard-sets v2 localizations create":     {languageExists("leaderboard set version", "asc game-center leaderboard-sets v2 localizations list --version-id VERSION_ID", "asc game-center leaderboard-sets v2 localizations update --id LOCALIZATION_ID")},
	"asc game-center leaderboard-sets member-localizations create": {languageExists("leaderboard in this set", "asc game-center leaderboard-sets member-localizations list --set-id SET_ID --leaderboard-id LEADERBOARD_ID", "asc game-center leaderboard-sets member-localizations update --id LOCALIZATION_ID")},
}

const productionOfferCodesNextStep = "Production codes need a live app and an approved subscription. To test before that, generate sandbox codes with `asc subscriptions offers offer-codes generate --offer-code-id OFFER_CODE_ID --environment SANDBOX --quantity 10 --expiration-date YYYY-MM-DD`."

// productIDUsed covers products that no list shows, because Apple keeps the ID
// of a deleted product.
var productIDUsed = conflictDetail{
	contains: "product id has already been used",
	nextStep: "Look for the product ID with `asc subscriptions list --app APP_ID --paginate` and `asc iap list --app APP_ID --paginate`. If neither lists it, it may belong to a deleted product: Apple keeps those IDs taken, so choose another one.",
}

// languageExists is the next step for a 409 that names the locale. It stays
// conditional because the locale can also be one Apple does not offer.
func languageExists(owner, list, update string) conflictDetail {
	return conflictDetail{
		contains: "locale",
		nextStep: "If the " + owner + " already has this language, find its localization ID with `" + list + "` and change it with `" + update + "` and the options to change.",
	}
}

// secondScheduledPrice deletes only the conflicting price by ID: a bulk delete
// by territory would also remove the other billing plan's schedule.
var secondScheduledPrice = conflictDetail{
	contains: "more than one future price",
	nextStep: "A territory can have only one scheduled price per billing plan. Find it with `asc subscriptions pricing prices list --subscription-id SUB_ID --territory TERRITORY --plan-type PLAN_TYPE`, delete only that price with `asc subscriptions pricing prices delete --price-id PRICE_ID --confirm`, then retry.",
}

// ConflictNextStep is the next step for an HTTP 409 that the command at path
// received, or "" when err is not a 409 or the command has none.
func ConflictNextStep(path string, err error) string {
	if apiErr, ok := errors.AsType[*asc.APIError](err); !ok || apiErr.HTTPStatusCode() != http.StatusConflict {
		return ""
	}
	return conflictNextStep(path, err)
}

func conflictNextStep(path string, err error) string {
	if apiErr, ok := errors.AsType[*asc.APIError](err); ok {
		for _, code := range apiErr.AllCodes {
			if hint := conflictCodeNextSteps[path][code]; hint != "" {
				return hint
			}
		}
		for _, entry := range apiErr.Entries {
			if hint := conflictPointerNextSteps[path][entry.Pointer]; hint != "" {
				return hint
			}
		}
		for _, entry := range apiErr.Entries {
			if entry.Code == duplicateValueCode && entry.Pointer == "/data/attributes/productId" && slices.Contains(conflictDetailNextSteps[path], productIDUsed) {
				return productIDUsed.nextStep
			}
		}
		if hint := refusedAttributeNextStep(path, apiErr.Entries); hint != "" {
			return hint
		}
		details := apiErr.AllDetails
		if len(details) == 0 {
			details = []string{apiErr.Detail}
		}
		for _, detail := range details {
			for _, known := range conflictDetailNextSteps[path] {
				if strings.Contains(strings.ToLower(detail), known.contains) {
					return known.nextStep
				}
			}
		}
	}
	return conflictNextSteps[path]
}

func JSONBearerTokenRecoveryHint(err error) string {
	if _, ok := errors.AsType[*shared.WaitTokenEndError](err); ok {
		return bearerTokenHint
	}
	if errors.Is(err, asc.ErrBearerTokenExpired) || errors.Is(err, asc.ErrInvalidBearerToken) || errors.Is(err, asc.ErrBearerTokenRenewal) {
		return bearerTokenHint
	}
	return ""
}

func rejectedReadSelectorHint(path string, apiErr *asc.APIError) string {
	if hint := reportVendorHint(apiErr); hint != "" {
		return hint
	}
	if apiErr.HTTPStatusCode() != http.StatusBadRequest {
		return ""
	}
	entries := apiErr.Entries
	if len(entries) == 0 {
		entries = []asc.APIErrorEntry{{Code: apiErr.Code, Detail: apiErr.Detail}}
	}
	for _, entry := range entries {
		if entry.Code != "PARAMETER_ERROR.INVALID" {
			continue
		}
		switch path {
		case "asc testflight crashes list", "asc testflight feedback list":
			if strings.Contains(entry.Detail, "Too many filters for this type. Only 1 supported.") {
				return "Use one value for each filter, and run a separate request for each further value. --device-model and --os-version accept several."
			}
		case "asc analytics sales":
			return "Verify --vendor, --type, --subtype, --frequency, and --date match an available App Store Connect sales report. If --type is INSTALLS, Apple stopped generating new INSTALLS reports on November 4, 2026."
		case "asc apps", "asc apps list", "asc apps view", "asc apps info list", "asc apps info view", "asc localizations list", "asc xcode-cloud products app":
			if strings.Contains(entry.Detail, "'kidsAgeBand' is not a valid field name") {
				return "Remove kidsAgeBand from the app info fields. Read it with asc age-rating view --app APP_ID --app-info-id APP_INFO_ID."
			}
		}
	}
	return ""
}

func JSONRecoveryHint(path string, err error) string {
	if hint := JSONBearerTokenRecoveryHint(err); hint != "" {
		return hint
	}
	switch {
	case errors.Is(err, config.ErrSymlinkedConfig):
		return symlinkedConfigHint
	case errors.Is(err, shared.ErrMissingAuth) && errors.Is(err, auth.ErrKeychainInteractionNotAllowed):
		return keychainApprovalHint
	case errors.Is(err, shared.ErrMissingAuth) && errors.Is(err, auth.ErrKeychainAccessDenied):
		return keychainDeniedHint
	case errors.Is(err, shared.ErrMissingAuth) && errors.Is(err, auth.ErrKeychainUnreachable):
		return "This process cannot reach the system keychain, and the config file has no credentials for this profile. " + keychainUnreachableHint
	case errors.Is(err, shared.ErrMissingAuth) && errors.Is(err, auth.ErrKeychainReadFailed):
		return keychainReadFailedHint
	case errors.Is(err, shared.ErrMissingAuth):
		return missingAuthHint
	case errors.Is(err, asc.ErrUploadDeadline):
		return uploadTimeoutHint + " Continue only after verifying the outcome of any write."
	case isStoreKitKeyRefused(err):
		return storeKitUnauthorizedHint
	}

	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr == nil {
		return ""
	}
	if hint := rejectedReadSelectorHint(path, apiErr); hint != "" {
		return hint
	}
	switch status := apiErr.HTTPStatusCode(); {
	case status == http.StatusUnauthorized:
		return unauthorizedHint
	case status == http.StatusForbidden:
		if hint := asc.RequiredAgreementRecoveryHint(err); hint != "" {
			return hint
		}
		if containsPrivacyError(err) || strings.TrimSpace(apiErr.Remediation) != "" {
			return ""
		}
		return forbiddenRoleHint(path, err)
	case status == http.StatusConflict:
		return conflictNextStep(path, err)
	case status >= http.StatusInternalServerError:
		return systemStatusHint + " Continue only after verifying the outcome of any write."
	case appNotFoundBundleID(apiErr) != "":
		return "App IDs are numeric. Find this app's ID with asc apps list --bundle-id BUNDLE_ID and use that ID."
	}
	if _, ok := appNotFoundID(apiErr); ok {
		return missingAppHint(apiErr, appNotFoundHint)
	}
	return ""
}

func FormatStderr(err error) string {
	return FormatCommandStderr("", err)
}

// FormatCommandStderr is FormatStderr for an error returned by the command at
// path, such as "asc review items add". An HTTP 409 that gets no other hint
// gets that command's conflictNextSteps entry.
func FormatCommandStderr(path string, err error) string {
	ce := classify(path, err)
	if ce.Hint == "" {
		if apiErr, ok := errors.AsType[*asc.APIError](err); ok {
			ce.Hint = rejectedReadSelectorHint(path, apiErr)
		}
	}
	if ce.Hint == "" && errors.Is(err, asc.ErrConflict) {
		ce.Hint = conflictNextStep(path, err)
	}
	if ce.Message == "" {
		return ""
	}
	message := asc.SanitizeTerminalTextPreservingNewlines(ce.Message)
	hint := asc.SanitizeTerminalTextPreservingNewlines(ce.Hint)
	if hint == "" {
		return fmt.Sprintf("Error: %s\n", message)
	}
	return fmt.Sprintf("Error: %s\nHint: %s\n", message, hint)
}
