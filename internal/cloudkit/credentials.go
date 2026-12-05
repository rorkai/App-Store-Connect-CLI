package cloudkit

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

// TokenType is a kind of CloudKit token asc can hold.
type TokenType string

const (
	// ManagementToken reaches teams, containers and schemas.
	ManagementToken TokenType = "management"
	// UserToken reaches a signed-in user's private and shared databases.
	UserToken TokenType = "user"
)

// Token sources reported by ResolveToken.
const (
	SourceEnvironment = "environment"
	SourceKeychain    = "keychain"
	SourceConfig      = "config"
)

const (
	keyringService    = "asc"
	keyringItemPrefix = "asc:cloudkit-token:"
)

// ParseTokenType parses the --type value of the auth commands.
func ParseTokenType(value string) (TokenType, error) {
	switch TokenType(strings.TrimSpace(value)) {
	case ManagementToken:
		return ManagementToken, nil
	case UserToken:
		return UserToken, nil
	}
	return "", fmt.Errorf("--type must be management or user")
}

// EnvVar is the environment variable that supplies t. Apple's cktool reads the
// same names, so CI can share them.
func (t TokenType) EnvVar() string {
	if t == UserToken {
		return "CLOUDKIT_USER_TOKEN"
	}
	return "CLOUDKIT_MANAGEMENT_TOKEN"
}

// LoginHint names the ways to supply a token of type t.
func (t TokenType) LoginHint() string {
	return fmt.Sprintf("Set %s, or save a token with `asc cloudkit auth login --type %s --token-stdin`.", t.EnvVar(), t)
}

// ResolvedToken is a token and where it came from.
type ResolvedToken struct {
	Token      string
	Source     string
	ConfigPath string
}

// ResolveToken returns the token of type t from its environment variable, then
// the keychain unless ASC_BYPASS_KEYCHAIN is set, then the config file. It
// never reads cktool's own token store. When no source has a token, the error
// matches ErrAuth.
func ResolveToken(t TokenType) (ResolvedToken, error) {
	if token := strings.TrimSpace(os.Getenv(t.EnvVar())); token != "" {
		return ResolvedToken{Token: token, Source: SourceEnvironment}, nil
	}
	if !auth.ShouldBypassKeychain() {
		token, err := readKeychain(t)
		switch {
		case err == nil:
			return ResolvedToken{Token: token, Source: SourceKeychain}, nil
		case !errors.Is(err, keyring.ErrKeyNotFound) && !errors.Is(err, keyring.ErrNoAvailImpl):
			return ResolvedToken{}, fmt.Errorf("read CloudKit %s token from keychain: %w", t, err)
		}
	}
	path, err := config.DefaultWritePath()
	if err != nil {
		return ResolvedToken{}, err
	}
	cfg, err := config.LoadAt(path)
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return ResolvedToken{}, err
	}
	if cfg != nil {
		if token := strings.TrimSpace(*configToken(cfg, t)); token != "" {
			return ResolvedToken{Token: token, Source: SourceConfig, ConfigPath: path}, nil
		}
	}
	return ResolvedToken{}, fmt.Errorf("%w: no CloudKit %s token found", ErrAuth, t)
}

// StoreToken saves token in the keychain, or in the config file when
// ASC_BYPASS_KEYCHAIN is set or no keychain is available, and returns where it
// went. A keychain save removes any copy in the config file.
func StoreToken(t TokenType, token string) (ResolvedToken, error) {
	if !auth.ShouldBypassKeychain() {
		err := writeKeychain(t, token)
		if err == nil {
			if _, err := updateConfigToken(t, ""); err != nil {
				return ResolvedToken{}, err
			}
			return ResolvedToken{Source: SourceKeychain}, nil
		}
		if !errors.Is(err, keyring.ErrNoAvailImpl) {
			return ResolvedToken{}, fmt.Errorf("save CloudKit %s token to keychain: %w", t, err)
		}
	}
	path, err := updateConfigToken(t, token)
	if err != nil {
		return ResolvedToken{}, err
	}
	return ResolvedToken{Source: SourceConfig, ConfigPath: path}, nil
}

// RemoveToken deletes the stored token of type t from the keychain, unless
// ASC_BYPASS_KEYCHAIN is set, and from the config file. It reports whether a
// token was removed.
func RemoveToken(t TokenType) (bool, error) {
	removed := false
	if !auth.ShouldBypassKeychain() {
		kr, err := openKeyring()
		switch {
		case err == nil:
			err = kr.Remove(keyringItemPrefix + string(t))
			if err == nil {
				removed = true
			} else if !errors.Is(err, keyring.ErrKeyNotFound) && !errors.Is(err, os.ErrNotExist) {
				return false, fmt.Errorf("remove CloudKit %s token from keychain: %w", t, err)
			}
		case !errors.Is(err, keyring.ErrNoAvailImpl):
			return false, fmt.Errorf("open keychain: %w", err)
		}
	}
	path, err := config.DefaultWritePath()
	if err != nil {
		return removed, err
	}
	cfg, err := config.LoadAt(path)
	if errors.Is(err, config.ErrNotFound) {
		return removed, nil
	}
	if err != nil {
		return removed, err
	}
	if strings.TrimSpace(*configToken(cfg, t)) == "" {
		return removed, nil
	}
	*configToken(cfg, t) = ""
	if err := config.SaveAt(path, cfg); err != nil {
		return removed, err
	}
	return true, nil
}

func configToken(cfg *config.Config, t TokenType) *string {
	if t == UserToken {
		return &cfg.CloudKit.UserToken
	}
	return &cfg.CloudKit.ManagementToken
}

// updateConfigToken sets the config token of type t and returns the config
// path. Clearing a token in a missing config writes nothing.
func updateConfigToken(t TokenType, token string) (string, error) {
	path, err := config.DefaultWritePath()
	if err != nil {
		return "", err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			return "", err
		}
		if token == "" {
			return path, nil
		}
		cfg = &config.Config{}
	}
	if *configToken(cfg, t) == token {
		return path, nil
	}
	*configToken(cfg, t) = token
	return path, config.SaveAt(path, cfg)
}

func openKeyring() (keyring.Keyring, error) {
	return testguard.OpenKeyring(keyring.Config{
		ServiceName:                    keyringService,
		KeychainTrustApplication:       true,
		KeychainSynchronizable:         false,
		KeychainAccessibleWhenUnlocked: true,
		AllowedBackends: []keyring.BackendType{
			keyring.KeychainBackend,
			keyring.WinCredBackend,
			keyring.SecretServiceBackend,
			keyring.KWalletBackend,
			keyring.KeyCtlBackend,
		},
	})
}

func readKeychain(t TokenType) (string, error) {
	kr, err := openKeyring()
	if err != nil {
		return "", err
	}
	item, err := kr.Get(keyringItemPrefix + string(t))
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(item.Data))
	if token == "" {
		return "", keyring.ErrKeyNotFound
	}
	return token, nil
}

func writeKeychain(t TokenType, token string) error {
	kr, err := openKeyring()
	if err != nil {
		return err
	}
	return kr.Set(keyring.Item{
		Key:   keyringItemPrefix + string(t),
		Data:  []byte(token),
		Label: "ASC CloudKit " + string(t) + " token",
	})
}
