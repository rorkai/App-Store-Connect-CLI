package signing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

type signingSyncBatchOptions struct {
	Transport                signingSyncTransport
	RepoURL                  string
	Branch                   string
	Password                 string
	ProfileType              string
	CertificateType          string
	DeviceIDs                []string
	CreateMissing            bool
	CreateMissingCertificate bool
	IdentityPassword         []byte
	Identity                 *signingIdentity
	BundleIDs                []string
	RenewExpired             bool
	ForceForNewDevices       bool
	IncludeMacDevices        bool
	// MinimumCertificateValidity treats certificates that expire within this
	// duration as expired.
	MinimumCertificateValidity time.Duration
}

type signingSyncBatchTarget struct {
	BundleID                 string
	BundleIDResourceID       string
	ProfileType              string
	Profile                  *asc.ProfileResponse
	Certificates             []asc.Resource[asc.CertificateAttributes]
	ProfileCreated           bool
	ProfileContent           []byte
	ProfilePath              string
	IdentityArtifacts        *signingIdentityArtifacts
	Files                    []string
	CertificateCreationState string
	ProfileCreationState     string
	CertificateAttempted     bool
	ProfileCreateAttempted   bool
	ProfileLifecycle         *asc.SigningSyncProfileLifecycle
}

type signingSyncBatchLegacyFile struct {
	RelativePath string
	Plaintext    []byte
	Profile      *signingpkg.EncryptedFileMetadata
}

// errSigningSyncLifecyclePreflightOnly stops a lifecycle preflight pass at
// the first App Store Connect mutation a target would make.
var errSigningSyncLifecyclePreflightOnly = errors.New("signing sync lifecycle preflight reached a mutation")

