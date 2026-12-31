package cloudkit

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

const maxPublicKeyBytes = 64 << 10

func keysCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "cloudkit keys",
		Name:        "keys",
		ShortUsage:  "asc cloudkit keys <subcommand> [flags]",
		ShortHelp:   "Manage CloudKit server-to-server keys.",
		LongHelp: `List, create and revoke the server-to-server keys of a container
environment, as CloudKit Console's Tokens & Keys page does. A key signs
CloudKit Web Services requests to the public database with --key-id and
--private-key.

` + consoleSessionHelp + `

Examples:
  asc cloudkit keys list --container iCloud.com.example.app --environment development
  asc cloudkit keys create --container iCloud.com.example.app --environment development --name CI --out ci-key.pem
  asc cloudkit keys revoke --container iCloud.com.example.app --environment development --key-id KEY_ID --confirm`,
	},
		keysListCommand(d),
		keysCreateCommand(d),
		keysRevokeCommand(d),
	)
}

var keyHeaders = []string{"Key ID", "Name", "Active"}

func keyRow(k cloudkitcore.Secret) []string {
	return []string{k.SecretID, asc.SanitizeTerminalText(k.Name), strconv.FormatBool(k.Active)}
}

type keysListResult struct {
	Keys []cloudkitcore.Secret `json:"keys"`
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

API tokens in the same list are left out; asc cloudkit tokens lists them.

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
				return d.UsageErr(err)
			}
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			var result keysListResult
			err = secretsSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
				secrets, err := listSecrets(ctx, c, path)
				result.Keys = secrets.OfType(cloudkitcore.ServerKeyType)
				return err
			})
			if err != nil {
				return err
			}
			rows := make([][]string, 0, len(result.Keys))
			for _, k := range result.Keys {
				rows = append(rows, keyRow(k))
			}
			return d.PrintOutputRows(result, format, *output.Pretty, keyHeaders, rows)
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

// keyCreatePlan is what asc cloudkit keys create prints instead of creating.
type keyCreatePlan struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	Name        string `json:"name"`
	KeySource   string `json:"keySource"`
	DryRun      bool   `json:"dryRun"`
}

func keysCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit keys create", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	name := fs.String("name", "", "Key name shown in CloudKit Console (required)")
	publicKey := fs.String("public-key", "", "P-256 public key PEM file")
	out := fs.String("out", "", "Generate a P-256 key pair and write the private key PEM here (mode 0600)")
	overwrite := fs.Bool("overwrite", false, "Replace the file at --out")
	dryRun := fs.Bool("dry-run", false, "Print the key to create without creating it")
	confirm := fs.Bool("confirm", false, "Confirm creating a key in production")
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
subscriptions commands. Creating in production needs --confirm; without
it, or with --dry-run, asc prints the key it would create and writes
nothing.

` + consoleSessionHelp + `

