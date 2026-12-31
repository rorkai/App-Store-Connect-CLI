package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	authsvc "github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

const maxTokenBytes = 64 << 10

func authCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "cloudkit auth",
		Name:        "auth",
		ShortUsage:  "asc cloudkit auth <subcommand> [flags]",
		ShortHelp:   "Manage CloudKit management and user tokens.",
		LongHelp: `Manage CloudKit management and user tokens.

Tokens resolve from CLOUDKIT_MANAGEMENT_TOKEN or CLOUDKIT_USER_TOKEN first,
then from the keychain unless ASC_BYPASS_KEYCHAIN is set, then from the
active config file (ASC_CONFIG_PATH, ./.asc/config.json, or
~/.asc/config.json). asc never reads the token store of Apple's cktool.

Examples:
  pbpaste | asc cloudkit auth login --type management --token-stdin
  asc cloudkit auth status
  asc cloudkit auth logout --type management --confirm`,
	},
		authLoginCommand(d),
		authStatusCommand(d),
		authLogoutCommand(d),
	)
}

func bindTokenTypeFlag(fs *flag.FlagSet) *string {
	return fs.String("type", "", "Token type: management or user")
}

func parseTokenTypeFlag(d *shared.Deps, value string) (cloudkitcore.TokenType, error) {
	if strings.TrimSpace(value) == "" {
		return "", d.RequiredFlag("--type")
	}
	t, err := cloudkitcore.ParseTokenType(value)
	if err != nil {
		return "", d.UsageErr(err)
	}
	return t, nil
}

func authLoginCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth login", flag.ExitOnError)
	tokenType := bindTokenTypeFlag(fs)
	tokenStdin := fs.Bool("token-stdin", false, "Read the token from stdin")
	bypassKeychain := fs.Bool("bypass-keychain", false, "Store the token in config.json instead of keychain")
	local := fs.Bool("local", false, "When bypassing keychain, write to ./.asc/config.json")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "login",
		ShortUsage: "asc cloudkit auth login --type management|user --token-stdin [flags]",
		ShortHelp:  "Save a CloudKit token read from stdin.",
		LongHelp: `Save a CloudKit management or user token read from stdin.

The token goes to the keychain, or to the config file when the keychain is
unavailable. Use --bypass-keychain to store it in config.json instead, which
also removes a keychain copy that would otherwise win (ASC_BYPASS_KEYCHAIN
stores it in config.json but leaves the keychain alone); add --local to write
./.asc/config.json for the current repo. The token is never printed.

Examples:
  pbpaste | asc cloudkit auth login --type management --token-stdin
  asc cloudkit auth login --type user --token-stdin < user-token.txt
  asc cloudkit auth login --type management --token-stdin --bypass-keychain --local < token.txt`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			t, err := parseTokenTypeFlag(d, *tokenType)
			if err != nil {
				return err
			}
			bypassKeychainEnabled := *bypassKeychain || authsvc.ShouldBypassKeychain()
			if *local && !bypassKeychainEnabled {
				return shared.WithDiagnostic(d.UsageError("--local requires --bypass-keychain or ASC_BYPASS_KEYCHAIN set to 1/true/yes/on"), shared.DiagnosticInvalidInput, "--local")
			}
			if !*tokenStdin {
				return d.RequiredFlag("--token-stdin")
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			if d.IO.StdinTerminal() {
				return d.UsageError("--token-stdin needs the token piped to stdin")
			}
			data, err := io.ReadAll(io.LimitReader(d.IO.In, maxTokenBytes+1))
			if err != nil {
				return fmt.Errorf("cloudkit auth login: read token: %w", err)
			}
			if len(data) > maxTokenBytes {
				return d.InvalidUsageErrorf("the token on stdin exceeds %d bytes", maxTokenBytes)
			}
			token := strings.TrimSpace(string(data))
			if token == "" {
				return d.UsageError("the token on stdin is empty")
			}
			if strings.ContainsAny(token, "\r\n") {
				return d.InvalidUsageError("the token on stdin must be a single line")
			}
			configPath := ""
			if bypassKeychainEnabled {
				if *local {
					configPath, err = config.LocalPath()
				} else {
					configPath, err = config.DefaultWritePath()
				}
				if err != nil {
					return fmt.Errorf("cloudkit auth login: %w", err)
				}
			}
			stored, err := cloudkitcore.StoreToken(t, token, configPath)
			if err != nil {
				return fmt.Errorf("cloudkit auth login: %w", err)
			}
			warnKeychainBypassed(d, t)
			if *local {
				fmt.Fprintf(d.IO.ErrOut, "Warning: the CloudKit %s token is stored in plain text in %s; keep that file out of version control.\n", t, shared.SanitizeTerminal(stored.ConfigPath))
				d.WarnLocalConfigShadowed(stored.ConfigPath)
			}
			if strings.TrimSpace(os.Getenv(t.EnvVar())) != "" {
				fmt.Fprintf(d.IO.ErrOut, "Warning: %s is set and takes precedence over the saved CloudKit %s token; unset it to use the saved one.\n", t.EnvVar(), t)
			}
			if stored.Source == cloudkitcore.SourceConfig {
				if path := cloudkitcore.ShadowingConfigPath(t, stored.ConfigPath); path != "" {
					fmt.Fprintf(d.IO.ErrOut, "Warning: %s holds a CloudKit %s token that takes precedence over the saved one; rerun with --bypass-keychain --local to replace it, or remove it from that file.\n", shared.SanitizeTerminal(path), t)
				}
			}
			result := authLoginOutput{Type: string(t), Storage: stored.Source, ConfigPath: stored.ConfigPath}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Type", "Storage", "Config Path"},
				[][]string{{result.Type, result.Storage, result.ConfigPath}})
		},
	}
}

