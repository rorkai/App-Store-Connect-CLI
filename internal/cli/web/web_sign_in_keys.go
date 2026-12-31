package web

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var webSignInKeyIDPattern = &lazyregexp.Regexp{Expr: `^[A-Za-z0-9]{1,32}$`}

func newWebSignInKeysCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web sign-in-keys",
		Name:        "sign-in-keys",
		ShortUsage:  "asc web sign-in-keys <subcommand> [flags]",
		ShortHelp:   "Create and download Sign in with Apple keys through Developer Portal.",
	}, newWebSignInKeysListCommand(d), newWebSignInKeysViewCommand(d), newWebSignInKeysCreateCommand(d), newWebSignInKeysDownloadCommand(d), webDeveloperKeyRevokeCommand(d, signInKeyKind))
}

func newWebSignInKeysListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web sign-in-keys list", flag.ExitOnError)
	authFlags := bindWebSessionFlags(fs)
	portalFlags := bindDeveloperPortalFlags(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{Name: "list", ShortUsage: "asc web sign-in-keys list [flags]", ShortHelp: "List Developer Portal authentication keys and download availability.", LongHelp: "Lists up to 1000 authentication keys, including other services, to inspect existing keys before creating one. JSON preserves Apple's response envelope. This does not download private keys.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc, Exec: func(ctx context.Context, args []string) error {
		if err := validateDeveloperPortalFlagsWith(d, portalFlags); err != nil {
			return err
		}
		if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
			return d.UsageErr(err)
		}
		session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
		defer cancel()
		if err != nil {
			return err
		}
		result, err := newDeveloperPortalClient(session, portalFlags).ListDeveloperSignInKeys(requestCtx)
		if err != nil {
			return withWebAuthHint(err, "web sign-in-keys list")
		}
		persistDeveloperPortalSessionWith(d, session)
		rows := [][]string{}
		for _, key := range result.Keys {
			rows = append(rows, []string{key.KeyID, key.KeyName, fmt.Sprint(key.CanDownload)})
		}
		headers := []string{"Key ID", "Name", "Can Download"}
		return d.PrintOutputWithRenderers(result, *output.Output, *output.Pretty, func() error { asc.RenderTableTo(d.IO.Out, headers, rows); return nil }, func() error { asc.RenderMarkdownTo(d.IO.Out, headers, rows); return nil })
	}}
}

func newWebSignInKeysViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web sign-in-keys view", flag.ExitOnError)
	authFlags := bindWebSessionFlags(fs)
	portalFlags := bindDeveloperPortalFlags(fs)
	output := d.BindOutputFlags(fs)
	keyID := fs.String("key-id", "", "Developer Portal authentication key ID")
	return &ffcli.Command{Name: "view", ShortUsage: "asc web sign-in-keys view --key-id ID [flags]", ShortHelp: "Inspect authentication key services and configured bundle IDs.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc, Exec: func(ctx context.Context, args []string) error {
		if strings.TrimSpace(*keyID) == "" {
			return d.RequiredFlag("--key-id")
		}
		if !webSignInKeyIDPattern.MatchString(*keyID) {
			return shared.WithDiagnostic(d.InvalidUsageError("invalid --key-id"), shared.DiagnosticInvalidInput, "--key-id")
		}
		if err := validateDeveloperPortalFlagsWith(d, portalFlags); err != nil {
			return err
		}
		if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
			return d.UsageErr(err)
		}
		session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
		defer cancel()
		if err != nil {
			return err
		}
		key, err := newDeveloperPortalClient(session, portalFlags).GetDeveloperSignInKey(requestCtx, *keyID)
		if err != nil {
			return withWebAuthHint(err, "web sign-in-keys view")
		}
		persistDeveloperPortalSessionWith(d, session)
		headers := []string{"Key ID", "Name", "Can Download"}
		rows := [][]string{{key.KeyID, key.KeyName, fmt.Sprint(key.CanDownload)}}
		return d.PrintOutputWithRenderers(json.RawMessage(key.Raw), *output.Output, *output.Pretty, func() error { asc.RenderTableTo(d.IO.Out, headers, rows); return nil }, func() error { asc.RenderMarkdownTo(d.IO.Out, headers, rows); return nil })
	}}
}

