package signing

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

// signingPushRepository is the authenticated metadata of the stored artifacts
// by repository path, as fetched.
type signingPushRepository map[string]signingStoredArtifact

type signingStoredArtifact struct {
	signingpkg.EncryptedFileMetadata
	// importedProfileUUID identifies a stored profile without metadata.
	importedProfileUUID string
	// The others are read from the same content. A Mac profile does not tell its
	// type, so that comes from its identity context and is empty without one.
	importedProfileSHA  string
	importedProfileName string
	importedBundleID    string
	importedProfileType string
	importedTeamID      string
	importedMacProfile  bool
}

// fetchSigningPushRepository fetches the encrypted store and authenticates
// every artifact in it. A push with another password would publish a store no
// single password opens, so this runs before App Store Connect is changed.
func fetchSigningPushRepository(ctx context.Context, transport signingSyncTransport, store *signingpkg.GitStore, password string) (signingPushRepository, error) {
	if err := transport.Fetch(ctx, store, true); err != nil {
		return nil, err
	}
	files, err := store.ListEncryptedFiles()
	if err != nil {
		return nil, err
	}
	if err := checkEncryptedSigningRepositorySize(store, files); err != nil {
		return nil, err
	}
	stored := make(signingPushRepository, len(files))
	for _, file := range files {
		plaintext, metadata, err := store.ReadEncryptedFileWithMetadata(file, password)
		if err != nil {
			return nil, fmt.Errorf("the sync password does not open %s in the signing repository: %w", file, err)
		}
		artifact := signingStoredArtifact{EncryptedFileMetadata: metadata}
		if metadata.Version == 0 && strings.HasPrefix(canonicalSigningPullPath(file), "profiles/") {
			if profile, err := parseIdentityMobileProvision(plaintext); err == nil {
				artifact.importedProfileUUID, artifact.importedProfileName = profile.UUID, profile.Name
				digest := sha256.Sum256(plaintext)
				artifact.importedProfileSHA = hex.EncodeToString(digest[:])
				artifact.importedProfileType = inferSigningCheckProfileType(profile)
				if signingPullProfilePlatformMatches(profile, "MAC_") {
					// A profile for several platforms gets its type from its
					// identity contexts only.
					artifact.importedProfileType = ""
					artifact.importedMacProfile = !signingPullProfilePlatformMatches(profile, "IOS_") && !signingPullProfilePlatformMatches(profile, "TVOS_")
				}
				if len(profile.TeamIdentifier) > 0 {
					artifact.importedTeamID = strings.TrimSpace(profile.TeamIdentifier[0])
				}
				if bundleID, err := signingPullProfileBundleID(profile); err == nil {
					artifact.importedBundleID = bundleID
				}
			}
		}
		stored[file] = artifact
	}
	stored.addImportedProfileTypes()
	return stored, nil
}

// addImportedProfileTypes takes the type of an imported profile whose content
// does not tell it from the identity contexts of exactly that content.
func (stored signingPushRepository) addImportedProfileTypes() {
	for file, artifact := range stored {
		if artifact.importedProfileUUID == "" || artifact.importedProfileType != "" {
			continue
		}
		types := make(map[string]struct{})
		for _, binding := range stored {
			if binding.Kind == "identity-context" && canonicalSigningPullPath(binding.ProfilePath) == canonicalSigningPullPath(file) &&
				strings.EqualFold(binding.ProfileSHA256, artifact.importedProfileSHA) {
				types[binding.ProfileType] = struct{}{}
			}
		}
		if len(types) == 1 {
			for profileType := range types {
				artifact.importedProfileType = profileType
			}
			stored[file] = artifact
		}
	}
}

// checkImportedProfile refuses to replace an imported profile of another bundle
// ID or type at the same path. Its own scope is not in the metadata, and an
// identity context that points at it would make every later pull fail.
func (stored signingPushRepository) checkImportedProfile(profilePath, bundleID, profileType string) error {
	for file, artifact := range stored {
		if artifact.importedProfileUUID == "" || canonicalSigningPullPath(file) != canonicalSigningPullPath(profilePath) {
			continue
		}
		if artifact.importedBundleID != "" && artifact.importedBundleID != bundleID {
			return fmt.Errorf("the signing repository stores a profile of %s at %s; use a profile with another name for %s", artifact.importedBundleID, file, bundleID)
		}
		if artifact.importedProfileType != "" && !strings.EqualFold(artifact.importedProfileType, profileType) {
			return fmt.Errorf("the signing repository stores a %s profile at %s; use a %s profile with another name", artifact.importedProfileType, file, profileType)
		}
		if artifact.importedMacProfile && !strings.HasPrefix(profileType, "MAC_") {
			return fmt.Errorf("the signing repository stores a Mac profile at %s; use a %s profile with another name", file, profileType)
		}
	}
	return nil
}

