package storekit

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

type commonFlags struct {
	Profile     *string
	BundleID    *string
	Environment *string
}

func bindCommonFlags(fs *flag.FlagSet) commonFlags {
	return commonFlags{
		Profile:     fs.String("storekit-profile", "", "StoreKit credential profile (or ASC_STOREKIT_PROFILE)"),
		BundleID:    fs.String("bundle-id", "", "App bundle identifier (or ASC_STOREKIT_BUNDLE_ID)"),
		Environment: fs.String("environment", "", "StoreKit environment: production or sandbox"),
	}
}

func resolveClient(ctx context.Context, d *shared.Deps, flags commonFlags) (*storekitapi.Client, storekitapi.Environment, error) {
	environment, err := resolveEnvironment(flags.Environment)
	if err != nil {
		return nil, "", err
	}
	credentials, _, err := resolveCredentialsWithSource(flags)
	if err != nil {
		return nil, "", err
	}
	_ = ctx
	client, err := storekitapi.NewClient(credentials, environment, storekitapi.WithTransport(d.HTTPTransport()))
	if err != nil {
		return nil, "", err
	}
	return client, environment, nil
}

func resolveEnvironment(flagValue *string) (storekitapi.Environment, error) {
	value := stringValue(flagValue)
	if value == "" {
		value = strings.TrimSpace(os.Getenv("ASC_STOREKIT_ENVIRONMENT"))
	}
	if value == "" {
		return "", &shared.MissingFlagError{Flag: "--environment", Message: "--environment is required (or set ASC_STOREKIT_ENVIRONMENT)"}
	}
	environment, err := storekitapi.ParseEnvironment(value)
	if err != nil {
		return "", &shared.InvalidFlagValueError{Flag: "--environment", Allowed: []string{string(storekitapi.Production), string(storekitapi.Sandbox)}, Message: err.Error()}
	}
	return environment, nil
}

func resolveCredentialsWithSource(flags commonFlags) (storekitapi.Credentials, string, error) {
	profile := stringValue(flags.Profile)
	profileSource := "--storekit-profile"
	if profile == "" {
		profile = strings.TrimSpace(os.Getenv("ASC_STOREKIT_PROFILE"))
		profileSource = "ASC_STOREKIT_PROFILE"
	}
	strict := parseBoolEnv("ASC_STOREKIT_STRICT_AUTH")
	if profile != "" {
		if strict && hasEnvironmentKeyCredentials() {
			return storekitapi.Credentials{}, "", shared.WithDiagnostic(errors.New("mixed StoreKit authentication sources detected: profile and ASC_STOREKIT_* key credentials"), shared.DiagnosticConflictingInput, profileSource)
		}
		credentials, _, err := storekitapi.GetCredentialsWithSource(profile)
		if err != nil {
			if isMissingCredentials(err) {
				err = missingCredentialsError(err)
			} else {
				err = wrapKeychainReadError(err, true)
			}
			return storekitapi.Credentials{}, "", err
		}
		credentials.BundleID = resolveBundleID(flags.BundleID, credentials.BundleID)
		if credentials.BundleID == "" {
			return storekitapi.Credentials{}, "", &shared.MissingFlagError{Flag: "--bundle-id", Message: "--bundle-id is required (or set ASC_STOREKIT_BUNDLE_ID or store it in the StoreKit profile)"}
		}
		return credentials, profileSource, nil
	}
	environmentCredentials, environmentSet, err := credentialsFromEnvironment()
	if err != nil {
		return storekitapi.Credentials{}, "", err
	}
	if environmentSet {
		environmentCredentials.BundleID = resolveBundleID(flags.BundleID, environmentCredentials.BundleID)
		if environmentCredentials.BundleID == "" {
			return storekitapi.Credentials{}, "", &shared.MissingFlagError{Flag: "--bundle-id", Message: "--bundle-id is required (or set ASC_STOREKIT_BUNDLE_ID)"}
		}
		return environmentCredentials, "ASC_STOREKIT_* environment credentials", nil
	}
	credentials, source, err := storekitapi.GetCredentialsWithSource("")
	if err != nil {
		if isMissingCredentials(err) {
			err = missingCredentialsError(fmt.Errorf("%w; %s", err, credentialsRemediation))
		} else {
			err = wrapKeychainReadError(err, false)
		}
		return storekitapi.Credentials{}, "", err
	}
	credentials.BundleID = resolveBundleID(flags.BundleID, credentials.BundleID)
	if credentials.BundleID == "" {
		return storekitapi.Credentials{}, "", &shared.MissingFlagError{Flag: "--bundle-id", Message: "--bundle-id is required (or set ASC_STOREKIT_BUNDLE_ID or store it in the StoreKit profile)"}
	}
	return credentials, source, nil
}