var createDeveloperSignInKeyFn = func(ctx context.Context, client *webcore.Client, name, bundleID string) (*webcore.DeveloperSignInKey, error) {
	return client.CreateDeveloperSignInKey(ctx, name, bundleID)
}

var downloadDeveloperSignInKeyFn = func(ctx context.Context, client *webcore.Client, keyID string) ([]byte, error) {
	return client.DownloadDeveloperSignInKey(ctx, keyID)
}

var createDeveloperPushKeyFn = func(ctx context.Context, client *webcore.Client, name string, bundleIDs []string, environment string) (*webcore.DeveloperSignInKey, error) {
	return client.CreateDeveloperPushKey(ctx, name, bundleIDs, environment)
}

var downloadDeveloperPushKeyFn = func(ctx context.Context, client *webcore.Client, keyID string) ([]byte, error) {
	return client.DownloadDeveloperPushKey(ctx, keyID)
}

var revokeDeveloperSignInKeyFn = func(ctx context.Context, client *webcore.Client, keyID string) error {
	return client.RevokeDeveloperSignInKey(ctx, keyID)
}

var revokeDeveloperPushKeyFn = func(ctx context.Context, client *webcore.Client, keyID string) error {
	return client.RevokeDeveloperPushKey(ctx, keyID)
}

type developerKeyRequest struct {
	name        string
	bundleID    string   // Sign in with Apple
	bundleIDs   []string // APNs
	environment string   // APNs
}

type developerKeyKind struct {
	group        string
	label        string
	article      string
	bundleScoped bool
	refusedHint  shared.JSONHint
	create       func(ctx context.Context, client *webcore.Client, request developerKeyRequest) (*webcore.DeveloperSignInKey, error)
	download     func(ctx context.Context, client *webcore.Client, keyID string) ([]byte, error)
	revoke       func(ctx context.Context, client *webcore.Client, keyID string) error
}

var signInKeyKind = developerKeyKind{
	group: "sign-in-keys", label: "Sign in with Apple", article: "a", bundleScoped: true,
	refusedHint: "Apple refused the key and did not create it. If the team has reached its limit for Sign in with Apple keys, list its keys with asc web sign-in-keys list and revoke one that is no longer used with asc web sign-in-keys revoke --key-id KEY_ID --confirm. Pass the same --developer-team.",
	create: func(ctx context.Context, client *webcore.Client, request developerKeyRequest) (*webcore.DeveloperSignInKey, error) {
		return createDeveloperSignInKeyFn(ctx, client, request.name, request.bundleID)
	},
	download: func(ctx context.Context, client *webcore.Client, keyID string) ([]byte, error) {
		return downloadDeveloperSignInKeyFn(ctx, client, keyID)
	},
	revoke: func(ctx context.Context, client *webcore.Client, keyID string) error {
		return revokeDeveloperSignInKeyFn(ctx, client, keyID)
	},
}

var pushKeyKind = developerKeyKind{
	group: "push-keys", label: "APNs", article: "an",
	refusedHint: "Apple refused the key and did not create it. If the team has reached its limit for APNs keys, list its keys with asc web sign-in-keys list and revoke one that is no longer used with asc web push-keys revoke --key-id KEY_ID --confirm. Pass the same --developer-team.",
	create: func(ctx context.Context, client *webcore.Client, request developerKeyRequest) (*webcore.DeveloperSignInKey, error) {
		return createDeveloperPushKeyFn(ctx, client, request.name, request.bundleIDs, request.environment)
	},
	download: func(ctx context.Context, client *webcore.Client, keyID string) ([]byte, error) {
		return downloadDeveloperPushKeyFn(ctx, client, keyID)
	},
	revoke: func(ctx context.Context, client *webcore.Client, keyID string) error {
		return revokeDeveloperPushKeyFn(ctx, client, keyID)
	},
}

type signInKeyDownloadRecovery interface {
	error
	RecoveryBody() []byte
}

func newWebSignInKeysCreateCommand(d *shared.Deps) *ffcli.Command {
	return webDeveloperKeySaveCommand(d, signInKeyKind, true)
}

