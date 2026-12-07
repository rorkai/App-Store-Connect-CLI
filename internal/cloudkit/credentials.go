package cloudkit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
// the keychain unless ASC_BYPASS_KEYCHAIN is set, then the active config file
// (ASC_CONFIG_PATH, a repo-local ./.asc/config.json, or the global config) and
// the global config that login writes by default. It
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
	paths, err := tokenConfigPaths()
	if err != nil {
		return ResolvedToken{}, err
	}
	for _, path := range paths {
		cfg, err := config.LoadAt(path)
		if err != nil && !errors.Is(err, config.ErrNotFound) {
			return ResolvedToken{}, err
		}
		if cfg != nil {
			if token := strings.TrimSpace(*configToken(cfg, t)); token != "" {
				return ResolvedToken{Token: token, Source: SourceConfig, ConfigPath: path}, nil
			}
		}
	}
	return ResolvedToken{}, fmt.Errorf("%w: no CloudKit %s token found", ErrAuth, t)
}

// StoreToken saves token in the config file at configPath when configPath is
// set. Otherwise it saves token in the keychain, or in the default config file
// when no keychain is available, and returns where it went. A keychain save
// removes any copy from the config files RemoveToken clears.
func StoreToken(t TokenType, token, configPath string) (ResolvedToken, error) {
	if configPath == "" {
		err := writeKeychain(t, token)
		if err == nil {
			if _, err := clearConfigTokens(t); err != nil {
				return ResolvedToken{}, err
			}
			return ResolvedToken{Source: SourceKeychain}, nil
		}
		if !errors.Is(err, keyring.ErrNoAvailImpl) {
			return ResolvedToken{}, fmt.Errorf("save CloudKit %s token to keychain: %w", t, err)
		}
		if configPath, err = config.DefaultWritePath(); err != nil {
			return ResolvedToken{}, err
		}
	}
	if _, err := setConfigToken(configPath, t, token); err != nil {
		return ResolvedToken{}, err
	}
	if !auth.ShouldBypassKeychain() {
		// A keychain copy would win over the config token on the next read.
		if _, err := removeKeychain(t); err != nil {
			return ResolvedToken{}, err
		}
	}
	return ResolvedToken{Source: SourceConfig, ConfigPath: configPath}, nil
}

// RemoveToken deletes the stored token of type t from the keychain, unless
// ASC_BYPASS_KEYCHAIN is set, and from the active config file and the default
// config file. It reports whether a token was removed.
func RemoveToken(t TokenType) (bool, error) {
	removed := false
	if !auth.ShouldBypassKeychain() {
		var err error
		if removed, err = removeKeychain(t); err != nil {
			return false, err
		}
	}
	cleared, err := clearConfigTokens(t)
	return removed || cleared, err
}

// ShadowingConfigPath returns the config file that ResolveToken reads before
// path and that holds a token of type t, or "" when none does.
func ShadowingConfigPath(t TokenType, path string) string {
	paths, err := tokenConfigPaths()
	if err != nil {
		return ""
	}
	for _, candidate := range paths {
		if filepath.Clean(candidate) == filepath.Clean(path) {
			return ""
		}
		if cfg, err := config.LoadAt(candidate); err == nil && strings.TrimSpace(*configToken(cfg, t)) != "" {
			return candidate
		}
	}
	return ""
}

// tokenConfigPaths returns the active config file, then the default one that
// login writes when they differ, such as inside a repo with ./.asc/config.json.
func tokenConfigPaths() ([]string, error) {
	activePath, err := config.Path()
	if err != nil {
		return nil, err
	}
	defaultPath, err := config.DefaultWritePath()
	if err != nil {
		return nil, err
	}
	if filepath.Clean(defaultPath) == filepath.Clean(activePath) {
		return []string{activePath}, nil
	}
	return []string{activePath, defaultPath}, nil
}

// clearConfigTokens removes the token of type t from the config files
// ResolveToken reads, and reports whether either held one.
func clearConfigTokens(t TokenType) (bool, error) {
	paths, err := tokenConfigPaths()
	if err != nil {
		return false, err
	}
	cleared := false
	for _, path := range paths {
		changed, err := setConfigToken(path, t, "")
		if err != nil {
			return cleared, err
		}
		cleared = cleared || changed
	}
	return cleared, nil
}

func configToken(cfg *config.Config, t TokenType) *string {
	if t == UserToken {
		return &cfg.CloudKit.UserToken
	}
	return &cfg.CloudKit.ManagementToken
}

// setConfigToken sets the token of type t in the config file at path and
// reports whether the file changed. Clearing a token in a missing config
// writes nothing.
func setConfigToken(path string, t TokenType, token string) (bool, error) {
	cfg, err := config.LoadAt(path)
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			return false, err
		}
		if token == "" {
			return false, nil
		}
		cfg = &config.Config{}
	}
	if *configToken(cfg, t) == token {
		return false, nil
	}
	*configToken(cfg, t) = token
	return true, config.SaveAt(path, cfg)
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

// removeKeychain deletes the keychain token of type t and reports whether one
// was there. A missing keychain counts as nothing to remove.
func removeKeychain(t TokenType) (bool, error) {
	kr, err := openKeyring()
	if errors.Is(err, keyring.ErrNoAvailImpl) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open keychain: %w", err)
	}
	err = kr.Remove(keyringItemPrefix + string(t))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, keyring.ErrKeyNotFound), errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return false, fmt.Errorf("remove CloudKit %s token from keychain: %w", t, err)
}

func readKeychain(t TokenType) (string, error) {
	kr, err := openKeyring()
	if err != nil {
		return "", err
	}
	item, err := kr.Get(keyringItemPrefix + string(t))
	if err != nil {
		return "", auth.WrapKeychainAccessError(err, "asc cloudkit auth status", "ASC_BYPASS_KEYCHAIN")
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