// credentialsRemediation tells a first-run caller how to authenticate when no
// StoreKit credential source is configured.
const credentialsRemediation = "run 'asc storekit auth login' to store StoreKit credentials, set ASC_STOREKIT_* environment credentials, or pass --storekit-profile"

func isMissingCredentials(err error) bool {
	return errors.Is(err, storekitapi.ErrCredentialsNotFound) || errors.Is(err, config.ErrNotFound)
}

// missingCredentialsError classifies err as missing StoreKit authentication
// without changing its message. It deliberately avoids shared.ErrMissingAuth,
// whose rendered hint points at App Store Connect credentials.
func missingCredentialsError(err error) error {
	return shared.NewErrorWithCause(err, storekitapi.ErrMissingCredentials)
}

func wrapKeychainReadError(err error, namedProfile bool) error {
	if !errors.Is(err, auth.ErrKeychainReadFailed) {
		return err
	}
	var hint shared.JSONHint
	switch {
	case errors.Is(err, auth.ErrKeychainAccessDenied) || errors.Is(err, auth.ErrKeychainInteractionNotAllowed):
		if namedProfile {
			hint = `Run ` + "`asc storekit auth status`" + ` once in Terminal and choose "Always Allow", or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 and configure the profile in the config file (or unset --storekit-profile and ASC_STOREKIT_PROFILE to use ASC_STOREKIT_* environment variables).`
		} else {
			hint = `Run ` + "`asc storekit auth status`" + ` once in Terminal and choose "Always Allow", or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 to use config-file or ASC_STOREKIT_* environment credentials.`
		}
	default:
		if namedProfile {
			hint = `Check StoreKit keychain access with ` + "`asc storekit auth status`" + `, or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 and configure the profile in the config file (or unset --storekit-profile and ASC_STOREKIT_PROFILE to use ASC_STOREKIT_* environment variables).`
		} else {
			hint = `Check StoreKit keychain access with ` + "`asc storekit auth status`" + `, or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 to use config-file or ASC_STOREKIT_* environment credentials.`
		}
	}
	err = shared.WithDiagnostic(err, shared.DiagnosticDependencyFailed, "")
	return shared.WithRecoveryHints(err, string(hint), hint)
}

func wrapKeychainSwitchError(err error) error {
	if !errors.Is(err, auth.ErrKeychainReadFailed) {
		return err
	}
	var hint shared.JSONHint
	if errors.Is(err, auth.ErrKeychainAccessDenied) || errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
		hint = `Run ` + "`asc storekit auth status`" + ` once in Terminal and choose "Always Allow", or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 to manage profiles in the config file.`
	} else {
		hint = `Check StoreKit keychain access with ` + "`asc storekit auth status`" + `, or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 to manage profiles in the config file.`
	}
	err = shared.WithDiagnostic(err, shared.DiagnosticDependencyFailed, "")
	return shared.WithRecoveryHints(err, string(hint), hint)
}