func runSigningSyncBatch(ctx context.Context, d *shared.Deps, client *asc.Client, options signingSyncBatchOptions) (SyncResult, error) {
	if client == nil {
		return SyncResult{}, fmt.Errorf("signing sync client is nil")
	}
	if len(options.BundleIDs) == 0 {
		return SyncResult{}, fmt.Errorf("targets manifest contains no bundle IDs")
	}
	if options.CreateMissingCertificate && len(options.IdentityPassword) == 0 {
		return SyncResult{}, fmt.Errorf("identity password is empty")
	}
	bundleIDs := append([]string(nil), options.BundleIDs...)
	sort.Slice(bundleIDs, func(i, j int) bool {
		left, right := strings.ToLower(bundleIDs[i]), strings.ToLower(bundleIDs[j])
		if left == right {
			return bundleIDs[i] < bundleIDs[j]
		}
		return left < right
	})

	tmpDir, err := os.MkdirTemp("", "asc-signing-sync-*")
	if err != nil {
		return SyncResult{}, fmt.Errorf("create temp dir: %w", err)
	}
	transport := options.Transport
	if transport == nil {
		transport = signingSyncGitTransport{repoURL: options.RepoURL, branch: options.Branch, stderr: d.IO.ErrOut}
	}
	store := newSigningSyncStore(transport, tmpDir, options.RepoURL, options.Branch)
	defer func() { _ = store.Cleanup() }()
	identity := options.Identity
	var createdCertificate asc.Resource[asc.CertificateAttributes]
	// The new private key must never be inside the clone that is published.
	var certificateDir signingSyncCertificateDir
	var attemptedIdentity createdSigningIdentity
	if options.CreateMissingCertificate {
		certificateDir.path, err = os.MkdirTemp("", "asc-signing-sync-certificate-*")
		if err != nil {
			return SyncResult{}, fmt.Errorf("create certificate temp dir: %w", err)
		}
		defer certificateDir.cleanup()
	}
	certificateOutputs := &signingCertificateOutputs{BasePath: certificateDir.path}
	defer func() { _ = certificateOutputs.Close() }()
	certificateRequest := signingCertificateCreateRequest{}
	if options.CreateMissingCertificate {
		certificateRequest = signingCertificateCreateRequest{
			Outputs:  certificateOutputs,
			KeyPath:  filepath.Join(certificateDir.path, "created.key"),
			CSRPath:  filepath.Join(certificateDir.path, "created.csr"),
			P12Path:  filepath.Join(certificateDir.path, "created.p12"),
			Password: options.IdentityPassword,
		}
	}

	var stored signingPushRepository
	replacedProfiles := make(map[string]*asc.Resource[asc.ProfileAttributes])
	prepareRepository := onceAfterSuccess(func() error {
		var err error
		stored, err = fetchSigningPushRepository(ctx, transport, store, options.Password)
		return err
	})

	fmt.Fprintln(d.IO.ErrOut, "Fetching signing assets from App Store Connect...")
	targets := make([]signingSyncBatchTarget, 0, len(options.BundleIDs))
	partial := func(err error, current []signingSyncBatchTarget) (SyncResult, error) {
		result := signingSyncBatchPartialResult(options, bundleIDs, current, identity)
		err = certificateDir.keep(signingSyncBatchPublicationError(err, current), attemptedIdentity, &result)
		return result, err
	}
	// beforeProfileCreate runs every local and repository check for one
	// target's profile creation before App Store Connect is changed.
	var fileCount signingPushFileCount
	beforeProfileCreate := func(bundleID string) func(profileCreatePlan) error {
		return func(plan profileCreatePlan) error {
			if identity != nil {
				if err := preflightIdentityForProfileCreate(identity, plan, options.Password, d.Now()); err != nil {
					return err
				}
			}
			if err := prepareRepository(); err != nil {
				return err
			}
			plannedPaths := []string{signingSyncBatchProfilePath(bundleID, options.ProfileType, "new")}
			for _, certificate := range plan.Certificates {
				certificateContent, err := decodeBase64Content("certificate", certificate.Attributes.CertificateContent)
				if err != nil {
					return err
				}
				relPath := filepath.Join("certs", certDirectoryName(options.ProfileType), safeFileName(certificate.Attributes.SerialNumber, certificate.ID)+".cer")
				if _, err := preflightSigningSyncLegacyArtifact(store, relPath, certificateContent, options.Password); err != nil {
					return fmt.Errorf("preflight certificate destination: %w", err)
				}
				plannedPaths = append(plannedPaths, relPath)
			}
			ownContextPath := ""
			if identity != nil {
				artifacts, err := prepareSigningIdentityArtifacts(identity, options.Password, bundleID, options.ProfileType)
				if err != nil {
					return err
				}
				if _, err := preflightSigningArtifact(store, artifacts.IdentityPath, artifacts.IdentityData, options.Password, artifacts.IdentityMetadata, func(existing, wanted []byte) bool {
					return samePKCS12Identity(existing, wanted, options.Password)
				}); err != nil {
					return fmt.Errorf("preflight signing identity: %w", err)
				}
				if err := preflightSigningIdentityArtifactsForContextUpdate(store, artifacts, options.Password); err != nil {
					return fmt.Errorf("preflight signing identity context: %w", err)
				}
				ownContextPath = artifacts.BindingPath
				plannedPaths = append(plannedPaths, artifacts.IdentityPath, artifacts.BindingPath)
			}
			superseded, err := supersededProfileArtifacts(store, stored, bundleID, options.ProfileType, plan.Replaced, "")
			if err != nil {
				return err
			}
			if err := fileCount.check(store, plannedPaths, superseded); err != nil {
				return err
			}
			replacedProfiles[bundleID] = plan.Replaced
			contexts := stored.identityContexts(plan.Replaced, "", ownContextPath)
			if err := checkIdentityContextsKeepCertificate(contexts, bundleID, plan.ProfileCertificates); err != nil {
				return err
			}
			return preflightSigningSyncBatchProfileCreate(store, plan, options.ProfileType)
		}
	}
	// Every target is compared with the same enabled device set, so it is
	// listed once before any target is resolved.
	deviceIDs := options.DeviceIDs
	if options.ForceForNewDevices && len(deviceIDs) == 0 && isDeviceProfileType(options.ProfileType) {
		devicesCtx, cancelDevices := d.Timeout(ctx)
		enabled, err := listEnabledProfileDeviceIDs(devicesCtx, client, options.ProfileType, options.IncludeMacDevices)
		cancelDevices()
		if err != nil {
			return partial(err, targets)
		}
		deviceIDs = enabled
	}
	// A lifecycle push deletes and recreates profiles one target at a time.
	// Resolve and preflight every target without mutations first, so a later
	// target that fails cannot leave an earlier target's profile replaced in
	// App Store Connect while the repository still holds the deleted one. A push
	// that creates missing profiles does the same, so the files of all targets
	// are counted before the first creation.
	lifecycle := options.RenewExpired || options.ForceForNewDevices
	if len(bundleIDs) > 1 && (lifecycle || options.CreateMissing) {
		needsCertificate := false
		unchanged := make([]signingSyncBatchTarget, 0, len(bundleIDs))
		for _, bundleID := range bundleIDs {
			requestCtx, cancelRequest := d.Timeout(ctx)
			bundleIDResponse, err := shared.FindUniqueBundleID(requestCtx, client, bundleID, "", signingBundleIDPlatforms(options.ProfileType)...)
			cancelRequest()
			if err != nil {
				return partial(fmt.Errorf("resolve bundle ID %s: %w", bundleID, err), targets)
			}
			planCtx, cancelPlan := d.Timeout(ctx)
			profile, certificates, _, err := resolveSigningAssets(planCtx, client, signingAssetsOptions{
				Now:                      d.Now,
				BundleIDResourceID:       bundleIDResponse.Data.ID,
				BundleIdentifier:         bundleID,
				ProfileType:              options.ProfileType,
				CertificateType:          options.CertificateType,
				DeviceIDs:                deviceIDs,
				CreateMissing:            options.CreateMissing,
				CreateMissingCertificate: options.CreateMissingCertificate,
				Progress:                 &signingAssetsProgress{},

				MinimumCertificateValidity: options.MinimumCertificateValidity,
				// The certificate the real pass would create changes how
				// later targets resolve, so it cannot be preflighted here.
				BeforeCertificateCreate: func(profileCreatePlan) error {
					if !lifecycle {
						needsCertificate = true
						return errSigningSyncLifecyclePreflightOnly
					}
					return errors.New("a multi-target --renew-expired or --force-for-new-devices push cannot create a certificate; create it with a single-target push first")
				},
				BeforeCreate: func(plan profileCreatePlan) error {
					if err := beforeProfileCreate(bundleID)(plan); err != nil {
						return err
					}
					return errSigningSyncLifecyclePreflightOnly
				},
				CertificateFilter:  identityCertificateFilter(identity, d.Now),
				RenewExpired:       options.RenewExpired,
				ForceForNewDevices: options.ForceForNewDevices,
				IncludeMacDevices:  options.IncludeMacDevices,
			})
			cancelPlan()
			switch {
			case errors.Is(err, errSigningSyncLifecyclePreflightOnly):
				// BeforeCreate already checked this target's replacement.
			case err != nil:
				return partial(fmt.Errorf("resolve signing assets for %s: %w", bundleID, err), targets)
			default:
				unchanged = append(unchanged, signingSyncBatchTarget{
					BundleID:     bundleID,
					ProfileType:  options.ProfileType,
					Profile:      profile,
					Certificates: certificates.Data,
				})
			}
		}
		// Targets that keep their profile skip BeforeCreate, so their
		// artifacts are checked here with the same repository preflight
		// the publication step runs.
		if len(unchanged) > 0 {
			if err := prepareRepository(); err != nil {
				return partial(err, targets)
			}
			legacyFiles, _, err := preflightSigningSyncBatchRepository(d, store, unchanged, identity, options.Password)
			if err != nil {
				return partial(err, targets)
			}
			if err := fileCount.check(store, signingSyncBatchRepositoryPaths(legacyFiles, unchanged), nil); err != nil {
				return partial(err, targets)
			}
		}
		if needsCertificate {
			if err := prepareRepository(); err != nil {
				return partial(err, targets)
			}
			// No target can keep a profile that lacks the new certificate. Its
			// files are counted under stand-in names, so start the count over.
			fileCount = signingPushFileCount{}
			for _, bundleID := range bundleIDs {
				paths := stored.newCertificateRepositoryPaths(signingSyncBatchProfilePath(bundleID, options.ProfileType, "new"), bundleID, options.ProfileType)
				if err := fileCount.check(store, paths, nil); err != nil {
					return partial(err, targets)
				}
			}
			fileCount = signingPushFileCount{}
		}
	}
	for _, bundleID := range bundleIDs {
		requestCtx, cancelRequest := d.Timeout(ctx)
		bundleIDResponse, err := shared.FindUniqueBundleID(requestCtx, client, bundleID, "", signingBundleIDPlatforms(options.ProfileType)...)
		if err != nil {
			cancelRequest()
			return partial(
				fmt.Errorf("resolve bundle ID %s: %w", bundleID, err),
				targets,
			)
		}
		cancelRequest()

		assetCtx, cancelAssets := d.Timeout(ctx)
		var createdIdentity createdSigningIdentity
		progress := &signingAssetsProgress{}
		profile, certificates, created, err := resolveSigningAssets(
			assetCtx,
			client,
			signingAssetsOptions{
				Now:                      d.Now,
				BundleIDResourceID:       bundleIDResponse.Data.ID,
				BundleIdentifier:         bundleID,
				ProfileType:              options.ProfileType,
				CertificateType:          options.CertificateType,
				DeviceIDs:                deviceIDs,
				CreateMissing:            options.CreateMissing,
				CreateMissingCertificate: options.CreateMissingCertificate,
				CertificateCreate:        certificateRequest,
				CreatedIdentity:          &createdIdentity,
				CertificateFallback:      &createdCertificate,
				CreatedCertificate:       &createdCertificate,
				Progress:                 progress,

				MinimumCertificateValidity: options.MinimumCertificateValidity,
				Stderr:                     d.IO.ErrOut,
				AfterCertificateCreate: func(created createdSigningIdentity) error {
					if identity != nil {
						return fmt.Errorf("--create-missing-certificate cannot replace an existing signing identity")
					}
					loaded, loadErr := loadPKCS12Identity(created.P12Path, string(options.IdentityPassword), "")
					if loadErr != nil {
						return loadErr
					}
					identity = loaded
					return nil
				},
				BeforeCertificateCreate: func(plan profileCreatePlan) error {
					if err := certificateOutputs.Prepare([]string{certificateRequest.KeyPath, certificateRequest.CSRPath, certificateRequest.P12Path}, false); err != nil {
						return err
					}
					if err := prepareRepository(); err != nil {
						return err
					}
					profileExtension := shared.ProvisioningProfileExtension("", options.ProfileType)
					profilePath := filepath.Join("profiles", profileDirectoryName(options.ProfileType), safeFileName(plan.ProfileName, "profile")+profileExtension)
					superseded, err := supersededProfileArtifacts(store, stored, bundleID, options.ProfileType, plan.Replaced, "")
					if err != nil {
						return err
					}
					newProfilePath := signingSyncBatchProfilePath(bundleID, options.ProfileType, "new")
					if err := new(signingPushFileCount).check(store, stored.newCertificateRepositoryPaths(newProfilePath, bundleID, options.ProfileType), superseded); err != nil {
						return err
					}
					return preflightSigningAssetDestinationsForProfile(store, plan, options.ProfileType, profilePath)
				},
				BeforeCreate: beforeProfileCreate(bundleID),
				CreateContext: func() (context.Context, context.CancelFunc) {
					return d.Timeout(ctx)
				},
				CertificateFilter:  identityCertificateFilter(identity, d.Now),
				RenewExpired:       options.RenewExpired,
				ForceForNewDevices: options.ForceForNewDevices,
				IncludeMacDevices:  options.IncludeMacDevices,
			},
		)
		cancelAssets()
		if createdIdentity.CertificateAttempted {
			attemptedIdentity = createdIdentity
		}
		if err != nil {
			candidateTargets := append([]signingSyncBatchTarget(nil), targets...)
			if createdIdentity.CertificateAttempted || progress.ProfileCreateAttempted || progress.ReplacementAttempted {
				candidate := signingSyncBatchTarget{
					BundleID:               bundleID,
					BundleIDResourceID:     bundleIDResponse.Data.ID,
					ProfileType:            options.ProfileType,
					Certificates:           append([]asc.Resource[asc.CertificateAttributes](nil), progress.Certificates...),
					CertificateAttempted:   createdIdentity.CertificateAttempted,
					ProfileCreateAttempted: progress.ProfileCreateAttempted,
					ProfileLifecycle:       progress.Lifecycle,
				}
				switch {
				case createdIdentity.CertificateID != "" && createdIdentity.P12Path != "":
					candidate.CertificateCreationState = "created"
				case createdIdentity.CertificateAttempted:
					candidate.CertificateCreationState = "unknown"
				case options.CreateMissingCertificate:
					candidate.CertificateCreationState = "reused"
				}
				if progress.ProfileCreateAttempted {
					candidate.ProfileCreationState = "unknown"
				}
				candidateTargets = append(candidateTargets, candidate)
			}
			return partial(
				fmt.Errorf("resolve signing assets for %s: %w", bundleID, err),
				candidateTargets,
			)
		}
		if created {
			fmt.Fprintf(d.IO.ErrOut, "Created new profile for %s\n", bundleID)
		}
		reportSigningProfileLifecycle(d, bundleID, progress.Lifecycle)

		target := signingSyncBatchTarget{
			BundleID:             bundleID,
			BundleIDResourceID:   bundleIDResponse.Data.ID,
			ProfileType:          options.ProfileType,
			Profile:              profile,
			Certificates:         certificates.Data,
			ProfileCreated:       created,
			CertificateAttempted: createdIdentity.CertificateAttempted,
			ProfileLifecycle:     progress.Lifecycle,
		}
		if createdIdentity.CertificateID != "" && createdIdentity.P12Path != "" {
			target.CertificateCreationState = "created"
		} else if options.CreateMissingCertificate {
			target.CertificateCreationState = "reused"
		}
		if created {
			target.ProfileCreationState = "created"
		} else if options.CreateMissing {
			target.ProfileCreationState = "reused"
		}
		if identity != nil {
			if err := validateIdentityForResolvedAssets(identity, profile, certificates, bundleID, options.ProfileType, d.Now()); err != nil {
				candidateTargets := append(append([]signingSyncBatchTarget(nil), targets...), target)
				return partial(fmt.Errorf("validate signing identity for %s: %w", bundleID, err), candidateTargets)
			}
		}
		targets = append(targets, target)
	}

	if err := prepareRepository(); err != nil {
		return partial(err, targets)
	}

	legacyFiles, identityCore, err := preflightSigningSyncBatchRepository(d, store, targets, identity, options.Password)
	if err != nil {
		return partial(err, targets)
	}

	for _, file := range legacyFiles {
		var err error
		if file.Profile != nil {
			err = writeOrReuseSigningProfileArtifact(store, file.RelativePath, file.Plaintext, options.Password, *file.Profile)
		} else {
			err = writeOrReuseSigningSyncLegacyArtifact(store, file.RelativePath, file.Plaintext, options.Password)
		}
		if err != nil {
			return partial(fmt.Errorf("encrypt %s: %w", file.RelativePath, err), targets)
		}
		fmt.Fprintf(d.IO.ErrOut, "  Encrypted %s\n", file.RelativePath)
	}
	for _, target := range targets {
		if target.IdentityArtifacts == nil {
			continue
		}
		if err := writeOrReuseSigningIdentityArtifacts(store, target.IdentityArtifacts, options.Password); err != nil {
			return partial(fmt.Errorf("encrypt signing identity for %s: %w", target.BundleID, err), targets)
		}
		fmt.Fprintf(d.IO.ErrOut, "  Encrypted %s\n", target.IdentityArtifacts.IdentityPath)
		fmt.Fprintf(d.IO.ErrOut, "  Encrypted %s\n", target.IdentityArtifacts.BindingPath)
	}

	for index := range targets {
		target := &targets[index]
		replaced := replacedProfiles[target.BundleID]
		ownContextPath := ""
		if target.IdentityArtifacts != nil {
			ownContextPath = target.IdentityArtifacts.BindingPath
		}
		storedContexts, err := rebindIdentityContexts(stored.identityContexts(replaced, target.ProfilePath, ownContextPath), target.Profile, target.ProfilePath, target.ProfileContent)
		if err != nil {
			return partial(fmt.Errorf("update stored signing identity for %s: %w", target.BundleID, err), targets)
		}
		for _, identityContext := range storedContexts {
			if err := store.ReplaceEncryptedFileWithMetadata(identityContext.BindingPath, identityContext.BindingData, options.Password, identityContext.BindingMetadata); err != nil {
				return partial(fmt.Errorf("encrypt signing identity context for %s: %w", target.BundleID, err), targets)
			}
			target.Files = append(target.Files, identityContext.BindingPath)
			fmt.Fprintf(d.IO.ErrOut, "  Encrypted %s\n", identityContext.BindingPath)
		}
		if signingLifecycleReplacedProfileID(target.ProfileLifecycle) == "" {
			continue
		}
		removed, err := removeSupersededProfileArtifacts(store, stored, target.BundleID, target.ProfileType, replaced, target.ProfilePath)
		if err != nil {
			return partial(fmt.Errorf("remove replaced profile artifacts for %s: %w", target.BundleID, err), targets)
		}
		for _, path := range removed {
			fmt.Fprintf(d.IO.ErrOut, "  Removed %s\n", path)
		}
	}

	commitMessage := fmt.Sprintf("Update signing assets for %s (%d targets)", options.ProfileType, len(targets))
	if err := publishSigningPush(ctx, transport, store, commitMessage); err != nil {
		return partial(err, targets)
	}
	fmt.Fprintln(d.IO.ErrOut, "Done")

	result := SyncResult{
		Operation:       "push",
		RepoURL:         transport.Locator(),
		Storage:         transport.Storage(),
		ProfileType:     options.ProfileType,
		Files:           make([]string, 0),
		IdentityPresent: identity != nil,
		Targets:         make([]SyncTargetResult, 0, len(targets)),
		BundleIDs:       bundleIDs,
	}
	result.MarkBatch()
	if identity != nil {
		result.IdentitySHA256 = identity.CertificateSHA256
		if identityCore != "" {
			result.SensitiveFiles = []string{identityCore}
		}
	}
	for _, target := range targets {
		result.CertificateIDs = append(result.CertificateIDs, extractIDs(target.Certificates)...)
		result.CertificateCreationState = mergeSigningCreationState(result.CertificateCreationState, target.CertificateCreationState)
		result.ProfileCreationState = mergeSigningCreationState(result.ProfileCreationState, target.ProfileCreationState)
	}
	result.CertificateIDs = uniqueSortedSigningSyncStrings(result.CertificateIDs)

	for _, target := range targets {
		files := uniqueSortedSigningSyncStrings(target.Files)
		result.Targets = append(result.Targets, SyncTargetResult{
			BundleID:                 target.BundleID,
			ProfileType:              target.ProfileType,
			ProfilePath:              target.ProfilePath,
			ProfileCreated:           target.ProfileCreated,
			CertificateCreationState: target.CertificateCreationState,
			ProfileCreationState:     target.ProfileCreationState,
			Files:                    files,
			ProfileLifecycle:         target.ProfileLifecycle,
		})
		result.Files = append(result.Files, files...)
	}
	result.Files = uniqueSortedSigningSyncStrings(result.Files)
	return result, nil
}

