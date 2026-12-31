package signing

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	fetchDeviceUnusedError    = "--device requires --create-missing or --force-for-new-devices, because an existing profile keeps its devices otherwise"
	syncPushDeviceUnusedError = "--device requires --create-missing, --renew-expired, or --force-for-new-devices, because an existing profile keeps its devices otherwise"
)

// maxProfileNameLength is the issue #2520 proposed guard, measured in Unicode
// code points. The OpenAPI snapshot has no maxLength; generated names stay
// within 64 and explicit --name values longer than that are rejected before
// any API call.
const maxProfileNameLength = 64

const profileNameHashSuffixLen = 6

// maxProfileNameRotations bounds the default names tried for one profile.
const maxProfileNameRotations = 20

// rejectUnusedDevice fails before any App Store Connect call when device IDs
// were supplied but could never be applied.
func rejectUnusedDevice(d *shared.Deps, deviceIDs string, used bool, message string) error {
	if !used && strings.TrimSpace(deviceIDs) != "" {
		return d.MissingUsageError(message)
	}
	return nil
}

func newSigningFetchCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("fetch", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID (optional); when set, --bundle-id must be this app's bundle ID")
	bundleID := fs.String("bundle-id", "", "Bundle identifier (e.g., com.example.app) - required")
	profileType := fs.String("profile-type", "", "Profile type: IOS_APP_STORE, IOS_APP_DEVELOPMENT, MAC_APP_STORE, etc. (required)")
	deviceIDs := shared.OnceCSVFlag(fs, "device", "", "Device ID(s), comma-separated (requires --create-missing or --force-for-new-devices; development and ad hoc profiles need --device or --all-devices)")
	allDevices := fs.Bool("all-devices", false, "Include every enabled device the profile type accepts in a new or replaced development or ad hoc profile (requires --create-missing or --force-for-new-devices)")
	certType := shared.OnceCSVFlag(fs, "certificate-type", "", "Certificate types to match, comma-separated; --create-missing-certificate creates the first (default: inferred from --profile-type, such as DISTRIBUTION,IOS_DISTRIBUTION)")
	outputPath := fs.String("output", "./signing", "Output directory for signing files")
	createMissing := fs.Bool("create-missing", false, "Create missing profiles")
	matchExtensions := fs.Bool("match-extensions", false, "Also fetch profiles for registered bundle IDs that extend this identifier, such as <id>.widget")
	strictMatch := fs.Bool("strict-match-identifier", false, "Fetch only the exact bundle identifier")
	deleteStale := fs.Bool("delete-stale-profiles", false, "Delete expired or invalid profiles for this bundle ID and profile type before matching (requires --confirm or --dry-run)")
	forceForNewDevices := fs.Bool("force-for-new-devices", false, "Replace an active development or ad hoc profile with a same-name profile when its devices differ from --device or the enabled device list (requires --confirm or --dry-run)")
	forceForNewCertificate := fs.Bool("force-for-new-certificate", false, "Replace an active profile with a same-name profile when it lacks the matching certificate with the latest expiration date (requires --confirm or --dry-run)")
	includeMac := fs.Bool("include-mac-in-profiles", false, "With --force-for-new-devices, also include enabled Apple silicon Macs in IOS_APP_DEVELOPMENT or IOS_APP_ADHOC profiles")
	confirm := fs.Bool("confirm", false, "Confirm --delete-stale-profiles deletions or a --force-for-new-devices or --force-for-new-certificate replacement")
	dryRun := fs.Bool("dry-run", false, "With --delete-stale-profiles, --force-for-new-devices, or --force-for-new-certificate, print the plan and exit without deleting, creating, or writing anything")
	createMissingCertificate := fs.Bool("create-missing-certificate", false, "Create a certificate when none are active, then create the profile")
	minimumValidityDays := fs.Int("minimum-validity-days", 0, "Treat certificates expiring within this many days as expired")
	identityPasswordFile := fs.String("identity-password-file", "", "Protected 0600 file containing the PKCS#12 password")
	keyOut := fs.String("key-out", "", "Private key output path (default: <output>/<type>.key)")
	csrOut := fs.String("csr-out", "", "CSR output path (default: <output>/<type>.csr)")
	p12Out := fs.String("p12-out", "", "PKCS#12 output path (default: <output>/<type>.p12)")
	p12Encoding := fs.String("p12-encoding", string(shared.PKCS12EncodingModern), shared.PKCS12EncodingFlagUsage+" (requires --create-missing-certificate)")
	force := fs.Bool("force", false, "Replace existing key, CSR, and p12 output files")
	output := shared.BindOutputFlagsWith(fs, "format", d.DefaultOutputFormat(), "Output format for metadata: json, table, markdown")

	return &ffcli.Command{
		Name:       "fetch",
		ShortUsage: "asc signing fetch [flags]",
		ShortHelp:  "Fetch signing files (certificates + profiles) for an app.",
		LongHelp: `Fetch signing certificates and provisioning profiles for an app.

This command resolves the bundle ID, finds matching certificates and profiles,
and writes them to the output directory.

Native macOS profiles are written as .provisionprofile files. iOS and tvOS
profiles continue to use .mobileprovision files.

With --create-missing, it will create a new profile if none exist for the
specified configuration; a development or ad hoc profile then needs --device or
--all-devices. An existing profile keeps its devices, so --device without
--create-missing or --force-for-new-devices is rejected with a usage error.
--force-for-new-devices replaces an active development or ad hoc profile when
its devices differ from --device or, without it, from the enabled devices the
profile type accepts. The new profile keeps the name and every certificate that
is still valid; the old one is deleted. It requires --confirm.
--dry-run lists the device IDs that would be added and removed under
profileLifecycle and changes nothing. Without --include-mac-in-profiles, Macs
are left out of iOS profiles.
--force-for-new-certificate replaces an active profile that lacks the matching
certificate with the latest expiration date. The new profile keeps the name and
the enabled devices. A profile type that takes several certificates also keeps
the others that are still valid. No certificate is revoked. It requires
--confirm, and --dry-run shows the replacement first.
--all-devices uses every enabled device the profile type accepts, and fails
before creating anything when none match. With --create-missing, it lists
devices only when a profile has to be created.
--create-missing-certificate also creates a key, CSR, certificate, and
password-protected .p12 when no active certificate exists. It requires
--create-missing and --identity-password-file. The .p12 uses the modern
encoding (PBES2 with AES-256-CBC and an HMAC-SHA-256 MAC) by default. Some
importers reject it with an error that looks like a wrong password;
--p12-encoding legacy writes 3DES with a SHA-1 MAC instead. The legacy
algorithms are weak; use them only when an importer requires it.
--minimum-validity-days skips certificates that expire within that many days,
as if they had already expired, so --create-missing-certificate replaces them
before signing breaks. The default, 0, skips only expired certificates.

--match-extensions also fetches a profile for every registered bundle ID that
extends --bundle-id with a dotted suffix (com.example.app.widget,
com.example.app.clip); wildcard identifiers never match. Each target gets its
own request timeout, a certificate shared by several targets is written once,
and the JSON receipt lists matchedBundleIds, results, and failures. The command
exits 1 after finishing the other targets if any target fails. It cannot be
combined with --create-missing-certificate. --strict-match-identifier is the
explicit exact-match default.

Active profiles whose expiration date has passed are never selected. When
several active profiles match, the one with the latest expiration date wins.
--delete-stale-profiles deletes expired or INVALID profiles for this bundle ID
and profile type before matching; it requires --confirm. Every stale profile is
listed before any deletion, and staleProfiles in the output separates planned,
deleted, and failed profiles. If any deletion fails, the command stops before
fetching or creating anything. --dry-run prints the plan and exits without
deleting, creating, or writing files. With --match-extensions, stale profiles
are planned for every matched bundle ID before any deletion, and each result
carries its own staleProfiles receipt.

Examples:
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_STORE --output ./signing
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_DEVELOPMENT --create-missing --device "DEVICE1,DEVICE2"
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_ADHOC --create-missing --all-devices
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_ADHOC --force-for-new-devices --dry-run
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_ADHOC --force-for-new-devices --confirm
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_STORE --force-for-new-certificate --dry-run
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_STORE --create-missing --create-missing-certificate --identity-password-file ./secrets/p12-password
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_STORE --match-extensions --output ./signing
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_STORE --delete-stale-profiles --dry-run
  asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_STORE --delete-stale-profiles --confirm --create-missing`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) (runErr error) {
			if err := d.RejectOutputFormatAsPath(*outputPath, "--format"); err != nil {
				return err
			}
			bundle := strings.TrimSpace(*bundleID)
			if bundle == "" {
				return d.RequiredFlag("--bundle-id")
			}

			profType := strings.TrimSpace(*profileType)
			if profType == "" {
				return d.RequiredFlag("--profile-type")
			}
			profType, err := normalizeSigningPullProfileType(profType)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := d.RejectBlankFlags(fs, "device", "certificate-type"); err != nil {
				return err
			}
			if *matchExtensions && *strictMatch {
				return d.InvalidUsageError("--match-extensions and --strict-match-identifier are mutually exclusive")
			}
			if *matchExtensions && *createMissingCertificate {
				const message = "--match-extensions cannot be combined with --create-missing-certificate; create the certificate with a single-bundle fetch first"
				return d.InvalidUsageError(message)
			}
			if err := validateSigningSyncLifecycleFlags(d, profType, signingSyncStorageGit, *deviceIDs, false, *forceForNewDevices, *forceForNewCertificate, *includeMac); err != nil {
				return err
			}
			replaceFlag := ""
			switch {
			case *forceForNewDevices:
				replaceFlag = "--force-for-new-devices"
			case *forceForNewCertificate:
				replaceFlag = "--force-for-new-certificate"
			}
			if replaceFlag != "" {
				for _, conflict := range []struct {
					name string
					set  bool
				}{{"--match-extensions", *matchExtensions}, {"--delete-stale-profiles", *deleteStale}, {"--create-missing-certificate", *createMissingCertificate}} {
					if conflict.set {
						return d.InvalidUsageErrorf("%s cannot be combined with %s; run them separately", replaceFlag, conflict.name)
					}
				}
				if !*confirm && !*dryRun {
					return d.RequiredFlagError("--confirm", "--confirm is required with "+replaceFlag+"; use --dry-run to see the changes first")
				}
			}
			if !*deleteStale && replaceFlag == "" {
				for _, dependent := range []struct {
					name string
					set  bool
				}{{"--confirm", *confirm}, {"--dry-run", *dryRun}} {
					if dependent.set {
						message := dependent.name + " requires --delete-stale-profiles, --force-for-new-devices, or --force-for-new-certificate"
						fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
						return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
					}
				}
			}
			if *deleteStale && !*confirm && !*dryRun {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --delete-stale-profiles")
				return shared.MissingRequiredUsageError("--confirm")
			}
			if *deleteStale {
				// Deletions are irreversible, so every value that would make the
				// later fetch fail deterministically is rejected before them.
				if _, err := resolveSigningCertificateTypes(profType, *certType); err != nil {
					message := fmt.Sprintf("--delete-stale-profiles: %v", err)
					fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
					return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
				}
			}
			if err := rejectUnusedDevice(d, *deviceIDs, *createMissing || *forceForNewDevices, fetchDeviceUnusedError); err != nil {
				return err
			}
			if *allDevices {
				if !*createMissing && !*forceForNewDevices {
					return d.UsageError("--all-devices requires --create-missing or --force-for-new-devices, because an existing profile keeps its devices otherwise")
				}
				if !isDeviceProfileType(profType) {
					return d.InvalidUsageErrorf("--all-devices requires a development or ad hoc profile type; %s profiles have no device list", profType)
				}
				if strings.TrimSpace(*deviceIDs) != "" {
					return d.InvalidUsageError("--all-devices and --device are mutually exclusive")
				}
			}
			if *createMissingCertificate && !*createMissing {
				return d.UsageError("--create-missing-certificate requires --create-missing")
			}
			if *minimumValidityDays < 0 || *minimumValidityDays > reconcileMaximumValidityDays {
				return d.InvalidUsageErrorf("--minimum-validity-days must be between 0 and %d", reconcileMaximumValidityDays)
			}
			minimumCertificateValidity := time.Duration(*minimumValidityDays) * 24 * time.Hour
			p12EncodingSet := shared.FlagProvided(fs, "p12-encoding")
			if p12EncodingSet && !*createMissingCertificate {
				return d.UsageError("--p12-encoding requires --create-missing-certificate")
			}
			encoding, err := shared.ParsePKCS12Encoding(*p12Encoding)
			if err != nil {
				return d.UsageErr(err)
			}
			if *createMissingCertificate && strings.TrimSpace(*identityPasswordFile) == "" {
				return d.RequiredFlag("--identity-password-file")
			}
			if *createMissing && isDevelopmentProfile(profType) && strings.TrimSpace(*deviceIDs) == "" && !*allDevices && !*forceForNewDevices {
				fmt.Fprintln(d.IO.ErrOut, "Error: --device or --all-devices is required for development and ad hoc profiles")
				return shared.MissingRequiredUsageError("--device")
			}

			outputDir := strings.TrimSpace(*outputPath)
			if outputDir == "" {
				outputDir = "./signing"
			}
			prepareOutputDir := onceAfterSuccess(func() error {
				if err := os.MkdirAll(outputDir, 0o755); err != nil {
					return fmt.Errorf("create output dir: %w", err)
				}
				return nil
			})
			// signing fetch never overwrites, so every colliding output file has
			// to be detected before the profile is created in App Store Connect.
			// Otherwise a failed write leaves a stray profile in the account.
			preflightOutput := func(profileName, profileID string, certificates []asc.Resource[asc.CertificateAttributes]) error {
				if err := prepareOutputDir(); err != nil {
					return err
				}
				return ensureOutputPathsAreFree(signingOutputPaths(outputDir, profileName, profileID, profType, certificates))
			}
			var password []byte
			if *createMissingCertificate {
				var err error
				password, err = readNonEmptyIdentityPasswordFile(d, *identityPasswordFile)
				if err != nil {
					return fmt.Errorf("signing fetch: %w", err)
				}
				defer clear(password)
			}
			certSlug := "distribution"
			if isDevelopmentProfile(profType) {
				certSlug = "development"
			}
			keyPath := firstNonEmpty(*keyOut, filepath.Join(outputDir, certSlug+".key"))
			csrPath := firstNonEmpty(*csrOut, filepath.Join(outputDir, certSlug+".csr"))
			p12Path := firstNonEmpty(*p12Out, filepath.Join(outputDir, certSlug+".p12"))
			certificateOutputs := &signingCertificateOutputs{
				BasePath:     outputDir,
				BaseSelected: shared.FlagProvided(fs, "output") && strings.TrimSpace(*outputPath) != "",
			}
			defer func() { _ = certificateOutputs.Close() }()

			var result *asc.SigningFetchResult
			emitted := false
			emit := func() error {
				emitted = true
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}
			// Stale-profile deletions are irreversible, so their receipt is
			// printed even when a later step of the fetch fails.
			defer func() {
				if runErr == nil || emitted || result == nil || result.StaleProfiles == nil || len(result.StaleProfiles.Deleted) == 0 {
					return
				}
				_ = emit()
			}()

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("signing fetch: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			// Only an explicit --app is cross-checked. The ASC_APP_ID or config
			// default app must not veto the bundle ID the caller named.
			if explicitAppID := strings.TrimSpace(*appID); explicitAppID != "" {
				if err := validateBundleIDMatchesApp(requestCtx, client, explicitAppID, bundle); err != nil {
					return fmt.Errorf("signing fetch: %w", err)
				}
			}

			result = &asc.SigningFetchResult{
				BundleID:    bundle,
				ProfileType: profType,
				OutputPath:  outputDir,
			}

			bundleIDs, err := listSigningBundleIDs(requestCtx, client, bundle, profType, *matchExtensions && !*strictMatch)
			if err != nil {
				return fmt.Errorf("signing fetch: %w", err)
			}
			if len(bundleIDs) > 1 {
				batch, batchErr := fetchMatchedSigningBundles(ctx, d, client, bundleIDs, matchedSigningFetchOptions{
					ProfileType:     profType,
					OutputDir:       outputDir,
					CertificateType: *certType,
					DeviceIDs:       shared.SplitCSV(*deviceIDs),
					AllDevices:      *allDevices,
					CreateMissing:   *createMissing,
					MinimumValidity: minimumCertificateValidity,
					DeleteStale:     *deleteStale,
					DryRun:          *dryRun,
					PrepareOutput:   prepareOutputDir,
				})
				if *dryRun {
					fmt.Fprintf(d.IO.ErrOut, "Dry run: would delete %d stale profile(s) across %d bundle ID(s); nothing was deleted, created, or written\n", batchStalePlanned(batch), len(bundleIDs))
				}
				if err := d.PrintOutput(batch, *output.Output, *output.Pretty); err != nil {
					return err
				}
				return batchErr
			}
			bundleIDResp := &asc.BundleIDResponse{Data: bundleIDs[0]}
			result.BundleIDResource = bundleIDResp.Data.ID

			if *deleteStale {
				planned, err := findStaleSigningProfiles(requestCtx, client, bundleIDResp.Data.ID, profType, d.Now)
				if err != nil {
					return fmt.Errorf("signing fetch: list stale profiles: %w", err)
				}
				result.StaleProfiles = &asc.SigningFetchStaleProfiles{
					DryRun:  *dryRun,
					Planned: planned,
					Deleted: []asc.SigningStaleProfile{},
				}
				if *dryRun {
					fmt.Fprintf(d.IO.ErrOut, "Dry run: would delete %d stale profile(s); nothing was deleted, created, or written\n", len(planned))
					return emit()
				}
				// The output directory is the one deterministic local check that
				// does not depend on which profile is later resolved, so it runs
				// before the irreversible deletions.
				if len(planned) > 0 {
					if err := prepareOutputDir(); err != nil {
						return fmt.Errorf("signing fetch: %w; no stale profiles were deleted", err)
					}
				}
				deleteStaleSigningProfiles(requestCtx, client, result.StaleProfiles)
				if failed := len(result.StaleProfiles.Failed); failed > 0 {
					_ = emit()
					return fmt.Errorf("signing fetch: failed to delete %d of %d stale profile(s); nothing was fetched or created", failed, len(planned))
				}
			}

			var createdIdentity createdSigningIdentity
			createdFlag := false
			progress := &signingAssetsProgress{}
			var dryRunPlan profileCreatePlan
			// A dry run does not create a missing output folder; --confirm does.
			warnExistingOutput := func(profileName, profileID string, certificates []asc.Resource[asc.CertificateAttributes]) {
				for _, path := range signingOutputPaths(outputDir, profileName, profileID, profType, certificates) {
					if _, err := os.Lstat(path); err == nil {
						fmt.Fprintf(d.IO.ErrOut, "Warning: with --confirm, the command stops before changing anything: output file already exists: %s\n", path)
					}
				}
			}

			if *createMissingCertificate {
				if err := prepareOutputDir(); err != nil {
					return fmt.Errorf("signing fetch: %w", err)
				}
			}
			var createContext func() (context.Context, context.CancelFunc)
			if replaceFlag != "" {
				createContext = func() (context.Context, context.CancelFunc) { return d.Timeout(ctx) }
			}
			profile, certs, created, err := resolveSigningAssets(
				requestCtx,
				client,
				signingAssetsOptions{
					Now:                      d.Now,
					ForceForNewDevices:       *forceForNewDevices,
					ForceForNewCertificate:   *forceForNewCertificate,
					IncludeMacDevices:        *includeMac,
					CreateContext:            createContext,
					BundleIDResourceID:       bundleIDResp.Data.ID,
					BundleIdentifier:         bundle,
					ProfileType:              profType,
					CertificateType:          *certType,
					DeviceIDs:                shared.SplitCSV(*deviceIDs),
					AllDevices:               *allDevices,
					CreateMissing:            *createMissing,
					CreateMissingCertificate: *createMissingCertificate,
					CertificateCreate: signingCertificateCreateRequest{
						Outputs:     certificateOutputs,
						KeyPath:     keyPath,
						CSRPath:     csrPath,
						P12Path:     p12Path,
						P12Encoding: encoding,
						Password:    password,
						Force:       *force,
					},
					CreatedIdentity: &createdIdentity,
					Progress:        progress,
					BeforeCertificateCreate: func(plan profileCreatePlan) error {
						if err := preflightOutput(plan.ProfileName, "", nil); err != nil {
							return err
						}
						if err := certificateOutputs.Prepare([]string{keyPath, csrPath, p12Path}, *force); err != nil {
							return err
						}
						plannedProfilePath := profileOutputPath(outputDir, plan.ProfileName, "", profType)
						if err := certificateOutputs.CheckDistinct(plannedProfilePath); err != nil {
							return err
						}
						metadataPath := filepath.Join(outputDir, "profiles.json")
						if err := certificateOutputs.CheckDistinct(metadataPath); err != nil {
							return err
						}
						return ensureOutputPathsAreFree([]string{metadataPath})
					},
					BeforeCreate: func(plan profileCreatePlan) error {
						if replaceFlag != "" {
							// Files that cannot be written must not cost the old profile.
							for _, certificate := range plan.Certificates {
								if _, err := decodeBase64Content("certificate", certificate.Attributes.CertificateContent); err != nil {
									return fmt.Errorf("certificate %s: %w", certificate.ID, err)
								}
							}
						}
						if *dryRun {
							warnExistingOutput(plan.ProfileName, "", plan.Certificates)
							dryRunPlan = plan
							return errSigningFetchDryRun
						}
						return preflightOutput(plan.ProfileName, "", plan.Certificates)
					},
					MinimumCertificateValidity: minimumCertificateValidity,
					Stderr:                     d.IO.ErrOut,
				},
			)
			createdFlag = createdIdentity.CertificateID != "" && createdIdentity.P12Path != ""
			if replaceFlag != "" && progress.Lifecycle == nil && (err == nil || errors.Is(err, errSigningFetchDryRun)) {
				progress.Lifecycle = &asc.SigningSyncProfileLifecycle{Action: asc.SigningFetchLifecycleCreated, DevicesAdded: progress.PlannedDevices}
				if err == nil {
					progress.Lifecycle.ProfileID = profile.Data.ID
				}
			}
			result.ProfileLifecycle = progress.Lifecycle
			if *dryRun && (err == nil || errors.Is(err, errSigningFetchDryRun)) {
				result.DryRun = true
				result.CertificateIDs = extractIDs(dryRunPlan.Certificates)
				if err == nil {
					result.ProfileID = profile.Data.ID
					result.CertificateIDs = extractIDs(certs.Data)
					warnExistingOutput(profile.Data.Attributes.Name, profile.Data.ID, certs.Data)
				}
				if count := len(dryRunPlan.Replaced); count > 0 && strings.HasPrefix(dryRunPlan.Replaced[count-1].Attributes.Name, standbyProfilePrefix) {
					leftover := dryRunPlan.Replaced[count-1]
					progress.Lifecycle.TemporaryProfileID, progress.Lifecycle.TemporaryProfileName = leftover.ID, leftover.Attributes.Name
				}
				reportSigningFetchDryRun(d, bundle, progress.Lifecycle, result.CertificateIDs, *forceForNewCertificate)
				return emit()
			}
			if err != nil {
				if createdFlag || createdIdentity.CertificateAttempted || progress.ProfileCreateAttempted || progress.ReplacementAttempted {
					result.Partial = true
					result.CertificateIDs = extractIDs(progress.Certificates)
					if createdIdentity.CertificateAttempted {
						result.CertificateCreationState = "unknown"
					}
					if createdFlag {
						result.CertificateCreationState = "created"
					}
					applyCreatedIdentity(result, createdIdentity, createdFlag)
					if progress.ProfileCreateAttempted {
						result.ProfileCreationState = "unknown"
					}
					if createdFlag {
						metadataPath := filepath.Join(outputDir, "profiles.json")
						if err := writeSigningProfilesMetadata(metadataPath, signingProfilesMetadata{
							CertificateID:     createdIdentity.CertificateID,
							CertificateSHA256: createdIdentity.CertificateSHA256,
							P12Path:           createdIdentity.P12Path,
							PrivateKeyPath:    createdIdentity.PrivateKeyPath,
						}); err == nil {
							result.ProfilesMetadataPath = metadataPath
						}
					}
					_ = emit()
				}
				return fmt.Errorf("signing fetch: %w", err)
			}
			reportSigningProfileLifecycle(d, bundle, progress.Lifecycle)
			result.CertificateIDs = extractIDs(certs.Data)
			result.ProfileID = profile.Data.ID
			result.Created = created
			if createdFlag {
				result.CertificateCreationState = "created"
			} else if *createMissingCertificate {
				result.CertificateCreationState = "reused"
				falseValue := false
				result.CertificateCreated = &falseValue
			}
			if created {
				result.ProfileCreationState = "created"
			} else if *createMissing {
				result.ProfileCreationState = "reused"
			}
			reportPartial := func(primary error) error {
				if !created && !progress.ProfileCreateAttempted && result.ProfileFile == "" && len(result.CertificateFiles) == 0 {
					return fmt.Errorf("signing fetch: %w", primary)
				}
				result.Partial = true
				if created {
					result.ProfileCreationState = "created"
				}
				applyCreatedIdentity(result, createdIdentity, createdFlag)
				_ = emit()
				return fmt.Errorf("signing fetch: %w", primary)
			}

			if err := preflightOutput(profile.Data.Attributes.Name, profile.Data.ID, certs.Data); err != nil {
				return reportPartial(err)
			}

			profilePath := profileOutputPath(outputDir, profile.Data.Attributes.Name, profile.Data.ID, profType)
			profileContent, err := decodeBase64Content("profile", profile.Data.Attributes.ProfileContent)
			if err != nil {
				return reportPartial(fmt.Errorf("decode profile: %w", err))
			}
			if err := shared.WriteProfileFile(profilePath, profileContent); err != nil {
				return reportPartial(fmt.Errorf("write profile: %w", err))
			}
			result.ProfileFile = profilePath

			for _, cert := range certs.Data {
				certPath := certificateOutputPath(outputDir, cert)
				certContent, err := decodeBase64Content("certificate", cert.Attributes.CertificateContent)
				if err != nil {
					return reportPartial(fmt.Errorf("decode certificate: %w", err))
				}
				if err := writeBinaryFile(certPath, certContent); err != nil {
					return reportPartial(fmt.Errorf("write certificate: %w", err))
				}
				result.CertificateFiles = append(result.CertificateFiles, certPath)
			}
			if createdFlag {
				applyCreatedIdentity(result, createdIdentity, createdFlag)
				metadataPath := filepath.Join(outputDir, "profiles.json")
				certificateID := ""
				if len(result.CertificateIDs) > 0 {
					certificateID = result.CertificateIDs[0]
				}
				if err := writeSigningProfilesMetadata(metadataPath, signingProfilesMetadata{
					CertificateID:     certificateID,
					CertificateSHA256: createdIdentity.CertificateSHA256,
					P12Path:           createdIdentity.P12Path,
					PrivateKeyPath:    createdIdentity.PrivateKeyPath,
					ProfilePath:       profilePath,
				}); err != nil {
					return reportPartial(fmt.Errorf("write profiles.json: %w", err))
				}
				result.ProfilesMetadataPath = metadataPath
			}

			return emit()
		},
	}
}