func wrapKeychainStatusError(err error) error {
	if !errors.Is(err, auth.ErrKeychainReadFailed) {
		return err
	}
	var hint shared.JSONHint
	if errors.Is(err, auth.ErrKeychainAccessDenied) || errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
		hint = `Run ` + "`asc storekit auth status`" + ` once in Terminal and choose "Always Allow", or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 to inspect config-file profiles without reading the keychain.`
	} else {
		hint = `Check StoreKit keychain access, or set ASC_STOREKIT_BYPASS_KEYCHAIN=1 to inspect config-file profiles without reading the keychain.`
	}
	err = shared.WithDiagnostic(err, shared.DiagnosticDependencyFailed, "")
	return shared.WithRecoveryHints(err, string(hint), hint)
}

func wrapKeychainLogoutError(err error) error {
	if !errors.Is(err, auth.ErrKeychainReadFailed) {
		return err
	}
	var hint shared.JSONHint
	if errors.Is(err, auth.ErrKeychainAccessDenied) || errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
		hint = `Run ` + "`asc storekit auth status`" + ` once in Terminal and choose "Always Allow" so keychain credentials can be removed.`
	} else {
		hint = `Check StoreKit keychain access with ` + "`asc storekit auth status`" + ` before retrying credential removal.`
	}
	err = shared.WithDiagnostic(err, shared.DiagnosticDependencyFailed, "")
	return shared.WithRecoveryHints(err, string(hint), hint)
}

func credentialsFromEnvironment() (storekitapi.Credentials, bool, error) {
	credentials := storekitapi.Credentials{
		KeyID:          strings.TrimSpace(os.Getenv("ASC_STOREKIT_KEY_ID")),
		IssuerID:       strings.TrimSpace(os.Getenv("ASC_STOREKIT_ISSUER_ID")),
		PrivateKeyPath: strings.TrimSpace(os.Getenv("ASC_STOREKIT_PRIVATE_KEY_PATH")),
		PrivateKeyPEM:  auth.NormalizePrivateKeyPEM(strings.TrimSpace(os.Getenv("ASC_STOREKIT_PRIVATE_KEY"))),
		BundleID:       strings.TrimSpace(os.Getenv("ASC_STOREKIT_BUNDLE_ID")),
	}
	encoded := strings.TrimSpace(os.Getenv("ASC_STOREKIT_PRIVATE_KEY_B64"))
	if encoded != "" {
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return storekitapi.Credentials{}, false, fmt.Errorf("ASC_STOREKIT_PRIVATE_KEY_B64 is not valid base64: %w", err)
		}
		if credentials.PrivateKeyPEM == "" {
			credentials.PrivateKeyPEM = string(decoded)
		}
	}
	anyKeyValue := credentials.KeyID != "" || credentials.IssuerID != "" || credentials.PrivateKeyPath != "" || credentials.PrivateKeyPEM != ""
	complete := credentials.KeyID != "" && credentials.IssuerID != "" && (credentials.PrivateKeyPath != "" || credentials.PrivateKeyPEM != "")
	if anyKeyValue && !complete {
		return storekitapi.Credentials{}, false, shared.WithDiagnostic(errors.New("incomplete StoreKit environment credentials: set ASC_STOREKIT_KEY_ID, ASC_STOREKIT_ISSUER_ID, and one of ASC_STOREKIT_PRIVATE_KEY_PATH, ASC_STOREKIT_PRIVATE_KEY, or ASC_STOREKIT_PRIVATE_KEY_B64"), shared.DiagnosticRequiredInputMissing, "")
	}
	return credentials, complete, nil
}

func hasEnvironmentKeyCredentials() bool {
	for _, name := range []string{
		"ASC_STOREKIT_KEY_ID",
		"ASC_STOREKIT_ISSUER_ID",
		"ASC_STOREKIT_PRIVATE_KEY_PATH",
		"ASC_STOREKIT_PRIVATE_KEY",
		"ASC_STOREKIT_PRIVATE_KEY_B64",
	} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
}

func resolveBundleID(flagValue *string, stored string) string {
	if value := stringValue(flagValue); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv("ASC_STOREKIT_BUNDLE_ID")); value != "" {
		return value
	}
	return strings.TrimSpace(stored)
}

func parseBoolEnv(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}
