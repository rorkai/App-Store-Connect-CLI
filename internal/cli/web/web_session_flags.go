package web

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var errNoCachedWebSession = errors.New("no cached web session is available")

type webSessionFlags struct {
	flagSet              *flag.FlagSet
	appleID              *string
	twoFactorCodeCommand *string
	twoFactorDelivery    twoFactorDeliveryFlags
	providerID           *int64
	publicProviderID     *string
	sessionFromEnv       *bool
}

func bindWebSessionFlags(fs *flag.FlagSet) webSessionFlags {
	return webSessionFlags{
		flagSet:              fs,
		appleID:              fs.String("apple-id", "", "Apple Account email used to scope a user-owned session cache (defaults to "+webAppleIDEnv+", then the last or only cached session)"),
		twoFactorCodeCommand: fs.String("two-factor-code-command", "", "Shell command that prints the 2FA code to stdout if verification is required"),
		twoFactorDelivery:    bindTwoFactorDeliveryFlags(fs),
		providerID:           fs.Int64("provider-id", 0, "Numeric App Store Connect provider ID to select for this web session (refused under --read-only or --dry-run when it names another provider)"),
		publicProviderID:     fs.String("public-provider-id", "", "Public App Store Connect provider ID (a GUID, not a Developer team ID) to select for this web session (refused under --read-only or --dry-run when it names another provider)"),
	}
}

func bindWebSessionFlagsWithSessionFromEnv(fs *flag.FlagSet) webSessionFlags {
	flags := bindWebSessionFlags(fs)
	flags.sessionFromEnv = fs.Bool("session-from-env", false, "Use ASC_WEB_SESSION in memory without persisting it to the session cache or keychain")
	return flags
}

// newWebRequestContextWith returns the bounded context for work that runs after
// web authentication finished. It is derived from the untimed parent context, so
// the timeout budget covers the request instead of the human in front of the
// prompt, while parent cancellation (Ctrl-C) still propagates.
func newWebRequestContextWith(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return d.Timeout(shared.ContextWithoutTimeout(ctx))
}

// resolveWebSessionForCommandWith resolves the web session for a command and
// returns the request context that command must use for its own work.
//
// Session resolution can block on an interactive password prompt, an interactive
// 2FA prompt, or a configured two-factor code command, none of which belong in a
// request timeout budget. Callers therefore pass their parent context and receive
// a request context whose timeout starts only once authentication is done; the
// returned cancel func is never nil, so it is safe to defer before checking err.
// The password and two-factor prompts still read and write the terminal itself.
func resolveWebSessionForCommandWith(ctx context.Context, d *shared.Deps, flags webSessionFlags) (*webcore.AuthSession, context.Context, context.CancelFunc, error) {
	if flags.sessionFromEnv != nil && *flags.sessionFromEnv {
		if err := refuseUnderWebBroker(d, "--session-from-env"); err != nil {
			requestCtx, cancel := newWebRequestContextWith(ctx, d)
			return nil, requestCtx, cancel, err
		}
		session, err := resolveSessionFromEnv(ctx, d, flags)
		requestCtx, cancel := newWebRequestContextWith(ctx, d)
		return session, requestCtx, cancel, err
	}
	preference, err := flags.twoFactorDelivery.resolveWith(d)
	if err == nil {
		err = d.RejectBlankFlags(flags.flagSet, "public-provider-id")
	}
	if err != nil {
		requestCtx, cancel := newWebRequestContextWith(ctx, d)
		return nil, requestCtx, cancel, err
	}
	selection := providerSelectionFromFlags(flags)
	session, _, err := callResolveSessionForProviderSelectionWith(
		contextWithTwoFactorPreference(ctx, preference),
		d,
		*flags.appleID,
		"",
		"",
		*flags.twoFactorCodeCommand,
		selection,
	)
	requestCtx, cancel := newWebRequestContextWith(ctx, d)
	if err != nil {
		return nil, requestCtx, cancel, err
	}
	if err := selectResolvedWebSessionProviderWith(requestCtx, d, session, selection); err != nil {
		return nil, requestCtx, cancel, err
	}
	return session, requestCtx, cancel, nil
}

func runWebSessionRequestWith[T any](ctx context.Context, d *shared.Deps, flags webSessionFlags, label, operation string, fn func(context.Context, *webcore.AuthSession) (T, error)) (T, error) {
	session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, flags)
	defer cancel()
	if err != nil {
		var zero T
		return zero, err
	}
	result, err := withWebSpinnerValueWith(d, label, func() (T, error) {
		return fn(requestCtx, session)
	})
	if err != nil {
		return result, withWebAuthHint(err, operation)
	}
	return result, nil
}

