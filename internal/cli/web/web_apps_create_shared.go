package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// AppsCreateRunOptions configures the canonical web-backed app-create flow.
type AppsCreateRunOptions struct {
	Name          string
	BundleID      string
	SKU           string
	PrimaryLocale string
	Platform      string
	Version       string
	CompanyName   string

	AppleID              string
	TwoFactorCodeCommand string

	AutoRename bool
	Output     string
	Pretty     bool

	// IfExists selects how an Apple 409 for an app that already exists is
	// handled. Empty means fail, the historical behavior.
	IfExists shared.IfExistsMode

	Access string
	Users  []string
}

const (
	appCreateAutoRenameAttempts   = 5
	appCreateDefaultPrimaryLocale = "en-US"
	appCreateDefaultPlatform      = "IOS"
	appCreateDefaultVersion       = "1.0"
)

var (
	appCreateAskOneFn                 = shared.AskOne
	resolveAppCreateSessionFn         any
	appCreateCanPromptInteractivelyFn = terminalPromptAvailable
)

func callResolveAppCreateSessionFn(ctx context.Context, d *shared.Deps, appleID, password, twoFactorCode, twoFactorCodeCommand string) (*webcore.AuthSession, string, error) {
	if resolveAppCreateSessionFn == nil {
		return resolveAppCreateSession(ctx, d, appleID, password, twoFactorCode, twoFactorCodeCommand)
	}
	return callSessionResolverHook(ctx, resolveAppCreateSessionFn, "app create session resolver", appleID, password, twoFactorCode, twoFactorCodeCommand)
}

// Keep the field wizard gated on interactive stdin and stdout. Stdout
// can be reserved for piped results even though prompts go to stderr.
func appCreateCanPromptForFields(d *shared.Deps) bool {
	return d.IO.StdinTTY && d.IO.StdoutTTY &&
		termIsTerminalFn(int(os.Stdin.Fd())) && termIsTerminalFn(int(os.Stdout.Fd()))
}

func trimAppsCreateRunOptions(opts AppsCreateRunOptions) AppsCreateRunOptions {
	opts.Name = strings.TrimSpace(opts.Name)
	opts.BundleID = strings.TrimSpace(opts.BundleID)
	opts.SKU = strings.TrimSpace(opts.SKU)
	opts.PrimaryLocale = strings.TrimSpace(opts.PrimaryLocale)
	opts.Platform = strings.ToUpper(strings.TrimSpace(opts.Platform))
	opts.Version = strings.TrimSpace(opts.Version)
	opts.CompanyName = strings.TrimSpace(opts.CompanyName)
	opts.AppleID = strings.TrimSpace(opts.AppleID)
	opts.TwoFactorCodeCommand = strings.TrimSpace(opts.TwoFactorCodeCommand)
	opts.Output = strings.TrimSpace(opts.Output)
	opts.Access = strings.TrimSpace(opts.Access)
	if len(opts.Users) > 0 {
		users := make([]string, 0, len(opts.Users))
		for _, userID := range opts.Users {
			users = append(users, strings.TrimSpace(userID))
		}
		opts.Users = users
	}
	return opts
}

func normalizeAppsCreateRunOptions(opts AppsCreateRunOptions) AppsCreateRunOptions {
	if opts.PrimaryLocale == "" {
		opts.PrimaryLocale = appCreateDefaultPrimaryLocale
	}
	if opts.Platform == "" {
		opts.Platform = appCreateDefaultPlatform
	}
	if opts.Version == "" {
		opts.Version = appCreateDefaultVersion
	}
	return opts
}

func explainAppsCreateError(err error) error {
	if webcore.IsMissingCompanyNameError(err) {
		return fmt.Errorf(
			"web apps create failed: Apple requires a company name for this account; retry with --company-name \"Your Company\": %w",
			err,
		)
	}
	return fmt.Errorf("web apps create failed: %w", err)
}

