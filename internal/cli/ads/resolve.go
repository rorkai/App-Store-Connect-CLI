package ads

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

type commonFlags struct {
	AdsProfile *string
	Org        *string
	AdAccount  *string
}

var errAdAccountRequired = &shared.MissingFlagError{Flag: "--ad-account", Message: "--ad-account is required (or set ASC_ADS_AD_ACCOUNT_ID or an Ads profile ad_account_id)"}

func resolvePlatformClientAndAdAccountID(ctx context.Context, d *shared.Deps, flags commonFlags, contextKind appleads.ContextKind) (*appleads.Client, string, error) {
	_ = ctx
	client, adAccountID, err := resolvePlatformClient(d, flags, contextKind)
	if errors.Is(err, errAdAccountRequired) {
		return nil, "", shared.WithJSONRecoveryHint(d.UsageErr(err), "Run asc ads auth discover with the same Ads profile and pass an accessible account ID with --ad-account.")
	}
	if errors.Is(err, appleads.ErrInvalidAdAccountID) {
		return nil, "", d.UsageErr(err)
	}
	return client, adAccountID, err
}

// resolvePlatformClient is resolvePlatformClientAndAdAccountID for callers
// that report a failure as data instead of returning it from the command: a
// missing ad account is errAdAccountRequired, and nothing is printed.
func resolvePlatformClient(d *shared.Deps, flags commonFlags, contextKind appleads.ContextKind) (*appleads.Client, string, error) {
	credentials, err := resolveCredentials(flags)
	if err != nil {
		return nil, "", err
	}
	adAccountID := ""
	if contextKind == appleads.ContextAdAccount || contextKind == appleads.ContextAdAccountOptional {
		adAccountID, err = resolveAdAccountID(flags, credentials)
		if err != nil {
			return nil, "", err
		}
		if adAccountID == "" && contextKind == appleads.ContextAdAccount {
			return nil, "", errAdAccountRequired
		}
		credentials.AdAccountID = adAccountID
	}
	client, err := appleads.NewClient(credentials, appleads.WithTransport(d.HTTPTransport()))
	return client, adAccountID, err
}

func resolveCredentials(flags commonFlags) (appleads.Credentials, error) {
	credentials, _, err := resolveCredentialsWithSource(flags)
	return credentials, err
}

func resolveCredentialsWithSource(flags commonFlags) (appleads.Credentials, string, error) {
	profile := strings.TrimSpace(value(flags.AdsProfile))
	profileSource := "--ads-profile"
	if profile == "" {
		profile = strings.TrimSpace(os.Getenv("ASC_ADS_PROFILE"))
		profileSource = "ASC_ADS_PROFILE"
	}
	accessToken := strings.TrimSpace(os.Getenv("ASC_ADS_ACCESS_TOKEN"))
	strict := parseBoolEnv("ASC_ADS_STRICT_AUTH")
	if profile != "" {
		if strict && accessToken != "" {
			return appleads.Credentials{}, "", unusableAdsCredentialsError(fmt.Errorf("mixed Apple Ads authentication sources detected: profile and ASC_ADS_ACCESS_TOKEN"), shared.DiagnosticConflictingInput)
		}
		if strict {
			if _, ok, err := envCredentials(); err != nil {
				return appleads.Credentials{}, "", err
			} else if ok {
				return appleads.Credentials{}, "", unusableAdsCredentialsError(fmt.Errorf("mixed Apple Ads authentication sources detected: profile and ASC_ADS_* key credentials"), shared.DiagnosticConflictingInput)
			}
		}
		credentials, _, err := getAdsCredentialsWithSource(profile)
		if err != nil {
			if errors.Is(err, appleads.ErrProfileNotFound) || errors.Is(err, config.ErrNotFound) {
				return appleads.Credentials{}, "", missingAdsCredentialsError(err)
			}
			return appleads.Credentials{}, "", storedAdsCredentialsError(err)
		}
		return credentials, profileSource, nil
	}
	if accessToken != "" {
		if strict {
			if _, ok, err := envCredentials(); err != nil {
				return appleads.Credentials{}, "", err
			} else if ok {
				return appleads.Credentials{}, "", unusableAdsCredentialsError(fmt.Errorf("mixed Apple Ads authentication sources detected: ASC_ADS_ACCESS_TOKEN and ASC_ADS_* key credentials"), shared.DiagnosticConflictingInput)
			}
		}
		return appleads.Credentials{AccessToken: accessToken}, "ASC_ADS_ACCESS_TOKEN", nil
	}

	env, ok, err := envCredentials()
	if err != nil {
		return appleads.Credentials{}, "", err
	}
	if ok {
		return env, "ASC_ADS_* key credentials", nil
	}

	credentials, _, err := getAdsCredentialsWithSource("")
	if err != nil {
		if errors.Is(err, appleads.ErrDefaultCredentialsNotFound) || errors.Is(err, config.ErrNotFound) {
			return appleads.Credentials{}, "", missingAdsCredentialsError(fmt.Errorf("%w; %s", err, adsCredentialsRemediation))
		}
		return appleads.Credentials{}, "", storedAdsCredentialsError(err)
	}
	return credentials, "default Ads profile", nil
}