// errSigningFetchDryRun stops a dry run at the last step before a change.
var errSigningFetchDryRun = errors.New("dry run")

func reportSigningFetchDryRun(d *shared.Deps, bundleID string, lifecycle *asc.SigningSyncProfileLifecycle, certificateIDs []string, forCertificate bool) {
	matched := "devices"
	if forCertificate {
		matched = "certificate"
	}
	if lifecycle.Action == asc.SigningSyncLifecycleCertificateReplaced {
		leftover := ""
		if lifecycle.TemporaryProfileID != "" {
			leftover = fmt.Sprintf(" and delete temporary profile %s (%q) of an interrupted replacement", lifecycle.TemporaryProfileID, lifecycle.TemporaryProfileName)
		}
		fmt.Fprintf(d.IO.ErrOut, "Dry run: would replace profile %s (%q) for %s with a same-name profile that has certificate %s%s; nothing was deleted, created, or written\n", lifecycle.ReplacedProfileID, lifecycle.ReplacedProfileName, bundleID, strings.Join(certificateIDs, ", "), leftover)
		return
	}
	if lifecycle.TemporaryProfileID != "" {
		step := fmt.Sprintf("replace profile %s (%d device(s) added, %d removed)", lifecycle.ReplacedProfileID, len(lifecycle.DevicesAdded), len(lifecycle.DevicesRemoved))
		if lifecycle.Action == asc.SigningSyncLifecycleUnchanged {
			step = fmt.Sprintf("keep profile %s, whose %s need no change,", lifecycle.ProfileID, matched)
		}
		fmt.Fprintf(d.IO.ErrOut, "Dry run: would %s for %s and delete temporary profile %s (%q) of an interrupted replacement; nothing was deleted, created, or written\n", step, bundleID, lifecycle.TemporaryProfileID, lifecycle.TemporaryProfileName)
		return
	}
	switch lifecycle.Action {
	case asc.SigningFetchLifecycleCreated:
		if forCertificate {
			fmt.Fprintf(d.IO.ErrOut, "Dry run: would create a profile for %s with certificate %s; nothing was deleted, created, or written\n", bundleID, strings.Join(certificateIDs, ", "))
			return
		}
		fmt.Fprintf(d.IO.ErrOut, "Dry run: would create a profile for %s with %d device(s); nothing was deleted, created, or written\n", bundleID, len(lifecycle.DevicesAdded))
	case asc.SigningSyncLifecycleUnchanged:
		fmt.Fprintf(d.IO.ErrOut, "Dry run: the %s of profile %s for %s already match; nothing would change\n", matched, lifecycle.ProfileID, bundleID)
	default:
		fmt.Fprintf(d.IO.ErrOut, "Dry run: would replace profile %s for %s (%d device(s) added, %d removed); nothing was deleted, created, or written\n", lifecycle.ReplacedProfileID, bundleID, len(lifecycle.DevicesAdded), len(lifecycle.DevicesRemoved))
	}
}