// withWebAppCreateRefusalHint names the next step for the 409 codes that no
// other create hint covers. Any other error is returned unchanged.
func withWebAppCreateRefusalHint(err error, platform string) error {
	apiErr, ok := errors.AsType[*webcore.APIError](err)
	if !ok || apiErr.Status != http.StatusConflict {
		return err
	}
	var hint shared.JSONHint
	codes := apiErr.AllCodes()
	switch {
	case slices.Contains(codes, "STATE_ERROR.APP_CREATE.PLATFORM_NOT_ALLOWED_DUE_TO_CONTRACT_STATE"):
		hint = "Apple does not allow a new app on this --platform because of the state of the account's agreements. " +
			"Run asc web agreements status for the Apple Developer Program License Agreement and asc web business agreements list for Business agreements. " +
			"If one is pending or expired, the Account Holder must accept it before you retry."
	case slices.Contains(codes, "ENTITY_ERROR.ATTRIBUTE.TYPE") && platform == "UNIVERSAL":
		// The Platform enum of appStoreVersions has no UNIVERSAL; only
		// BundleIdPlatform does.
		hint = "Apple rejected the type or value of an app attribute. UNIVERSAL is a Bundle ID platform, not an App Store version platform; " +
			"retry with --platform IOS, MAC_OS, or TV_OS."
	case slices.Contains(codes, "ENTITY_ERROR.ATTRIBUTE.TYPE"):
		hint = "Apple rejected the type or value of an app attribute without a code that says which one. " +
			"Check --platform, --primary-locale, and --version before retrying."
	default:
		return err
	}
	return shared.WithRecoveryHints(err, string(hint), hint)
}

func promptAppsCreateFields(d *shared.Deps, opts *AppsCreateRunOptions) error {
	if opts == nil {
		return fmt.Errorf("app create options are %w", inputerror.ErrRequired)
	}
	fullWizard := strings.TrimSpace(opts.Name) == "" && strings.TrimSpace(opts.BundleID) == "" && strings.TrimSpace(opts.SKU) == ""

	fmt.Fprintln(d.IO.ErrOut)
	fmt.Fprintln(d.IO.ErrOut, "Create a new app in App Store Connect")
	fmt.Fprintln(d.IO.ErrOut)
	fmt.Fprintln(d.IO.ErrOut, "Note: App creation uses Apple's web-session create flow.")
	fmt.Fprintln(d.IO.ErrOut)

	nameValue := strings.TrimSpace(opts.Name)
	if nameValue == "" {
		if err := appCreateAskOneFn(&shared.PromptInput{
			Message: "App name:",
			Help:    "The name of your app as it will appear in App Store Connect",
		}, &nameValue, shared.PromptRequired); err != nil {
			return err
		}
	}

	bundleIDValue := strings.TrimSpace(opts.BundleID)
	if bundleIDValue == "" {
		if err := appCreateAskOneFn(&shared.PromptInput{
			Message: "Bundle ID:",
			Help:    "The bundle identifier (for example, com.example.myapp). Must match an App ID in your developer account.",
		}, &bundleIDValue, shared.PromptRequired); err != nil {
			return err
		}
	}

	skuValue := strings.TrimSpace(opts.SKU)
	if skuValue == "" {
		if err := appCreateAskOneFn(&shared.PromptInput{
			Message: "SKU:",
			Help:    "A unique identifier for your app used internally by Apple",
		}, &skuValue, shared.PromptRequired); err != nil {
			return err
		}
	}

	localeValue := strings.TrimSpace(opts.PrimaryLocale)
	platformValue := strings.TrimSpace(opts.Platform)
	if fullWizard {
		if localeValue == "" {
			localeValue = appCreateDefaultPrimaryLocale
		}
		if err := appCreateAskOneFn(&shared.PromptInput{
			Message: "Primary locale:",
			Default: localeValue,
			Help:    "The primary language for your app (for example, en-US, en-GB, de-DE)",
		}, &localeValue); err != nil {
			return err
		}

		if platformValue == "" {
			platformValue = appCreateDefaultPlatform
		}
		if err := appCreateAskOneFn(&shared.PromptSelect{
			Message: "Platform:",
			Options: []string{"IOS", "MAC_OS", "TV_OS", "UNIVERSAL"},
			Default: platformValue,
			Help:    "The primary platform for your app",
		}, &platformValue); err != nil {
			return err
		}
	}

	opts.Name = strings.TrimSpace(nameValue)
	opts.BundleID = strings.TrimSpace(bundleIDValue)
	opts.SKU = strings.TrimSpace(skuValue)
	opts.PrimaryLocale = strings.TrimSpace(localeValue)
	opts.Platform = strings.ToUpper(strings.TrimSpace(platformValue))
	return nil
}