// adsCredentialsRemediation tells a first-run caller how to authenticate when
// no Apple Ads credential source is configured.
const adsCredentialsRemediation = "run 'asc ads auth login' to store Apple Ads credentials, set ASC_ADS_* environment credentials, or pass --ads-profile"

// missingAdsCredentialsError classifies err as missing Apple Ads
// authentication without changing its message. It deliberately avoids
// shared.ErrMissingAuth, whose rendered hint points at App Store Connect
// credentials instead of Apple Ads ones.
func missingAdsCredentialsError(err error) error {
	return shared.NewErrorWithCause(err, appleads.ErrMissingCredentials)
}

// unusableAdsCredentialsError reports an Apple Ads credential setup the
// command cannot use the way missing credentials are reported, with the
// diagnostic that names what is wrong with it.
func unusableAdsCredentialsError(err error, code shared.DiagnosticCode) error {
	return shared.WithDiagnostic(missingAdsCredentialsError(err), code, "")
}

var getAdsCredentialsWithSource = appleads.GetCredentialsWithSource

// storedAdsCredentialsError reports a keychain this process cannot read or a
// config file that does not parse or validate the way asc auth does: as
// unusable credentials with the diagnostic that names what is wrong.
func storedAdsCredentialsError(err error) error {
	switch {
	case errors.Is(err, auth.ErrKeychainReadFailed):
		return unusableAdsCredentialsError(err, shared.DiagnosticDependencyFailed)
	case shared.IsInvalidConfigFile(err):
		return unusableAdsCredentialsError(err, shared.DiagnosticFileInvalidFormat)
	}
	return err
}

func envCredentials() (appleads.Credentials, bool, error) {
	rawOrgID := os.Getenv("ASC_ADS_ORG_ID")
	if err := appleads.ValidateOrgID(rawOrgID); err != nil {
		return appleads.Credentials{}, false, unusableAdsCredentialsError(fmt.Errorf("ASC_ADS_ORG_ID: %w", err), shared.DiagnosticInvalidInput)
	}
	rawAdAccountID := os.Getenv("ASC_ADS_AD_ACCOUNT_ID")
	if err := appleads.ValidateAdAccountID(rawAdAccountID); err != nil {
		return appleads.Credentials{}, false, unusableAdsCredentialsError(fmt.Errorf("ASC_ADS_AD_ACCOUNT_ID: %w", err), shared.DiagnosticInvalidInput)
	}
	credentials := appleads.Credentials{
		ClientID:       strings.TrimSpace(os.Getenv("ASC_ADS_CLIENT_ID")),
		TeamID:         strings.TrimSpace(os.Getenv("ASC_ADS_TEAM_ID")),
		KeyID:          strings.TrimSpace(os.Getenv("ASC_ADS_KEY_ID")),
		PrivateKeyPath: strings.TrimSpace(os.Getenv("ASC_ADS_PRIVATE_KEY_PATH")),
		PrivateKeyPEM:  auth.NormalizePrivateKeyPEM(strings.TrimSpace(os.Getenv("ASC_ADS_PRIVATE_KEY"))),
		OrgID:          strings.TrimSpace(rawOrgID),
		AdAccountID:    strings.TrimSpace(rawAdAccountID),
	}
	privateKeyB64 := strings.TrimSpace(os.Getenv("ASC_ADS_PRIVATE_KEY_B64"))
	if privateKeyB64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(privateKeyB64)
		if err != nil {
			return appleads.Credentials{}, false, unusableAdsCredentialsError(fmt.Errorf("ASC_ADS_PRIVATE_KEY_B64 is not valid base64: %w", err), shared.DiagnosticInvalidInput)
		}
		if credentials.PrivateKeyPEM == "" {
			credentials.PrivateKeyPEM = string(decoded)
		}
	}
	complete := credentials.ClientID != "" &&
		credentials.TeamID != "" &&
		credentials.KeyID != "" &&
		(credentials.PrivateKeyPath != "" || credentials.PrivateKeyPEM != "")
	keyEnvSet := credentials.ClientID != "" ||
		credentials.TeamID != "" ||
		credentials.KeyID != "" ||
		credentials.PrivateKeyPath != "" ||
		credentials.PrivateKeyPEM != ""
	if !complete && keyEnvSet {
		return appleads.Credentials{}, false, unusableAdsCredentialsError(fmt.Errorf("incomplete Apple Ads environment credentials: set ASC_ADS_CLIENT_ID, ASC_ADS_TEAM_ID, ASC_ADS_KEY_ID, and one of ASC_ADS_PRIVATE_KEY_PATH, ASC_ADS_PRIVATE_KEY, or ASC_ADS_PRIVATE_KEY_B64"), shared.DiagnosticRequiredInputMissing)
	}
	return credentials, complete, nil
}