type matchedSigningFetchOptions struct {
	ProfileType     string
	OutputDir       string
	CertificateType string
	DeviceIDs       []string
	AllDevices      bool
	CreateMissing   bool
	MinimumValidity time.Duration
	DeleteStale     bool
	DryRun          bool
	PrepareOutput   func() error
}

// writtenSigningFile is a file this run created, kept so a failed target can
// remove exactly what it wrote.
type writtenSigningFile struct {
	path string
	data []byte
}

// fetchMatchedSigningBundles fetches one profile per matched bundle ID. Each
// target gets its own request timeout. A certificate shared by several
// targets is written once and reported for every target that uses it. A
// target that fails removes only the files it created, never a shared
// certificate an earlier target already wrote.
func fetchMatchedSigningBundles(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	bundleIDs []asc.Resource[asc.BundleIDAttributes],
	opts matchedSigningFetchOptions,
) (*asc.SigningFetchBatchResult, error) {
	batch := &asc.SigningFetchBatchResult{
		MatchedBundleIDs: make([]string, 0, len(bundleIDs)),
		Results:          make([]asc.SigningFetchResult, 0, len(bundleIDs)),
	}
	identifiers := make([]string, 0, len(bundleIDs))
	for _, item := range bundleIDs {
		identifiers = append(identifiers, strings.TrimSpace(item.Attributes.Identifier))
	}
	batch.MatchedBundleIDs = append(batch.MatchedBundleIDs, identifiers...)

	stale := make([]*asc.SigningFetchStaleProfiles, len(bundleIDs))
	if opts.DeleteStale {
		done, err := deleteMatchedStaleProfiles(ctx, d, client, bundleIDs, identifiers, opts, stale, batch)
		if done || err != nil {
			return batch, err
		}
	}

	writtenCertificates := make(map[string]string)
	for i, item := range bundleIDs {
		result, err := fetchMatchedSigningBundle(ctx, d, client, item, identifiers[i], opts, writtenCertificates)
		if err != nil {
			failure := asc.SigningFetchBatchFailure{BundleID: identifiers[i], Error: err.Error(), StaleProfiles: stale[i]}
			if result != nil {
				failure.ProfileID = result.ProfileID
				failure.ProfileCreationState = result.ProfileCreationState
			}
			batch.Failures = append(batch.Failures, failure)
			continue
		}
		result.StaleProfiles = stale[i]
		batch.Results = append(batch.Results, *result)
	}
	if len(batch.Failures) > 0 {
		return batch, fmt.Errorf("signing fetch: %d of %d bundle ID(s) failed", len(batch.Failures), len(bundleIDs))
	}
	return batch, nil
}

// deleteMatchedStaleProfiles applies --delete-stale-profiles to every matched
// bundle ID. Every target is planned before anything is deleted. A dry run
// records the plans and stops. If any deletion fails, every target is
// reported as a failure with its receipt and nothing is fetched or created.
// done reports that the batch is complete and must not continue to fetch.
func deleteMatchedStaleProfiles(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	bundleIDs []asc.Resource[asc.BundleIDAttributes],
	identifiers []string,
	opts matchedSigningFetchOptions,
	stale []*asc.SigningFetchStaleProfiles,
	batch *asc.SigningFetchBatchResult,
) (bool, error) {
	for i, item := range bundleIDs {
		planCtx, cancel := d.Timeout(ctx)
		planned, err := findStaleSigningProfiles(planCtx, client, item.ID, opts.ProfileType, d.Now)
		cancel()
		if err != nil {
			batch.Failures = append(batch.Failures, asc.SigningFetchBatchFailure{BundleID: identifiers[i], Error: fmt.Sprintf("list stale profiles: %v", err)})
			return true, fmt.Errorf("signing fetch: list stale profiles for %s: %w; nothing was deleted", identifiers[i], err)
		}
		stale[i] = &asc.SigningFetchStaleProfiles{DryRun: opts.DryRun, Planned: planned, Deleted: []asc.SigningStaleProfile{}}
	}
	if opts.DryRun {
		for i, item := range bundleIDs {
			batch.Results = append(batch.Results, asc.SigningFetchResult{
				BundleID:         identifiers[i],
				BundleIDResource: item.ID,
				ProfileType:      opts.ProfileType,
				OutputPath:       opts.OutputDir,
				StaleProfiles:    stale[i],
			})
		}
		return true, nil
	}
	for _, plan := range stale {
		if len(plan.Planned) == 0 {
			continue
		}
		// Check the output directory before the irreversible deletions.
		if err := opts.PrepareOutput(); err != nil {
			batch.Failures = append(batch.Failures, asc.SigningFetchBatchFailure{BundleID: identifiers[0], Error: err.Error()})
			return true, fmt.Errorf("signing fetch: %w; no stale profiles were deleted", err)
		}
		break
	}
	failed, planned := 0, 0
	for i := range bundleIDs {
		deleteCtx, cancel := d.Timeout(ctx)
		deleteStaleSigningProfiles(deleteCtx, client, stale[i])
		cancel()
		failed += len(stale[i].Failed)
		planned += len(stale[i].Planned)
	}
	if failed == 0 {
		return false, nil
	}
	for i := range bundleIDs {
		message := "not fetched: stale profile deletion failed for another bundle ID"
		if count := len(stale[i].Failed); count > 0 {
			message = fmt.Sprintf("failed to delete %d stale profile(s)", count)
		}
		batch.Failures = append(batch.Failures, asc.SigningFetchBatchFailure{BundleID: identifiers[i], Error: message, StaleProfiles: stale[i]})
	}
	return true, fmt.Errorf("signing fetch: failed to delete %d of %d stale profile(s); nothing was fetched or created", failed, planned)
}

func batchStalePlanned(batch *asc.SigningFetchBatchResult) int {
	total := 0
	for _, result := range batch.Results {
		if result.StaleProfiles != nil {
			total += len(result.StaleProfiles.Planned)
		}
	}
	return total
}