// signingPushFileCount counts the files a push would leave in the repository,
// before it writes any, across all of its targets.
type signingPushFileCount struct {
	planned map[string]struct{}
	removed map[string]struct{}
}

// check adds the paths one target writes and removes. It refuses a repository
// with more files than pull accepts.
func (count *signingPushFileCount) check(store *signingpkg.GitStore, planned, removed []string) error {
	if count.planned == nil {
		count.planned = make(map[string]struct{})
		count.removed = make(map[string]struct{})
	}
	for _, path := range planned {
		count.planned[canonicalSigningPullPath(path)] = struct{}{}
	}
	for _, path := range removed {
		count.removed[canonicalSigningPullPath(path)] = struct{}{}
	}
	existing, err := store.ListEncryptedFiles()
	if err != nil {
		return err
	}
	total := len(count.planned)
	for _, path := range existing {
		canonical := canonicalSigningPullPath(path)
		_, replaced := count.planned[canonical]
		_, gone := count.removed[canonical]
		if !replaced && !gone {
			total++
		}
	}
	if total > maxEncryptedSigningFiles {
		return fmt.Errorf("the signing repository would contain %d files; pull accepts at most %d", total, maxEncryptedSigningFiles)
	}
	return nil
}

// newCertificateRepositoryPaths are the files a push writes together with a
// certificate that does not exist yet, under stand-in names. An identity context
// that is already stored for the target is replaced.
func (stored signingPushRepository) newCertificateRepositoryPaths(profilePath, bundleID, profileType string) []string {
	contextPath := "identity-contexts/new.json"
	for file, artifact := range stored {
		if artifact.Kind == "identity-context" && artifact.BundleID == bundleID && strings.EqualFold(artifact.ProfileType, profileType) {
			contextPath = file
		}
	}
	return []string{profilePath, "certs/new.cer", "identities/new.p12", contextPath}
}

// publishSigningPush publishes the store unless pull would refuse its size.
func publishSigningPush(ctx context.Context, transport signingSyncTransport, store *signingpkg.GitStore, message string) error {
	files, err := store.ListEncryptedFiles()
	if err != nil {
		return err
	}
	if err := checkEncryptedSigningRepositorySize(store, files); err != nil {
		return err
	}
	return transport.Publish(ctx, store, message)
}

// withImportedUUIDs fills in the UUID of a replaced profile that App Store
// Connect no longer has. An imported profile has no resource ID, so its stored
// copy is found by its name, bundle ID, profile type, and team, unless
// different profiles match. A copy whose type or team is unknown stays.
func (stored signingPushRepository) withImportedUUIDs(plan profileCreatePlan, bundleID, profileType string) []asc.Resource[asc.ProfileAttributes] {
	replaced := slices.Clone(plan.Replaced)
	teamID := profilePlanTeamID(plan)
	if teamID == "" {
		return replaced
	}
	for index := range replaced {
		attributes := &replaced[index].Attributes
		if attributes.UUID != "" || attributes.Name == "" {
			continue
		}
		uuids := make(map[string]struct{})
		for _, artifact := range stored {
			if artifact.importedProfileName == attributes.Name && artifact.importedBundleID == bundleID &&
				strings.EqualFold(artifact.importedProfileType, profileType) && strings.EqualFold(artifact.importedTeamID, teamID) {
				uuids[artifact.importedProfileUUID] = struct{}{}
			}
		}
		if len(uuids) == 1 {
			for uuid := range uuids {
				attributes.UUID = uuid
			}
		}
	}
	return replaced
}

// profilePlanTeamID returns the team of the certificates of a planned profile,
// or nothing if they do not agree on one.
func profilePlanTeamID(plan profileCreatePlan) string {
	teamID := ""
	for _, resource := range plan.ProfileCertificates {
		certificate, ok := parseSigningCertificateContent(resource.Attributes)
		if !ok {
			continue
		}
		team := certificateTeamID(certificate)
		if teamID != "" && !strings.EqualFold(team, teamID) {
			return ""
		}
		teamID = team
	}
	return teamID
}

