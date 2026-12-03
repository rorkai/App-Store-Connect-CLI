package cloudkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	authsvc "github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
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
		LongHelp: `Manage CloudKit credentials for schema and record operations.

CloudKit uses three separate credential types:
  management  Long-lived token from CloudKit Console for schema commands
  user        Short-lived user token for private/shared database queries
  server-key  Server-to-Server ECDSA P-256 key for headless public DB access

Examples:
  asc cloudkit auth login --type management --token MANAGEMENT_TOKEN
  asc cloudkit auth login --type server-key --name prod --key-id KEY_ID --private-key ./eckey.pem
  asc cloudkit auth status
  asc cloudkit auth switch --name prod
  asc cloudkit auth logout --type management --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			authLoginCommand(d),
			authStatusCommand(d),
			authSwitchCommand(d),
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
	KeyID  string `json:"keyId,omitempty"`
	Stored string `json:"stored"`
}

func authLoginCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth login", flag.ExitOnError)
	credType := fs.String("type", "", "Credential type: management, user, or server-key")
	name := fs.String("name", "", "Credential profile name")
	token := fs.String("token", "", "CloudKit management or user token")
	tokenStdin := fs.Bool("token-stdin", false, "Read token from stdin")
	keyID := fs.String("key-id", "", "Server-to-Server key ID")
	privateKey := fs.String("private-key", "", "Path to Server-to-Server ECDSA P-256 private key PEM file")
	skipValidation := fs.Bool("skip-validation", false, "Skip local ECDSA private key validation")
	bypassKeychain := fs.Bool("bypass-keychain", false, "Store credentials in config.json instead of keychain")
	local := fs.Bool("local", false, "When bypassing keychain, write to ./.asc/config.json")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "login",
		ShortUsage: "asc cloudkit auth login --type <management|user|server-key> [flags]",
		ShortHelp:  "Store CloudKit credentials.",
		LongHelp: `Store CloudKit management tokens, user tokens, or Server-to-Server ECDSA keys.