func signingSyncBatchPartialResult(options signingSyncBatchOptions, bundleIDs []string, targets []signingSyncBatchTarget, identity *signingIdentity) SyncResult {
	locator := sanitizeRepoURLForOutput(options.RepoURL)
	storage := gitSigningSyncStorage(options.RepoURL, options.Branch)
	if options.Transport != nil {
		locator = options.Transport.Locator()
		storage = options.Transport.Storage()
	}
	result := SyncResult{
		Operation:       "push",
		RepoURL:         locator,
		Storage:         storage,
		ProfileType:     options.ProfileType,
		Files:           []string{},
		IdentityPresent: identity != nil,
		BundleIDs:       append([]string(nil), bundleIDs...),
		Targets:         make([]SyncTargetResult, 0, len(targets)),
		Partial:         len(targets) > 0,
	}
	result.MarkBatch()
	if identity != nil {
		result.IdentitySHA256 = identity.CertificateSHA256
	}
	for _, target := range targets {
		files := uniqueSortedSigningSyncStrings(target.Files)
		result.Targets = append(result.Targets, SyncTargetResult{
			BundleID:                 target.BundleID,
			ProfileType:              target.ProfileType,
			ProfilePath:              target.ProfilePath,
			ProfileCreated:           target.ProfileCreated,
			CertificateCreationState: target.CertificateCreationState,
			ProfileCreationState:     target.ProfileCreationState,
			Files:                    files,
			ProfileLifecycle:         target.ProfileLifecycle,
		})
		result.Files = append(result.Files, files...)
		result.CertificateIDs = append(result.CertificateIDs, extractIDs(target.Certificates)...)
		result.CertificateCreationState = mergeSigningCreationState(result.CertificateCreationState, target.CertificateCreationState)
		result.ProfileCreationState = mergeSigningCreationState(result.ProfileCreationState, target.ProfileCreationState)
	}
	result.Files = uniqueSortedSigningSyncStrings(result.Files)
	result.CertificateIDs = uniqueSortedSigningSyncStrings(result.CertificateIDs)
	if result.Partial {
		result.PublicationState = "unknown"
		if result.ProfileCreationState == "" {
			result.ProfileCreationState = "unknown"
		}
		if options.CreateMissingCertificate && result.CertificateCreationState == "" {
			result.CertificateCreationState = "unknown"
		}
	}
	return result
}

