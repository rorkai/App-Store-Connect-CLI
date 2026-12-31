package signing

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	modernpkcs12 "software.sslmate.com/src/go-pkcs12"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

func syncCheckCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("check", flag.ExitOnError)

	repoURL := fs.String("repo", "", "Git repo URL (required with --storage git)")
	passwordFile := fs.String("password-file", "", "Protected file containing the repository encryption password (or set ASC_SIGNING_SYNC_PASSWORD)")
	branch := fs.String("branch", "main", "Git branch")
	sourceFormat := fs.String("source-format", "", "Set to openssl to check an OpenSSL-encrypted signing repository from --repo (a Git URL or local checkout; --branch then defaults to master)")
	minimumValidityDays := fs.Int("minimum-validity-days", 0, "Report files that expire within this many days as expiring")
	offline := fs.Bool("offline", false, "Do not contact App Store Connect; read the store and check only its files")
	storageFlags := bindSigningSyncStorageFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "check",
		ShortUsage: "asc signing sync check [--storage STORAGE] [storage options] [--source-format openssl] [--password-file PATH] [--minimum-validity-days N] [--offline]",
		ShortHelp:  "Check whether the signing files of a store still work.",
		LongHelp: `Check every signing identity and provisioning profile of a signing sync store,
without changing the store or App Store Connect. The files are decrypted in
memory only, and no keychain is used.

` + signingCheckStatesHelp + `
  certificate-missing   the store has no .cer file for the profile, so sync pull --bundle-id refuses it

A store with files of several teams exits 1 with any API key, because one key
can judge only its own team. Read state for each file, or use --offline.

A file that a working one replaces, such as the previous profile of a renewed
one, has unused set and does not fail the check. An unexpired profile without
its .cer file still fails it, because a pull for the bundle ID reads it too.

` + signingCheckLimitsHelp + `

Examples:
  asc signing sync check --repo git@github.com:team/certs.git --password-file ~/.config/asc/signing-sync-password
  asc signing sync check --repo git@github.com:team/certs.git --password-file ~/.config/asc/signing-sync-password --minimum-validity-days 30 --output table
  asc signing sync check --storage object --object-bucket team-certs --object-prefix asc/ --password-file ~/.config/asc/signing-sync-password`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			if err := d.RejectBlankFlags(fs, "password-file", "branch", "gitlab-host", "object-prefix", "object-region", "object-endpoint"); err != nil {
				return err
			}
			repo := strings.TrimSpace(*repoURL)
			openSSLSource, sourceBranch, err := parseSigningPullSourceFormat(d, providedSigningSyncFlags(fs), *sourceFormat, *storageFlags.storage, repo, *branch)
			if err != nil {
				return err
			}
			selection, err := parseSigningSyncStorage(d, fs, storageFlags, repo, *branch)
			if err != nil {
				return err
			}
			if err := validateSigningCheckMinimumValidity(d, *minimumValidityDays); err != nil {
				return err
			}
			password, err := resolveSyncPassword(d, *passwordFile)
			if err != nil {
				return err
			}
			if !*offline {
				// Missing credentials fail before the store is downloaded.
				if _, err := d.Client(); err != nil {
					return fmt.Errorf("signing sync check: %w", err)
				}
			}

			check := &signingCheck{now: d.Now(), minimumValidityDays: *minimumValidityDays, store: true}
			var result asc.SigningCheckResult
			if openSSLSource {
				result.SourceFormat = signingSyncSourceFormatOpenSSL
				result.RepoURL, err = check.loadOpenSSLSource(ctx, d, repo, sourceBranch, password)
			} else {
				check.pushFlags = signingCheckStorageFlags(fs)
				var transport signingSyncTransport
				transport, err = selection.transport(ctx, d)
				if err != nil {
					return err
				}
				result.RepoURL, result.Storage = transport.Locator(), transport.Storage()
				err = check.loadStore(ctx, d, transport, repo, *branch, password)
			}
			if err != nil {
				return fmt.Errorf("signing sync check: %w", err)
			}
			if len(check.targets) == 0 {
				return errors.New("signing sync check: the store holds no signing identity or provisioning profile")
			}
			return check.run(ctx, d, "signing sync check", *offline, result, output)
		},
	}
}

