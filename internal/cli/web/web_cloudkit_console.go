package web

import (
	"context"
	"errors"
	"flag"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// SignInFlags are the sign-in flags of `asc web auth login`.
type SignInFlags struct {
	noPrompt             *bool
	appleID              *string
	twoFactorCodeCommand *string
	twoFactorDelivery    twoFactorDeliveryFlags
}

// BindSignInFlags binds the sign-in flags of `asc web auth login` to fs.
func BindSignInFlags(fs *flag.FlagSet) SignInFlags {
	return SignInFlags{
		noPrompt:             fs.Bool("no-prompt", false, "Disable interactive password and verification-code prompts"),
		appleID:              fs.String("apple-id", "", "Apple Account email (defaults to "+webAppleIDEnv+", then the last or only cached session)"),
		twoFactorCodeCommand: fs.String("two-factor-code-command", "", "Shell command that prints the 2FA code to stdout if verification is required"),
		twoFactorDelivery:    bindTwoFactorDeliveryFlags(fs),
	}
}

// signIn signs in the way `asc web auth login` does and saves the web session.
func (f SignInFlags) signIn(ctx context.Context, d *shared.Deps, command string, selection webcore.ProviderSelection) (*webcore.AuthSession, string, error) {
	if err := refuseUnderWebBroker(d, command); err != nil {
		return nil, "", err
	}
	preference, err := f.twoFactorDelivery.resolveWith(d)
	if err != nil {
		return nil, "", err
	}
	ctx = contextWithTwoFactorPreference(contextForWebSignIn(ctx), preference)
	if *f.noPrompt {
		ctx = context.WithValue(ctx, webNoPromptContextKey{}, true)
	}
	session, source, err := callResolveSessionForProviderSelectionWith(ctx, d, *f.appleID, "", "", *f.twoFactorCodeCommand, selection)
	if err != nil {
		return nil, "", classifyWebAuthLoginError(err)
	}
	return session, source, nil
}

// SignInCloudKitConsole signs in the way `asc web auth login` does, checking
// the session with CloudKit Console in place of App Store Connect, and saves
// it as the account's web session.
func (f SignInFlags) SignInCloudKitConsole(ctx context.Context, d *shared.Deps) (*webcore.AuthSession, string, error) {
	return f.signIn(webcore.WithCloudKitConsoleSessionCheck(ctx), d, "asc cloudkit console login", webcore.ProviderSelection{})
}

// ResolveCloudKitConsoleSession returns the account's web session once
// CloudKit Console accepts it, signing in again the way other web commands do
// when it expired.
func ResolveCloudKitConsoleSession(ctx context.Context, d *shared.Deps, appleID string) (*webcore.AuthSession, string, error) {
	if err := refuseUnderWebBroker(d, "asc cloudkit console"); err != nil {
		return nil, "", err
	}
	return callResolveSessionForProviderSelectionWith(webcore.WithCloudKitConsoleSessionCheck(ctx), d, appleID, "", "", "", webcore.ProviderSelection{})
}

// CloudKitConsoleAppleID returns the Apple Account a CloudKit Console command
// uses: the flag value, then ASC_WEB_APPLE_ID, then the last or only cached
// web session. It is empty when none applies; a cache that cannot be read is
// returned as an error.
func CloudKitConsoleAppleID(flagValue string) (string, error) {
	if appleID := strings.TrimSpace(flagValue); appleID != "" {
		return appleID, nil
	}
	if appleID := envAppleID(); appleID != "" {
		return appleID, nil
	}
	appleID, _, err := defaultCachedAppleIDFn()
	if _, ambiguous := errors.AsType[*webcore.AmbiguousCachedSessionError](err); ambiguous || errors.Is(err, webcore.ErrNoCachedSession) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(appleID), nil
}