// providerSwitchRefusalSetting names the setting under which this command must
// not move the web session to another provider: read-only mode, or the
// command's own --dry-run. Signing in stays allowed under both.
func providerSwitchRefusalSetting(fs *flag.FlagSet) string {
	if readonly.Enabled() {
		return readonly.Source()
	}
	if fs != nil {
		if dryRun := fs.Lookup("dry-run"); dryRun != nil && dryRun.Value.String() == "true" {
			return "--dry-run"
		}
	}
	return ""
}

func providerSelectionFromFlags(flags webSessionFlags) webcore.ProviderSelection {
	var providerID int64
	if flags.providerID != nil {
		providerID = *flags.providerID
	}
	var publicProviderID string
	if flags.publicProviderID != nil {
		publicProviderID = *flags.publicProviderID
	}
	return webcore.ProviderSelection{
		ProviderID:        providerID,
		PublicProviderID:  publicProviderID,
		RefuseSwitchUnder: providerSwitchRefusalSetting(flags.flagSet),
	}
}

// webForbiddenError reports a web 403. A missing or expired agreement is
// checked first, because accepting it, not a role change, fixes the request.
// roleRequirement names the role the action needs; when empty, the generic
// role and session advice is used.
func webForbiddenError(err error, operation, roleRequirement string) (error, bool) {
	apiErr, ok := errors.AsType[*webcore.APIError](err)
	if !ok || apiErr.Status != http.StatusForbidden {
		return nil, false
	}
	for _, code := range apiErr.AllCodes() {
		if remediation := asc.RequiredAgreementRemediation(code); remediation != "" {
			return shared.WithJSONRecoveryHint(fmt.Errorf("%s failed: %w\n\n%s", operation, err, remediation), shared.JSONHint(remediation)), true
		}
	}
	if roleRequirement != "" {
		return fmt.Errorf("%s failed: %s: %w", operation, roleRequirement, err), true
	}
	return shared.WithJSONRecoveryHint(
		fmt.Errorf("%s failed: Apple denied the request (403); the account role likely lacks permission for this action, or the web session expired (run 'asc web auth status' to check): %w", operation, err),
		"Run asc web auth status and verify the selected Apple account has access to the requested action.",
	), true
}

func withWebAuthHint(err error, operation string) error {
	return withUnconfirmedWebChange(explainWebError(err, operation), operation)
}

// webChangeReads names the command that shows whether an unanswered change of
// an operation was applied.
var webChangeReads = map[string]shared.JSONHint{
	"rating-reset create":                                    `asc versions rating-reset view --version-id "VERSION_ID"`,
	"rating-reset delete":                                    `asc versions rating-reset view --version-id "VERSION_ID"`,
	"web api-keys revoke":                                    "asc web api-keys list",
	"web app-bundles apps set":                               `asc web app-bundles view --id "BUNDLE_ID"`,
	"web app-bundles remove-from-review":                     `asc web app-bundles view --id "BUNDLE_ID"`,
	"web app-bundles submit":                                 `asc web app-bundles view --id "BUNDLE_ID"`,
	"web apps age-ratings edit":                              `asc web apps age-ratings list --app "APP_ID" --output json`,
	"web apps availability create":                           `asc pricing availability view --app "APP_ID"`,
	"web apps compatibility edit":                            `asc web apps compatibility view --app "APP_ID"`,
	"web apps delete":                                        "asc web removed-apps list --paginate",
	"web apps compliance set":                                `asc web apps compliance list --app "APP_ID"`,
	"web apps medical-device region set":                     `asc web apps medical-device view --app "APP_ID" (registration numbers and support details only show in App Store Connect)`,
	"web apps medical-device set":                            `asc web apps medical-device view --app "APP_ID"`,
	"web apps motion set":                                    `asc web apps motion view --version-id "VERSION_ID"`,
	"web apps tax-category set":                              `asc web apps tax-category view --app "APP_ID"`,
	"web iap tax-category reset":                             `asc web iap tax-category view --iap "IAP_ID"`,
	"web iap tax-category set":                               `asc web iap tax-category view --iap "IAP_ID"`,
	"web api-keys create-individual":                         "asc web api-keys list",
	"web privacy publish":                                    `asc web privacy pull --app "APP_ID"`,
	"web subscriptions pricing monthly-commitment prices":    `asc subscriptions pricing prices list --subscription-id "SUBSCRIPTION_ID" --territory "TERRITORY" --include subscriptionPricePoint --paginate`,
	"web review drafts create":                               `asc web review threads --app "APP_ID" --drafts`,
	"web review drafts delete":                               `asc web review threads --app "APP_ID" --drafts`,
	"web review drafts update":                               `asc web review threads --app "APP_ID" --drafts`,
	"web review iaps attach":                                 `asc review items list --submission "SUBMISSION_ID" --include inAppPurchaseVersion --paginate`,
	"web review sandbox-entitlements apply":                  `asc web review sandbox-entitlements list --version-id "VERSION_ID"`,
	"web review sandbox-entitlements delete":                 `asc web review sandbox-entitlements list --version-id "VERSION_ID"`,
	"web review sandbox-entitlements set":                    `asc web review sandbox-entitlements list --version-id "VERSION_ID"`,
	"web review subscriptions attach":                        `asc web review subscriptions list --app "APP_ID"`,
	"web review subscriptions attach-group":                  `asc web review subscriptions list --app "APP_ID"`,
	"web review subscriptions remove":                        `asc web review subscriptions list --app "APP_ID"`,
	"web review subscriptions remove-group":                  `asc web review subscriptions list --app "APP_ID"`,
	"web subscriptions availability remove-from-sale":        `asc subscriptions pricing plan-availability show --subscription-id "SUBSCRIPTION_ID"`,
	"web subscriptions pricing monthly-commitment bootstrap": `asc subscriptions pricing plan-availability show --subscription-id "SUBSCRIPTION_ID"`,
	"xcode-cloud env-vars delete":                            `asc web xcode-cloud env-vars list --product-id "PRODUCT_ID" --workflow-id "WORKFLOW_ID"`,
	"xcode-cloud env-vars set":                               `asc web xcode-cloud env-vars list --product-id "PRODUCT_ID" --workflow-id "WORKFLOW_ID" (the value of a secret stays hidden; setting it to the same value again is safe)`,
	"xcode-cloud env-vars shared delete":                     `asc web xcode-cloud env-vars shared list --product-id "PRODUCT_ID"`,
	"xcode-cloud env-vars shared set":                        `asc web xcode-cloud env-vars shared list --product-id "PRODUCT_ID" (the value of a secret stays hidden; setting it to the same value again is safe)`,
	"xcode-cloud workflows disable":                          `asc web xcode-cloud workflows describe --product-id "PRODUCT_ID" --workflow-id "WORKFLOW_ID" --output json`,
	"xcode-cloud workflows edit":                             `asc web xcode-cloud workflows describe --product-id "PRODUCT_ID" --workflow-id "WORKFLOW_ID" --output json`,
	"xcode-cloud workflows enable":                           `asc web xcode-cloud workflows describe --product-id "PRODUCT_ID" --workflow-id "WORKFLOW_ID" --output json`,
}