type authLoginOutput struct {
	Type       string `json:"type"`
	Storage    string `json:"storage"`
	ConfigPath string `json:"configPath,omitempty"`
}

type authLogoutOutput struct {
	Type    string `json:"type"`
	Removed bool   `json:"removed"`
}

type authStatusOutput struct {
	Credentials []authStatusCredential `json:"credentials"`
}

type authStatusCredential struct {
	Type       string `json:"type"`
	Configured bool   `json:"configured"`
	Source     string `json:"source,omitempty"`
	EnvVar     string `json:"envVar,omitempty"`
	ConfigPath string `json:"configPath,omitempty"`
	Token      string `json:"token,omitempty"`
	// Accepted is whether Apple accepted the credential; it is absent for a
	// user token or server-to-server key without --container and when the
	// check could not finish.
	Accepted *bool `json:"accepted,omitempty"`
	// UserRecordName is the CloudKit user record the credential acts as in
	// --container, when Apple reports it.
	UserRecordName string   `json:"userRecordName,omitempty"`
	PrivateKeyPath string   `json:"privateKeyPath,omitempty"`
	AppleID        string   `json:"appleId,omitempty"`
	Teams          []string `json:"teams,omitempty"`
	Error          string   `json:"error,omitempty"`
}

func authStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth status", flag.ExitOnError)
	container := fs.String("container", "", "Also check the user token, server-to-server key and CloudKit Console session against this iCloud container")
	environment := fs.String("environment", "development", "Environment of --container: development or production")
	keyID := fs.String("key-id", "", "Server-to-server key ID (or "+keyIDEnvVar+")")
	privateKey := fs.String("private-key", "", "Path to the server-to-server private key PEM (or "+privateKeyPathEnvVar+")")
	appleID := bindConsoleAppleIDFlag(fs)
	teamID := fs.String("team-id", "", "Apple Developer team ID of --container for the CloudKit Console session (default: the only team the session reaches)")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc cloudkit auth status [--container ID [--environment ENV] [--team-id TEAM]] [flags]",
		ShortHelp:  "Show which CloudKit credentials resolve and whether Apple accepts them.",
		LongHelp: `Show which CloudKit credentials resolve, where each comes from, and
whether Apple accepts them: the management token (one request to list
teams), the user token, the server-to-server key (from --key-id and
--private-key, or ASC_CLOUDKIT_KEY_ID and ASC_CLOUDKIT_PRIVATE_KEY_PATH;
the private key file must hold a P-256 key), and the CloudKit Console
session (one session check, then one request to list its teams).

With --container, it also checks the user token with one request that lists
the zones of the container's private database, the server-to-server key
with one users/caller request to the public database, and the Console
session with one request for the environment's settings; pass --team-id when
the session reaches several teams. The user token and
key rows show the CloudKit user record each acts as. Tokens and key IDs are
shown redacted. auth status never signs in or writes the web session; run
asc cloudkit console login for that. It exits 3 when Apple rejects a
credential it checked.

Examples:
  asc cloudkit auth status
  asc cloudkit auth status --container iCloud.com.example.app
  asc cloudkit auth status --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			userScope := cloudkitcore.Scope{Container: strings.TrimSpace(*container), Environment: strings.ToLower(strings.TrimSpace(*environment))}
			if userScope.Container != "" {
				if _, err := cloudkitcore.PathSegment("container", userScope.Container); err != nil {
					return d.UsageErr(err)
				}
				if _, err := cloudkitcore.ParseEnvironment(userScope.Environment); err != nil {
					return d.UsageErr(err)
				}
			} else if shared.FlagProvided(fs, "environment") {
				return d.UsageError("--environment needs --container")
			} else if shared.FlagProvided(fs, "team-id") {
				return d.UsageError("--team-id needs --container")
			}
			if err := checkTeamIDFlag(d, *teamID); err != nil {
				return err
			}
			result := authStatusOutput{}
			for _, t := range []cloudkitcore.TokenType{cloudkitcore.ManagementToken, cloudkitcore.UserToken} {
				entry := authStatusCredential{Type: string(t)}
				resolved, err := cloudkitcore.ResolveToken(t)
				switch {
				case errors.Is(err, cloudkitcore.ErrAuth):
				case err != nil:
					entry.Error = err.Error()
				default:
					entry.Configured = true
					entry.Source = resolved.Source
					entry.ConfigPath = resolved.ConfigPath
					entry.Token = redactToken(resolved.Token)
					if resolved.Source == cloudkitcore.SourceEnvironment {
						entry.EnvVar = t.EnvVar()
					}
				}
				if entry.Configured && (t == cloudkitcore.ManagementToken || userScope.Container != "") {
					reqCtx, cancel := d.Timeout(ctx)
					if t == cloudkitcore.ManagementToken {
						_, err = cloudkitcore.NewManagementClient(resolved.Token, d.HTTPTransport(), d.After).ListTeams(reqCtx)
					} else {
						entry.UserRecordName, err = cloudkitcore.NewDatabaseClient(resolved.Token, d.HTTPTransport(), d.After).CheckToken(reqCtx, userScope.Container, userScope.Environment)
					}
					cancel()
					setAccepted(&entry, err)
				}
				result.Credentials = append(result.Credentials, entry)
			}
			result.Credentials = append(result.Credentials,
				serverKeyStatus(ctx, d, *keyID, *privateKey, userScope),
				consoleSessionStatus(ctx, d, *appleID, *teamID, userScope))
			rows := make([][]string, 0, len(result.Credentials))
			for _, entry := range result.Credentials {
				accepted := "-"
				if entry.Accepted != nil {
					accepted = strconv.FormatBool(*entry.Accepted)
				}
				source := entry.Source
				if entry.EnvVar != "" {
					source += " (" + entry.EnvVar + ")"
				} else if entry.ConfigPath != "" {
					source += " (" + entry.ConfigPath + ")"
				}
				user := entry.UserRecordName
				if entry.AppleID != "" {
					user = strings.Join(append([]string{entry.AppleID}, entry.Teams...), " ")
				}
				rows = append(rows, []string{entry.Type, strconv.FormatBool(entry.Configured), source, entry.Token, accepted, user, entry.Error})
			}
			if err := d.PrintOutputRows(result, format, *output.Pretty, []string{"Type", "Configured", "Source", "Token", "Accepted", "User", "Error"}, rows); err != nil {
				return err
			}
			var rejected []string
			for _, entry := range result.Credentials {
				if entry.Accepted != nil && !*entry.Accepted {
					rejected = append(rejected, entry.Type)
				}
			}
			if len(rejected) > 0 {
				return fmt.Errorf("cloudkit auth status: Apple rejected the %s credentials: %w", strings.Join(rejected, ", "), cloudkitcore.ErrAuth)
			}
			return nil
		},
	}
}

func setAccepted(entry *authStatusCredential, err error) {
	switch {
	case err == nil:
		entry.Accepted = new(true)
	case errors.Is(err, cloudkitcore.ErrAuth):
		entry.Accepted = new(false)
		entry.Error = err.Error()
	default:
		entry.Error = err.Error()
	}
}

// serverKeyStatus reports the server-to-server key from the flags or
// environment: whether its private key file holds a P-256 key and, with a
// container, whether Apple accepts it and which user record it acts as.
func serverKeyStatus(ctx context.Context, d *shared.Deps, keyIDFlag, keyPathFlag string, scope cloudkitcore.Scope) authStatusCredential {
	entry := authStatusCredential{Type: "serverKey"}
	keyID, keyPath := strings.TrimSpace(keyIDFlag), strings.TrimSpace(keyPathFlag)
	fromFlags := keyID != "" || keyPath != ""
	var envVars []string
	if keyID == "" {
		if envKeyID := strings.TrimSpace(os.Getenv(keyIDEnvVar)); envKeyID != "" {
			keyID = envKeyID
			envVars = append(envVars, keyIDEnvVar)
		}
	}
	if keyPath == "" {
		if envKeyPath := strings.TrimSpace(os.Getenv(privateKeyPathEnvVar)); envKeyPath != "" {
			keyPath = envKeyPath
			envVars = append(envVars, privateKeyPathEnvVar)
		}
	}
	switch {
	case fromFlags && len(envVars) > 0:
		entry.Source = "flags, " + cloudkitcore.SourceEnvironment
		entry.EnvVar = strings.Join(envVars, ", ")
	case fromFlags:
		entry.Source = "flags"
	case len(envVars) > 0:
		entry.Source = cloudkitcore.SourceEnvironment
		entry.EnvVar = strings.Join(envVars, ", ")
	}
	switch {
	case keyID == "" && keyPath == "":
		return authStatusCredential{Type: entry.Type}
	case keyID == "":
		entry.Error = "the key ID is missing: pass --key-id or set " + keyIDEnvVar
		return entry
	case keyPath == "":
		entry.Error = "the private key path is missing: pass --private-key or set " + privateKeyPathEnvVar
		return entry
	}
	entry.Configured, entry.Token, entry.PrivateKeyPath = true, redactToken(keyID), keyPath
	key, err := cloudkitcore.LoadServerKey(keyPath)
	if err != nil {
		entry.Error = err.Error()
		return entry
	}
	if scope.Container == "" {
		return entry
	}
	reqCtx, cancel := d.Timeout(ctx)
	defer cancel()
	entry.UserRecordName, err = cloudkitcore.NewWebServicesClient(keyID, key, cloudkitcore.WithTransport(d.HTTPTransport())).Caller(reqCtx, scope.Container, scope.Environment)
	setAccepted(&entry, err)
	return entry
}

const consoleRejectedHint = "CloudKit Console rejected the session; run `asc cloudkit console login` or `asc web auth login`"

// consoleSessionStatus reports the account's cached web session as CloudKit
// Console sees it: whether the Console accepts it, the teams it reaches and,
// with a container, whether it reaches the environment's settings. It never
// signs in and never writes the session.
func consoleSessionStatus(ctx context.Context, d *shared.Deps, appleIDFlag, teamID string, scope cloudkitcore.Scope) authStatusCredential {
	entry := authStatusCredential{Type: "consoleSession"}
	appleID, err := webcli.CloudKitConsoleAppleID(appleIDFlag)
	if err != nil {
		entry.Error = err.Error()
		return entry
	}
	session, ok, err := webcore.LoadCachedSession(appleID)
	if err != nil {
		entry.Error = err.Error()
		return entry
	}
	if !ok || session == nil || session.Client == nil {
		return entry
	}
	c := newConsole(d, session)
	entry.Configured, entry.Source, entry.AppleID = true, "web session cache", c.appleID
	reqCtx, cancel := d.Timeout(ctx)
	defer cancel()
	err = webcore.ProbeCloudKitConsoleSession(reqCtx, &http.Client{Jar: session.Client.Jar, Transport: d.HTTPTransport(), Timeout: asc.ResolveTimeout()})
	if errors.Is(err, webcore.ErrCloudKitConsoleSessionRejected) {
		entry.Accepted = new(false)
		entry.Error = consoleRejectedHint
		return entry
	}
	if err != nil {
		setAccepted(&entry, err)
		return entry
	}
	raw, err := c.client.Get(reqCtx, "/users/current/teams", nil)
	if err == nil {
		var teams cloudkitcore.TeamsResponse
		if err = json.Unmarshal(raw, &teams); err == nil {
			for _, team := range teams.Teams {
				entry.Teams = append(entry.Teams, team.TeamID)
			}
		}
	}
	if err == nil && scope.Container != "" {
		flags := consoleTargetFlags{appleID: &c.appleID, teamID: &teamID, container: &scope.Container}
		var target consoleTarget
		if target, err = flags.resolve(reqCtx, d, c); err == nil {
			env, _ := cloudkitcore.ParseEnvironment(scope.Environment)
			_, err = c.client.Get(reqCtx, target.path+"/environments/"+env+"/settings", nil)
		}
	}
	if isConsoleSessionRejected(err) {
		entry.Accepted = new(false)
		entry.Error = consoleRejectedHint
		return entry
	}
	setAccepted(&entry, err)
	return entry
}

// warnKeychainBypassed says that ASC_BYPASS_KEYCHAIN left any keychain copy
// of the token in place, where it still wins once the keychain is read.
func warnKeychainBypassed(d *shared.Deps, t cloudkitcore.TokenType) {
	if authsvc.ShouldBypassKeychain() {
		fmt.Fprintf(d.IO.ErrOut, "Warning: ASC_BYPASS_KEYCHAIN is set, so any CloudKit %s token in the keychain is left in place and is still used when the keychain is read.\n", t)
	}
}

// redactToken keeps the last four characters of a long token so the operator
// can tell tokens apart, and hides short tokens entirely.
func redactToken(token string) string {
	if len(token) < 16 {
		return "****"
	}
	return "****" + token[len(token)-4:]
}

func authLogoutCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth logout", flag.ExitOnError)
	tokenType := bindTokenTypeFlag(fs)
	confirm := fs.Bool("confirm", false, "Confirm removing the saved token")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "logout",
		ShortUsage: "asc cloudkit auth logout --type management|user --confirm [flags]",
		ShortHelp:  "Remove a saved CloudKit token.",
		LongHelp: `Remove a saved CloudKit token from the keychain, the active config file,
and ~/.asc/config.json (or ASC_CONFIG_PATH when it is set).

The token in CLOUDKIT_MANAGEMENT_TOKEN or CLOUDKIT_USER_TOKEN is not touched
and still applies while it is set.

Examples:
  asc cloudkit auth logout --type management --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			t, err := parseTokenTypeFlag(d, *tokenType)
			if err != nil {
				return err
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			removed, err := cloudkitcore.RemoveToken(t)
			if err != nil {
				return fmt.Errorf("cloudkit auth logout: %w", err)
			}
			warnKeychainBypassed(d, t)
			if strings.TrimSpace(os.Getenv(t.EnvVar())) != "" {
				fmt.Fprintf(d.IO.ErrOut, "Warning: %s is set and still supplies a CloudKit %s token.\n", t.EnvVar(), t)
			}
			result := authLogoutOutput{Type: string(t), Removed: removed}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Type", "Removed"},
				[][]string{{result.Type, strconv.FormatBool(result.Removed)}})
		},
	}
}
