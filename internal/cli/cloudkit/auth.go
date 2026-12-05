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

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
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
then from the keychain, then from the config file when the keychain is
bypassed (ASC_BYPASS_KEYCHAIN) or unavailable. asc never reads the token
store of Apple's cktool.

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
	return &ffcli.Command{
		Name:       "login",
		ShortUsage: "asc cloudkit auth login --type management|user --token-stdin",
		ShortHelp:  "Save a CloudKit token read from stdin.",
		LongHelp: `Save a CloudKit management or user token read from stdin.

The token goes to the keychain, or to the config file when the keychain is
bypassed (ASC_BYPASS_KEYCHAIN) or unavailable. It is never printed.

Examples:
  pbpaste | asc cloudkit auth login --type management --token-stdin
  asc cloudkit auth login --type user --token-stdin < user-token.txt`,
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
			if !*tokenStdin {
				return d.RequiredFlag("--token-stdin")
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
			stored, err := cloudkitcore.StoreToken(t, token)
			if err != nil {
				return fmt.Errorf("cloudkit auth login: %w", err)
			}
			where := stored.Source
			if stored.ConfigPath != "" {
				where += " " + stored.ConfigPath
			}
			fmt.Fprintf(d.IO.Out, "Saved CloudKit %s token to %s\n", t, where)
			return nil
		},
	}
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
	// Accepted is whether Apple accepted the management token; it is absent
	// for user tokens and when the check could not finish.
	Accepted *bool  `json:"accepted,omitempty"`
	Error    string `json:"error,omitempty"`
}

func authStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth status", flag.ExitOnError)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc cloudkit auth status [flags]",
		ShortHelp:  "Show which CloudKit tokens resolve and whether Apple accepts them.",
		LongHelp: `Show which CloudKit tokens resolve, where each comes from, and whether
Apple accepts the management token (one request to list teams). Tokens are
shown redacted.

Examples:
  asc cloudkit auth status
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
				if entry.Configured && t == cloudkitcore.ManagementToken {
					client := cloudkitcore.NewManagementClient(resolved.Token, d.HTTPTransport(), d.After)
					reqCtx, cancel := d.Timeout(ctx)
					_, err := client.ListTeams(reqCtx)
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
	return &ffcli.Command{
		Name:       "logout",
		ShortUsage: "asc cloudkit auth logout --type management|user --confirm",
		ShortHelp:  "Remove a saved CloudKit token.",
		LongHelp: `Remove a saved CloudKit token from the keychain and the config file.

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
			removed, err := cloudkitcore.RemoveToken(t)
			if err != nil {
				return fmt.Errorf("cloudkit auth logout: %w", err)
			}
			if removed {
				fmt.Fprintf(d.IO.Out, "Removed the saved CloudKit %s token\n", t)
			} else {
				fmt.Fprintf(d.IO.Out, "No saved CloudKit %s token to remove\n", t)
			}
			if strings.TrimSpace(os.Getenv(t.EnvVar())) != "" {
				fmt.Fprintf(d.IO.ErrOut, "Warning: %s is set and still supplies a CloudKit %s token.\n", t.EnvVar(), t)
			}
			return nil
		},
	}
}
