package cloudkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func authCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "auth",
		ShortUsage: "asc cloudkit auth <subcommand> [flags]",
		ShortHelp:  "Manage CloudKit credentials.",
		LongHelp: `Manage CloudKit management tokens used by schema operations.

Examples:
  printf '%s' "$CLOUDKIT_MANAGEMENT_TOKEN" | asc cloudkit auth login --token-stdin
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

type authLoginResult struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Stored string `json:"stored"`
}

func authLoginCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth login", flag.ExitOnError)
	credType := fs.String("type", cloudkitcore.CredentialTypeManagement, "Credential type: management")
	name := fs.String("name", "", "Credential profile name (default: management)")
	token := fs.String("token", "", "CloudKit management token (prefer --token-stdin to avoid shell history exposure)")
	tokenStdin := fs.Bool("token-stdin", false, "Read management token from stdin")
	bypassKeychain := fs.Bool("bypass-keychain", false, "Store token in config.json instead of keychain")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "login",
		ShortUsage: "asc cloudkit auth login [--type management] [--name NAME] (--token-stdin | --token TOKEN) [flags]",
		ShortHelp:  "Store a CloudKit management token.",
		LongHelp: `Store a CloudKit management token in the system keychain, or in config.json
when --bypass-keychain is set or no system keychain is available.

Examples:
  printf '%s' "$CLOUDKIT_MANAGEMENT_TOKEN" | asc cloudkit auth login --token-stdin
  printf '%s' "$CLOUDKIT_MANAGEMENT_TOKEN" | asc cloudkit auth login --type management --name team-a --token-stdin`,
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
			cleanType := cloudkitcore.NormalizeCredentialType(*credType)
			if !cloudkitcore.IsValidCredentialType(cleanType) {
				return d.UsageError("--type must be management")
			}

			hasToken := strings.TrimSpace(*token) != ""
			if hasToken && *tokenStdin {
				return d.UsageError("--token and --token-stdin are mutually exclusive")
			}
			if !hasToken && !*tokenStdin {
				return d.UsageError("exactly one of --token or --token-stdin is required")
			}

			tokenValue := strings.TrimSpace(*token)
			if *tokenStdin {
				data, err := io.ReadAll(io.LimitReader(d.IO.In, 64*1024))
				if err != nil {
					return fmt.Errorf("cloudkit auth login: read token from stdin: %w", err)
				}
				tokenValue = strings.TrimSpace(string(data))
				if tokenValue == "" {
					return d.UsageError("token read from stdin is empty")
				}
			}

			cleanName := strings.TrimSpace(*name)
			if cleanName == "" {
				cleanName = cleanType
			}

			storeRes, err := cloudkitcore.StoreManagementToken(cleanName, tokenValue, *bypassKeychain)
			if err != nil {
				return fmt.Errorf("cloudkit auth login: store credentials: %w", err)
			}
			if storeRes.KeychainFallback {
				fmt.Fprintf(
					d.IO.ErrOut,
					"Warning: system keychain is unavailable; stored CloudKit management token in plaintext at %s. Prefer ASC_CLOUDKIT_MANAGEMENT_TOKEN in headless environments.\n",
					shared.SanitizeTerminal(storeRes.Path),
				)
			}

			result := authLoginResult{
				Name:   cleanName,
				Type:   cleanType,
				Stored: storeRes.Target,
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Name", "Type", "Stored"},
				[][]string{{result.Name, result.Type, result.Stored}},
			)
		},
	}
}

type authStatusOutput struct {
	Credentials []cloudkitcore.StoredCredential `json:"credentials"`
}

func authStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth status", flag.ExitOnError)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc cloudkit auth status [flags]",
		ShortHelp:  "Show configured CloudKit credentials.",
		LongHelp: `Show stored and environment-provided CloudKit credentials without exposing secrets.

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
			credentials, err := cloudkitcore.ListCredentials()
			if err != nil && !errors.Is(err, config.ErrNotFound) {
				return fmt.Errorf("cloudkit auth status: %w", err)
			}
			credentials = append(credentials, cloudkitcore.ActiveEnvStatusEntries()...)
			if credentials == nil {
				credentials = []cloudkitcore.StoredCredential{}
			}
			rows := make([][]string, 0, len(credentials))
			for _, c := range credentials {
				rows = append(rows, []string{c.Name, c.Type, c.Source})
			}
			return d.PrintOutputRows(
				authStatusOutput{Credentials: credentials},
				format,
				*output.Pretty,
				[]string{"Name", "Type", "Source"},
				rows,
			)
		},
	}
}

func authLogoutCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth logout", flag.ExitOnError)
	credType := fs.String("type", "", "Credential type to remove: management")
	name := fs.String("name", "", "Credential profile name to remove")
	all := fs.Bool("all", false, "Remove all stored CloudKit credentials")
	confirm := fs.Bool("confirm", false, "Confirm removal of stored credentials")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "logout",
		ShortUsage: "asc cloudkit auth logout (--name NAME | --type management | --all) --confirm",
		ShortHelp:  "Remove stored CloudKit credentials.",
		LongHelp: `Remove stored CloudKit credentials from keychain and config.

Passing --type management without --name removes every stored management profile.

Examples:
  asc cloudkit auth logout --type management --confirm
  asc cloudkit auth logout --name team-a --confirm
  asc cloudkit auth logout --all --confirm`,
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
			cleanType := cloudkitcore.NormalizeCredentialType(*credType)
			cleanName := strings.TrimSpace(*name)
			if *all {
				if cleanType != "" || cleanName != "" {
					return d.UsageError("--all cannot be combined with --name or --type")
				}
			} else {
				if cleanType == "" && cleanName == "" {
					return d.UsageError("at least one of --name, --type, or --all is required")
				}
				if cleanType != "" && !cloudkitcore.IsValidCredentialType(cleanType) {
					return d.UsageError("--type must be management")
				}
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			if *all {
				if err := cloudkitcore.RemoveAllCredentials(); err != nil {
					return fmt.Errorf("cloudkit auth logout: %w", err)
				}
				result := struct {
					RemovedAll bool `json:"removedAll"`
				}{RemovedAll: true}
				return d.PrintOutputRows(result, format, *output.Pretty,
					[]string{"Removed All"},
					[][]string{{"true"}},
				)
			}

			if cleanName == "" {
				removedCount, err := cloudkitcore.RemoveCredentialsByType(cleanType)
				if err != nil {
					return fmt.Errorf("cloudkit auth logout: %w", err)
				}
				result := struct {
					Type         string `json:"type"`
					RemovedCount int    `json:"removedCount"`
					Removed      bool   `json:"removed"`
				}{Type: cleanType, RemovedCount: removedCount, Removed: true}
				return d.PrintOutputRows(result, format, *output.Pretty,
					[]string{"Type", "Removed Count", "Removed"},
					[][]string{{cleanType, fmt.Sprintf("%d", removedCount), "true"}},
				)
			}

			if err := cloudkitcore.RemoveCredential(cleanType, cleanName); err != nil {
				return fmt.Errorf("cloudkit auth logout: %w", err)
			}
			result := struct {
				Name    string `json:"name"`
				Type    string `json:"type,omitempty"`
				Removed bool   `json:"removed"`
			}{Name: cleanName, Type: cleanType, Removed: true}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Name", "Type", "Removed"},
				[][]string{{cleanName, cleanType, "true"}},
			)
		},
	}
}