func resolveAdAccountID(flags commonFlags, credentials appleads.Credentials) (string, error) {
	adAccountID, _, err := resolveAdAccountIDWithSource(flags, credentials)
	return adAccountID, err
}

func resolveAdAccountIDWithSource(flags commonFlags, credentials appleads.Credentials) (string, string, error) {
	if flags.AdAccount != nil {
		adAccountID, source, err := normalizeAdAccountIDWithSource(*flags.AdAccount, "--ad-account")
		if err != nil || adAccountID != "" {
			return adAccountID, source, err
		}
	}
	if adAccountID, source, err := normalizeAdAccountIDWithSource(os.Getenv("ASC_ADS_AD_ACCOUNT_ID"), "ASC_ADS_AD_ACCOUNT_ID"); err != nil || adAccountID != "" {
		return adAccountID, source, err
	}
	profileSource := "credential ad_account_id"
	if strings.TrimSpace(credentials.Profile) != "" {
		profileSource = "Ads profile ad_account_id"
	}
	if adAccountID, source, err := normalizeAdAccountIDWithSource(credentials.AdAccountID, profileSource); err != nil || adAccountID != "" {
		return adAccountID, source, err
	}
	if strings.TrimSpace(credentials.Profile) != "" {
		return "", "", nil
	}
	cfg, err := config.Load()
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return "", "", nil
		}
		return "", "", storedAdsCredentialsError(err)
	}
	return normalizeAdAccountIDWithSource(cfg.Ads.AdAccountID, "ads.ad_account_id")
}

func normalizeAdAccountIDWithSource(raw, source string) (string, string, error) {
	if err := appleads.ValidateAdAccountID(raw); err != nil {
		parameter := ""
		if source == "--ad-account" {
			parameter = source
		}
		return "", "", shared.WithDiagnostic(fmt.Errorf("%s: %w", source, err), shared.DiagnosticInvalidInput, parameter)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	return trimmed, source, nil
}

func resolveOrgIDWithSource(flags commonFlags, credentials appleads.Credentials) (string, string, error) {
	if orgID, source, err := normalizeOrgIDWithSource(value(flags.Org), "--org"); err != nil || orgID != "" {
		return orgID, source, err
	}
	if orgID, source, err := normalizeOrgIDWithSource(os.Getenv("ASC_ADS_ORG_ID"), "ASC_ADS_ORG_ID"); err != nil || orgID != "" {
		return orgID, source, err
	}
	profileSource := "credential org_id"
	if strings.TrimSpace(credentials.Profile) != "" {
		profileSource = "Ads profile org_id"
	}
	if orgID, source, err := normalizeOrgIDWithSource(credentials.OrgID, profileSource); err != nil || orgID != "" {
		if strings.TrimSpace(credentials.Profile) != "" {
			return orgID, source, err
		}
		return orgID, source, err
	}
	if strings.TrimSpace(credentials.Profile) != "" {
		return "", "", nil
	}
	cfg, err := config.Load()
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return "", "", nil
		}
		return "", "", err
	}
	return normalizeOrgIDWithSource(cfg.Ads.OrgID, "ads.org_id")
}

func normalizeOrgIDWithSource(raw, source string) (string, string, error) {
	if err := appleads.ValidateOrgID(raw); err != nil {
		return "", "", fmt.Errorf("%s: %w", source, err)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	return trimmed, source, nil
}

func parseBoolEnv(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

func value(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return strings.TrimSpace(*ptr)
}