// identityContexts returns the stored contexts that point at a profile this push
// replaces: the deleted profile or the artifact at profilePath. Pull rejects the
// whole repository when such a context still describes the earlier profile. The
// context at ownPath is written from the identity this push supplies and is
// left out.
func (stored signingPushRepository) identityContexts(replaced []asc.Resource[asc.ProfileAttributes], profilePath, ownPath string) []*signingIdentityArtifacts {
	var selected []*signingIdentityArtifacts
	for _, file := range slices.Sorted(maps.Keys(stored)) {
		metadata := stored[file].EncryptedFileMetadata
		if metadata.Kind != "identity-context" || canonicalSigningPullPath(file) == canonicalSigningPullPath(ownPath) {
			continue
		}
		// An imported profile has no resource ID, so its context is found by UUID.
		points := slices.ContainsFunc(replaced, func(profile asc.Resource[asc.ProfileAttributes]) bool {
			return metadata.ProfileResourceID == profile.ID || sameProfileUUID(metadata.ProfileUUID, profile.Attributes.UUID)
		})
		points = points || profilePath != "" && canonicalSigningPullPath(metadata.ProfilePath) == canonicalSigningPullPath(profilePath)
		if !points {
			continue
		}
		selected = append(selected, &signingIdentityArtifacts{
			IdentityMetadata: signingpkg.EncryptedFileMetadata{CertificateSHA256: metadata.CertificateSHA256, TeamID: metadata.TeamID},
			BindingPath:      file,
			BindingMetadata:  metadata,
		})
	}
	return selected
}

func errStoredIdentityNotInProfile(fingerprint string) error {
	return fmt.Errorf("the signing repository holds the identity %s for this profile, but the new profile does not contain its certificate; pass a signing identity of the new profile with --identity", fingerprint)
}

// checkIdentityContextsKeepCertificate runs before a profile is replaced and
// refuses a replacement that a stored identity could not sign with.
func checkIdentityContextsKeepCertificate(contexts []*signingIdentityArtifacts, bundleID string, certificates []asc.Resource[asc.CertificateAttributes]) error {
	embedded := make(map[string]struct{}, len(certificates))
	for _, certificate := range certificates {
		der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(certificate.Attributes.CertificateContent))
		if err != nil {
			continue
		}
		digest := sha256.Sum256(der)
		embedded[strings.ToUpper(hex.EncodeToString(digest[:]))] = struct{}{}
	}
	for _, stored := range contexts {
		if stored.BindingMetadata.BundleID != bundleID {
			return fmt.Errorf("the signing repository stores a profile and signing identity of %s at %s; rename one of the two profiles", stored.BindingMetadata.BundleID, stored.BindingMetadata.ProfilePath)
		}
		fingerprint := stored.IdentityMetadata.CertificateSHA256
		if _, kept := embedded[strings.ToUpper(fingerprint)]; !kept {
			return errStoredIdentityNotInProfile(fingerprint)
		}
	}
	return nil
}

// rebindIdentityContexts points stored identity contexts at the profile this
// push writes and returns the ones that changed.
func rebindIdentityContexts(contexts []*signingIdentityArtifacts, profile *asc.ProfileResponse, profilePath string, profileContent []byte) ([]*signingIdentityArtifacts, error) {
	var changed []*signingIdentityArtifacts
	for _, stored := range contexts {
		before := stored.BindingMetadata
		if err := bindSigningIdentityProfile(stored, profile, profilePath, profileContent); err != nil {
			return nil, err
		}
		if stored.BindingMetadata == before {
			continue
		}
		parsed, err := parseIdentityMobileProvision(profileContent)
		if err != nil {
			return nil, err
		}
		if !profileEmbedsCertificate(parsed, stored.IdentityMetadata.CertificateSHA256) {
			return nil, errStoredIdentityNotInProfile(stored.IdentityMetadata.CertificateSHA256)
		}
		changed = append(changed, stored)
	}
	return changed, nil
}

func profileEmbedsCertificate(profile *identityMobileProvision, fingerprint string) bool {
	for _, der := range profile.DeveloperCertificates {
		certificate, err := x509.ParseCertificate(der)
		if err == nil && strings.EqualFold(signingCertificateSHA256(certificate), fingerprint) {
			return true
		}
	}
	return false
}
