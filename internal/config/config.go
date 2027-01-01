package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

const (
	configDirName    = ".asc"
	configFileName   = "config.json"
	configPathEnvVar = "ASC_CONFIG_PATH"
	maxConfigRetries = 30
)

const (
	// CredentialKeyTypeTeam is the default App Store Connect API key type.
	CredentialKeyTypeTeam = "team"
	// CredentialKeyTypeIndividual signs JWTs with sub:"user" and no issuer.
	CredentialKeyTypeIndividual = "individual"
	// CredentialKeyTypeEnterprise is an Enterprise Program API team key.
	CredentialKeyTypeEnterprise = "enterprise"
)

// NormalizeCredentialKeyType returns the canonical credential key type.
func NormalizeCredentialKeyType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return CredentialKeyTypeTeam
	}
	return value
}

// IsValidCredentialKeyType reports whether value names a supported key type.
func IsValidCredentialKeyType(value string) bool {
	switch NormalizeCredentialKeyType(value) {
	case CredentialKeyTypeTeam, CredentialKeyTypeIndividual, CredentialKeyTypeEnterprise:
		return true
	default:
		return false
	}
}

// IsIndividualCredentialKeyType reports whether value names an individual key.
func IsIndividualCredentialKeyType(value string) bool {
	return NormalizeCredentialKeyType(value) == CredentialKeyTypeIndividual
}

// IsEnterpriseCredentialKeyType reports whether value names an Enterprise
// Program API key.
func IsEnterpriseCredentialKeyType(value string) bool {
	return NormalizeCredentialKeyType(value) == CredentialKeyTypeEnterprise
}

// DurationValue stores a duration with its raw string representation.
// It marshals to/from JSON as a string to preserve config compatibility.
type DurationValue struct {
	Duration time.Duration
	Raw      string
}

// ParseDurationValue parses a duration string or seconds value into a DurationValue.
func ParseDurationValue(raw string) (DurationValue, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DurationValue{}, nil
	}
	parsed, err := parseDurationValue(raw)
	if err != nil {
		return DurationValue{}, err
	}
	return DurationValue{Duration: parsed, Raw: raw}, nil
}

// Value returns the parsed duration if it's positive.
func (d DurationValue) Value() (time.Duration, bool) {
	if d.Duration > 0 {
		return d.Duration, true
	}
	raw := strings.TrimSpace(d.Raw)
	if raw == "" {
		return 0, false
	}
	parsed, err := parseDurationValue(raw)
	if err != nil || parsed <= 0 {
		return 0, false
	}
	return parsed, true
}

// String returns the raw string when available, falling back to the duration value.
func (d DurationValue) String() string {
	if strings.TrimSpace(d.Raw) != "" {
		return d.Raw
	}
	if d.Duration == 0 {
		return ""
	}
	return d.Duration.String()
}

// MarshalJSON stores the raw string when available, preserving the config format.
func (d DurationValue) MarshalJSON() ([]byte, error) {
	raw := strings.TrimSpace(d.Raw)
	if raw == "" {
		if d.Duration == 0 {
			return json.Marshal("")
		}
		raw = d.Duration.String()
	}
	return json.Marshal(raw)
}

// UnmarshalJSON parses duration strings or seconds values from JSON.
func (d *DurationValue) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	raw = strings.TrimSpace(raw)
	d.Raw = raw
	if raw == "" {
		d.Duration = 0
		return nil
	}
	parsed, err := parseDurationValue(raw)
	if err != nil {
		d.Duration = 0
		return nil
	}
	d.Duration = parsed
	return nil
}

