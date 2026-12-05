package cloudkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	authsvc "github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

const maxTokenBytes = 64 << 10

func authCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "auth",
		ShortUsage: "asc cloudkit auth <subcommand> [flags]",
		ShortHelp:  "Manage CloudKit management and user tokens.",
		LongHelp: `Manage CloudKit management and user tokens.

Tokens resolve from CLOUDKIT_MANAGEMENT_TOKEN or CLOUDKIT_USER_TOKEN first,
then from the keychain unless ASC_BYPASS_KEYCHAIN is set, then from the
active config file (ASC_CONFIG_PATH, ./.asc/config.json, or
~/.asc/config.json). asc never reads the token store of Apple's cktool.

Examples:
  pbpaste | asc cloudkit auth login --type management --token-stdin
  asc cloudkit auth status
  asc cloudkit auth logout --type management --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			authLoginCommand(d),
			authStatusCommand(d),
			authLogoutCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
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
		return "", d.UsageError(err.Error())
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
unavailable. Use --bypass-keychain (or ASC_BYPASS_KEYCHAIN) to store it in
config.json instead, which also removes a keychain copy that would otherwise
win; add --local to write ./.asc/config.json for the current repo. The token
is never printed.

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
				return d.UsageError(err.Error())
			}
			if d.IO.StdinTerminal() {
				return d.UsageError("--token-stdin needs the token piped to stdin")
			}
			data, err := io.ReadAll(io.LimitReader(d.IO.In, maxTokenBytes+1))
			if err != nil {
				return fmt.Errorf("cloudkit auth login: read token: %w", err)
			}
			if len(data) > maxTokenBytes {
				return d.UsageErrorf("the token on stdin exceeds %d bytes", maxTokenBytes)
			}
			token := strings.TrimSpace(string(data))
			if token == "" {
				return d.UsageError("the token on stdin is empty")
			}
			if strings.ContainsAny(token, "\r\n") {
				return d.UsageError("the token on stdin must be a single line")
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
			if *local {
				d.WarnLocalConfigShadowed(stored.ConfigPath)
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
	// Accepted is whether Apple accepted the token; it is absent for a user
	// token without --container and when the check could not finish.
	Accepted *bool  `json:"accepted,omitempty"`
	Error    string `json:"error,omitempty"`
}

func authStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth status", flag.ExitOnError)
	container := fs.String("container", "", "Also check the user token against this iCloud container")
	environment := fs.String("environment", "development", "Environment of --container: development or production")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc cloudkit auth status [--container ID [--environment ENV]] [flags]",
		ShortHelp:  "Show which CloudKit tokens resolve and whether Apple accepts them.",
		LongHelp: `Show which CloudKit tokens resolve, where each comes from, and whether
Apple accepts the management token (one request to list teams). With
--container, it also checks the user token with one request that lists the
zones of the container's private database. Tokens are shown redacted.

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
				return d.UsageError(err.Error())
			}
			userScope := cloudkitcore.Scope{Container: strings.TrimSpace(*container), Environment: strings.ToLower(strings.TrimSpace(*environment))}
			if userScope.Container != "" {
				if _, err := cloudkitcore.PathSegment("container", userScope.Container); err != nil {
					return d.UsageError(err.Error())
				}
				if _, err := cloudkitcore.ParseEnvironment(userScope.Environment); err != nil {
					return d.UsageError(err.Error())
				}
			} else if wasFlagSet(fs, "environment") {
				return d.UsageError("--environment needs --container")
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
						err = cloudkitcore.NewDatabaseClient(resolved.Token, d.HTTPTransport(), d.After).CheckToken(reqCtx, userScope.Container, userScope.Environment)
					}
					cancel()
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
				result.Credentials = append(result.Credentials, entry)
			}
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
				rows = append(rows, []string{entry.Type, strconv.FormatBool(entry.Configured), source, entry.Token, accepted, entry.Error})
			}
			return d.PrintOutputRows(result, format, *output.Pretty, []string{"Type", "Configured", "Source", "Token", "Accepted", "Error"}, rows)
		},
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
				return d.UsageError(err.Error())
			}
			removed, err := cloudkitcore.RemoveToken(t)
			if err != nil {
				return fmt.Errorf("cloudkit auth logout: %w", err)
			}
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