func fetchMatchedSigningBundle(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	item asc.Resource[asc.BundleIDAttributes],
	identifier string,
	opts matchedSigningFetchOptions,
	writtenCertificates map[string]string,
) (*asc.SigningFetchResult, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	// Certificates written for an earlier target are reused, so only the
	// remaining ones must be free before a profile is created or written.
	preflight := func(profileName, profileID string, certificates []asc.Resource[asc.CertificateAttributes]) error {
		if err := opts.PrepareOutput(); err != nil {
			return err
		}
		pending := make([]asc.Resource[asc.CertificateAttributes], 0, len(certificates))
		for _, certificate := range certificates {
			if _, ok := writtenCertificates[certificate.ID]; !ok {
				pending = append(pending, certificate)
			}
		}
		return ensureOutputPathsAreFree(signingOutputPaths(opts.OutputDir, profileName, profileID, opts.ProfileType, pending))
	}

	progress := &signingAssetsProgress{}
	profile, certs, created, err := resolveSigningAssets(requestCtx, client, signingAssetsOptions{
		Now:                d.Now,
		BundleIDResourceID: item.ID,
		BundleIdentifier:   identifier,
		ProfileType:        opts.ProfileType,
		CertificateType:    opts.CertificateType,
		DeviceIDs:          opts.DeviceIDs,
		AllDevices:         opts.AllDevices,
		CreateMissing:      opts.CreateMissing,
		Progress:           progress,
		BeforeCreate: func(plan profileCreatePlan) error {
			return preflight(plan.ProfileName, "", plan.Certificates)
		},
		MinimumCertificateValidity: opts.MinimumValidity,
	})
	if err != nil {
		if progress.ProfileCreateAttempted {
			// The create request may have reached App Store Connect.
			return &asc.SigningFetchResult{BundleID: identifier, ProfileCreationState: "unknown"}, err
		}
		return nil, err
	}
	result := &asc.SigningFetchResult{
		BundleID:         identifier,
		BundleIDResource: item.ID,
		ProfileType:      opts.ProfileType,
		ProfileID:        profile.Data.ID,
		CertificateIDs:   extractIDs(certs.Data),
		OutputPath:       opts.OutputDir,
		Created:          created,
	}
	if created {
		result.ProfileCreationState = "created"
	}
	// Once a profile exists, failures still return the result so the batch
	// receipt can report the profile this run created.
	partial := func(cause error) (*asc.SigningFetchResult, error) {
		if created {
			return result, cause
		}
		return nil, cause
	}
	fail := func(written []writtenSigningFile, cause error) error {
		if cleanupErr := removeWrittenSigningFiles(opts.OutputDir, written); cleanupErr != nil {
			return errors.Join(cause, fmt.Errorf("remove partial files: %w", cleanupErr))
		}
		return cause
	}
	if err := preflight(profile.Data.Attributes.Name, profile.Data.ID, certs.Data); err != nil {
		return partial(err)
	}
	profilePath := profileOutputPath(opts.OutputDir, profile.Data.Attributes.Name, profile.Data.ID, opts.ProfileType)
	profileContent, err := decodeBase64Content("profile", profile.Data.Attributes.ProfileContent)
	if err != nil {
		return partial(fmt.Errorf("decode profile: %w", err))
	}
	if err := shared.WriteProfileFile(profilePath, profileContent); err != nil {
		return partial(fmt.Errorf("write profile: %w", err))
	}
	result.ProfileFile = profilePath
	written := []writtenSigningFile{{path: profilePath, data: profileContent}}
	newCertificates := make(map[string]string)
	for _, cert := range certs.Data {
		if path, ok := writtenCertificates[cert.ID]; ok {
			result.CertificateFiles = append(result.CertificateFiles, path)
			continue
		}
		certPath := certificateOutputPath(opts.OutputDir, cert)
		certContent, err := decodeBase64Content("certificate", cert.Attributes.CertificateContent)
		if err != nil {
			result.ProfileFile, result.CertificateFiles = "", nil
			return partial(fail(written, fmt.Errorf("decode certificate: %w", err)))
		}
		if err := writeBinaryFile(certPath, certContent); err != nil {
			result.ProfileFile, result.CertificateFiles = "", nil
			return partial(fail(written, fmt.Errorf("write certificate: %w", err)))
		}
		written = append(written, writtenSigningFile{path: certPath, data: certContent})
		newCertificates[cert.ID] = certPath
		result.CertificateFiles = append(result.CertificateFiles, certPath)
	}
	for id, path := range newCertificates {
		writtenCertificates[id] = path
	}
	return result, nil
}

