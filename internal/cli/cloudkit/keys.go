package cloudkit

import (
	"bytes"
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
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const maxPublicKeyBytes = 64 << 10

func keysCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit keys", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "keys",
		ShortUsage: "asc cloudkit keys <subcommand> [flags]",
		ShortHelp:  "Manage CloudKit server-to-server keys.",
		LongHelp: `List, create and revoke the server-to-server keys of a container
environment, as CloudKit Console's Tokens & Keys page does. A key signs
CloudKit Web Services requests to the public database with --key-id and
--private-key.

` + consoleSessionHelp + `

Examples:
  asc cloudkit keys list --container iCloud.com.example.app --environment development
  asc cloudkit keys create --container iCloud.com.example.app --environment development --name CI --out ci-key.pem
  asc cloudkit keys revoke --container iCloud.com.example.app --environment development --key-id KEY_ID --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			keysListCommand(d),
			keysCreateCommand(d),
			keysRevokeCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

var keyHeaders = []string{"Key ID", "Name", "Active"}

func keyRow(k cloudkitcore.ServerKey) []string {
	return []string{k.SecretID, k.Name, strconv.FormatBool(k.Active)}
}

// keysSession opens the Console session and runs fn with the secrets path
// of the target environment.
func keysSession(ctx context.Context, d *shared.Deps, flags consoleTargetFlags, env string, fn func(context.Context, *console, string) error) error {
	c, err := openConsole(d, *flags.appleID)
	if err != nil {
		return err
	}
	var target consoleTarget
	err = c.run(ctx, func(ctx context.Context) error {
		var err error
		if target, err = flags.resolve(ctx, d, c); err != nil {
			return err
		}
		return fn(ctx, c, target.path+"/environments/"+env+"/secrets")
	})
	if err != nil {
		return explainConsoleError(err, c.appleID, target.teamID, target.containerID)
	}
	return nil
}

func listKeys(ctx context.Context, c *console, path string) (json.RawMessage, []cloudkitcore.ServerKey, error) {
	raw, err := c.client.Get(ctx, path, nil)
	if err != nil {
		return nil, nil, err
	}
	var body cloudkitcore.ServerKeys
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, nil, fmt.Errorf("decode CloudKit keys: %w", err)
	}
	return raw, body.Keys(), nil
}

func keysListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit keys list", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc cloudkit keys list --container ID --environment ENV [flags]",
		ShortHelp:  "List an environment's server-to-server keys.",
		LongHelp: `List the server-to-server keys of a container environment.

JSON output is Apple's response body unchanged. The table shows only
server-to-server keys.

` + consoleSessionHelp + `

Examples:
  asc cloudkit keys list --container iCloud.com.example.app --environment development`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			var raw json.RawMessage
			var keys []cloudkitcore.ServerKey
			err = keysSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
				raw, keys, err = listKeys(ctx, c, path)
				return err
			})
			if err != nil {
				return err
			}
			rows := make([][]string, 0, len(keys))
			for _, k := range keys {
				rows = append(rows, keyRow(k))
			}
			return printRaw(d, raw, format, *output.Pretty, keyHeaders, rows)
		},
	}
}

// keyCreateResult is the receipt of asc cloudkit keys create.
type keyCreateResult struct {
	Container      string `json:"container"`
	Environment    string `json:"environment"`
	KeyID          string `json:"keyId"`
	Name           string `json:"name"`
	PrivateKeyPath string `json:"privateKeyPath,omitempty"`
}

func keysCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit keys create", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	name := fs.String("name", "", "Key name shown in CloudKit Console (required)")
	publicKey := fs.String("public-key", "", "PEM file with the P-256 public key, or a private key to take it from")
	out := fs.String("out", "", "Generate a P-256 key pair and write the private key PEM here (mode 0600)")
	overwrite := fs.Bool("overwrite", false, "Replace the file at --out")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc cloudkit keys create --container ID --environment ENV --name NAME (--public-key FILE | --out FILE) [flags]",
		ShortHelp:  "Create a server-to-server key.",
		LongHelp: `Create a server-to-server key for a container environment.

Pass --public-key with a P-256 public key PEM (openssl ec -in key.pem
-pubout), or --out to have asc generate the key pair: the private key is
written to --out with mode 0600 once Apple has created the key. --out does not replace an existing file without
--overwrite. The receipt's keyId is the --key-id for records and
subscriptions commands.

` + consoleSessionHelp + `

Examples:
  asc cloudkit keys create --container iCloud.com.example.app --environment development --name CI --out ci-key.pem
  asc cloudkit keys create --container iCloud.com.example.app --environment production --name CI --public-key ci-public.pem`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			keyName := strings.TrimSpace(*name)
			if keyName == "" {
				return d.RequiredFlag("--name")
			}
			publicPath, outPath := strings.TrimSpace(*publicKey), strings.TrimSpace(*out)
			switch {
			case publicPath != "" && outPath != "":
				return d.UsageError("--public-key and --out cannot be used together")
			case publicPath == "" && outPath == "":
				return d.UsageError("--public-key or --out is required")
			case *overwrite && outPath == "":
				return d.UsageError("--overwrite needs --out")
			}
			if err := readonly.Check(ctx, http.MethodPost, "CloudKit keys create"); err != nil {
				return err
			}
			var value string
			var privatePEM []byte
			var reserved *os.File
			if publicPath != "" {
				data, err := readKeyFile(publicPath)
				if err != nil {
					return d.InvalidInputErrorf("--public-key: %v", err)
				}
				if value, err = cloudkitcore.ServerKeyPublicValue(data); err != nil {
					return d.InvalidInputErrorf("--public-key: %v", err)
				}
			} else {
				if privatePEM, value, err = cloudkitcore.GenerateServerKey(); err != nil {
					return err
				}
				if !*overwrite {
					if reserved, err = shared.OpenNewFileNoFollow(outPath, 0o600); err != nil {
						if errors.Is(err, os.ErrExist) {
							return d.UsageErrorf("%s already exists; pass --overwrite to replace it", outPath)
						}
						return fmt.Errorf("write private key: %w", err)
					}
					defer reserved.Close()
				}
			}
			var created cloudkitcore.ServerKey
			err = keysSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
				var err error
				created, err = c.client.CreateServerKey(ctx, path, keyName, value)
				return err
			})
			if err != nil {
				if reserved != nil {
					_ = os.Remove(outPath)
				}
				return err
			}
			if outPath != "" {
				if err := writePrivateKey(reserved, outPath, privatePEM); err != nil {
					return fmt.Errorf("created key %s, but %w; revoke it with `asc cloudkit keys revoke`", created.SecretID, err)
				}
			}
			result := keyCreateResult{
				Container:      strings.TrimSpace(*target.container),
				Environment:    strings.ToLower(env),
				KeyID:          created.SecretID,
				Name:           created.Name,
				PrivateKeyPath: outPath,
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "Key ID", "Name", "Private Key"},
				[][]string{{result.Container, result.Environment, result.KeyID, result.Name, result.PrivateKeyPath}})
		},
	}
}

func readKeyFile(path string) ([]byte, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxPublicKeyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPublicKeyBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxPublicKeyBytes)
	}
	return data, nil
}

// writePrivateKey writes pemData with mode 0600 to file, the new file
// reserved at path, or replaces path when file is nil. It never follows a
// symlink.
func writePrivateKey(file *os.File, path string, pemData []byte) error {
	if file == nil {
		if _, err := shared.WriteFileNoSymlinkOverwrite(path, bytes.NewReader(pemData), 0o600, ".asc-cloudkit-key-*", ".asc-cloudkit-key-backup-*"); err != nil {
			return fmt.Errorf("write private key: %w", err)
		}
		return nil
	}
	if _, err := file.Write(pemData); err != nil {
		return fmt.Errorf("write private key: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("write private key: %w", err)
	}
	return nil
}

// keyRevokeResult is the receipt of asc cloudkit keys revoke.
type keyRevokeResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	KeyID       string `json:"keyId"`
	Name        string `json:"name"`
	DryRun      bool   `json:"dryRun"`
	Revoked     bool   `json:"revoked"`
}

func keysRevokeCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit keys revoke", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	keyID := fs.String("key-id", "", "ID of the server-to-server key to revoke (required)")
	confirm := fs.Bool("confirm", false, "Confirm revoking the key")
	dryRun := fs.Bool("dry-run", false, "Check that the key exists and print it without revoking it")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "revoke",
		ShortUsage: "asc cloudkit keys revoke --container ID --environment ENV --key-id ID (--confirm | --dry-run) [flags]",
		ShortHelp:  "Revoke a server-to-server key.",
		LongHelp: `Revoke a server-to-server key: Apple stops accepting requests signed
with it within minutes. Needs --confirm, or --dry-run to check the key without revoking it.

` + consoleSessionHelp + `

Examples:
  asc cloudkit keys revoke --container iCloud.com.example.app --environment development --key-id KEY_ID --dry-run
  asc cloudkit keys revoke --container iCloud.com.example.app --environment development --key-id KEY_ID --confirm`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			id := strings.TrimSpace(*keyID)
			if id == "" {
				return d.RequiredFlag("--key-id")
			}
			if _, err := cloudkitcore.PathSegment("key-id", id); err != nil {
				return d.UsageError(err.Error())
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}
			if !*dryRun {
				if err := readonly.Check(ctx, http.MethodDelete, "CloudKit keys revoke"); err != nil {
					return err
				}
			}
			result := keyRevokeResult{Container: strings.TrimSpace(*target.container), Environment: strings.ToLower(env), KeyID: id, DryRun: *dryRun}
			err = keysSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
				_, keys, err := listKeys(ctx, c, path)
				if err != nil {
					return err
				}
				found := false
				for _, k := range keys {
					if k.SecretID == id {
						found, result.Name = true, k.Name
					}
				}
				if !found {
					return fmt.Errorf("no server-to-server key %s in %s; list keys with `asc cloudkit keys list`: %w", id, strings.ToLower(env), asc.ErrNotFound)
				}
				if *dryRun {
					return nil
				}
				if err := c.client.RevokeServerKey(ctx, path, id); err != nil {
					return err
				}
				result.Revoked = true
				return nil
			})
			if err != nil {
				return err
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "Key ID", "Name", "Dry Run", "Revoked"},
				[][]string{{result.Container, result.Environment, result.KeyID, result.Name, strconv.FormatBool(result.DryRun), strconv.FormatBool(result.Revoked)}})
		},
	}
}