// loadStore downloads the encrypted files into a temporary directory and
// decrypts them in memory. Like pull, it refuses a store whose identities,
// contexts, and profiles contradict each other.
func (check *signingCheck) loadStore(ctx context.Context, d *shared.Deps, transport signingSyncTransport, repo, branch, password string) error {
	tmpDir, err := os.MkdirTemp("", "asc-signing-sync-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	store := newSigningSyncStore(transport, tmpDir, repo, branch)
	defer func() { _ = store.Cleanup() }()
	if err := transport.Fetch(ctx, store, false); err != nil {
		return err
	}
	files, err := readSigningNukeFiles(store, password)
	if err != nil {
		return err
	}
	for index := range files {
		file := &files[index]
		file.Sensitive, file.Identity, err = classifySigningFile(file.RelativePath, file.Plaintext, file.Metadata, password)
		if err != nil {
			return fmt.Errorf("validate %s: %w", file.RelativePath, err)
		}
	}
	if _, err := validateIdentityArtifactGraph(d, files); err != nil {
		return err
	}
	return check.addStoredFiles(files, password)
}

func (check *signingCheck) addStoredFiles(files []decryptedSigningFile, password string) error {
	profileTypes := make(map[string]string)
	check.links = make(map[string]string)
	for _, file := range files {
		switch file.Metadata.Kind {
		case signingProfileArtifactKind:
			profileTypes[canonicalSigningPullPath(file.RelativePath)] = file.Metadata.ProfileType
		case "identity-context":
			var binding identityContextBinding
			if err := json.Unmarshal(file.Plaintext, &binding); err != nil {
				return fmt.Errorf("decode identity context: %w", err)
			}
			profilePath := canonicalSigningPullPath(binding.ProfilePath)
			profileTypes[profilePath] = binding.ProfileType
			check.links[profilePath] = binding.CertificateSHA256
		}
	}
	for _, file := range files {
		path := canonicalSigningPullPath(file.RelativePath)
		switch {
		case file.Identity:
			_, certificate, err := modernpkcs12.Decode(file.Plaintext, password)
			if err != nil {
				return fmt.Errorf("decode identity %s: password or file is invalid", path)
			}
			check.addIdentity(path, certificate)
		case strings.HasSuffix(strings.ToLower(path), ".cer"):
			certificate, err := x509.ParseCertificate(file.Plaintext)
			if err != nil {
				return fmt.Errorf("stored certificate %s is invalid", path)
			}
			check.certificates = append(check.certificates, certificate)
		case shared.IsProvisioningProfilePath(path):
			profile, err := parseIdentityMobileProvision(file.Plaintext)
			if err != nil {
				return fmt.Errorf("stored profile %s is invalid: %w", path, err)
			}
			check.addProfile(path, profileTypes[path], file.Plaintext, profile)
		}
	}
	return nil
}

func (check *signingCheck) loadOpenSSLSource(ctx context.Context, d *shared.Deps, repo, branch, password string) (string, error) {
	root, label, cleanup, err := openOpenSSLImportSource(ctx, d, repo, branch, (*signingpkg.GitStore).Clone)
	if err != nil {
		return "", err
	}
	defer cleanup()
	certificates, profiles, skipped, err := loadOpenSSLImportSource(d, root, password, true)
	if err != nil {
		return "", err
	}
	for _, certificate := range certificates {
		check.addIdentity(certificate.sourcePath, certificate.cert)
	}
	for _, profile := range profiles {
		check.addProfile(profile.sourcePath, profile.profileType, profile.content, profile.profile)
	}
	for _, entry := range skipped {
		check.gaps = append(check.gaps, asc.SigningCheckGap(entry))
	}
	return label, nil
}