// removeWrittenSigningFiles removes files this run created beneath outputDir
// through a rooted handle, and only while their content is unchanged.
func removeWrittenSigningFiles(outputDir string, files []writtenSigningFile) error {
	if len(files) == 0 {
		return nil
	}
	absoluteDir, err := filepath.Abs(outputDir)
	if err != nil {
		return err
	}
	root, err := rootfs.New(absoluteDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var errs []error
	for _, written := range files {
		absolutePath, err := filepath.Abs(written.path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		name, err := filepath.Rel(absoluteDir, absolutePath)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		file, err := root.OpenFile(name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		info, statErr := file.Stat()
		data, readErr := io.ReadAll(io.LimitReader(file, int64(len(written.data))+1))
		closeErr := file.Close()
		if statErr != nil || readErr != nil || closeErr != nil {
			errs = append(errs, errors.Join(statErr, readErr, closeErr))
			continue
		}
		if !bytes.Equal(data, written.data) {
			errs = append(errs, fmt.Errorf("%s changed after it was written; leaving it in place", written.path))
			continue
		}
		if err := root.RemoveFileIfSame(name, info, data); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func validateBundleIDMatchesApp(ctx context.Context, client *asc.Client, appID, bundleID string) error {
	app, err := client.GetApp(ctx, appID)
	if err != nil {
		return fmt.Errorf("fetch app: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(app.Data.Attributes.BundleID), strings.TrimSpace(bundleID)) {
		return fmt.Errorf("bundle ID %s does not match app %s (expected %s)", bundleID, appID, app.Data.Attributes.BundleID)
	}
	return nil
}

// bundleIdentifierMatches reports whether candidate is parent itself or, with
// matchExtensions, a dotted descendant such as parent.widget. Wildcard
// identifiers are never expanded or matched as extensions.
func bundleIdentifierMatches(parent, candidate string, matchExtensions bool) bool {
	parent = strings.TrimSpace(parent)
	candidate = strings.TrimSpace(candidate)
	if parent == "" || candidate == "" {
		return false
	}
	if strings.EqualFold(parent, candidate) {
		return true
	}
	if !matchExtensions || strings.Contains(parent, "*") || strings.Contains(candidate, "*") {
		return false
	}
	return strings.HasPrefix(strings.ToLower(candidate), strings.ToLower(parent)+".")
}

// listSigningBundleIDs returns the exact bundle ID first, followed by its
// registered extension bundle IDs when matchExtensions is set. App Store
// Connect's filter[identifier] is a prefix/substring match, so the filtered
// list is read in full and narrowed client-side to the exact identifier and
// its dotted descendants. An identifier registered on several platforms
// resolves to the bundle ID that profileType can sign, and extensions that
// profileType cannot sign are skipped.
func listSigningBundleIDs(ctx context.Context, client *asc.Client, identifier, profileType string, matchExtensions bool) ([]asc.Resource[asc.BundleIDAttributes], error) {
	platforms := signingBundleIDPlatforms(profileType)
	if !matchExtensions || strings.Contains(identifier, "*") {
		exact, err := shared.FindUniqueBundleID(ctx, client, identifier, "", platforms...)
		if err != nil {
			return nil, err
		}
		return []asc.Resource[asc.BundleIDAttributes]{exact.Data}, nil
	}

	var exact []asc.Resource[asc.BundleIDAttributes]
	extensions := make(map[string][]asc.Resource[asc.BundleIDAttributes])
	var extensionOrder []string
	seen := make(map[string]struct{})
	var nextGuard asc.NextPageGuard
	next := ""
	page := 1
	for {
		opts := []asc.BundleIDsOption{asc.WithBundleIDsFilterIdentifier(identifier), asc.Limit[asc.BundleIDsOption](200)}
		if next != "" {
			opts = []asc.BundleIDsOption{asc.NextURL[asc.BundleIDsOption](next)}
		}
		resp, err := client.GetBundleIDs(ctx, opts...)
		if err != nil {
			return nil, err
		}
		for _, item := range resp.Data {
			if _, exists := seen[item.ID]; exists {
				continue
			}
			candidate := strings.TrimSpace(item.Attributes.Identifier)
			switch {
			case strings.EqualFold(candidate, strings.TrimSpace(identifier)):
				exact = append(exact, item)
			case bundleIdentifierMatches(identifier, candidate, true):
				key := strings.ToLower(candidate)
				if _, exists := extensions[key]; !exists {
					extensionOrder = append(extensionOrder, key)
				}
				extensions[key] = append(extensions[key], item)
			default:
				continue
			}
			seen[item.ID] = struct{}{}
		}
		if strings.TrimSpace(resp.Links.Next) == "" {
			break
		}
		if err := nextGuard.Check(page+1, resp.Links.Next); err != nil {
			return nil, fmt.Errorf("list bundle IDs %w", err)
		}
		page++
		next = resp.Links.Next
	}
	if len(exact) == 0 {
		return nil, fmt.Errorf("bundle ID not found: %s", identifier)
	}
	selected, err := shared.SelectUniqueBundleID(identifier, "", exact, platforms...)
	if err != nil {
		return nil, err
	}
	matched := []asc.Resource[asc.BundleIDAttributes]{selected}
	for _, key := range extensionOrder {
		extension, err := shared.SelectUniqueBundleID(extensions[key][0].Attributes.Identifier, "", extensions[key], platforms...)
		var platformErr *shared.BundleIDPlatformError
		if errors.As(err, &platformErr) {
			continue
		}
		if err != nil {
			return nil, err
		}
		matched = append(matched, extension)
	}
	return matched, nil
}

// signingBundleIDPlatforms returns the bundle ID platforms a profileType can
// sign. iOS, tvOS, and Mac Catalyst profiles use iOS App IDs.
func signingBundleIDPlatforms(profileType string) []asc.BundleIDPlatform {
	profileType = strings.ToUpper(strings.TrimSpace(profileType))
	switch {
	case strings.HasPrefix(profileType, "MAC_APP_"):
		return []asc.BundleIDPlatform{asc.BundleIDPlatformMacOS, asc.BundleIDPlatformUniversal}
	case strings.HasPrefix(profileType, "IOS_"), strings.HasPrefix(profileType, "TVOS_"), strings.HasPrefix(profileType, "MAC_CATALYST_"):
		return []asc.BundleIDPlatform{asc.BundleIDPlatformIOS, asc.BundleIDPlatformUniversal}
	default:
		return nil
	}
}

func findCertificates(ctx context.Context, client *asc.Client, profileType, certType string) (*asc.CertificatesResponse, error) {
	certType = strings.TrimSpace(certType)
	if certType == "" {
		inferred, err := inferCertificateType(profileType)
		if err != nil {
			return nil, err
		}
		certType = inferred
	}

	var (
		all   []asc.Resource[asc.CertificateAttributes]
		links asc.Links
		next  string
	)
	page := 1
	var nextGuard asc.NextPageGuard
	for {
		resp, err := client.GetCertificates(
			ctx,
			asc.WithCertificatesFilterType(certType),
			asc.Limit[asc.CertificatesOption](200),
			asc.NextURL[asc.CertificatesOption](next),
		)
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		links = resp.Links
		if strings.TrimSpace(resp.Links.Next) == "" {
			break
		}
		if err := nextGuard.Check(page+1, resp.Links.Next); err != nil {
			return nil, err
		}
		page++
		next = resp.Links.Next
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("no certificates found for type %s", certType)
	}
	return &asc.CertificatesResponse{Data: all, Links: links}, nil
}

type signingAssetsOptions struct {
	BundleIDResourceID string
	BundleIdentifier   string
	ProfileType        string
	CertificateType    string
	DeviceIDs          []string
	// DevicesListed says that DeviceIDs come from the enabled device list, not
	// from the user, so they need no check.
	DevicesListed            bool
	CreateMissing            bool
	CreateMissingCertificate bool
	CertificateCreate        signingCertificateCreateRequest
	CreatedIdentity          *createdSigningIdentity
	CertificateFallback      *asc.Resource[asc.CertificateAttributes]
	CreatedCertificate       *asc.Resource[asc.CertificateAttributes]
	AfterCertificateCreate   func(createdSigningIdentity) error
	BeforeCertificateCreate  func(profileCreatePlan) error
	Progress                 *signingAssetsProgress
	BeforeCreate             func(profileCreatePlan) error
	CreateContext            func() (context.Context, context.CancelFunc)
	CertificateFilter        func(asc.Resource[asc.CertificateAttributes]) bool
	Now                      func() time.Time
	// RenewExpired replaces the most recently expired profile of ProfileType
	// with a same-name profile when no active profile resolves.
	RenewExpired bool
	// ForceForNewDevices replaces a resolved device profile whose devices
	// differ from DeviceIDs or, when DeviceIDs is empty, from the enabled
	// devices that belong in ProfileType.
	ForceForNewDevices bool
	// ForceForNewCertificate replaces an active profile that lacks the matching
	// certificate with the latest expiration date.
	ForceForNewCertificate bool
	// IncludeMacDevices adds enabled Apple silicon Macs to the enabled device
	// set used by ForceForNewDevices for iOS profiles.
	IncludeMacDevices bool
	// AllDevices uses every enabled device ProfileType accepts when a profile
	// is created and DeviceIDs is empty.
	AllDevices bool
	// MinimumCertificateValidity treats certificates that expire within this
	// duration of Now as expired.
	MinimumCertificateValidity time.Duration
	// Stderr receives warnings, such as a created certificate that expires
	// within MinimumCertificateValidity.
	Stderr io.Writer
}

// profileCreatePlan describes the profile that is about to be created so callers
// can fail before App Store Connect is mutated.
type profileCreatePlan struct {
	ProfileName  string
	Certificates []asc.Resource[asc.CertificateAttributes]
	// ProfileCertificates are the certificates the new profile embeds:
	// Certificates and any others the replaced profile had.
	ProfileCertificates []asc.Resource[asc.CertificateAttributes]
	// Replaced are the profiles that the new one replaces: the old profile and
	// what an interrupted replacement left behind.
	Replaced []asc.Resource[asc.ProfileAttributes]
}

type signingAssetsProgress struct {
	Certificates           []asc.Resource[asc.CertificateAttributes]
	ProfileCreateAttempted bool
	// Lifecycle reports how a replacement option treated an
	// existing profile. It is set before any replacement mutation so partial
	// receipts can describe it.
	Lifecycle *asc.SigningSyncProfileLifecycle
	// PlannedDevices are the devices resolved for a profile that is created.
	PlannedDevices []string
	// ReplacementAttempted is true once a write that replaces a profile was
	// requested. ProfileCreateAttempted covers the same-name profile only.
	ReplacementAttempted bool
}

var errNoMatchingProfileCertificates = errors.New("profile has no matching associated certificates")

// errProfileCertificatesUnusable marks a profile whose certificates have the
// requested type but are all inactive or expired.
var errProfileCertificatesUnusable = fmt.Errorf("%w", errNoMatchingProfileCertificates)

func resolveSigningAssets(ctx context.Context, client *asc.Client, options signingAssetsOptions) (*asc.ProfileResponse, *asc.CertificatesResponse, bool, error) {
	certificateType, err := resolveSigningCertificateTypes(options.ProfileType, options.CertificateType)
	if err != nil {
		return nil, nil, false, err
	}
	certificateType = signingCertificateTypesForClient(client, options.CertificateType, certificateType)

	now := options.Now()
	profileName := profileCreateNameForTarget(options.ProfileType, options.BundleIdentifier, now)
	certificateCutoff := func() time.Time { return options.Now().Add(options.MinimumCertificateValidity) }

	profiles, err := findActiveProfiles(ctx, client, options.BundleIDResourceID, options.ProfileType, options.Now)
	if err != nil {
		return nil, nil, false, err
	}
	profiles, standbys := separateStandbyProfiles(profiles, options.ProfileType)
	var (
		desiredDevices  []string
		desiredResolved bool
	)
	resolveDesiredDevices := func() ([]string, error) {
		if desiredResolved {
			return desiredDevices, nil
		}
		if len(options.DeviceIDs) > 0 {
			ids := uniqueSortedSigningSyncStrings(options.DeviceIDs)
			if options.ForceForNewDevices && !options.DevicesListed {
				if err := checkProfileDeviceIDs(ctx, client, options.ProfileType, ids); err != nil {
					return nil, err
				}
			}
			desiredDevices = ids
		} else {
			ids, listErr := listEnabledProfileDeviceIDs(ctx, client, options.ProfileType, options.IncludeMacDevices)
			if listErr != nil {
				return nil, listErr
			}
			desiredDevices = ids
		}
		desiredResolved = true
		return desiredDevices, nil
	}

	replaces := options.ForceForNewDevices || options.ForceForNewCertificate || options.RenewExpired
	var certificateMatchErr, unreadableProfileErr error
	// outdated is the active profile that ForceForNewCertificate replaces, and
	// newest the certificate it lacks, when that is known.
	var outdated *asc.Resource[asc.ProfileAttributes]
	var newest *asc.Resource[asc.CertificateAttributes]
	for _, profileResource := range profiles {
		profile := &asc.ProfileResponse{Data: profileResource}
		certificates, err := findProfileCertificates(ctx, client, profile.Data.ID, certificateType, certificateCutoff, options.MinimumCertificateValidity > 0)
		if err == nil {
			certificates.Data = filterSigningCertificates(certificates.Data, options.CertificateFilter)
			if len(certificates.Data) == 0 {
				certificateMatchErr = fmt.Errorf("profile %s has no associated certificate matching the local signing identity: %w", profile.Data.ID, errNoMatchingProfileCertificates)
				if outdated == nil {
					outdated = &profile.Data
				}
				continue
			}
			if options.ForceForNewCertificate {
				if newest, err = newestSigningCertificate(ctx, client, options, certificateType, certificateCutoff()); err != nil {
					return nil, nil, false, err
				}
			}
			var associated []asc.Resource[asc.CertificateAttributes]
			if replaces {
				// A replacement keeps every valid certificate, also those of
				// types that were not requested.
				associated, _, err = listProfileCertificates(ctx, client, profile.Data.ID)
				if err != nil {
					return nil, nil, false, fmt.Errorf("list certificates of profile %s: %w", profile.Data.ID, err)
				}
				validAt := options.Now()
				if options.ForceForNewCertificate {
					validAt = certificateCutoff()
				}
				associated = usableProfileCertificates(associated, validAt, false)
				if _, _, interrupted := parseStandbyProfileName(profileResource.Attributes.Name, options.ProfileType); interrupted {
					owned, err := ownsReplacedProfile(ctx, client, options, profileResource)
					if err != nil {
						replacedID, _, _ := parseStandbyProfileName(profileResource.Attributes.Name, options.ProfileType)
						return nil, nil, false, fmt.Errorf("profile %s, which the name of profile %s (%q) says it replaces, could not be checked: %w", replacedID, profileResource.ID, profileResource.Attributes.Name, err)
					}
					if owned {
						if newest != nil {
							certificates = &asc.CertificatesResponse{Data: []asc.Resource[asc.CertificateAttributes]{*newest}}
							associated = profileCertificatesWith(*newest, associated, options.ProfileType)
						}
						return finishStandbyReplacement(ctx, client, options, profileResource, certificates, associated, resolveDesiredDevices)
					}
				}
			}
			if newest != nil && !slices.Contains(extractIDs(associated), newest.ID) {
				outdated = &profile.Data
				break
			}
			var leftovers []asc.Resource[asc.ProfileAttributes]
			if replaces {
				leftovers = ownedLeftoverStandbys(ctx, client, options, profileResource, standbys)
			}
			if options.ForceForNewDevices {
				return refreshSigningProfileDevices(ctx, client, options, profile, certificates, associated, leftovers, resolveDesiredDevices)
			}
			if options.RenewExpired || options.ForceForNewCertificate {
				lifecycle := &asc.SigningSyncProfileLifecycle{Action: asc.SigningSyncLifecycleUnchanged, ProfileID: profile.Data.ID}
				if options.Progress != nil {
					options.Progress.Lifecycle = lifecycle
				}
				if err := settleLeftovers(ctx, client, options, profileResource, certificates.Data, associated, leftovers, lifecycle); err != nil {
					return nil, nil, false, err
				}
			}
			return profile, certificates, false, nil
		}
		if asc.IsNotFound(err) {
			if unreadableProfileErr == nil {
				unreadableProfileErr = fmt.Errorf("profile %s is listed as active, but App Store Connect cannot find its certificates; use --create-missing to create a new profile: %w", profile.Data.ID, err)
			}
			continue
		}
		if !errors.Is(err, errNoMatchingProfileCertificates) {
			return nil, nil, false, err
		}
		certificateMatchErr = err
		if outdated == nil {
			outdated = &profile.Data
		}
	}

	var replacement *profileReplacement
	replacesCertificate := options.ForceForNewCertificate && outdated != nil
	if replacesCertificate {
		if replacedID, _, isStandby := parseStandbyProfileName(outdated.Attributes.Name, options.ProfileType); isStandby {
			owned, err := ownsReplacedProfile(ctx, client, options, *outdated)
			if err != nil {
				return nil, nil, false, fmt.Errorf("profile %s, which the name of profile %s (%q) says it replaces, could not be checked: %w", replacedID, outdated.ID, outdated.Attributes.Name, err)
			}
			if newest, err = newestSigningCertificate(ctx, client, options, certificateType, certificateCutoff()); err != nil {
				return nil, nil, false, err
			}
			if owned && newest == nil {
				return nil, nil, false, fmt.Errorf("profile %s (%q) is the temporary copy of an interrupted replacement, and no usable certificate matches to finish it; keep the profile and run the same command again when there is one", outdated.ID, outdated.Attributes.Name)
			}
			if owned {
				associated, _, err := listProfileCertificates(ctx, client, outdated.ID)
				if err != nil {
					return nil, nil, false, fmt.Errorf("list certificates of profile %s: %w", outdated.ID, err)
				}
				associated = profileCertificatesWith(*newest, usableProfileCertificates(associated, certificateCutoff(), false), options.ProfileType)
				return finishStandbyReplacement(ctx, client, options, *outdated, &asc.CertificatesResponse{Data: []asc.Resource[asc.CertificateAttributes]{*newest}}, associated, resolveDesiredDevices)
			}
			return nil, nil, false, fmt.Errorf("profile %s (%q) was not replaced, although its certificate differs: its name says that it is a temporary copy of profile %s; check it with asc profiles view --id %q, and if nothing uses it, delete it with asc profiles delete --id %q --confirm and run the same command again with --create-missing", outdated.ID, outdated.Attributes.Name, replacedID, outdated.ID, outdated.ID)
		}
		replacement = &profileReplacement{
			Profile: *outdated,
			Lifecycle: &asc.SigningSyncProfileLifecycle{
				Action:              asc.SigningSyncLifecycleCertificateReplaced,
				ReplacedProfileID:   outdated.ID,
				ReplacedProfileName: outdated.Attributes.Name,
			},
		}
		if strings.TrimSpace(outdated.Attributes.Name) != "" {
			profileName = outdated.Attributes.Name
		}
	}
	// Renewal applies only when no active, unexpired profile of the type
	// exists. An active profile whose certificates do not match keeps its
	// mismatch error instead of gaining an unrelated renewed sibling.
	if options.RenewExpired && len(profiles) == 0 {
		expired, err := findLatestExpiredProfile(ctx, client, options.BundleIDResourceID, options.ProfileType, options.Now)
		if err != nil {
			return nil, nil, false, fmt.Errorf("find expired profiles: %w", err)
		}
		if expired != nil {
			replacement = &profileReplacement{
				Profile: *expired,
				Lifecycle: &asc.SigningSyncProfileLifecycle{
					Action:                 asc.SigningSyncLifecycleRenewed,
					ReplacedProfileID:      expired.ID,
					ReplacedProfileName:    expired.Attributes.Name,
					ReplacedExpirationDate: expired.Attributes.ExpirationDate,
				},
			}
			if name := strings.TrimSpace(expired.Attributes.Name); name != "" {
				profileName = expired.Attributes.Name
			}
		}
	}

	if !options.CreateMissing && replacement == nil {
		if certificateMatchErr != nil {
			if isDirectDistributionProfile(options.ProfileType) && errors.Is(certificateMatchErr, errProfileCertificatesUnusable) {
				certificateMatchErr = fmt.Errorf("%w; a Developer ID profile outlives its certificate, so use --create-missing to create a new profile with a current certificate", certificateMatchErr)
			}
			if days := int(options.MinimumCertificateValidity / (24 * time.Hour)); days > 0 {
				return nil, nil, false, fmt.Errorf("%w; certificates must stay valid for at least %d more days (--minimum-validity-days)", certificateMatchErr, days)
			}
			return nil, nil, false, certificateMatchErr
		}
		if unreadableProfileErr != nil {
			return nil, nil, false, unreadableProfileErr
		}
		return nil, nil, false, fmt.Errorf(
			"no active %s profile found for bundle ID %s; use --create-missing to create one",
			options.ProfileType,
			options.BundleIdentifier,
		)
	}

	deviceIDs := options.DeviceIDs
	if isDeviceProfileType(options.ProfileType) && (options.ForceForNewDevices || options.AllDevices || replacement != nil) {
		if options.ForceForNewDevices || (options.AllDevices && !replacesCertificate) {
			desired, err := resolveDesiredDevices()
			if err != nil {
				return nil, nil, false, err
			}
			deviceIDs = desired
			if options.Progress != nil {
				options.Progress.PlannedDevices = desired
			}
		}
		if replacement != nil {
			current, err := listProfileDevices(ctx, client, replacement.Profile.ID)
			if err != nil {
				return nil, nil, false, err
			}
			if replacesCertificate || (!options.ForceForNewDevices && len(options.DeviceIDs) == 0) {
				deviceIDs = deviceResourceIDs(current, true)
				if len(deviceIDs) == 0 {
					if replacesCertificate {
						return nil, nil, false, fmt.Errorf("profile %s was not replaced: it has no enabled devices to keep", replacement.Profile.ID)
					}
					return nil, nil, false, fmt.Errorf("expired profile %s has no enabled devices to renew; pass --device or --force-for-new-devices", replacement.Profile.ID)
				}
			}
			replacement.Lifecycle.DevicesAdded, replacement.Lifecycle.DevicesRemoved = diffDeviceIDs(deviceResourceIDs(current, false), uniqueSortedSigningSyncStrings(deviceIDs))
		}
	}
	if replacement != nil && options.Progress != nil {
		options.Progress.Lifecycle = replacement.Lifecycle
	}

	certificates, err := findCertificates(ctx, client, options.ProfileType, certificateType)
	if err != nil && (!options.CreateMissingCertificate || !noSigningCertificates(err)) {
		return nil, nil, false, err
	}
	if certificates == nil {
		certificates = &asc.CertificatesResponse{}
	}
	if options.CertificateFallback != nil && options.CertificateFallback.ID != "" {
		seen := false
		for _, certificate := range certificates.Data {
			if certificate.ID == options.CertificateFallback.ID {
				seen = true
				break
			}
		}
		if !seen {
			certificates.Data = append(certificates.Data, *options.CertificateFallback)
		}
	}
	fetched := certificates.Data
	certificates.Data = filterSigningCertificates(certificates.Data, options.CertificateFilter)
	if options.CertificateFilter != nil && len(fetched) > 0 && len(certificates.Data) == 0 {
		return nil, nil, false, errors.New("no App Store Connect certificate matches the local signing identity or requested --identity-sha256")
	}
	eligible := certificatesForProfileCreation(certificates.Data, options.ProfileType, certificateCutoff())
	if fallback := options.CertificateFallback; len(eligible) == 0 && fallback != nil && fallback.ID != "" {
		// A certificate this run created is reused even inside the window,
		// so a later target does not issue another.
		eligible = certificatesForProfileCreation(filterSigningCertificates([]asc.Resource[asc.CertificateAttributes]{*fallback}, options.CertificateFilter), options.ProfileType, options.Now())
	}
	certificates.Data = eligible
	if len(certificates.Data) == 0 {
		if !options.CreateMissingCertificate {
			if days := int(options.MinimumCertificateValidity / (24 * time.Hour)); days > 0 {
				return nil, nil, false, fmt.Errorf(
					"no active certificates valid for at least %d more days available to create %s profile",
					days, options.ProfileType,
				)
			}
			return nil, nil, false, fmt.Errorf(
				"no active, unexpired certificates available to create %s profile",
				options.ProfileType,
			)
		}
		primaryType, typeErr := primarySigningCertificateType(options.ProfileType, options.CertificateType)
		if typeErr != nil {
			return nil, nil, false, typeErr
		}
		if lifetime, known := signingCertificateLifetime(fetched, primaryType); known && options.MinimumCertificateValidity >= lifetime {
			return nil, nil, false, fmt.Errorf(
				"--minimum-validity-days %d is at least the %d-day lifetime of a new %s certificate; lower it",
				int(options.MinimumCertificateValidity/(24*time.Hour)), int(lifetime/(24*time.Hour)), primaryType,
			)
		}
		// Read-only mode refuses the request, so refuse before a private key is
		// written for a certificate that cannot exist.
		if err := readonly.Check(ctx, http.MethodPost, "/v1/certificates"); err != nil {
			return nil, nil, false, fmt.Errorf("create certificate: %w", err)
		}
		if options.BeforeCertificateCreate != nil {
			plan := profileCreatePlan{ProfileName: profileName}
			if replacement != nil {
				plan.Replaced = []asc.Resource[asc.ProfileAttributes]{replacement.Profile}
			}
			if err := options.BeforeCertificateCreate(plan); err != nil {
				return nil, nil, false, fmt.Errorf("preflight before creating certificate: %w", err)
			}
		}
		request := options.CertificateCreate
		request.CertificateType = primaryType
		created, identity, createErr := createMissingSigningCertificate(ctx, client, request)
		if options.Progress != nil && created.ID != "" {
			options.Progress.Certificates = []asc.Resource[asc.CertificateAttributes]{created}
		}
		if createErr != nil {
			if options.CreatedIdentity != nil {
				*options.CreatedIdentity = identity
			}
			return nil, nil, false, createErr
		}
		if options.CreatedIdentity != nil {
			*options.CreatedIdentity = identity
		}
		if options.CreatedCertificate != nil {
			*options.CreatedCertificate = created
		}
		if options.AfterCertificateCreate != nil {
			if err := options.AfterCertificateCreate(identity); err != nil {
				return nil, nil, false, err
			}
		}
		// App Store Connect issues no longer-lived certificate, so a new one
		// inside the window is still used rather than left without a profile.
		if days := int(options.MinimumCertificateValidity / (24 * time.Hour)); days > 0 && options.Stderr != nil && len(certificatesForProfileCreation([]asc.Resource[asc.CertificateAttributes]{created}, options.ProfileType, certificateCutoff())) == 0 {
			fmt.Fprintf(options.Stderr, "Warning: created certificate %s expires %s, within --minimum-validity-days %d; using it because App Store Connect issues no longer-lived certificate\n", created.ID, created.Attributes.ExpirationDate, days)
		}
		certificates.Data = []asc.Resource[asc.CertificateAttributes]{created}
	}
	if replacesCertificate {
		current, err := keepProfileForNewCertificate(ctx, client, options, newest, certificateCutoff(), certificates, standbys, deviceIDs, replacement)
		if err != nil {
			return nil, nil, false, err
		}
		if current {
			return &asc.ProfileResponse{Data: replacement.Profile}, certificates, false, nil
		}
	} else if replacement != nil && options.CertificateFilter != nil && !isSingleCertificateProfile(options.ProfileType) {
		associated, _, err := listProfileCertificates(ctx, client, replacement.Profile.ID)
		if err != nil {
			return nil, nil, false, fmt.Errorf("list certificates of expired profile %s: %w", replacement.Profile.ID, err)
		}
		replacement.Certificates = slices.Clone(certificates.Data)
		for _, certificate := range associated {
			if slices.Contains(extractIDs(replacement.Certificates), certificate.ID) {
				continue
			}
			if len(certificatesForProfileCreation([]asc.Resource[asc.CertificateAttributes]{certificate}, options.ProfileType, certificateCutoff())) == 0 {
				if options.Stderr != nil {
					fmt.Fprintf(options.Stderr, "Warning: leaving certificate %s (%s) out of the renewed profile; it is deactivated, expired or about to expire, or has no known expiry\n", certificate.ID, certificate.Attributes.Name)
				}
				continue
			}
			replacement.Certificates = append(replacement.Certificates, certificate)
		}
	}
	profile, err := createSigningProfile(ctx, client, options, profileName, certificates.Data, deviceIDs, replacement)
	// A replacement keeps the name of the profile it deleted, so only a default
	// name moves on. Each attempt reruns the caller's preflight for its name.
	for rotation := 2; replacement == nil && asc.IsProfileNameTakenError(err) && rotation <= maxProfileNameRotations; rotation++ {
		profileName = rotatedProfileCreateName(options.ProfileType, options.BundleIdentifier, now, rotation)
		profile, err = createSigningProfile(ctx, client, options, profileName, certificates.Data, deviceIDs, replacement)
	}
	if err != nil {
		return nil, nil, false, err
	}
	return profile, certificates, true, nil
}

// refreshSigningProfileDevices keeps a resolved device profile when its
// devices already match the desired device set, and otherwise replaces it
// with a same-name profile that keeps every certificate that is still valid.
// Those are associated, and certificates may be the subset that matches the
// requested types or a local signing identity.
func refreshSigningProfileDevices(
	ctx context.Context,
	client *asc.Client,
	options signingAssetsOptions,
	profile *asc.ProfileResponse,
	certificates *asc.CertificatesResponse,
	associated []asc.Resource[asc.CertificateAttributes],
	leftovers []asc.Resource[asc.ProfileAttributes],
	resolveDesiredDevices func() ([]string, error),
) (*asc.ProfileResponse, *asc.CertificatesResponse, bool, error) {
	desired, err := resolveDesiredDevices()
	if err != nil {
		return nil, nil, false, err
	}
	current, err := listProfileDevices(ctx, client, profile.Data.ID)
	if err != nil {
		return nil, nil, false, err
	}
	added, removed := diffDeviceIDs(deviceResourceIDs(current, false), desired)
	lifecycle := &asc.SigningSyncProfileLifecycle{Action: asc.SigningSyncLifecycleUnchanged, ProfileID: profile.Data.ID}
	if options.Progress != nil {
		options.Progress.Lifecycle = lifecycle
	}
	if len(added) == 0 && len(removed) == 0 {
		if err := settleLeftovers(ctx, client, options, profile.Data, certificates.Data, associated, leftovers, lifecycle); err != nil {
			return nil, nil, false, err
		}
		return profile, certificates, false, nil
	}
	if replacedID, _, isStandby := parseStandbyProfileName(profile.Data.Attributes.Name, options.ProfileType); isStandby {
		// A standby that this run may finish never gets here.
		return nil, nil, false, fmt.Errorf("profile %s (%q) was not replaced, although its devices differ: its name says that it is a temporary copy of profile %s, which has another name, bundle ID, or profile type; check it with asc profiles view --id %q, and if nothing uses it, delete it with asc profiles delete --id %q --confirm and run the same command again with --create-missing", profile.Data.ID, profile.Data.Attributes.Name, replacedID, profile.Data.ID, profile.Data.ID)
	}
	lifecycle.Action = asc.SigningSyncLifecycleDevicesRefreshed
	lifecycle.ProfileID = ""
	lifecycle.ReplacedProfileID = profile.Data.ID
	lifecycle.ReplacedProfileName = profile.Data.Attributes.Name
	lifecycle.DevicesAdded = added
	lifecycle.DevicesRemoved = removed
	profileName := profile.Data.Attributes.Name
	if strings.TrimSpace(profileName) == "" {
		profileName = profileCreateNameForTarget(options.ProfileType, options.BundleIdentifier, options.Now())
	}
	replacement := &profileReplacement{Profile: profile.Data, Lifecycle: lifecycle, Certificates: associated}
	if err := replacement.adoptStandbys(ctx, client, options, leftovers, associated, desired); err != nil {
		return nil, nil, false, err
	}
	created, err := createSigningProfile(ctx, client, options, profileName, certificates.Data, desired, replacement)
	if err != nil {
		return nil, nil, false, err
	}
	return created, certificates, true, nil
}

// keepProfileForNewCertificate reduces certificates to newest, or to the one with
// the latest expiration date when newest is nil, and makes
// replacement keep what is otherwise in the profile: its devices, and every
// certificate that is still valid when the profile type takes several. It reports
// true, and changes nothing but leftovers, when the profile has the certificate
// after all: App Store Connect can list it there without its content.
func keepProfileForNewCertificate(ctx context.Context, client *asc.Client, options signingAssetsOptions, newest *asc.Resource[asc.CertificateAttributes], cutoff time.Time, certificates *asc.CertificatesResponse, standbys []asc.Resource[asc.ProfileAttributes], deviceIDs []string, replacement *profileReplacement) (bool, error) {
	if newest == nil {
		latest := latestExpiringCertificate(certificates.Data)
		newest = &latest
	}
	certificates.Data = []asc.Resource[asc.CertificateAttributes]{*newest}
	associated, _, err := listProfileCertificates(ctx, client, replacement.Profile.ID)
	if err != nil {
		return false, fmt.Errorf("list certificates of profile %s: %w", replacement.Profile.ID, err)
	}
	leftovers := ownedLeftoverStandbys(ctx, client, options, replacement.Profile, standbys)
	if slices.Contains(extractIDs(associated), newest.ID) {
		lifecycle := &asc.SigningSyncProfileLifecycle{Action: asc.SigningSyncLifecycleUnchanged, ProfileID: replacement.Profile.ID}
		if options.Progress != nil {
			options.Progress.Lifecycle = lifecycle
		}
		return true, settleLeftovers(ctx, client, options, replacement.Profile, certificates.Data, associated, leftovers, lifecycle)
	}
	replacement.Certificates = profileCertificatesWith(*newest, usableProfileCertificates(associated, cutoff, false), options.ProfileType)
	return false, replacement.adoptStandbys(ctx, client, options, leftovers, replacement.Certificates, uniqueSortedSigningSyncStrings(deviceIDs))
}

// profileCertificatesWith returns the certificates of a profile that moves to
// newest: only newest, or newest and current when the type takes several.
func profileCertificatesWith(newest asc.Resource[asc.CertificateAttributes], current []asc.Resource[asc.CertificateAttributes], profileType string) []asc.Resource[asc.CertificateAttributes] {
	certificates := []asc.Resource[asc.CertificateAttributes]{newest}
	if isSingleCertificateProfile(profileType) {
		return certificates
	}
	for _, certificate := range current {
		if certificate.ID != newest.ID {
			certificates = append(certificates, certificate)
		}
	}
	return certificates
}

// newestSigningCertificate returns the usable certificate with the latest
// expiration date, or nil when none matches.
func newestSigningCertificate(ctx context.Context, client *asc.Client, options signingAssetsOptions, certificateType string, cutoff time.Time) (*asc.Resource[asc.CertificateAttributes], error) {
	certificates, err := findCertificates(ctx, client, options.ProfileType, certificateType)
	if err != nil {
		if noSigningCertificates(err) {
			return nil, nil
		}
		return nil, err
	}
	eligible := certificatesForProfileCreation(filterSigningCertificates(certificates.Data, options.CertificateFilter), options.ProfileType, cutoff)
	if len(eligible) == 0 {
		return nil, nil
	}
	newest := latestExpiringCertificate(eligible)
	return &newest, nil
}

// createSigningProfile runs the caller's preflight, then creates the profile or
// puts it in the place of the one being replaced. Every read and local check
// happens before the first write, so a failed preflight changes nothing.
func createSigningProfile(
	ctx context.Context,
	client *asc.Client,
	options signingAssetsOptions,
	profileName string,
	certificates []asc.Resource[asc.CertificateAttributes],
	deviceIDs []string,
	replacement *profileReplacement,
) (*asc.ProfileResponse, error) {
	profileCertificates := certificates
	if replacement != nil && len(replacement.Certificates) > 0 {
		profileCertificates = replacement.Certificates
	}
	if options.Progress != nil {
		options.Progress.Certificates = append([]asc.Resource[asc.CertificateAttributes](nil), certificates...)
	}
	if options.BeforeCreate != nil {
		plan := profileCreatePlan{ProfileName: profileName, Certificates: certificates, ProfileCertificates: profileCertificates}
		if replacement != nil {
			plan.Replaced = append([]asc.Resource[asc.ProfileAttributes]{replacement.Profile}, replacement.Leftovers...)
			if replacement.Standby != nil {
				plan.Replaced = append(plan.Replaced, *replacement.Standby)
			}
		}
		if err := options.BeforeCreate(plan); err != nil {
			return nil, fmt.Errorf("preflight before creating profile: %w", err)
		}
	}
	mutator := profileMutator{ctx: ctx, client: client, options: options, certificates: profileCertificates, deviceIDs: deviceIDs}
	if replacement != nil {
		return mutator.replace(profileName, replacement)
	}
	if options.Progress != nil {
		options.Progress.ProfileCreateAttempted = true
	}
	return mutator.create(profileName)
}

func filterSigningCertificates(certificates []asc.Resource[asc.CertificateAttributes], filter func(asc.Resource[asc.CertificateAttributes]) bool) []asc.Resource[asc.CertificateAttributes] {
	if filter == nil {
		return certificates
	}
	filtered := make([]asc.Resource[asc.CertificateAttributes], 0, len(certificates))
	for _, certificate := range certificates {
		if filter(certificate) {
			filtered = append(filtered, certificate)
		}
	}
	return filtered
}

func certificatesForProfileCreation(certificates []asc.Resource[asc.CertificateAttributes], profileType string, now time.Time) []asc.Resource[asc.CertificateAttributes] {
	eligible := usableProfileCertificates(certificates, now, true)
	if len(eligible) == 0 {
		return nil
	}
	if !isSingleCertificateProfile(profileType) {
		return eligible
	}
	return []asc.Resource[asc.CertificateAttributes]{latestExpiringCertificate(eligible)}
}

// latestExpiringCertificate returns the certificate with the latest expiration
// date, and the lowest ID among equals. certificates must not be empty.
func latestExpiringCertificate(certificates []asc.Resource[asc.CertificateAttributes]) asc.Resource[asc.CertificateAttributes] {
	return slices.MinFunc(certificates, func(a, b asc.Resource[asc.CertificateAttributes]) int {
		expiresA, _ := signingCertificateExpiry(a.Attributes)
		expiresB, _ := signingCertificateExpiry(b.Attributes)
		return cmp.Or(expiresB.Compare(expiresA), strings.Compare(a.ID, b.ID))
	})
}

func isSingleCertificateProfile(profileType string) bool {
	switch strings.ToUpper(strings.TrimSpace(profileType)) {
	case "IOS_APP_STORE", "IOS_APP_ADHOC", "IOS_APP_INHOUSE",
		"TVOS_APP_STORE", "TVOS_APP_ADHOC", "TVOS_APP_INHOUSE",
		"MAC_APP_STORE", "MAC_CATALYST_APP_STORE":
		return true
	default:
		return false
	}
}

func resolveSigningCertificateTypes(profileType, raw string) (string, error) {
	certificateTypes := shared.SplitCSVUpper(raw)
	if len(certificateTypes) == 0 {
		inferred, err := inferCertificateType(profileType)
		if err != nil {
			return "", err
		}
		certificateTypes = shared.SplitCSVUpper(inferred)
	}

	for index, certificateType := range certificateTypes {
		canonical, ok := shared.CanonicalCertificateType(certificateType)
		if !ok {
			return "", fmt.Errorf("unsupported certificate type %s", certificateType)
		}
		certificateTypes[index] = canonical
	}
	return strings.Join(certificateTypes, ","), nil
}

// signingCertificateTypesForClient removes the G2 types signing infers for
// Developer ID profiles, which the Enterprise Program API does not have. Types
// the caller named stay as given so that Apple reports them.
func signingCertificateTypesForClient(client *asc.Client, explicit, resolved string) string {
	if strings.TrimSpace(explicit) != "" || !client.IsEnterpriseProgramAPI() {
		return resolved
	}
	var supported []string
	for _, certificateType := range strings.Split(resolved, ",") {
		if !strings.HasSuffix(certificateType, "_G2") {
			supported = append(supported, certificateType)
		}
	}
	return strings.Join(supported, ",")
}

func profileIsStale(profile asc.Resource[asc.ProfileAttributes], profileType string, now time.Time) bool {
	if !strings.EqualFold(strings.TrimSpace(profile.Attributes.ProfileType), profileType) {
		return false
	}
	return asc.ProfileIsStale(profile.Attributes, now)
}

// findStaleSigningProfiles collects every expired or INVALID profile of the
// given type for a bundle ID. It reads all pages before anything is deleted so
// deletions cannot shift pages and hide profiles from the plan.
func findStaleSigningProfiles(ctx context.Context, client *asc.Client, bundleIDResourceID, profileType string, clock func() time.Time) ([]asc.SigningStaleProfile, error) {
	stale := []asc.SigningStaleProfile{}
	next := ""
	page := 1
	var nextGuard asc.NextPageGuard
	now := clock()
	for {
		profiles, err := client.GetBundleIDProfiles(ctx, bundleIDResourceID, asc.Limit[asc.BundleIDProfilesOption](200), asc.NextURL[asc.BundleIDProfilesOption](next))
		if err != nil {
			return nil, err
		}
		for _, profile := range profiles.Data {
			if !profileIsStale(profile, profileType, now) {
				continue
			}
			stale = append(stale, asc.SigningStaleProfile{
				ID:             profile.ID,
				Name:           profile.Attributes.Name,
				ExpirationDate: profile.Attributes.ExpirationDate,
				State:          string(profile.Attributes.ProfileState),
			})
		}
		if strings.TrimSpace(profiles.Links.Next) == "" {
			return stale, nil
		}
		if err := nextGuard.Check(page+1, profiles.Links.Next); err != nil {
			return nil, err
		}
		page++
		next = profiles.Links.Next
	}
}

// deleteStaleSigningProfiles deletes every planned profile, recording a
// profile as deleted only after Apple confirms the deletion.
func deleteStaleSigningProfiles(ctx context.Context, client *asc.Client, report *asc.SigningFetchStaleProfiles) {
	for _, profile := range report.Planned {
		if err := client.DeleteProfile(ctx, profile.ID); err != nil {
			report.Failed = append(report.Failed, asc.SigningStaleProfileFailure{
				ID:    profile.ID,
				Name:  profile.Name,
				Error: err.Error(),
			})
			continue
		}
		report.Deleted = append(report.Deleted, profile)
	}
}

// findActiveProfiles returns the bundle ID's usable profiles of the given type,
// latest expiration first and by ID for equal dates, so a renewed profile wins
// over the predecessor it overlaps. A profile with no readable date comes last.
func findActiveProfiles(ctx context.Context, client *asc.Client, bundleIDResourceID, profileType string, clock func() time.Time) ([]asc.Resource[asc.ProfileAttributes], error) {
	var matches []asc.Resource[asc.ProfileAttributes]
	next := ""
	page := 1
	var nextGuard asc.NextPageGuard
	for {
		profiles, err := client.GetBundleIDProfiles(
			ctx,
			bundleIDResourceID,
			asc.Limit[asc.BundleIDProfilesOption](200),
			asc.NextURL[asc.BundleIDProfilesOption](next),
		)
		if err != nil {
			return nil, err
		}

		for _, profile := range profiles.Data {
			if profile.Attributes.ProfileState != asc.ProfileStateActive {
				continue
			}
			if asc.ProfileExpirationPassed(profile.Attributes.ExpirationDate, clock()) {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(profile.Attributes.ProfileType), profileType) {
				matches = append(matches, profile)
			}
		}

		if strings.TrimSpace(profiles.Links.Next) == "" {
			sort.Slice(matches, func(i, j int) bool {
				left := normalizedProfileExpiry(matches[i].Attributes.ExpirationDate)
				right := normalizedProfileExpiry(matches[j].Attributes.ExpirationDate)
				if left != right {
					return left > right
				}
				return matches[i].ID < matches[j].ID
			})
			return matches, nil
		}
		if err := nextGuard.Check(page+1, profiles.Links.Next); err != nil {
			return nil, err
		}
		page++
		next = profiles.Links.Next
	}
}

func listProfileCertificates(ctx context.Context, client *asc.Client, profileID string) ([]asc.Resource[asc.CertificateAttributes], asc.Links, error) {
	var (
		all   []asc.Resource[asc.CertificateAttributes]
		links asc.Links
		next  string
	)
	page := 1
	var nextGuard asc.NextPageGuard
	for {
		response, err := client.GetProfileCertificates(
			ctx,
			profileID,
			asc.Limit[asc.ProfileCertificatesOption](200),
			asc.NextURL[asc.ProfileCertificatesOption](next),
		)
		if err != nil {
			return nil, links, err
		}
		all = append(all, response.Data...)
		links = response.Links
		if strings.TrimSpace(response.Links.Next) == "" {
			return all, links, nil
		}
		if err := nextGuard.Check(page+1, response.Links.Next); err != nil {
			return nil, links, err
		}
		page++
		next = response.Links.Next
	}
}

func findProfileCertificates(ctx context.Context, client *asc.Client, profileID, certificateType string, clock func() time.Time, requireExpiry bool) (*asc.CertificatesResponse, error) {
	all, links, err := listProfileCertificates(ctx, client, profileID)
	if err != nil {
		return nil, err
	}

	requestedTypes := shared.SplitCSVUpper(certificateType)
	if len(requestedTypes) > 0 {
		requestedTypeSet := make(map[string]struct{}, len(requestedTypes))
		for _, requestedType := range requestedTypes {
			requestedTypeSet[requestedType] = struct{}{}
		}
		filtered := make([]asc.Resource[asc.CertificateAttributes], 0, len(all))
		for _, certificate := range all {
			certificateType := strings.ToUpper(strings.TrimSpace(certificate.Attributes.CertificateType))
			if _, matches := requestedTypeSet[certificateType]; matches {
				filtered = append(filtered, certificate)
			}
		}
		all = filtered
	}
	if len(all) == 0 {
		if len(requestedTypes) > 0 {
			return nil, fmt.Errorf("profile %s has no associated certificates of type %s: %w", profileID, strings.Join(requestedTypes, ","), errNoMatchingProfileCertificates)
		}
		return nil, fmt.Errorf("profile %s has no associated certificates: %w", profileID, errNoMatchingProfileCertificates)
	}

	usable := usableProfileCertificates(all, clock(), requireExpiry)
	if len(usable) == 0 {
		return nil, fmt.Errorf("profile %s has no active, unexpired associated certificates: %w", profileID, errProfileCertificatesUnusable)
	}
	return &asc.CertificatesResponse{Data: usable, Links: links}, nil
}

// usableProfileCertificates drops the certificates an existing profile is
// associated with that App Store Connect reports as deactivated or expired, so
// signing fetch never writes and signing sync push never publishes a dead
// certificate. Unlike the creation path this keeps certificates whose metadata
// does not prove they are unusable, because a resolved profile must stay
// usable when the API omits those attributes. requireExpiry drops certificates
// whose expiry is unknown, for a minimum validity window that must be proven.
func usableProfileCertificates(certificates []asc.Resource[asc.CertificateAttributes], now time.Time, requireExpiry bool) []asc.Resource[asc.CertificateAttributes] {
	usable := make([]asc.Resource[asc.CertificateAttributes], 0, len(certificates))
	for _, certificate := range certificates {
		if activated := certificate.Attributes.Activated; activated != nil && !*activated {
			continue
		}
		expiresAt, known := signingCertificateExpiry(certificate.Attributes)
		if (known && !expiresAt.After(now)) || (!known && requireExpiry) {
			continue
		}
		usable = append(usable, certificate)
	}
	return usable
}

// signingCertificateExpiry reads expirationDate, or the X.509 NotAfter of
// certificateContent when App Store Connect omits it.
func signingCertificateExpiry(attributes asc.CertificateAttributes) (time.Time, bool) {
	if expiresAt, err := time.Parse(time.RFC3339, strings.TrimSpace(attributes.ExpirationDate)); err == nil {
		return expiresAt, true
	}
	certificate, ok := parseSigningCertificateContent(attributes)
	if !ok {
		return time.Time{}, false
	}
	return certificate.NotAfter, true
}

// signingCertificateLifetime reports the longest full lifetime of the existing
// certificates of certificateType, which a newly issued one will not exceed.
func signingCertificateLifetime(certificates []asc.Resource[asc.CertificateAttributes], certificateType string) (time.Duration, bool) {
	var longest time.Duration
	for _, resource := range certificates {
		if !strings.EqualFold(strings.TrimSpace(resource.Attributes.CertificateType), certificateType) {
			continue
		}
		if certificate, ok := parseSigningCertificateContent(resource.Attributes); ok {
			longest = max(longest, certificate.NotAfter.Sub(certificate.NotBefore))
		}
	}
	return longest, longest > 0
}

func parseSigningCertificateContent(attributes asc.CertificateAttributes) (*x509.Certificate, bool) {
	der, err := decodeBase64Content("certificate", attributes.CertificateContent)
	if err != nil {
		return nil, false
	}
	certificate, err := x509.ParseCertificate(der)
	return certificate, err == nil
}

func createProfile(ctx context.Context, client *asc.Client, bundleIDResourceID, profileName, profileType string, certIDs, deviceIDs []string) (*asc.ProfileResponse, error) {
	if len(certIDs) == 0 {
		return nil, fmt.Errorf("no certificates available to create profile")
	}
	return client.CreateProfile(ctx, asc.ProfileCreateAttributes{
		Name:        profileName,
		ProfileType: profileType,
	}, bundleIDResourceID, certIDs, deviceIDs)
}

func profileCreateName(profileType string, now time.Time) string {
	return fmt.Sprintf("%s-%s", profileType, now.Format("20060102"))
}

// rotatedProfileCreateName numbers a default name that a profile already holds.
func rotatedProfileCreateName(profileType, bundleIdentifier string, now time.Time, rotation int) string {
	return profileNameWithPrefix(fmt.Sprintf("%s-%d", profileCreateName(profileType, now), rotation), bundleIdentifier)
}

// profileCreateNameForTarget preserves the historical type/date prefix while
// making names unambiguous across bundle IDs to App Store Connect.
func profileCreateNameForTarget(profileType, bundleIdentifier string, now time.Time) string {
	return profileNameWithPrefix(profileCreateName(profileType, now), bundleIdentifier)
}

// profileNameWithPrefix appends the bundle ID to prefix within the name limit.
// Bundle IDs have already passed the manifest validation boundary, but use the
// same filename-safe component as repository paths so direct callers cannot
// introduce separators into the API name either.
func profileNameWithPrefix(prefix, bundleIdentifier string) string {
	component := safeFileName(bundleIdentifier, "target")
	full := prefix + "-" + component
	if utf8.RuneCountInString(full) <= maxProfileNameLength {
		return full
	}
	hash := profileNameHash(bundleIdentifier)
	budget := maxProfileNameLength - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(hash) - 2
	if budget < 1 {
		budget = 1
	}
	componentRunes := []rune(component)
	if len(componentRunes) > budget {
		component = string(componentRunes[:budget])
	}
	return prefix + "-" + component + "-" + hash
}

func profileNameHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:profileNameHashSuffixLen]
}

// ValidateProfileNameLength reports a usage error when an explicit profile
// name exceeds the generated-name guard.
func ValidateProfileNameLength(name string) error {
	length := utf8.RuneCountInString(name)
	if length <= maxProfileNameLength {
		return nil
	}
	return fmt.Errorf("profile name must be at most %d characters; got %d", maxProfileNameLength, length)
}

func isDevelopmentProfile(profileType string) bool {
	normalized := strings.ToUpper(strings.TrimSpace(profileType))
	return strings.Contains(normalized, "DEVELOPMENT") ||
		strings.Contains(normalized, "ADHOC") ||
		strings.Contains(normalized, "AD_HOC")
}

func inferCertificateType(profileType string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(profileType))

	switch {
	case strings.Contains(normalized, "IOS_APP_DEVELOPMENT"):
		return "DEVELOPMENT,IOS_DEVELOPMENT", nil
	case strings.Contains(normalized, "IOS_APP_STORE"),
		strings.Contains(normalized, "IOS_APP_ADHOC"):
		return "DISTRIBUTION,IOS_DISTRIBUTION", nil
	case strings.Contains(normalized, "IOS_APP_INHOUSE"):
		return "IOS_DISTRIBUTION,DISTRIBUTION", nil
	case strings.Contains(normalized, "TVOS_APP_DEVELOPMENT"):
		return "DEVELOPMENT,IOS_DEVELOPMENT", nil
	case strings.Contains(normalized, "TVOS_APP_STORE"),
		strings.Contains(normalized, "TVOS_APP_ADHOC"):
		return "DISTRIBUTION,IOS_DISTRIBUTION", nil
	case strings.Contains(normalized, "TVOS_APP_INHOUSE"):
		return "IOS_DISTRIBUTION,DISTRIBUTION", nil
	case strings.Contains(normalized, "MAC_CATALYST_APP_DEVELOPMENT"):
		return "MAC_APP_DEVELOPMENT,DEVELOPMENT", nil
	case strings.Contains(normalized, "MAC_CATALYST_APP_STORE"):
		return "MAC_APP_DISTRIBUTION,DISTRIBUTION", nil
	case strings.Contains(normalized, "MAC_CATALYST_APP_DIRECT"):
		return "DEVELOPER_ID_APPLICATION,DEVELOPER_ID_APPLICATION_G2", nil
	case strings.Contains(normalized, "MAC_APP_DEVELOPMENT"):
		return "MAC_APP_DEVELOPMENT,DEVELOPMENT", nil
	case strings.Contains(normalized, "MAC_APP_STORE"):
		return "MAC_APP_DISTRIBUTION,DISTRIBUTION", nil
	case strings.Contains(normalized, "MAC_APP_DIRECT"):
		return "DEVELOPER_ID_APPLICATION,DEVELOPER_ID_APPLICATION_G2", nil
	default:
		return "", fmt.Errorf("unable to infer certificate type for profile type %s; use --certificate-type", profileType)
	}
}

func decodeBase64Content(label, content string) ([]byte, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil, fmt.Errorf("%s content is empty", label)
	}
	data, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", label, err)
	}
	return data, nil
}

// signingOutputPaths returns every file signing fetch writes for the resolved
// assets. profileID is empty while the profile is still being planned.
func signingOutputPaths(outputDir, profileName, profileID, profileType string, certificates []asc.Resource[asc.CertificateAttributes]) []string {
	paths := make([]string, 0, len(certificates)+1)
	paths = append(paths, profileOutputPath(outputDir, profileName, profileID, profileType))
	for _, certificate := range certificates {
		paths = append(paths, certificateOutputPath(outputDir, certificate))
	}
	return paths
}

func profileOutputPath(outputDir, profileName, profileID, profileType string) string {
	extension := shared.ProvisioningProfileExtension("", profileType)
	return filepath.Join(outputDir, safeFileName(profileName, profileID)+extension)
}

func certificateOutputPath(outputDir string, certificate asc.Resource[asc.CertificateAttributes]) string {
	return filepath.Join(outputDir, safeFileName(certificate.Attributes.SerialNumber, certificate.ID)+".cer")
}

// validateOutputPathStructure rejects output paths whose parents cannot accept
// a file and rejects aliases within one write set. These failures are
// deterministic, so callers must detect them before any remote mutation.
func validateOutputPathStructure(paths []string) error {
	seen := make(map[string]string, len(paths))
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("output path is empty")
		}
		clean, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve output path %s: %w", path, err)
		}
		if previous, exists := seen[clean]; exists {
			return fmt.Errorf("output paths must be distinct: %s aliases %s", path, previous)
		}
		seen[clean] = path

		parent := filepath.Dir(path)
		info, err := os.Stat(parent)
		if err != nil {
			return fmt.Errorf("inspect output parent %s: %w", parent, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("output parent is not a directory: %s", parent)
		}
		probe, err := os.CreateTemp(parent, ".asc-output-preflight-*")
		if err != nil {
			return fmt.Errorf("probe output parent %s: %w", parent, err)
		}
		probePath := probe.Name()
		if err := probe.Close(); err != nil {
			_ = os.Remove(probePath)
			return fmt.Errorf("close output preflight probe %s: %w", parent, err)
		}
		if err := os.Remove(probePath); err != nil {
			return fmt.Errorf("remove output preflight probe %s: %w", parent, err)
		}
	}
	return nil
}

