package signing

import (
	"context"
	"crypto/subtle"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
	modernpkcs12 "software.sslmate.com/src/go-pkcs12"
)

func syncRotatePasswordCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("rotate-password", flag.ExitOnError)

	repoURL := fs.String("repo", "", "Git repo URL (required with --storage git)")
	passwordFile := fs.String("password-file", "", "Protected file containing the current repository encryption password (required)")
	newPasswordFile := fs.String("new-password-file", "", "Protected file containing the new repository encryption password (required)")
	branch := fs.String("branch", "main", "Git branch")
	storage := fs.String("storage", signingSyncStorageGit, "Encrypted artifact storage ("+signingSyncStorageGit+" or "+signingSyncStorageObject+")")
	objectFlags := bindSigningSyncObjectFlags(fs)
	confirm := fs.Bool("confirm", false, "Confirm that the previous password will no longer decrypt the stored artifacts")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "rotate-password",
		ShortUsage: "asc signing sync rotate-password (--repo URL | --storage object --object-bucket NAME) --password-file PATH --new-password-file PATH --confirm",
		ShortHelp:  "Re-encrypt every signing asset with a new repository password.",
		LongHelp: `Re-encrypt every artifact in an encrypted signing Git repository or
object storage prefix.

The complete store is authenticated and validated with the current password
before any local rewrite. Private PKCS#12 identities are rewrapped with the
new password, and the rewritten artifacts are validated again before anything
is published.

Git storage publishes all artifacts in one Git commit.

Object storage cannot replace several objects atomically, so rotation writes
new objects first and then swaps them in:
  1. Every new ciphertext is written to a staged key,
     <key>.asc-rotation-<id>, which pulls ignore. A failure here removes
     the staged objects and changes no live artifact.
  2. Every live object must still match the version that was fetched, and
     no artifact may have been added. A concurrent push aborts the rotation
     before any live write.
  3. Each live object is replaced only if it still matches the fetched
     version. If the service refuses a replacement, or a push added an
     artifact with the current password, the artifacts already replaced
     are restored, so every artifact keeps the current password. If
     restoring also fails, or the outcome of a write is unknown, the error
     lists the affected artifacts, and the staged objects are kept so you
     can finish the rotation by copying each one over its live key.
  4. The store is listed once more. If that fails, the rotation is complete,
     and a warning says that an artifact added meanwhile was not ruled out.

Staged objects are deleted after a successful rotation; any that cannot be
deleted are reported and are safe to remove. A process killed during step 3
can leave a mixed store; the staged objects hold the complete new set.

Both password files must be protected regular files with mode 0600 or more
restrictive. Distribute the new secret before dependent jobs pull again.

Examples:
  asc signing sync rotate-password --repo git@github.com:team/certs.git \
    --password-file ~/.config/asc/signing-sync-password \
    --new-password-file ~/.config/asc/signing-sync-password-next --confirm

  asc signing sync rotate-password --storage object --object-bucket team-certs --object-prefix asc/ \
    --password-file ~/.config/asc/signing-sync-password \
    --new-password-file ~/.config/asc/signing-sync-password-next --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			selectedStorage := strings.ToLower(strings.TrimSpace(*storage))
			provided := providedSigningSyncFlags(fs)
			repo := strings.TrimSpace(*repoURL)
			selectedBranch := strings.TrimSpace(*branch)
			var objectOptions signingpkg.ObjectStorageOptions
			switch selectedStorage {
			case signingSyncStorageGit:
				if err := rejectSigningSyncObjectFlags(d, provided); err != nil {
					return err
				}
				if repo == "" {
					return d.RequiredFlagError("--repo", "--repo is required")
				}
			case signingSyncStorageObject:
				if err := rejectGitOnlySigningSyncFlags(d, provided, selectedStorage); err != nil {
					return err
				}
				var err error
				objectOptions, err = parseSigningSyncObjectStorage(d, objectFlags)
				if err != nil {
					return err
				}
			default:
				return d.InvalidUsageErrorf("signing sync rotate-password supports only --storage %s or --storage %s", signingSyncStorageGit, signingSyncStorageObject)
			}
			currentPath := strings.TrimSpace(*passwordFile)
			if currentPath == "" {
				return d.RequiredFlagError("--password-file", "--password-file is required")
			}
			newPath := strings.TrimSpace(*newPasswordFile)
			if newPath == "" {
				return d.RequiredFlagError("--new-password-file", "--new-password-file is required")
			}
			if selectedStorage == signingSyncStorageGit && selectedBranch == "" {
				return d.InvalidUsageError("--branch must not be empty")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			currentPassword, nextPassword, err := readSigningSyncRotationPasswords(d, currentPath, newPath)
			if err != nil {
				return err
			}

			var target signingSyncRotationTarget
			if selectedStorage == signingSyncStorageObject {
				backend, err := newSigningSyncObjectStore(ctx, d, objectOptions)
				if err != nil {
					return fmt.Errorf("signing sync rotate-password: %w", err)
				}
				target = &signingSyncObjectRotationTarget{backend: backend, currentPassword: currentPassword, nextPassword: nextPassword, stderr: d.IO.ErrOut}
			} else {
				target = signingSyncGitRotationTarget{repoURL: repo, branch: selectedBranch, stderr: d.IO.ErrOut}
			}

			tmpDir, err := os.MkdirTemp("", "asc-signing-sync-rotate-*")
			if err != nil {
				return fmt.Errorf("signing sync rotate-password: create temp dir: %w", err)
			}
			store := &signingpkg.GitStore{LocalDir: tmpDir}
			if selectedStorage == signingSyncStorageGit {
				store.RepoURL = repo
				store.Branch = selectedBranch
			}
			defer func() { _ = store.Cleanup() }()

			if err := target.Fetch(ctx, store); err != nil {
				return fmt.Errorf("signing sync rotate-password: %w", err)
			}
			encryptedFiles, err := store.ListEncryptedFiles()
			if err != nil {
				return fmt.Errorf("signing sync rotate-password: list files: %w", err)
			}
			slices.Sort(encryptedFiles)
			if len(encryptedFiles) == 0 {
				fmt.Fprintln(d.IO.ErrOut, "No encrypted signing files found in repo")
				return d.PrintOutput(&SyncResult{
					Operation: "rotate-password",
					RepoURL:   target.Locator(),
					Storage:   target.Storage(),
					Files:     []string{},
				}, *output.Output, *output.Pretty)
			}

			decrypted, _, err := loadAndValidateSigningFiles(d, store, encryptedFiles, currentPassword)
			if err != nil {
				return fmt.Errorf("signing sync rotate-password: %w", err)
			}
			for _, profile := range expiredSigningProfiles(decrypted) {
				fmt.Fprintf(d.IO.ErrOut, "Warning: stored profile %s is no longer usable; %s\n", profile.Path, profile.Reason)
			}
			if err := rewriteSigningFilesWithPassword(store, decrypted, currentPassword, nextPassword); err != nil {
				return fmt.Errorf("signing sync rotate-password: %w", err)
			}
			rewritten, _, err := loadAndValidateSigningFiles(d, store, encryptedFiles, nextPassword)
			if err != nil {
				return fmt.Errorf("signing sync rotate-password: validate rewritten repository: %w", err)
			}

			fmt.Fprintln(d.IO.ErrOut, "Publishing rotated signing assets...")
			if err := target.Publish(ctx, store); err != nil {
				return fmt.Errorf("signing sync rotate-password: %w", err)
			}

			sensitiveFiles := make([]string, 0)
			identityPresent := false
			for _, file := range rewritten {
				if file.Sensitive {
					sensitiveFiles = append(sensitiveFiles, file.RelativePath)
				}
				identityPresent = identityPresent || file.Identity
			}
			fmt.Fprintf(d.IO.ErrOut, "Done — %d encrypted signing files rotated\n", len(encryptedFiles))
			return d.PrintOutput(&SyncResult{
				Operation:       "rotate-password",
				RepoURL:         target.Locator(),
				Storage:         target.Storage(),
				Files:           encryptedFiles,
				IdentityPresent: identityPresent,
				SensitiveFiles:  sensitiveFiles,
			}, *output.Output, *output.Pretty)
		},
	}
}

// signingSyncRotationTarget fetches the complete encrypted store for a
// rotation and publishes the rewritten artifacts.
type signingSyncRotationTarget interface {
	Fetch(ctx context.Context, store *signingpkg.GitStore) error
	Publish(ctx context.Context, store *signingpkg.GitStore) error
	Locator() string
	Storage() *asc.SigningSyncStorage
}

type signingSyncGitRotationTarget struct {
	repoURL string
	branch  string
	stderr  io.Writer
}

func (t signingSyncGitRotationTarget) Fetch(ctx context.Context, store *signingpkg.GitStore) error {
	fmt.Fprintln(t.stderr, "Cloning signing repo...")
	return store.CloneExistingBranch(ctx)
}

func (t signingSyncGitRotationTarget) Publish(ctx context.Context, store *signingpkg.GitStore) error {
	return store.CommitAndPush(ctx, "Rotate signing sync password")
}

func (t signingSyncGitRotationTarget) Locator() string { return sanitizeRepoURLForOutput(t.repoURL) }

func (t signingSyncGitRotationTarget) Storage() *asc.SigningSyncStorage {
	return gitSigningSyncStorage(t.repoURL, t.branch)
}

// signingSyncObjectRotationTarget keeps the fetched ciphertext so a failed
// swap can restore the artifacts that were already replaced.
type signingSyncObjectRotationTarget struct {
	backend         *signingpkg.ObjectStorageStore
	previous        map[string][]byte
	currentPassword string
	nextPassword    string
	stderr          io.Writer
}

func (t *signingSyncObjectRotationTarget) Fetch(ctx context.Context, store *signingpkg.GitStore) error {
	fmt.Fprintln(t.stderr, "Fetching encrypted signing artifacts from object storage...")
	if err := t.backend.Fetch(ctx, store); err != nil {
		return err
	}
	warnStagedRotationObjects(t.stderr, t.backend)
	files, err := store.ListEncryptedFiles()
	if err != nil {
		return err
	}
	t.previous = make(map[string][]byte, len(files))
	for _, relPath := range files {
		ciphertext, err := store.ReadEncryptedArtifact(relPath)
		if err != nil {
			return fmt.Errorf("read fetched %s: %w", relPath, err)
		}
		t.previous[relPath] = ciphertext
	}
	return nil
}

func (t *signingSyncObjectRotationTarget) Publish(ctx context.Context, store *signingpkg.GitStore) error {
	report, err := t.backend.PublishRotation(ctx, store, t.previous, func(ciphertext []byte) (bool, bool) {
		_, _, currentErr := signingpkg.DecryptFile(ciphertext, t.currentPassword)
		_, _, nextErr := signingpkg.DecryptFile(ciphertext, t.nextPassword)
		return currentErr == nil, nextErr == nil
	})
	if err != nil {
		return err
	}
	if report.AddedCheckError != nil {
		fmt.Fprintf(t.stderr, "Warning: every fetched artifact now uses the new password, but could not confirm that no other push added one with the current password: %v\n", report.AddedCheckError)
	}
	for _, key := range report.LeftoverStagedKeys {
		fmt.Fprintf(t.stderr, "Warning: could not delete staged rotation object %s; it is ignored by pulls and safe to delete\n", key)
	}
	return nil
}

func (t *signingSyncObjectRotationTarget) Locator() string { return t.backend.Locator() }

func (t *signingSyncObjectRotationTarget) Storage() *asc.SigningSyncStorage {
	return &asc.SigningSyncStorage{Kind: signingSyncStorageObject, Location: t.backend.Locator()}
}

func readSigningSyncRotationPasswords(d *shared.Deps, currentPath, newPath string) (string, string, error) {
	currentInfo, err := os.Stat(currentPath)
	if err == nil {
		if nextInfo, nextErr := os.Stat(newPath); nextErr == nil && os.SameFile(currentInfo, nextInfo) {
			return "", "", d.UsageError("--password-file and --new-password-file must identify different files")
		}
	}
	currentData, err := readProtectedSecretFile(currentPath, "current signing sync password")
	if err != nil {
		return "", "", err
	}
	nextData, err := readProtectedSecretFile(newPath, "new signing sync password")
	if err != nil {
		return "", "", err
	}
	currentPassword := trimPasswordFileNewline(string(currentData))
	if currentPassword == "" {
		return "", "", d.UsageError("current signing sync password file is empty")
	}
	nextPassword := trimPasswordFileNewline(string(nextData))
	if nextPassword == "" {
		return "", "", d.UsageError("new signing sync password file is empty")
	}
	if subtle.ConstantTimeCompare([]byte(currentPassword), []byte(nextPassword)) == 1 {
		return "", "", d.UsageError("current and new signing sync passwords must differ")
	}
	return currentPassword, nextPassword, nil
}

func rewriteSigningFilesWithPassword(store *signingpkg.GitStore, files []decryptedSigningFile, currentPassword, newPassword string) error {
	for _, file := range files {
		plaintext := file.Plaintext
		if file.Identity {
			privateKey, certificate, err := modernpkcs12.Decode(plaintext, currentPassword)
			if err != nil || certificate == nil {
				return fmt.Errorf("rewrap %s: identity is not decodable with the current password", file.RelativePath)
			}
			plaintext, err = normalizeSigningIdentity(&signingIdentity{
				PrivateKey:        privateKey,
				Certificate:       certificate,
				CertificateSHA256: signingCertificateSHA256(certificate),
			}, newPassword)
			if err != nil {
				return fmt.Errorf("rewrap %s: %w", file.RelativePath, err)
			}
		}

		var err error
		if file.Metadata.Version == 0 {
			err = store.ReplaceEncryptedFile(file.RelativePath, plaintext, newPassword)
		} else {
			err = store.ReplaceEncryptedFileWithMetadata(file.RelativePath, plaintext, newPassword, file.Metadata)
		}
		if err != nil {
			return fmt.Errorf("reencrypt %s: %w", file.RelativePath, err)
		}
	}
	return nil
}