func newWebSignInKeysDownloadCommand(d *shared.Deps) *ffcli.Command {
	return webDeveloperKeySaveCommand(d, signInKeyKind, false)
}

func newWebPushKeysCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web push-keys",
		Name:        "push-keys",
		ShortUsage:  "asc web push-keys <subcommand> [flags]",
		ShortHelp:   "Create and download APNs keys through Developer Portal.",
		LongHelp:    "Creates team-scoped APNs keys for sandbox and production, or topic-specific keys with --bundle-id and --environment. Inspect existing keys, including APNs keys, with asc web sign-in-keys list.",
	}, webDeveloperKeySaveCommand(d, pushKeyKind, true), webDeveloperKeySaveCommand(d, pushKeyKind, false), webDeveloperKeyRevokeCommand(d, pushKeyKind))
}

func webDeveloperKeyRevokeCommand(d *shared.Deps, kind developerKeyKind) *ffcli.Command {
	fs := d.NewFlagSet("web "+kind.group+" revoke", flag.ExitOnError)
	authFlags := bindWebSessionFlags(fs)
	portalFlags := bindDeveloperPortalFlags(fs)
	output := d.BindOutputFlags(fs)
	keyID := fs.String("key-id", "", "Developer Portal authentication key ID")
	confirm := fs.Bool("confirm", false, "Confirm permanently revoking this "+kind.label+" key")
	return &ffcli.Command{Name: "revoke", ShortUsage: "asc web " + kind.group + " revoke --key-id ID --confirm [flags]", ShortHelp: "Revoke " + kind.article + " " + kind.label + " key.", LongHelp: "Permanently revokes the key; services signing with it stop working. Refuses keys of another service, keys shared with another service, or keys this account cannot revoke, verifies the key is no longer listed, and never retries automatically.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc, Exec: func(ctx context.Context, args []string) error {
		id := strings.TrimSpace(*keyID)
		if id == "" {
			return d.RequiredFlag("--key-id")
		}
		if !webSignInKeyIDPattern.MatchString(id) {
			return shared.WithDiagnostic(d.InvalidUsageError("invalid --key-id"), shared.DiagnosticInvalidInput, "--key-id")
		}
		if err := d.RequireConfirm(*confirm); err != nil {
			return err
		}
		if err := validateDeveloperPortalFlagsWith(d, portalFlags); err != nil {
			return err
		}
		if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
			return d.UsageErr(err)
		}
		session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
		defer cancel()
		if err != nil {
			return err
		}
		if err := kind.revoke(requestCtx, newDeveloperPortalClient(session, portalFlags), id); err != nil {
			return withWebAuthHint(err, "web "+kind.group+" revoke")
		}
		persistDeveloperPortalSessionWith(d, session)
		return d.PrintOutput(&asc.WebDeveloperKeyRevokeResult{KeyID: id, Revoked: true}, *output.Output, *output.Pretty)
	}}
}