// ensureOutputPathsAreFree reports the first colliding output file. Writes use
// O_EXCL, so a collision always fails the command; detecting it up front keeps
// the failure free of remote and on-disk side effects.
func ensureOutputPathsAreFree(paths []string) error {
	if err := validateOutputPathStructure(paths); err != nil {
		return err
	}
	for _, path := range paths {
		_, err := os.Lstat(path)
		switch {
		case err == nil:
			return fmt.Errorf("output file already exists: %s: %w", path, os.ErrExist)
		case errors.Is(err, os.ErrNotExist):
			continue
		default:
			return fmt.Errorf("inspect output path %s: %w", path, err)
		}
	}
	return nil
}

func writeBinaryFile(path string, data []byte) error {
	file, err := shared.OpenNewFileNoFollow(path, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("output file already exists: %w", err)
		}
		return err
	}
	defer file.Close()

	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}

func extractIDs[T any](items []asc.Resource[T]) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

func safeFileName(value, fallback string) string {
	sanitize := func(input string) string {
		clean := strings.TrimSpace(input)
		clean = strings.ReplaceAll(clean, "/", "_")
		clean = strings.ReplaceAll(clean, "\\", "_")
		return strings.Trim(clean, ". ")
	}

	clean := sanitize(value)
	if clean == "" || clean == "." || clean == ".." {
		clean = sanitize(fallback)
	}
	return clean
}
