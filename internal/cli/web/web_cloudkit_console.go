package web

import (
	"context"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var cloudKitConsoleLoginFn = webcore.LoginCloudKitConsole

// CloudKitConsoleAppleID returns the Apple Account a CloudKit Console command
// uses: the flag value, then ASC_WEB_APPLE_ID, then the only account with a
// cached CloudKit Console or web session. It is empty when none applies.
func CloudKitConsoleAppleID(flagValue string) string {
	if appleID := strings.TrimSpace(flagValue); appleID != "" {
		return appleID
	}
	if appleID := envAppleID(); appleID != "" {
		return appleID
	}
	if ids, err := webcore.CloudKitConsoleAppleIDs(); err == nil && len(ids) == 1 {
		return ids[0]
	}
	if appleID, err := webcore.DefaultCachedAppleID(); err == nil {
		return strings.TrimSpace(appleID)
	}
	return ""
}

// SignInCloudKitConsole signs appleID in to the CloudKit Console with the
// password from ASC_WEB_PASSWORD or a terminal prompt, and a 2FA code from the
// terminal or twoFactorCodeCommand when Apple asks for one. The password is
// never saved. The returned session still needs
// webcore.FinishCloudKitConsoleSignIn.
func SignInCloudKitConsole(ctx context.Context, d *shared.Deps, appleID, twoFactorCodeCommand string, noPrompt bool) (*webcore.AuthSession, error) {
	ctx = contextForWebSignIn(ctx)
	if noPrompt {
		ctx = context.WithValue(ctx, webNoPromptContextKey{}, true)
	}
	password, err := readPasswordFromInput(ctx)
	if err != nil {
		return nil, err
	}
	if !webPasswordProvided(password) {
		return nil, passwordRequiredUsageErrorWith(d)
	}
	command := strings.TrimSpace(twoFactorCodeCommand)
	if command == "" {
		command = strings.TrimSpace(os.Getenv(webTwoFactorCodeCommandEnv))
	}
	session, err := loginWithOptionalTwoFactorUsing(ctx, d, "Signing in to CloudKit Console", appleID, password, "", cloudKitConsoleLoginFn, nil, nil, command)
	if err != nil {
		return nil, classifyWebAuthLoginError(err)
	}
	return session, nil
}