func mergeSigningCreationState(current, next string) string {
	if current == "unknown" || next == "unknown" {
		return "unknown"
	}
	if current == "created" || next == "created" {
		return "created"
	}
	if current == "reused" || next == "reused" {
		return "reused"
	}
	return current
}

func signingSyncBatchPublicationError(err error, targets []signingSyncBatchTarget) error {
	if err == nil {
		return nil
	}
	for _, target := range targets {
		if target.ProfileCreated {
			return fmt.Errorf("%w; repository publication did not complete; earlier App Store Connect profile creations may remain", err)
		}
	}
	return err
}

// preflightSigningSyncBatchRepository prepares every encrypted artifact for
// the resolved targets and checks each repository destination without
// writing. It fills each target's repository paths and files.
func preflightSigningSyncBatchRepository(d *shared.Deps, store *signingpkg.GitStore, targets []signingSyncBatchTarget, identity *signingIdentity, password string) ([]signingSyncBatchLegacyFile, string, error) {
	legacyFiles, identityCore, err := prepareSigningSyncBatchFiles(d, store, targets, identity, password)
	if err != nil {
		return nil, "", err
	}
	if err := store.CheckEncryptedRepositoryPaths(signingSyncBatchRepositoryPaths(legacyFiles, targets)); err != nil {
		return nil, "", fmt.Errorf("preflight repository paths: %w", err)
	}
	for _, file := range legacyFiles {
		var err error
		if file.Profile != nil {
			_, err = preflightSigningProfileArtifact(store, file.RelativePath, file.Plaintext, password, *file.Profile)
		} else {
			_, err = preflightSigningSyncLegacyArtifact(store, file.RelativePath, file.Plaintext, password)
		}
		if err != nil {
			return nil, "", fmt.Errorf("preflight %s: %w", file.RelativePath, err)
		}
	}
	for _, target := range targets {
		if target.IdentityArtifacts == nil {
			continue
		}
		if err := preflightSigningIdentityArtifactsForContextUpdate(store, target.IdentityArtifacts, password); err != nil {
			return nil, "", fmt.Errorf("preflight signing identity for %s: %w", target.BundleID, err)
		}
	}
	return legacyFiles, identityCore, nil
}