// withUnconfirmedWebChange says that a change Apple did not answer may be
// applied and names the read that settles it. An error that carries advice of
// its own is returned as it is.
func withUnconfirmedWebChange(err error, operation string) error {
	if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); unknown || !webChangeOutcomeUnknown(err) || shared.JSONRecoveryHint(err) != "" {
		return err
	}
	var check shared.JSONHint = "Check the current state"
	if read := webChangeReads[operation]; read != "" {
		check = "Check the current state with " + read
	}
	hint := "The change is unconfirmed: Apple may have applied it. " + check + " before you run this command again."
	return shared.WithRecoveryHints(&shared.MutationOutcomeUnknownError{Err: err}, string(hint), hint)
}

func explainWebError(err error, operation string) error {
	if err == nil {
		return nil
	}
	if strings.HasPrefix(err.Error(), operation+" failed:") {
		return err
	}
	// A refused provider switch already names the setting, both providers and
	// the command that switches; it is not a failure of the web session.
	if _, ok := errors.AsType[*webcore.ProviderSwitchRefusedError](err); ok {
		return err
	}
	if webcore.IsDeveloperPortalSessionError(err) {
		return shared.WithJSONRecoveryHint(
			fmt.Errorf("%s failed: %w", operation, err),
			"Check the Apple web session with asc web auth status. If it no longer works, sign in to Apple again; otherwise verify that the account has access to the requested action.",
		)
	}
	if forbidden, ok := webForbiddenError(err, operation, ""); ok {
		return forbidden
	}
	if webcore.IsSessionAuthFailure(err) {
		advice := webSignInAdvice()
		return shared.WithJSONRecoveryHint(
			fmt.Errorf("%s failed: web session is unauthorized or expired (%s): %w", operation, advice, err),
			"Check the Apple web session with asc web auth status, then "+shared.JSONHint(advice)+".",
		)
	}
	wrapped := fmt.Errorf("%s failed: %w", operation, err)
	if teamErr, ok := errors.AsType[*webcore.DeveloperPortalTeamError](err); ok {
		switch {
		case teamErr.NoTeam:
			return shared.WithDiagnostic(wrapped, shared.DiagnosticAuthenticationRejected, "")
		case teamErr.SelectorGiven:
			return shared.WithDiagnostic(wrapped, shared.DiagnosticInvalidInput, "--developer-team")
		default:
			return shared.WithDiagnostic(wrapped, shared.DiagnosticRequiredInputMissing, "--developer-team")
		}
	}
	if _, ok := errors.AsType[*webcore.DeveloperPortalResultError](err); ok {
		return shared.WithDiagnostic(wrapped, shared.DiagnosticRequestFailed, "")
	}
	return wrapped
}