func webDeveloperKeySaveCommand(d *shared.Deps, kind developerKeyKind, create bool) *ffcli.Command {
	operation := "download"
	if create {
		operation = "create"
	}
	shortUsage := "asc web " + kind.group + " download --key-id ID --output-dir DIR --confirm [flags]"
	longHelp := "Requires an authenticated Developer Portal session and macOS or Linux for private file publication. Uses the existing --developer-team selection. Saves AuthKey_<KEY_ID>.p8 with mode 0600; private bytes are never printed. An uncertain create or download is never automatically retried. Inspect list before retrying a failed create."
	fs := d.NewFlagSet("web "+kind.group+" "+operation, flag.ExitOnError)
	authFlags := bindWebSessionFlags(fs)
	portalFlags := bindDeveloperPortalFlags(fs)
	output := d.BindOutputFlags(fs)
	outputDir := fs.String("output-dir", "", "Directory for the private P8 file (mode 0600; never overwrite)")
	var name, bundleID, keyID, environment string
	bundleIDs := new([]string)
	var confirm bool
	if create && kind.bundleScoped {
		fs.StringVar(&name, "name", "", "Key display name")
		fs.StringVar(&bundleID, "bundle-id", "", "Primary Sign in with Apple Bundle ID resource ID, not reverse-DNS identifier")
		shortUsage = "asc web " + kind.group + " create --name NAME --bundle-id BUNDLE_RESOURCE_ID --output-dir DIR --confirm [flags]"
	} else if create {
		fs.StringVar(&name, "name", "", "Key display name")
		bundleIDs = shared.BindRepeatableResourceIDFlag(fs, "bundle-id", "bundleIds", "Bundle ID resource ID the key is limited to, not reverse-DNS identifier (repeatable; requires --environment)")
		fs.StringVar(&environment, "environment", "", "APNs environment the key is limited to: production or sandbox (requires --bundle-id)")
		shortUsage = "asc web " + kind.group + " create --name NAME [--bundle-id BUNDLE_RESOURCE_ID --environment production|sandbox] --output-dir DIR --confirm [flags]"
		longHelp += " Without --bundle-id the key can push to every app of the team, in sandbox and production."
	} else {
		fs.StringVar(&keyID, "key-id", "", "Developer Portal authentication key ID")
	}
	confirmHelp := "Confirm consuming this one-time " + kind.label + " private key download"
	if create {
		confirmHelp = "Confirm creating this " + kind.label + " private key and consuming its one-time download"
		longHelp += " Creating a new Developer Portal key and consuming its one-time download require --confirm."
	} else {
		longHelp += " Consuming this one-time key download requires --confirm."
	}
	fs.BoolVar(&confirm, "confirm", false, confirmHelp)
	return &ffcli.Command{Name: operation, ShortUsage: shortUsage, ShortHelp: strings.ToUpper(operation[:1]) + operation[1:] + " " + kind.article + " " + kind.label + " key and save its one-time P8 privately.", LongHelp: longHelp, FlagSet: fs, UsageFunc: d.DefaultUsageFunc, Exec: func(ctx context.Context, args []string) error {
		name = strings.TrimSpace(name)
		bundleID = strings.TrimSpace(bundleID)
		keyID = strings.TrimSpace(keyID)
		if create && name == "" {
			return d.RequiredFlag("--name")
		}
		if create && kind.bundleScoped && bundleID == "" {
			return d.RequiredFlag("--bundle-id")
		}
		if !create && keyID == "" {
			return d.RequiredFlag("--key-id")
		}
		if create && kind.bundleScoped && !webSignInKeyIDPattern.MatchString(bundleID) {
			return shared.WithDiagnostic(d.InvalidUsageError("--bundle-id must be an opaque Bundle ID resource ID"), shared.DiagnosticInvalidInput, "--bundle-id")
		}
		for _, id := range *bundleIDs {
			if !webSignInKeyIDPattern.MatchString(id) {
				return shared.WithDiagnostic(d.InvalidUsageError("--bundle-id must be an opaque Bundle ID resource ID"), shared.DiagnosticInvalidInput, "--bundle-id")
			}
		}
		keyBundleIDs := slices.Compact(slices.Sorted(slices.Values(*bundleIDs)))
		if err := d.RejectBlankFlags(fs, "environment"); err != nil {
			return err
		}
		environment = strings.ToLower(strings.TrimSpace(environment))
		if environment != "" && environment != "production" && environment != "sandbox" {
			return shared.WithDiagnostic(d.InvalidUsageError("--environment must be one of: production, sandbox"), shared.DiagnosticInvalidInput, "--environment")
		}
		if len(*bundleIDs) > 0 && environment == "" {
			return d.InvalidUsageError("--environment is required with --bundle-id")
		}
		if environment != "" && len(*bundleIDs) == 0 {
			return d.InvalidUsageError("--bundle-id is required with --environment")
		}
		if !create && !webSignInKeyIDPattern.MatchString(keyID) {
			return shared.WithDiagnostic(d.InvalidUsageError("invalid --key-id"), shared.DiagnosticInvalidInput, "--key-id")
		}
		if strings.TrimSpace(*outputDir) == "" {
			return d.RequiredFlag("--output-dir")
		}
		if err := d.RequireConfirm(confirm); err != nil {
			return err
		}
		if err := validateDeveloperPortalFlagsWith(d, portalFlags); err != nil {
			return err
		}
		if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
			return d.UsageErr(err)
		}
		root, err := rootfs.New(d.OSPath(*outputDir))
		if err != nil {
			return err
		}
		defer root.Close()
		if err = root.MkdirAll(".", 0o700); err != nil {
			return err
		}
		// Probe the same conditional publication used below before consuming a key.
		probeName, err := newIndividualAPIKeyStagingName()
		if err != nil {
			return err
		}
		probe, err := root.CreateNewFileAtomicWithIdentity(probeName, nil, 0o600)
		if err != nil {
			return err
		}
		publishedProbe, probeErr := root.ReplaceFileIfSame(probeName, probe, nil, 0o600, false)
		if publishedProbe != nil {
			probe = publishedProbe
		}
		cleanupErr := root.RemoveFileIfSameIdentity(probeName, probe)
		if err = errors.Join(probeErr, cleanupErr); err != nil {
			return fmt.Errorf("verify private-key output publication before contacting Apple: %w", err)
		}
		stagedName, err := newIndividualAPIKeyStagingName()
		if err != nil {
			return err
		}
		stagedPath := filepath.Join(root.Path(), stagedName)
		opened, err := root.OpenRoot()
		if err != nil {
			return err
		}
		defer opened.Close()
		stagedFile, err := secureopen.OpenNewPrivateFileNoFollowInRoot(opened, stagedName, 0o600)
		if err != nil {
			return fmt.Errorf("prepare private recovery file before contacting Apple: %w", err)
		}
		defer stagedFile.Close()
		if err = secureopen.PreparePrivateFile(stagedFile, 0o600); err != nil {
			return err
		}
		if err = errors.Join(stagedFile.Sync(), syncSignInKeyDirectory(opened)); err != nil {
			return fmt.Errorf("prepare durable private recovery file before contacting Apple: %w", err)
		}
		emptyStage, err := root.CaptureFile(stagedName)
		if err != nil {
			return err
		}
		keepStage := false
		defer func() {
			if !keepStage {
				_ = root.RemoveFileIfSameIdentity(stagedName, emptyStage)
			}
		}()

		session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
		defer cancel()
		if err != nil {
			return err
		}
		client := newDeveloperPortalClient(session, portalFlags)
		if create {
			key, createErr := kind.create(requestCtx, client, developerKeyRequest{name: name, bundleID: bundleID, bundleIDs: keyBundleIDs, environment: environment})
			if createErr != nil {
				_, notCreated := errors.AsType[*webcore.DeveloperKeyNotCreatedError](createErr)
				if _, refused := errors.AsType[*webcore.DeveloperPortalResultError](createErr); notCreated && refused {
					return shared.WithRecoveryHints(withWebAuthHint(createErr, "web "+kind.group+" create"), string(kind.refusedHint), kind.refusedHint)
				}
				return withWebAuthHint(createErr, "web "+kind.group+" create")
			}
			keyID = key.KeyID
		}
		persistDeveloperPortalSessionWith(d, session)
		fileName := "AuthKey_" + keyID + ".p8"
		reservation, err := root.CreateNewFileAtomicWithIdentity(fileName, nil, 0o600)
		if err != nil {
			return fmt.Errorf("key %s exists, but destination %s could not be reserved; P8 was not downloaded. Recover with asc web %s download --key-id %s --output-dir OTHER_DIR --confirm; do not rerun create: %w", keyID, filepath.Join(root.Path(), fileName), kind.group, keyID, err)
		}
		defer func() { _ = root.RemoveFileIfSameIdentity(fileName, reservation) }()
		p8, err := kind.download(requestCtx, client, keyID)
		if err != nil {
			var recovery signInKeyDownloadRecovery
			if errors.As(err, &recovery) {
				raw := recovery.RecoveryBody()
				if len(raw) > 0 {
					// The one-time response may already be consumed. Preserve the
					// raw bytes privately before returning the validation error.
					keepStage = true
					writeErr := writeSignInKeyStage(stagedFile, raw)
					if writeErr != nil {
						cleanupErr := root.RemoveFileIfSameIdentity(fileName, reservation)
						return errors.Join(
							fmt.Errorf("key %s returned an invalid one-time response; private recovery file at %s may be partial; inspect before retrying; do not retry automatically: %w", keyID, stagedPath, writeErr),
							err,
							cleanupErr,
						)
					}
					if verifyErr := verifySignInKeyStage(root, stagedName, stagedFile); verifyErr != nil {
						cleanupErr := root.RemoveFileIfSameIdentity(fileName, reservation)
						return errors.Join(
							fmt.Errorf("key %s returned an invalid one-time response; inspect recovery path %s before retrying; do not retry automatically: %w", keyID, stagedPath, verifyErr),
							err,
							cleanupErr,
						)
					}
					cleanupErr := root.RemoveFileIfSameIdentity(fileName, reservation)
					return errors.Join(fmt.Errorf("key %s returned an invalid one-time response; raw response retained at %s; inspect before retrying; do not retry automatically: %w", keyID, stagedPath, err), cleanupErr)
				}
			}
			cleanupErr := root.RemoveFileIfSameIdentity(fileName, reservation)
			return errors.Join(fmt.Errorf("key %s exists, but download failed; inspect before retrying: %w", keyID, err), cleanupErr)
		}
		keepStage = true
		writeErr := writeSignInKeyStage(stagedFile, p8)
		if writeErr != nil {
			cleanupErr := root.RemoveFileIfSameIdentity(fileName, reservation)
			return errors.Join(fmt.Errorf("key %s downloaded but writing failed; private recovery file at %s may be partial; inspect before retrying because the one-time download may be consumed: %w", keyID, stagedPath, writeErr), cleanupErr)
		}
		if err = verifySignInKeyStage(root, stagedName, stagedFile); err != nil {
			return fmt.Errorf("key %s downloaded; inspect private recovery file %s before retrying: %w", keyID, stagedPath, err)
		}
		if err = stagedFile.Close(); err != nil {
			return fmt.Errorf("key %s downloaded; inspect private recovery file %s: %w", keyID, stagedPath, err)
		}

		if err = root.RemoveFileIfSameIdentity(fileName, reservation); err != nil {
			return fmt.Errorf("key %s downloaded; destination changed; private recovery copy retained at %s: %w", keyID, stagedPath, err)
		}
		if err = materializeIndividualAPIKey(root, stagedName, fileName); err != nil {
			return fmt.Errorf("key %s downloaded; publication failed; inspect private recovery copy at %s and destination %s before retrying: %w", keyID, stagedPath, filepath.Join(root.Path(), fileName), err)
		}
		if err = syncSignInKeyDirectory(opened); err != nil {
			return fmt.Errorf("key %s saved at %s but directory durability could not be confirmed; preserve this file and do not retry the one-time download: %w", keyID, filepath.Join(root.Path(), fileName), err)
		}
		persistDeveloperPortalSessionWith(d, session)
		return d.PrintOutput(&asc.WebSignInKeyReceipt{KeyID: keyID, Name: name, BundleID: bundleID, BundleIDs: keyBundleIDs, Environment: environment, P8Path: filepath.Join(root.Path(), fileName)}, *output.Output, *output.Pretty)
	}}
}

func writeSignInKeyStage(stagedFile *os.File, p8 []byte) error {
	written, err := stagedFile.Write(p8)
	if err == nil && written != len(p8) {
		err = io.ErrShortWrite
	}
	return errors.Join(err, stagedFile.Sync())
}

func verifySignInKeyStage(root rootfs.Root, stagedName string, stagedFile *os.File) error {
	// Verify the named recovery file still refers to our open private inode.
	saved, err := root.OpenFile(stagedName)
	if err != nil {
		return err
	}
	savedInfo, statErr := saved.Stat()
	openInfo, openErr := stagedFile.Stat()
	closeErr := saved.Close()
	if err := errors.Join(statErr, openErr, closeErr); err != nil {
		return err
	}
	if !os.SameFile(savedInfo, openInfo) {
		return fmt.Errorf("recovery path was replaced")
	}
	return nil
}

func syncSignInKeyDirectory(root *os.Root) error {
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