func signingSyncBatchRepositoryPaths(legacyFiles []signingSyncBatchLegacyFile, targets []signingSyncBatchTarget) []string {
	paths := make([]string, 0, len(legacyFiles)+len(targets)*2)
	for _, file := range legacyFiles {
		paths = append(paths, file.RelativePath)
	}
	for _, target := range targets {
		if target.IdentityArtifacts != nil {
			paths = append(paths, target.IdentityArtifacts.IdentityPath, target.IdentityArtifacts.BindingPath)
		}
	}
	return paths
}

func prepareSigningSyncBatchFiles(d *shared.Deps, store *signingpkg.GitStore, targets []signingSyncBatchTarget, identity *signingIdentity, password string) ([]signingSyncBatchLegacyFile, string, error) {
	legacyByPath := make(map[string][]byte)
	profileMetadataByPath := make(map[string]signingpkg.EncryptedFileMetadata)
	legacyOrder := make([]string, 0)
	certificateContentByID := make(map[string][]byte)
	certificatePathByID := make(map[string]string)
	certificateIDByPath := make(map[string]string)
	var sharedIdentityArtifacts *signingIdentityArtifacts
	identityCore := ""

	for index := range targets {
		target := &targets[index]
		if target.Profile == nil {
			return nil, "", fmt.Errorf("profile for %s is missing", target.BundleID)
		}
		profileContent, err := decodeBase64Content("profile", target.Profile.Data.Attributes.ProfileContent)
		if err != nil {
			return nil, "", fmt.Errorf("decode profile for %s: %w", target.BundleID, err)
		}
		if strings.TrimSpace(target.Profile.Data.ID) == "" {
			return nil, "", fmt.Errorf("profile for %s has no resource ID", target.BundleID)
		}
		target.ProfileContent = profileContent
		target.ProfilePath = signingSyncBatchProfilePath(target.BundleID, target.ProfileType, target.Profile.Data.ID)
		target.ProfilePath, err = resolveCompatibleSigningProfilePath(store, target.ProfilePath)
		if err != nil {
			return nil, "", fmt.Errorf("resolve profile repository path for %s: %w", target.BundleID, err)
		}
		profileMetadata, err := signingProfileArtifactMetadata(target.Profile, target.BundleID, target.ProfileType)
		if err != nil {
			return nil, "", fmt.Errorf("profile for %s metadata: %w", target.BundleID, err)
		}
		if existing, exists := profileMetadataByPath[target.ProfilePath]; exists && !sameSigningProfileArtifactScope(existing, profileMetadata) {
			return nil, "", fmt.Errorf("profile for %s maps to a conflicting authenticated scope", target.BundleID)
		}
		profileMetadataByPath[target.ProfilePath] = profileMetadata
		if err := addSigningSyncBatchLegacyFile(legacyByPath, &legacyOrder, target.ProfilePath, profileContent); err != nil {
			return nil, "", fmt.Errorf("profile for %s: %w", target.BundleID, err)
		}
		target.Files = append(target.Files, target.ProfilePath)

		if identity != nil {
			if err := validateIdentityForResolvedAssets(identity, target.Profile, &asc.CertificatesResponse{Data: target.Certificates}, target.BundleID, target.ProfileType, d.Now()); err != nil {
				return nil, "", fmt.Errorf("validate signing identity for %s: %w", target.BundleID, err)
			}
			artifacts, err := prepareSigningIdentityArtifacts(identity, password, target.BundleID, target.ProfileType)
			if err != nil {
				return nil, "", fmt.Errorf("prepare signing identity for %s: %w", target.BundleID, err)
			}
			if sharedIdentityArtifacts == nil {
				sharedIdentityArtifacts = artifacts
				identityCore = artifacts.IdentityPath
			} else {
				artifacts.IdentityPath = sharedIdentityArtifacts.IdentityPath
				artifacts.IdentityData = sharedIdentityArtifacts.IdentityData
				artifacts.IdentityMetadata = sharedIdentityArtifacts.IdentityMetadata
			}
			if err := bindSigningIdentityProfile(artifacts, target.Profile, target.ProfilePath, profileContent); err != nil {
				return nil, "", fmt.Errorf("bind signing identity for %s: %w", target.BundleID, err)
			}
			target.IdentityArtifacts = artifacts
			target.Files = append(target.Files, artifacts.IdentityPath, artifacts.BindingPath)
		}

		for _, certificate := range target.Certificates {
			certificateContent, err := decodeBase64Content("certificate", certificate.Attributes.CertificateContent)
			if err != nil {
				return nil, "", fmt.Errorf("decode certificate %s for %s: %w", certificate.ID, target.BundleID, err)
			}
			relPath := filepath.Join("certs", certDirectoryName(target.ProfileType), safeFileName(certificate.Attributes.SerialNumber, certificate.ID)+".cer")
			certificateID := strings.TrimSpace(certificate.ID)
			if certificateID != "" {
				if existing, ok := certificateContentByID[certificateID]; ok && !bytes.Equal(existing, certificateContent) {
					return nil, "", fmt.Errorf("certificate %s returned conflicting content", certificateID)
				}
				if existingPath, ok := certificatePathByID[certificateID]; ok && existingPath != relPath {
					return nil, "", fmt.Errorf("certificate %s maps to conflicting repository paths", certificateID)
				}
				certificateContentByID[certificateID] = append([]byte(nil), certificateContent...)
				certificatePathByID[certificateID] = relPath
			}
			if existingID, ok := certificateIDByPath[relPath]; !ok || certificateID < existingID {
				certificateIDByPath[relPath] = certificateID
			}
			if err := addSigningSyncBatchLegacyFile(legacyByPath, &legacyOrder, relPath, certificateContent); err != nil {
				return nil, "", fmt.Errorf("certificate %s for %s: %w", certificate.ID, target.BundleID, err)
			}
			target.Files = append(target.Files, relPath)
		}
	}

	if err := store.CheckEncryptedRepositoryPaths(append([]string(nil), legacyOrder...)); err != nil {
		return nil, "", err
	}
	sort.Slice(legacyOrder, func(i, j int) bool {
		left, right := legacyOrder[i], legacyOrder[j]
		leftCertificate := strings.HasPrefix(filepath.ToSlash(left), "certs/")
		rightCertificate := strings.HasPrefix(filepath.ToSlash(right), "certs/")
		if leftCertificate != rightCertificate {
			return leftCertificate
		}
		if leftCertificate {
			leftID, rightID := certificateIDByPath[left], certificateIDByPath[right]
			if leftID != rightID {
				return leftID < rightID
			}
		}
		return left < right
	})
	legacyFiles := make([]signingSyncBatchLegacyFile, 0, len(legacyOrder))
	for _, path := range legacyOrder {
		file := signingSyncBatchLegacyFile{RelativePath: path, Plaintext: legacyByPath[path]}
		if metadata, exists := profileMetadataByPath[path]; exists {
			metadataCopy := metadata
			file.Profile = &metadataCopy
		}
		legacyFiles = append(legacyFiles, file)
	}
	return legacyFiles, identityCore, nil
}