Examples:
  asc cloudkit auth login --type management --token MANAGEMENT_TOKEN
  asc cloudkit auth login --type user --token-stdin
  asc cloudkit auth login --type server-key --name prod --key-id KEY_ID --private-key ./eckey.pem`,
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
			if cleanType == "" {
				return d.RequiredFlag("--type")
			}
			if !cloudkitcore.IsValidCredentialType(cleanType) {
				return d.UsageErrorf("--type must be one of: management, user, server-key")
			}
			if *local && !*bypassKeychain && !cloudkitcore.ShouldBypassKeychain() {
				return d.UsageError("--local requires --bypass-keychain, ASC_BYPASS_KEYCHAIN, or ASC_CLOUDKIT_BYPASS_KEYCHAIN")
			}

			cleanName := strings.TrimSpace(*name)
			if cleanName == "" {
				if cleanType == cloudkitcore.CredentialTypeServerKey {
					cleanName = "default"
				} else {
					cleanName = cleanType
				}
			}

			storageTarget := "keychain"
			if *bypassKeychain || cloudkitcore.ShouldBypassKeychain() {
				if *local {
					storageTarget = "local config"
				} else {
					storageTarget = "config"
				}
			}

			if cleanType == cloudkitcore.CredentialTypeServerKey {
				if flagWasSet(fs, "token") || *tokenStdin {
					return d.UsageError("--token and --token-stdin are only valid for --type management or user")
				}
				cleanKeyID := strings.TrimSpace(*keyID)
				cleanPrivateKey := strings.TrimSpace(*privateKey)
				if cleanKeyID == "" {
					return d.RequiredFlag("--key-id")
				}
				if cleanPrivateKey == "" {
					return d.RequiredFlag("--private-key")
				}
				creds := cloudkitcore.ServerKeyCredentials{
					KeyID:          cleanKeyID,
					PrivateKeyPath: cleanPrivateKey,
					Profile:        cleanName,
				}
				if !*skipValidation {
					pemData, err := authsvc.ReadValidatedKeyFile(cleanPrivateKey)
					if err != nil {
						return d.InvalidInputErrorf("cloudkit auth login: invalid private key: %v", err)
					}
					if _, err := authsvc.LoadPrivateKeyFromPEM(pemData); err != nil {
						return d.InvalidInputErrorf("cloudkit auth login: invalid private key: %v", err)
					}
					creds.PrivateKeyPEM = string(pemData)
				}
				if err := cloudkitcore.StoreServerKey(cleanName, creds, *bypassKeychain, *local); err != nil {
					return fmt.Errorf("cloudkit auth login: store credentials: %w", err)
				}
				result := authLoginResult{
					Name:   cleanName,
					Type:   cleanType,
					KeyID:  cleanKeyID,
					Stored: storageTarget,
				}
				return d.PrintOutputRows(result, format, *output.Pretty,
					[]string{"Name", "Type", "Key ID", "Stored"},
					[][]string{{result.Name, result.Type, result.KeyID, result.Stored}},
				)
			}

			if flagWasSet(fs, "key-id") || flagWasSet(fs, "private-key") || *skipValidation {
				return d.UsageError("--key-id, --private-key, and --skip-validation are only valid for --type server-key")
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

			if err := cloudkitcore.StoreToken(cleanType, cleanName, tokenValue, *bypassKeychain, *local); err != nil {
				return fmt.Errorf("cloudkit auth login: store credentials: %w", err)
			}
			result := authLoginResult{
				Name:   cleanName,
				Type:   cleanType,
				Stored: storageTarget,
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
			envEntries := cloudkitcore.ActiveEnvStatusEntries()
			credentials = append(credentials, envEntries...)
			if credentials == nil {
				credentials = []cloudkitcore.StoredCredential{}
			}
			rows := make([][]string, 0, len(credentials))
			for _, c := range credentials {
				rows = append(rows, []string{c.Name, c.Type, c.KeyID, boolString(c.IsDefault), c.Source})
			}
			return d.PrintOutputRows(
				authStatusOutput{Credentials: credentials},
				format,
				*output.Pretty,
				[]string{"Name", "Type", "Key ID", "Default", "Source"},
				rows,
			)
		},
	}
}

func authSwitchCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth switch", flag.ExitOnError)
	name := fs.String("name", "", "CloudKit server-key profile name")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "switch",
		ShortUsage: "asc cloudkit auth switch --name NAME [flags]",
		ShortHelp:  "Set the default CloudKit server-key profile.",
		LongHelp: `Set the default CloudKit Server-to-Server credential profile.

Examples:
  asc cloudkit auth switch --name prod`,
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
			cleanName := strings.TrimSpace(*name)
			if cleanName == "" {
				return d.RequiredFlag("--name")
			}
			if err := cloudkitcore.SetDefaultServerKey(cleanName); err != nil {
				return fmt.Errorf("cloudkit auth switch: %w", err)
			}
			result := struct {
				DefaultServerKey string `json:"defaultServerKey"`
			}{DefaultServerKey: cleanName}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Default Server Key"},
				[][]string{{cleanName}},
			)
		},
	}
}

func authLogoutCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit auth logout", flag.ExitOnError)
	credType := fs.String("type", "", "Credential type to remove: management, user, or server-key")
	name := fs.String("name", "", "Credential profile name to remove")
	all := fs.Bool("all", false, "Remove all stored CloudKit credentials")
	confirm := fs.Bool("confirm", false, "Confirm removal of stored credentials")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "logout",
		ShortUsage: "asc cloudkit auth logout (--name NAME | --type TYPE | --all) --confirm",
		ShortHelp:  "Remove stored CloudKit credentials.",
		LongHelp: `Remove stored CloudKit credentials from keychain and config.

Examples:
  asc cloudkit auth logout --type management --confirm
  asc cloudkit auth logout --type server-key --name prod --confirm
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
					return d.UsageError("exactly one of --name, --type, or --all is required")
				}
				if cleanType != "" && !cloudkitcore.IsValidCredentialType(cleanType) {
					return d.UsageErrorf("--type must be one of: management, user, server-key")
				}
				if cleanName == "" {
					if cleanType == cloudkitcore.CredentialTypeServerKey {
						return d.UsageError("--name is required when --type is server-key")
					}
					cleanName = cleanType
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
