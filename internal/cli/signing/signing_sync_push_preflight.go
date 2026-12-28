package signing

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

// fetchSigningPushRepository fetches the encrypted store and authenticates
// every artifact in it. A push with another password would publish a store no
// single password opens, so this runs before App Store Connect is changed.
func fetchSigningPushRepository(ctx context.Context, transport signingSyncTransport, store *signingpkg.GitStore, password string) error {
	if err := transport.Fetch(ctx, store, true); err != nil {
		return err
	}
	files, err := store.ListEncryptedFiles()
	if err != nil {
		return err
	}
	for _, file := range files {
		if _, _, err := store.ReadEncryptedFileWithMetadata(file, password); err != nil {
			return fmt.Errorf("the sync password does not open %s in the signing repository: %w", file, err)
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

// newCertificateRepositoryPaths are the files a push adds together with a
// certificate that does not exist yet, under stand-in names.
func newCertificateRepositoryPaths(profilePath string) []string {
	return []string{profilePath, "certs/new.cer", "identities/new.p12"}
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

// identityContextsForProfile returns the stored identity contexts that point
// at a profile artifact this push replaces: the profile with replacedProfileID
// or the artifact at profilePath. Pull rejects the whole repository when such a
// context still describes the earlier profile. The context at ownPath is
// written from the identity this push supplies and is left out.
func identityContextsForProfile(store *signingpkg.GitStore, password, replacedProfileID, profilePath, ownPath string) ([]*signingIdentityArtifacts, error) {
	files, err := store.ListEncryptedFiles()
	if err != nil {
		return nil, err
	}
	var contexts []*signingIdentityArtifacts
	for _, file := range files {
		canonical := canonicalSigningPullPath(file)
		if !strings.HasPrefix(canonical, "identity-contexts/") || canonical == canonicalSigningPullPath(ownPath) {
			continue
		}
		_, metadata, err := store.ReadEncryptedFileWithMetadata(file, password)
		if err != nil {
			return nil, fmt.Errorf("authenticate %s: %w", file, err)
		}
		replaced := replacedProfileID != "" && metadata.ProfileResourceID == replacedProfileID
		overwritten := profilePath != "" && canonicalSigningPullPath(metadata.ProfilePath) == canonicalSigningPullPath(profilePath)
		if metadata.Kind != "identity-context" || (!replaced && !overwritten) {
			continue
		}
		contexts = append(contexts, &signingIdentityArtifacts{
			IdentityMetadata: signingpkg.EncryptedFileMetadata{CertificateSHA256: metadata.CertificateSHA256, TeamID: metadata.TeamID},
			BindingPath:      file,
			BindingMetadata:  metadata,
		})
	}
	return contexts, nil
}

func errStoredIdentityNotInProfile(fingerprint string) error {
	return fmt.Errorf("the signing repository holds the identity %s for this profile, but the new profile does not contain its certificate; pass a signing identity of the new profile with --identity", fingerprint)
}

// checkIdentityContextsKeepCertificate runs before a profile is replaced and
// refuses a replacement that a stored identity could not sign with.
func checkIdentityContextsKeepCertificate(contexts []*signingIdentityArtifacts, certificates []asc.Resource[asc.CertificateAttributes]) error {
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