func addSigningSyncBatchLegacyFile(files map[string][]byte, order *[]string, relPath string, plaintext []byte) error {
	if existing, ok := files[relPath]; ok {
		if !bytes.Equal(existing, plaintext) {
			return fmt.Errorf("repository path %s maps to conflicting certificate or profile content", relPath)
		}
		return nil
	}
	files[relPath] = append([]byte(nil), plaintext...)
	*order = append(*order, relPath)
	return nil
}

func preflightSigningSyncBatchProfileCreate(store *signingpkg.GitStore, plan profileCreatePlan, profileType string) error {
	certDir := certDirectoryName(profileType)
	for _, certificate := range plan.Certificates {
		relPath := filepath.Join("certs", certDir, safeFileName(certificate.Attributes.SerialNumber, certificate.ID)+".cer")
		if err := store.CheckWriteEncryptedFile(relPath); err != nil {
			return fmt.Errorf("preflight certificate destination: %w", err)
		}
	}
	profileExtension := shared.ProvisioningProfileExtension("", profileType)
	placeholder := filepath.Join("profiles", profileDirectoryName(profileType), "target-placeholder"+profileExtension)
	if err := store.CheckEncryptedFileParent(placeholder); err != nil {
		return fmt.Errorf("preflight profile destination: %w", err)
	}
	return nil
}