func promptAppsCreateAppleID(appleID *string) error {
	if appleID == nil {
		return fmt.Errorf("apple id target is %w", inputerror.ErrRequired)
	}
	value := strings.TrimSpace(*appleID)
	if err := appCreateAskOneFn(&shared.PromptInput{
		Message: "Apple ID (email):",
		Help:    "Your Apple ID email address",
	}, &value, shared.PromptRequired); err != nil {
		return err
	}
	*appleID = strings.TrimSpace(value)
	return nil
}

func promptAppsCreatePassword(password *string) error {
	if password == nil {
		return fmt.Errorf("password target is %w", inputerror.ErrRequired)
	}
	value := *password
	if err := appCreateAskOneFn(&shared.PromptPassword{
		Message: "Apple ID password:",
		Help:    "Your Apple ID password",
	}, &value, shared.PromptRequired); err != nil {
		return err
	}
	*password = value
	return nil
}

func promptAppsCreateSessionAppleID(appleID *string) error {
	if !appCreateCanPromptInteractivelyFn() {
		return newMissingWebSessionError("", "")
	}
	return promptAppsCreateAppleID(appleID)
}

// soleMissingFlag names the failing parameter only when exactly one required
// flag is absent. Multi-parameter requirements stay unattributed so the
// telemetry dimension never guesses which flag the caller meant to pass.
func soleMissingFlag(missingFlags []string) string {
	if len(missingFlags) != 1 {
		return ""
	}
	return missingFlags[0]
}

func resolveAppCreatePassword(d *shared.Deps, password string) (string, error) {
	if webPasswordProvided(password) {
		return password, nil
	}
	password = os.Getenv(webPasswordEnv)
	if webPasswordProvided(password) {
		return password, nil
	}
	if !appCreateCanPromptInteractivelyFn() {
		return "", nil
	}
	if err := promptAppsCreatePassword(&password); err != nil {
		return "", err
	}
	if !webPasswordProvided(password) {
		// The terminal was available and the prompt came back empty: that is
		// missing input, not a missing session.
		return "", passwordRequiredUsageErrorWith(d)
	}
	return password, nil
}

func persistFreshAppCreateSession(d *shared.Deps, session *webcore.AuthSession) error {
	// App creation can proceed with the in-memory session even if cache persistence fails.
	printSessionCacheWriteWarningWith(d, persistWebSessionFn(session))
	return nil
}

func persistAutoReauthAppCreateSession(d *shared.Deps, session *webcore.AuthSession) {
	_ = persistFreshAppCreateSession(d, session)
}

func rollbackCreatedBundleID(ctx context.Context, d *shared.Deps, bundleID string) error {
	bundleID = strings.TrimSpace(bundleID)
	if bundleID == "" {
		return nil
	}
	rollbackCtx, cancel := d.Timeout(shared.ContextWithoutTimeout(ctx))
	defer cancel()
	return withWebSpinnerWith(d, "Rolling back created Bundle ID", func() error {
		return deleteBundleIDFn(rollbackCtx, d, bundleID)
	})
}