func parseDurationValue(raw string) (time.Duration, error) {
	if parsed, err := time.ParseDuration(raw); err == nil {
		return parsed, nil
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	return time.Duration(seconds) * time.Second, nil
}

// Credential stores a named API credential in config.json.
type Credential struct {
	Name           string `json:"name"`
	KeyID          string `json:"key_id"`
	IssuerID       string `json:"issuer_id"`
	PrivateKeyPath string `json:"private_key_path"`
	KeyType        string `json:"key_type,omitempty"`
}

// AdsCredential stores a named Apple Ads API credential in config.json.
type AdsCredential struct {
	Name           string `json:"name"`
	ClientID       string `json:"client_id"`
	TeamID         string `json:"team_id"`
	KeyID          string `json:"key_id"`
	PrivateKeyPath string `json:"private_key_path"`
	OrgID          string `json:"org_id,omitempty"`
	AdAccountID    string `json:"ad_account_id,omitempty"`
}

// KeychainMetadata stores non-secret metadata for keychain-backed credentials.
type KeychainMetadata struct {
	Name       string `json:"name"`
	KeyID      string `json:"key_id"`
	IssuerID   string `json:"issuer_id"`
	KeyType    string `json:"key_type,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
	// PrivateKeyPath names the key file the stored key was read from, and
	// PublicKeySHA256 the SHA-256 of that key's public key, so a run that
	// cannot read the keychain can use the file while it still holds the key.
	PrivateKeyPath  string `json:"private_key_path,omitempty"`
	PublicKeySHA256 string `json:"public_key_sha256,omitempty"`
}

// AdsKeychainMetadata stores non-secret metadata for keychain-backed Apple Ads credentials.
type AdsKeychainMetadata struct {
	Name        string `json:"name"`
	ClientID    string `json:"client_id"`
	TeamID      string `json:"team_id"`
	KeyID       string `json:"key_id"`
	OrgID       string `json:"org_id,omitempty"`
	AdAccountID string `json:"ad_account_id,omitempty"`
	ModifiedAt  string `json:"modified_at,omitempty"`
}

// AdsConfig stores Apple Ads-specific auth configuration.
type AdsConfig struct {
	DefaultKeyName   string                `json:"default_key_name,omitempty"`
	Keys             []AdsCredential       `json:"keys,omitempty"`
	KeychainMetadata []AdsKeychainMetadata `json:"keychain_metadata,omitempty"`
	OrgID            string                `json:"org_id,omitempty"`
	AdAccountID      string                `json:"ad_account_id,omitempty"`
}

// StoreKitCredential stores a named In-App Purchase API credential.
// Private key material stays in the keychain; config-backed credentials store
// only a path to the key file.
type StoreKitCredential struct {
	Name           string `json:"name"`
	KeyID          string `json:"key_id"`
	IssuerID       string `json:"issuer_id"`
	PrivateKeyPath string `json:"private_key_path"`
	BundleID       string `json:"bundle_id"`
}

// StoreKitConfig stores StoreKit-specific authentication configuration.
type StoreKitConfig struct {
	DefaultKeyName string               `json:"default_key_name,omitempty"`
	Keys           []StoreKitCredential `json:"keys,omitempty"`
}

// CloudKitConfig stores CloudKit tokens when the keychain is bypassed or
// unavailable.
type CloudKitConfig struct {
	ManagementToken string `json:"management_token,omitempty"`
	UserToken       string `json:"user_token,omitempty"`
}

// Config holds the application configuration
type Config struct {
	KeyID            string             `json:"key_id"`
	IssuerID         string             `json:"issuer_id"`
	PrivateKeyPath   string             `json:"private_key_path"`
	PrivateKeyPEM    string             `json:"-"`
	KeyType          string             `json:"key_type,omitempty"`
	DefaultKeyName   string             `json:"default_key_name"`
	Keys             []Credential       `json:"keys,omitempty"`
	KeychainMetadata []KeychainMetadata `json:"keychain_metadata,omitempty"`
	AppID            string             `json:"app_id"`

	VendorNumber          string `json:"vendor_number"`
	AnalyticsVendorNumber string `json:"analytics_vendor_number"`
	SkillsCheckedAt       string `json:"skills_checked_at,omitempty"`

	Timeout              DurationValue `json:"timeout"`
	TimeoutSeconds       DurationValue `json:"timeout_seconds"`
	UploadTimeout        DurationValue `json:"upload_timeout"`
	UploadTimeoutSeconds DurationValue `json:"upload_timeout_seconds"`
	MaxRetries           string        `json:"max_retries"`
	BaseDelay            string        `json:"base_delay"`
	MaxDelay             string        `json:"max_delay"`
	RetryLog             string        `json:"retry_log"`
	Debug                string        `json:"debug"`

	Ads      AdsConfig      `json:"ads,omitempty"`
	StoreKit StoreKitConfig `json:"storekit,omitempty"`
	CloudKit CloudKitConfig `json:"cloudkit,omitzero"`
}

// ErrNotFound is returned when the config file doesn't exist
var ErrNotFound = fmt.Errorf("configuration not found")

// ErrParse is returned when the config file is not valid JSON.
var ErrParse = errors.New("failed to parse config")

// ErrSymlinkedConfig is returned when the config file or a directory on its
// path is a symlink.
var ErrSymlinkedConfig = errors.New("symlinked config files and directories are not followed")

// ErrNoHomeDirectory is returned when the global config has no home directory
// to live in, as in a container that does not set HOME.
var ErrNoHomeDirectory = errors.New("failed to get home directory")

// ErrInvalidPath is returned when the config path is invalid.
var ErrInvalidPath = errors.New("invalid config path")

// ErrInvalidConfig is returned when config values fail validation.
var ErrInvalidConfig = errors.New("invalid configuration")

// configDir returns the path to the configuration directory
func configDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNoHomeDirectory, err)
	}
	return filepath.Join(home, configDirName), nil
}

// configPath returns the path to the config file
func configPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFileName), nil
}

// GlobalPath returns the global configuration file path.
func GlobalPath() (string, error) {
	return configPath()
}

// Path returns the active configuration file path.
func Path() (string, error) {
	return resolvePath()
}

// OverridePath returns the ASC_CONFIG_PATH override and true when it is set.
func OverridePath() (string, bool, error) {
	raw := os.Getenv(configPathEnvVar)
	envPath := strings.TrimSpace(raw)
	if envPath == "" {
		return "", false, nil
	}
	// Surrounding spaces are usually a slip, unless a file has that exact name.
	// Windows drops trailing spaces, so both spellings are one file there.
	if raw != envPath && filepath.IsAbs(raw) && runtime.GOOS != "windows" {
		if _, err := os.Lstat(raw); err == nil {
			envPath = raw
		}
	}
	path, err := cleanConfigPath(envPath)
	if err != nil {
		return "", true, err
	}
	return path, true, nil
}

// DefaultWritePath returns the config file that commands storing credentials
// write to when no explicit destination is requested: ASC_CONFIG_PATH when it
// is set, because reads then use only that file, otherwise the global config.
// Unlike Path, it never selects a repo-local config found by the upward search;
// callers write there only when the user asks for it explicitly.
func DefaultWritePath() (string, error) {
	path, ok, err := OverridePath()
	if err != nil || ok {
		return path, err
	}
	return GlobalPath()
}

// LocalPath returns the local configuration file path.
func LocalPath() (string, error) {
	baseDir, err := localConfigBaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(baseDir, configDirName, configFileName), nil
}

// ActiveLocalPath returns the repo-local config file found by the upward search,
// which Path returns unless ASC_CONFIG_PATH is set. Without such a file the
// error is ErrNotFound.
func ActiveLocalPath() (string, error) {
	path, err := findLocalConfigPath()
	if err == nil && path == "" {
		err = ErrNotFound
	}
	return path, err
}

func resolvePath() (string, error) {
	if path, ok, err := OverridePath(); ok || err != nil {
		return path, err
	}

	localPath, err := findLocalConfigPath()
	if err != nil {
		return "", err
	}
	if localPath != "" {
		warnIfAccountHomeLocalConfig(localPath)
		return localPath, nil
	}

	return GlobalPath()
}

func cleanConfigPath(path string) (string, error) {
	cleaned := filepath.Clean(path)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("%w: %s must be an absolute path", ErrInvalidPath, configPathEnvVar)
	}
	return cleaned, nil
}

func findLocalConfigPath() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get working directory: %w", err)
	}

	for {
		ascDir := filepath.Join(dir, configDirName)
		info, err := os.Stat(ascDir)
		if err != nil {
			if !os.IsNotExist(err) {
				return "", fmt.Errorf("failed to stat config directory: %w", err)
			}
		} else if info.IsDir() {
			candidate := filepath.Join(ascDir, configFileName)
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			} else if !os.IsNotExist(err) {
				return "", fmt.Errorf("failed to stat config: %w", err)
			}
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// localConfigBaseDir returns the project root above the working directory. A
// home directory above it is never that root, because its .asc directory holds
// the global config.
func localConfigBaseDir() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get working directory: %w", err)
	}

	dir := cwd
	for {
		if dir != cwd && isHomeDirectory(dir) {
			return cwd, nil
		}

		ascDir := filepath.Join(dir, configDirName)
		if info, err := os.Stat(ascDir); err == nil {
			if info.IsDir() {
				return dir, nil
			}
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("failed to stat %s: %w", ascDir, err)
		}

		gitEntry := filepath.Join(dir, ".git")
		if _, err := os.Stat(gitEntry); err == nil {
			return dir, nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("failed to stat %s: %w", gitEntry, err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return cwd, nil
		}
		dir = parent
	}
}

// Load loads the configuration from the config file
func Load() (*Config, error) {
	path, err := Path()
	if err != nil {
		return nil, err
	}
	return LoadAt(path)
}

// LoadAt loads the configuration from the provided path.
func LoadAt(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("failed to read config: empty path")
	}
	if testguard.Hides(path) {
		return nil, ErrNotFound
	}

	file, err := rootfs.OpenFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		if errors.Is(err, rootfs.ErrSymlink) {
			return nil, fmt.Errorf("config %s is a symlink or is inside a symlinked directory; %w", path, ErrSymlinkedConfig)
		}
		return nil, fmt.Errorf("failed to read config: %w", err)
	}
	data, readErr := io.ReadAll(file)
	closeErr := file.Close()
	if readErr != nil {
		return nil, fmt.Errorf("failed to read config: %w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("failed to close config: %w", closeErr)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("%w %s: %w", ErrParse, path, err)
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("failed to validate config: %w", err)
	}

	return &cfg, nil
}

// Validate ensures configuration values are parseable and within safe bounds.
func (c *Config) Validate() error {
	if err := validateDurationValue("timeout", c.Timeout); err != nil {
		return wrapInvalidConfig(err)
	}
	if err := validateDurationValue("timeout_seconds", c.TimeoutSeconds); err != nil {
		return wrapInvalidConfig(err)
	}
	if err := validateDurationValue("upload_timeout", c.UploadTimeout); err != nil {
		return wrapInvalidConfig(err)
	}
	if err := validateDurationValue("upload_timeout_seconds", c.UploadTimeoutSeconds); err != nil {
		return wrapInvalidConfig(err)
	}
	if err := validateMaxRetries(c.MaxRetries); err != nil {
		return wrapInvalidConfig(err)
	}

	baseDelay, baseSet, err := parseOptionalDuration("base_delay", c.BaseDelay)
	if err != nil {
		return wrapInvalidConfig(err)
	}
	maxDelay, maxSet, err := parseOptionalDuration("max_delay", c.MaxDelay)
	if err != nil {
		return wrapInvalidConfig(err)
	}
	if baseSet && maxSet && maxDelay < baseDelay {
		return wrapInvalidConfig(fmt.Errorf("max_delay must be >= base_delay"))
	}
	return nil
}

func wrapInvalidConfig(err error) error {
	return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
}

func validateDurationValue(field string, value DurationValue) error {
	raw := strings.TrimSpace(value.Raw)
	if raw == "" {
		return nil
	}
	parsed, err := parseDurationValue(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if parsed <= 0 {
		return fmt.Errorf("%s must be positive", field)
	}
	return nil
}

func validateMaxRetries(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 0 {
		return fmt.Errorf("max_retries must be a non-negative integer")
	}
	if parsed > maxConfigRetries {
		return fmt.Errorf("max_retries must be <= %d", maxConfigRetries)
	}
	return nil
}

func parseOptionalDuration(field, raw string) (time.Duration, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return 0, false, fmt.Errorf("%s: %w", field, err)
	}
	if parsed <= 0 {
		return 0, false, fmt.Errorf("%s must be positive", field)
	}
	return parsed, true, nil
}

// SaveAt replaces the configuration at the provided path, holding the same
// lock as UpdateAt. To change part of an existing config, use UpdateAt.
func SaveAt(path string, cfg *Config) error {
	return SaveAtContext(context.Background(), path, cfg)
}

// SaveAtContext is SaveAt that writes nothing once ctx ends, for example while
// it waits for the lock.
func SaveAtContext(ctx context.Context, path string, cfg *Config) error {
	return saveAt(ctx, path, cfg, false)
}

// CreateAt is SaveAtContext for a config that must not exist yet: it returns
// os.ErrExist when the file is there once the lock is held.
func CreateAt(ctx context.Context, path string, cfg *Config) error {
	return saveAt(ctx, path, cfg, true)
}

func saveAt(ctx context.Context, path string, cfg *Config, mustCreate bool) error {
	if err := checkWritablePath(path); err != nil {
		return err
	}
	data, err := marshalConfig(cfg)
	if err != nil {
		return err
	}
	unlock, err := lockConfigs(ctx, []string{path})
	if err != nil {
		return err
	}
	defer unlock()
	if mustCreate {
		if _, err := os.Lstat(path); err == nil {
			return os.ErrExist
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("failed to check config: %w", err)
		}
	}
	if err := writeConfigFile(path, data); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}
	return nil
}