func preflightSigningSyncLegacyArtifact(store *signingpkg.GitStore, relPath string, wanted []byte, password string) (bool, error) {
	existing, metadata, err := store.ReadEncryptedFileWithMetadata(relPath, password)
	if errors.Is(err, os.ErrNotExist) {
		if err := store.CheckNewEncryptedFile(relPath); err != nil {
			return false, err
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("existing signing artifact cannot be authenticated")
	}
	if metadata.Version != 0 {
		return false, fmt.Errorf("existing signing artifact has incompatible authenticated metadata")
	}
	if bytes.Equal(existing, wanted) {
		return true, nil
	}
	if err := store.CheckWriteEncryptedFile(relPath); err != nil {
		return false, err
	}
	return false, nil
}

func writeOrReuseSigningSyncLegacyArtifact(store *signingpkg.GitStore, relPath string, plaintext []byte, password string) error {
	same, err := preflightSigningSyncLegacyArtifact(store, relPath, plaintext, password)
	if err != nil || same {
		return err
	}
	return store.WriteEncryptedFile(relPath, plaintext, password)
}

func signingSyncBatchProfilePath(bundleID, profileType, profileID string) string {
	profileExtension := shared.ProvisioningProfileExtension("", profileType)
	return filepath.Join(
		"profiles",
		profileDirectoryName(profileType),
		safeFileName(bundleID, "bundle")+"--"+safeFileName(profileID, "profile")+profileExtension,
	)
}

func uniqueSortedSigningSyncStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	sorted := append([]string(nil), values...)
	sort.Strings(sorted)
	unique := sorted[:0]
	for _, value := range sorted {
		if len(unique) == 0 || unique[len(unique)-1] != value {
			unique = append(unique, value)
		}
	}
	return unique
}