func resolveAppCreateSession(ctx context.Context, d *shared.Deps, appleID, password, twoFactorCode string, twoFactorCodeCommand ...string) (*webcore.AuthSession, string, error) {
	command := ""
	if len(twoFactorCodeCommand) > 0 {
		command = twoFactorCodeCommand[0]
	}
	session, source, err := resolveWebSessionWith(ctx, d, appleID, password, twoFactorCode, webSessionResolveOptions{
		promptAppleID: promptAppsCreateSessionAppleID,
		resolvePassword: func(_ context.Context, password string) (string, error) {
			return resolveAppCreatePassword(d, password)
		},
		persistFresh: func(session *webcore.AuthSession) error {
			return persistFreshAppCreateSession(d, session)
		},
		persistAutoReauth: func(session *webcore.AuthSession) {
			persistAutoReauthAppCreateSession(d, session)
		},
		twoFactorCodeCommand: command,
	})
	if err != nil {
		return nil, "", err
	}
	return session, source, nil
}

// RunAppsCreate executes the canonical web-backed app-create flow.
func RunAppsCreate(ctx context.Context, d *shared.Deps, opts AppsCreateRunOptions) error {
	opts = trimAppsCreateRunOptions(opts)

	access, userIDs, err := normalizeAppCreateAccess(d, opts.Access, opts.Users)
	if err != nil {
		return err
	}
	if opts.IfExists, err = d.ParseOptionalIfExistsMode(string(opts.IfExists), webAppCreateIfExistsModes...); err != nil {
		return err
	}
	if opts.IfExists == shared.IfExistsSkip && access != "" {
		return d.InvalidUsageError("--if-exists skip cannot be combined with --access: skip leaves an existing app unchanged, so the access change would not be applied")
	}

	missingName := opts.Name == ""
	missingBundleID := opts.BundleID == ""
	missingSKU := opts.SKU == ""
	if missingName || missingBundleID || missingSKU {
		if !appCreateCanPromptForFields(d) {
			missingFlags := make([]string, 0, 3)
			if missingName {
				missingFlags = append(missingFlags, "--name")
			}
			if missingBundleID {
				missingFlags = append(missingFlags, "--bundle-id")
			}
			if missingSKU {
				missingFlags = append(missingFlags, "--sku")
			}
			return shared.WithDiagnostic(
				d.MissingUsageError(fmt.Sprintf("missing required flags: %s", strings.Join(missingFlags, ", "))),
				shared.DiagnosticRequiredInputMissing,
				soleMissingFlag(missingFlags),
			)
		}
		if err := promptAppsCreateFields(d, &opts); err != nil {
			return err
		}
	}

	opts = normalizeAppsCreateRunOptions(opts)
	canonicalLocale, err := shared.ResolveSupportedAppStoreLocalizationLocale(opts.PrimaryLocale)
	if err != nil {
		return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("web apps create: %w", err)), shared.DiagnosticInvalidInput, "--primary-locale")
	}
	opts.PrimaryLocale = canonicalLocale

	var ifExistsClient *asc.Client
	if opts.IfExists == shared.IfExistsSkip {
		ifExistsClient, err = d.Client()
		if err != nil {
			return fmt.Errorf("web apps create failed: --if-exists skip requires official App Store Connect API authentication for the read-back: %w", err)
		}
	}

	var accessClient *asc.Client
	if access != "" {
		accessClient, err = d.Client()
		if err != nil {
			return fmt.Errorf("web apps create failed: --access requires official App Store Connect API authentication: %w", err)
		}
		if len(userIDs) > 0 {
			lookupCtx, lookupCancel := d.Timeout(ctx)
			defer lookupCancel()
			if lookupErr := withWebSpinnerWith(d, "Checking users", func() error {
				return ensureAppCreateUsersExist(lookupCtx, d, accessClient, userIDs)
			}); lookupErr != nil {
				return lookupErr
			}
		} else {
			probeCtx, probeCancel := d.Timeout(ctx)
			defer probeCancel()
			if probeErr := withWebSpinnerWith(d, "Checking App Store Connect API access", func() error {
				return ensureAppCreateAPIAccess(probeCtx, accessClient)
			}); probeErr != nil {
				return fmt.Errorf("web apps create failed: --access requires working App Store Connect API authentication: %w", probeErr)
			}
		}
	}

	fmt.Fprintln(d.IO.ErrOut)
	fmt.Fprintf(d.IO.ErrOut, "  Name:      %s\n", opts.Name)
	fmt.Fprintf(d.IO.ErrOut, "  Bundle ID: %s\n", opts.BundleID)
	fmt.Fprintf(d.IO.ErrOut, "  SKU:       %s\n", opts.SKU)
	fmt.Fprintf(d.IO.ErrOut, "  Locale:    %s\n", opts.PrimaryLocale)
	if opts.Platform != "" {
		fmt.Fprintf(d.IO.ErrOut, "  Platform:  %s\n", opts.Platform)
	}
	fmt.Fprintln(d.IO.ErrOut)

	session, source, err := callResolveAppCreateSessionFn(
		ctx,
		d,
		opts.AppleID,
		"",
		"",
		opts.TwoFactorCodeCommand,
	)
	if err != nil {
		return err
	}

	requestCtx, cancel := newWebRequestContextWith(ctx, d)
	defer cancel()

	switch source {
	case "fresh":
		fmt.Fprintln(d.IO.ErrOut, "Authenticated via fresh web login.")
	case webSessionSourceBroker:
		fmt.Fprintln(d.IO.ErrOut, "Using the brokered web session.")
	default:
		fmt.Fprintln(d.IO.ErrOut, "Using cached web session.")
	}

	client := newWebClientFn(session)
	attrs := webcore.AppCreateAttributes{
		Name:          opts.Name,
		BundleID:      opts.BundleID,
		SKU:           opts.SKU,
		PrimaryLocale: opts.PrimaryLocale,
		Platform:      opts.Platform,
		VersionString: opts.Version,
		CompanyName:   opts.CompanyName,
	}

	createdBundleID, preflightErr := withWebSpinnerValueWith(d, "Checking or creating Bundle ID", func() (bool, error) {
		return ensureBundleIDFn(requestCtx, d, opts.BundleID, opts.Name, opts.Platform)
	})
	if preflightErr != nil {
		if errors.Is(preflightErr, shared.ErrMissingAuth) || errors.Is(preflightErr, errBundleIDPreflightAuthUnavailable) {
			fmt.Fprintln(d.IO.ErrOut, "Skipping Bundle ID preflight because official ASC API authentication is unavailable or misconfigured.")
			createdBundleID = false
		} else {
			return fmt.Errorf("web apps create failed: bundle id preflight failed: %w", preflightErr)
		}
	}
	if createdBundleID {
		fmt.Fprintf(d.IO.ErrOut, "Bundle ID %q was missing; created automatically.\n", opts.BundleID)
	}

	app, err := withWebSpinnerValueWith(d, "Creating app via Apple web API", func() (*webcore.AppResponse, error) {
		return createWebAppFn(requestCtx, client, attrs)
	})
	// --if-exists skip runs before --auto-rename: a 409 for an app this
	// account already owns must never be retried under a new name. Only when
	// the read-back finds neither the bundle ID nor the SKU on this account
	// does the historical rename path below run.
	conflictHandled := false
	if err != nil && ifExistsClient != nil {
		existing, handled, resolveErr := resolveWebAppCreateConflict(ctx, d, ifExistsClient, opts, err)
		if handled {
			conflictHandled = true
			if resolveErr == nil {
				fmt.Fprintf(d.IO.ErrOut, "web apps create: app %s already exists with bundle ID %q; left unchanged (--if-exists skip)\n", existing.ID, existing.BundleID)
				return d.PrintOutput(existing, opts.Output, opts.Pretty)
			}
			err = resolveErr
		}
	}
	if err != nil && !conflictHandled && opts.AutoRename && webcore.IsDuplicateAppNameError(err) {
		suffix := bundleIDNameSuffix(opts.BundleID)
		if suffix != "" {
			for i := 0; i < appCreateAutoRenameAttempts; i++ {
				tryName := autoRenameCandidate(opts.Name, suffix, i)
				if tryName == "" || tryName == attrs.Name {
					continue
				}
				fmt.Fprintf(d.IO.ErrOut, "App name in use; retrying with %q...\n", tryName)
				attrs.Name = tryName
				app, err = withWebSpinnerValueWith(d, "Creating app via Apple web API", func() (*webcore.AppResponse, error) {
					return createWebAppFn(requestCtx, client, attrs)
				})
				if err == nil || !webcore.IsDuplicateAppNameError(err) {
					break
				}
			}
		}
	}
	if err != nil {
		if createdBundleID && webAppCreateOutcomeUnknown(err) {
			fmt.Fprintf(d.IO.ErrOut, "Bundle ID %q was kept because Apple may have created an app that uses it.\n", opts.BundleID)
		} else if createdBundleID {
			if rollbackErr := rollbackCreatedBundleID(ctx, d, opts.BundleID); rollbackErr != nil {
				err = errors.Join(err, fmt.Errorf("failed to roll back created bundle id %q: %w", opts.BundleID, rollbackErr))
			}
		}
		err = explainAppsCreateError(err)
		offerSkipHint := opts.IfExists != shared.IfExistsSkip && access == "" && isWebAppCreateExistsConflict(err)
		if !conflictHandled && webcore.IsDuplicateAppNameError(err) && (!isWebAppCreateSameAccountConflict(err) || (access == "" && !offerSkipHint)) {
			const hint = "Apple reports that the app name is already in use. Choose a different --name before retrying."
			return shared.WithRecoveryHints(err, hint, hint)
		}
		if offerSkipHint {
			return shared.IfExistsSkipHint(err, fmt.Sprintf("this account already has the app with bundle ID %s and SKU %s", opts.BundleID, opts.SKU), webAppsCreateSkipRerun(opts))
		}
		if access != "" && isWebAppCreateExistsConflict(err) {
			return webAppCreateAccessConflictHint(err, opts)
		}
		if webAppCreateOutcomeUnknown(err) {
			return webAppCreateOutcomeUnknownHint(err, opts, access)
		}
		return withWebAppCreateRefusalHint(err, opts.Platform)
	}

	fmt.Fprintf(d.IO.ErrOut, "Created app successfully (id=%s)\n", strings.TrimSpace(app.Data.ID))
	if access == "" {
		row := []string{app.Data.ID, attrs.Name, attrs.BundleID, attrs.SKU}
		return d.PrintOutputRows(app, opts.Output, opts.Pretty, []string{"ID", "Name", "Bundle ID", "SKU"}, [][]string{row})
	}

	accessCtx, accessCancel := d.Timeout(ctx)
	defer accessCancel()
	receipt, applyErr := withWebSpinnerValueWith(d, "Applying app access", func() (*asc.WebAppCreateResult, error) {
		return applyAndReadAppCreateAccess(accessCtx, d, accessClient, strings.TrimSpace(app.Data.ID), access, userIDs)
	})
	if applyErr != nil {
		return applyErr
	}
	if err := d.PrintOutput(receipt, opts.Output, opts.Pretty); err != nil {
		return err
	}
	if missing := missingAppCreateUserIDs(userIDs, receipt.Users); len(missing) > 0 {
		return shared.WithRecoveryTemplate(
			fmt.Errorf("web apps create: app %s was created, but App Store Connect does not list it for the requested users: %s", receipt.ID, strings.Join(missing, ", ")),
			"The app exists, so do not run the create again. Check each user's apps with asc users visible-apps list --id USER_ID.",
			"USER_ID", missing[0],
		)
	}
	return nil
}