Examples:
  asc cloudkit keys create --container iCloud.com.example.app --environment development --name CI --out ci-key.pem
  asc cloudkit keys create --container iCloud.com.example.app --environment production --name CI --public-key ci-public.pem --confirm`,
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
				return d.InvalidUsageError("--public-key and --out cannot be used together")
			case publicPath == "" && outPath == "":
				return d.MissingUsageError("--public-key or --out is required")
			case *overwrite && outPath == "":
				return d.UsageError("--overwrite needs --out")
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, env == "PRODUCTION", "keys create")
			if err != nil {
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
			} else if !plan {
				if privatePEM, value, err = cloudkitcore.GenerateServerKey(); err != nil {
					return err
				}
				info, err := os.Lstat(outPath)
				switch {
				case err != nil && !errors.Is(err, os.ErrNotExist):
					return fmt.Errorf("write private key: %w", err)
				case err == nil && info.IsDir():
					return d.InvalidUsageErrorf("--out %s is a directory; name the key file to write", outPath)
				}
				if !*overwrite {
					if reserved, err = shared.OpenNewFileNoFollow(outPath, 0o600); err != nil {
						if errors.Is(err, os.ErrExist) {
							return d.InvalidUsageErrorf("%s already exists; pass --overwrite to replace it", outPath)
						}
						return fmt.Errorf("write private key: %w", err)
					}
					defer reserved.Close()
				} else if err == nil && info.Mode()&os.ModeSymlink != 0 {
					return d.InvalidUsageErrorf("refusing to overwrite symlink %q", outPath)
				} else if err := checkWritableDir(filepath.Dir(outPath)); err != nil {
					return fmt.Errorf("write private key: %w", err)
				}
			}
			if plan {
				source := "public key " + publicPath
				if outPath != "" {
					source = "generated; private key to " + outPath
				}
				result := keyCreatePlan{Container: strings.TrimSpace(*target.container), Environment: strings.ToLower(env), Name: keyName, KeySource: source, DryRun: true}
				if err := d.PrintOutputRows(result, format, *output.Pretty,
					[]string{"Container", "Environment", "Name", "Key", "Dry Run"},
					[][]string{{result.Container, result.Environment, result.Name, result.KeySource, "true"}}); err != nil {
					return err
				}
				return confirmRequired(d, plan, *dryRun, "create a key in production")
			}
			var created cloudkitcore.Secret
			var unknown error
			err = secretsSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
				var err error
				created, err = c.client.CreateServerKey(ctx, path, keyName, value)
				return unconfirmedWrite(err, &unknown)
			})
			if err == nil && unknown != nil {
				if outPath == "" {
					return fmt.Errorf("CloudKit did not confirm the key was created; check with `asc cloudkit keys list` before creating again (%s)", unknown.Error())
				}
				if err := writePrivateKey(reserved, outPath, privatePEM); err != nil {
					return fmt.Errorf("CloudKit did not confirm the key was created, and %w; check with `asc cloudkit keys list` (%s)", err, unknown.Error())
				}
				return fmt.Errorf("CloudKit did not confirm the key was created; check with `asc cloudkit keys list`; the private key is saved at %s; revoke the key if you don't keep it (%s)", outPath, unknown.Error())
			}
			if err != nil {
				if reserved != nil {
					_ = reserved.Close()
					if isEmptyFile(outPath) {
						_ = os.Remove(outPath)
					}
				}
				return err
			}
			if outPath != "" {
				if err := writePrivateKey(reserved, outPath, privatePEM); err != nil {
					return fmt.Errorf("created key %s, but %w; without its private key, revoke it with `asc cloudkit keys revoke`", created.SecretID, err)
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
// symlink. If the reserved file is gone from path, the key goes to a new file
// at path or, when another file took the name, to a file next to it.
func writePrivateKey(file *os.File, path string, pemData []byte) error {
	if file == nil {
		if _, err := shared.WriteFileNoSymlinkOverwrite(path, bytes.NewReader(pemData), 0o600, ".asc-cloudkit-key-*", ".asc-cloudkit-key-backup-*"); err != nil {
			return fmt.Errorf("write private key: %w", err)
		}
		return nil
	}
	reserved, err := writeReservedKey(file, path, pemData)
	if err == nil && !reserved {
		if file, err = shared.OpenNewFileNoFollow(path, 0o600); err == nil {
			reserved, err = writeReservedKey(file, path, pemData)
		}
	}
	if reserved && err == nil {
		return nil
	}
	if err == nil || errors.Is(err, os.ErrExist) {
		if file, err = secureopen.CreateTempNoFollow(filepath.Dir(path), ".asc-cloudkit-key-*", 0o600); err == nil {
			if reserved, err = writeReservedKey(file, file.Name(), pemData); err == nil && !reserved {
				err = fmt.Errorf("%s and %s were both replaced", path, file.Name())
			}
			if err == nil {
				return fmt.Errorf("write private key: %s was replaced while the key was created; the private key is saved at %s", path, file.Name())
			}
		}
	}
	return fmt.Errorf("write private key: %w", err)
}

// isEmptyFile reports whether path is still an empty file, as reserved for a
// key. A file with contents belongs to someone else.
func isEmptyFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == 0
}

// writeReservedKey writes pemData to the empty file, closes it, and reports
// whether path now holds the key.
func writeReservedKey(file *os.File, path string, pemData []byte) (bool, error) {
	if !isEmptyFile(path) {
		return false, file.Close()
	}
	_, err := file.Write(pemData)
	written, statErr := file.Stat()
	current, pathErr := os.Lstat(path)
	reserved := statErr == nil && pathErr == nil && os.SameFile(written, current)
	if err = errors.Join(err, file.Close()); err != nil && reserved {
		_ = os.Remove(path)
	}
	return reserved, err
}

// checkWritableDir fails unless a file can be created in dir, so --overwrite
// never leaves Apple a key whose private half could not be saved.
func checkWritableDir(dir string) error {
	probe, err := os.CreateTemp(dir, ".asc-cloudkit-key-*")
	if err != nil {
		return err
	}
	_ = probe.Close()
	return os.Remove(probe.Name())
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
with it within minutes. Without --confirm, or with --dry-run, it
only looks the key up and prints it.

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
				return d.UsageErr(err)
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
				return d.UsageErr(err)
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, true, "keys revoke")
			if err != nil {
				return err
			}
			result := keyRevokeResult{Container: strings.TrimSpace(*target.container), Environment: strings.ToLower(env), KeyID: id, DryRun: plan}
			result.Name, err = revokeSecret(ctx, d, target, env, cloudkitcore.ServerKeyType, "server-to-server key", "keys list", id, plan)
			if err != nil {
				return err
			}
			result.Revoked = !plan
			if err := d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "Key ID", "Name", "Dry Run", "Revoked"},
				[][]string{{result.Container, result.Environment, result.KeyID, result.Name, strconv.FormatBool(result.DryRun), strconv.FormatBool(result.Revoked)}}); err != nil {
				return err
			}
			return confirmRequired(d, plan, *dryRun, "revoke the key")
		},
	}
}
