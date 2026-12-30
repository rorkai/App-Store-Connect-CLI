package signing

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

// Encrypted signing artifacts are always produced and consumed locally. The
// storage backend only transports the resulting ciphertext.
const (
	signingSyncStorageGit    = "git"
	signingSyncStorageGitLab = "gitlab-secure-files"
	signingSyncStorageAWS    = "aws-secrets-manager"
	signingSyncStorageObject = "object"
)

const signingSyncStorageValues = signingSyncStorageGit + ", " + signingSyncStorageGitLab + ", " + signingSyncStorageAWS + ", or " + signingSyncStorageObject

// signingSyncObjectFlagNames lists the flags that only --storage object accepts.
var signingSyncObjectFlagNames = []string{"object-bucket", "object-prefix", "object-region", "object-endpoint"}

// signingSyncObjectFlags holds the S3-compatible object storage locator.
// Credentials never come from flags; the standard AWS chain supplies them.
type signingSyncObjectFlags struct {
	bucket   *string
	prefix   *string
	region   *string
	endpoint *string
}

func bindSigningSyncObjectFlags(fs *flag.FlagSet) *signingSyncObjectFlags {
	return &signingSyncObjectFlags{
		bucket: fs.String("object-bucket", "",
			"Bucket holding the encrypted artifacts (required with --storage "+signingSyncStorageObject+")"),
		prefix: fs.String("object-prefix", "",
			"Key prefix inside --object-bucket, such as asc/ (default: bucket root)"),
		region: fs.String("object-region", "",
			"Bucket region (default: the standard AWS configuration, such as AWS_REGION)"),
		endpoint: fs.String("object-endpoint", "",
			"HTTPS origin of an S3-compatible service, addressed path-style (default: AWS S3)"),
	}
}

func (f *signingSyncObjectFlags) options() signingpkg.ObjectStorageOptions {
	return signingpkg.ObjectStorageOptions{
		Bucket:   strings.TrimSpace(*f.bucket),
		Prefix:   strings.TrimSpace(*f.prefix),
		Region:   strings.TrimSpace(*f.region),
		Endpoint: strings.TrimSpace(*f.endpoint),
	}
}

// parseSigningSyncObjectStorage validates the object storage locator without
// reading credentials or contacting the network.
func parseSigningSyncObjectStorage(d *shared.Deps, flags *signingSyncObjectFlags) (signingpkg.ObjectStorageOptions, error) {
	options := flags.options()
	if options.Bucket == "" {
		return signingpkg.ObjectStorageOptions{}, d.MissingUsageErrorf("--object-bucket is required with --storage %s", signingSyncStorageObject)
	}
	if err := signingpkg.ValidateObjectStorageOptions(options); err != nil {
		return signingpkg.ObjectStorageOptions{}, d.UsageErr(err)
	}
	return options, nil
}

func rejectSigningSyncObjectFlags(d *shared.Deps, provided map[string]bool) error {
	for _, name := range signingSyncObjectFlagNames {
		if provided[name] {
			return d.MissingUsageErrorf("--%s requires --storage %s", name, signingSyncStorageObject)
		}
	}
	return nil
}

// newSigningSyncObjectStore resolves AWS configuration and credentials. It is
// the first step that may contact the network.
func newSigningSyncObjectStore(ctx context.Context, d *shared.Deps, options signingpkg.ObjectStorageOptions) (*signingpkg.ObjectStorageStore, error) {
	options.MaxArtifacts = maxEncryptedSigningFiles
	options.RequestContext = d.Timeout
	return signingpkg.NewObjectStorageStore(ctx, options)
}

// signingSyncStorageFlags holds the remote storage selectors.
type signingSyncStorageFlags struct {
	storage         *string
	prefix          *string
	region          *string
	gitlabHost      *string
	gitlabProject   *string
	gitlabTokenFile *string
	object          *signingSyncObjectFlags
}

func bindSigningSyncStorageFlags(fs *flag.FlagSet) *signingSyncStorageFlags {
	flags := &signingSyncStorageFlags{
		storage: fs.String("storage", signingSyncStorageGit,
			"Encrypted artifact storage ("+signingSyncStorageValues+")"),
		prefix: fs.String("prefix", "",
			"Short path prefix scoping artifacts in a remote store (required with --storage "+signingSyncStorageGitLab+" or --storage "+signingSyncStorageAWS+")"),
		region: fs.String("region", "",
			"AWS region (required with --storage "+signingSyncStorageAWS+")"),
		gitlabHost: fs.String("gitlab-host", "",
			"HTTPS GitLab base URL (default https://gitlab.com)"),
		gitlabProject: fs.String("gitlab-project", "",
			"Numeric GitLab project ID (required with --storage "+signingSyncStorageGitLab+")"),
		gitlabTokenFile: fs.String("gitlab-token-file", "",
			"Protected file containing the GitLab API token (required with --storage "+signingSyncStorageGitLab+")"),
	}
	flags.object = bindSigningSyncObjectFlags(fs)
	return flags
}

// signingSyncStorageSelection is the validated storage choice. Parsing it
// performs no file or network access so flag errors stay ordered ahead of
// secret reads and outbound requests.
type signingSyncStorageSelection struct {
	kind            string
	repoURL         string
	branch          string
	prefix          string
	region          string
	gitlabHost      string
	gitlabProject   string
	gitlabTokenFile string
	object          signingpkg.ObjectStorageOptions
}

func providedSigningSyncFlags(fs *flag.FlagSet) map[string]bool {
	provided := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		provided[f.Name] = true
	})
	return provided
}

func parseSigningSyncStorage(d *shared.Deps, fs *flag.FlagSet, flags *signingSyncStorageFlags, repoURL, branch string) (signingSyncStorageSelection, error) {
	kind := strings.ToLower(strings.TrimSpace(*flags.storage))
	provided := providedSigningSyncFlags(fs)
	selection := signingSyncStorageSelection{
		kind:            kind,
		repoURL:         strings.TrimSpace(repoURL),
		branch:          branch,
		prefix:          strings.TrimSpace(*flags.prefix),
		region:          strings.TrimSpace(*flags.region),
		gitlabHost:      strings.TrimSpace(*flags.gitlabHost),
		gitlabProject:   strings.TrimSpace(*flags.gitlabProject),
		gitlabTokenFile: strings.TrimSpace(*flags.gitlabTokenFile),
	}

	if kind != signingSyncStorageObject {
		if err := rejectSigningSyncObjectFlags(d, provided); err != nil {
			return signingSyncStorageSelection{}, err
		}
	}

	switch kind {
	case signingSyncStorageGit:
		for _, name := range []string{"prefix", "region", "gitlab-host", "gitlab-project", "gitlab-token-file"} {
			if provided[name] {
				return signingSyncStorageSelection{}, d.MissingUsageErrorf("--%s requires --storage %s or --storage %s", name, signingSyncStorageGitLab, signingSyncStorageAWS)
			}
		}
		if selection.repoURL == "" {
			return signingSyncStorageSelection{}, d.RequiredFlagError("--repo", "--repo is required")
		}
	case signingSyncStorageGitLab:
		if err := rejectGitOnlySigningSyncFlags(d, provided, kind); err != nil {
			return signingSyncStorageSelection{}, err
		}
		if provided["region"] {
			return signingSyncStorageSelection{}, d.MissingUsageErrorf("--region requires --storage %s", signingSyncStorageAWS)
		}
		if selection.gitlabProject == "" {
			return signingSyncStorageSelection{}, d.MissingUsageErrorf("--gitlab-project is required with --storage %s", signingSyncStorageGitLab)
		}
		if selection.prefix == "" {
			return signingSyncStorageSelection{}, d.MissingUsageErrorf("--prefix is required with --storage %s", signingSyncStorageGitLab)
		}
		if selection.gitlabTokenFile == "" {
			return signingSyncStorageSelection{}, d.MissingUsageErrorf("--gitlab-token-file is required with --storage %s", signingSyncStorageGitLab)
		}
		if err := signingpkg.ValidateArtifactPrefix(selection.prefix); err != nil {
			return signingSyncStorageSelection{}, d.UsageErr(err)
		}
	case signingSyncStorageAWS:
		if err := rejectGitOnlySigningSyncFlags(d, provided, kind); err != nil {
			return signingSyncStorageSelection{}, err
		}
		for _, name := range []string{"gitlab-host", "gitlab-project", "gitlab-token-file"} {
			if provided[name] {
				return signingSyncStorageSelection{}, d.MissingUsageErrorf("--%s requires --storage %s", name, signingSyncStorageGitLab)
			}
		}
		if selection.prefix == "" {
			return signingSyncStorageSelection{}, d.MissingUsageErrorf("--prefix is required with --storage %s", signingSyncStorageAWS)
		}
		if selection.region == "" {
			return signingSyncStorageSelection{}, d.MissingUsageErrorf("--region is required with --storage %s", signingSyncStorageAWS)
		}
		if err := signingpkg.ValidateArtifactPrefix(selection.prefix); err != nil {
			return signingSyncStorageSelection{}, d.UsageErr(err)
		}
	case signingSyncStorageObject:
		if err := rejectGitOnlySigningSyncFlags(d, provided, kind); err != nil {
			return signingSyncStorageSelection{}, err
		}
		for _, name := range []string{"prefix", "region"} {
			if provided[name] {
				return signingSyncStorageSelection{}, d.InvalidUsageErrorf("--%s is not supported with --storage %s; use --object-%s", name, signingSyncStorageObject, name)
			}
		}
		for _, name := range []string{"gitlab-host", "gitlab-project", "gitlab-token-file"} {
			if provided[name] {
				return signingSyncStorageSelection{}, d.MissingUsageErrorf("--%s requires --storage %s", name, signingSyncStorageGitLab)
			}
		}
		objectOptions, err := parseSigningSyncObjectStorage(d, flags.object)
		if err != nil {
			return signingSyncStorageSelection{}, err
		}
		selection.object = objectOptions
	default:
		return signingSyncStorageSelection{}, d.InvalidUsageErrorf("unsupported --storage %q; use %s", kind, signingSyncStorageValues)
	}
	return selection, nil
}

func rejectGitOnlySigningSyncFlags(d *shared.Deps, provided map[string]bool, kind string) error {
	for _, name := range []string{"repo", "branch"} {
		if provided[name] {
			return d.InvalidUsageErrorf("--%s is only supported with --storage %s, not --storage %s", name, signingSyncStorageGit, kind)
		}
	}
	return nil
}

// signingSyncTransport moves encrypted artifacts between the local working
// tree and the selected storage backend. It never sees the sync password.
type signingSyncTransport interface {
	Fetch(ctx context.Context, store *signingpkg.GitStore, allowCreate bool) error
	Publish(ctx context.Context, store *signingpkg.GitStore, message string) error
	Locator() string
	Kind() string
	Storage() *asc.SigningSyncStorage
}

// transport resolves the selection into a usable backend. It is the first step
// that reads a token file or contacts a remote service.
func (s signingSyncStorageSelection) transport(ctx context.Context, d *shared.Deps) (signingSyncTransport, error) {
	switch s.kind {
	case signingSyncStorageGit:
		return signingSyncGitTransport{repoURL: s.repoURL, branch: s.branch, stderr: d.IO.ErrOut}, nil
	case signingSyncStorageGitLab:
		tokenData, err := readProtectedSecretFile(s.gitlabTokenFile, "GitLab token")
		if err != nil {
			return nil, err
		}
		token := trimPasswordFileNewline(string(tokenData))
		if strings.TrimSpace(token) == "" {
			return nil, d.UsageError("GitLab token file is empty")
		}
		backend, err := signingpkg.NewGitLabSecureFilesStore(signingpkg.GitLabSecureFilesOptions{
			Host:           s.gitlabHost,
			ProjectID:      s.gitlabProject,
			Prefix:         s.prefix,
			Token:          token,
			MaxArtifacts:   maxEncryptedSigningFiles,
			RequestContext: d.Timeout,
			UploadContext:  d.UploadTimeout,
		})
		if err != nil {
			return nil, d.UsageErr(err)
		}
		return signingSyncRemoteTransport{kind: s.kind, label: "GitLab Secure Files", backend: backend, stderr: d.IO.ErrOut}, nil
	case signingSyncStorageAWS:
		backend, err := signingpkg.NewAWSSecretsManagerStore(ctx, signingpkg.AWSSecretsManagerOptions{
			Region:         s.region,
			Prefix:         s.prefix,
			MaxArtifacts:   maxEncryptedSigningFiles,
			RequestContext: d.Timeout,
		})
		if err != nil {
			return nil, fmt.Errorf("aws secrets manager: %w", err)
		}
		return signingSyncRemoteTransport{kind: s.kind, label: "AWS Secrets Manager", backend: backend, stderr: d.IO.ErrOut}, nil
	case signingSyncStorageObject:
		backend, err := newSigningSyncObjectStore(ctx, d, s.object)
		if err != nil {
			return nil, err
		}
		return signingSyncRemoteTransport{kind: s.kind, label: "object storage", backend: backend, stderr: d.IO.ErrOut}, nil
	default:
		return nil, d.InvalidUsageErrorf("unsupported --storage %q; use %s", s.kind, signingSyncStorageValues)
	}
}

type signingSyncGitTransport struct {
	repoURL string
	branch  string
	stderr  io.Writer
}

func (t signingSyncGitTransport) Fetch(ctx context.Context, store *signingpkg.GitStore, allowCreate bool) error {
	fmt.Fprintln(t.stderr, "Cloning signing repo...")
	if err := store.Clone(ctx, allowCreate); err != nil {
		return err
	}
	// Push once stored a new certificate's private key here unencrypted.
	if _, err := os.Lstat(filepath.Join(store.LocalDir, "created.key")); err == nil {
		fmt.Fprintln(t.stderr, "Warning: this repository holds created.key, a signing certificate's private key that an earlier asc version stored unencrypted. Revoke that certificate, then remove created.key from the repository and its history.")
	}
	return nil
}

func (t signingSyncGitTransport) Publish(ctx context.Context, store *signingpkg.GitStore, message string) error {
	fmt.Fprintln(t.stderr, "Pushing to git...")
	return store.CommitAndPush(ctx, message)
}

func (t signingSyncGitTransport) Locator() string { return sanitizeRepoURLForOutput(t.repoURL) }

func (t signingSyncGitTransport) Kind() string { return signingSyncStorageGit }

func (t signingSyncGitTransport) Storage() *asc.SigningSyncStorage {
	return gitSigningSyncStorage(t.repoURL, t.branch)
}

// gitSigningSyncStorage describes git storage with the same redacted locator
// that repoUrl reports.
func gitSigningSyncStorage(repoURL, branch string) *asc.SigningSyncStorage {
	return &asc.SigningSyncStorage{Kind: signingSyncStorageGit, Location: sanitizeRepoURLForOutput(repoURL), Branch: branch}
}

// signingSyncRemoteBackend transports already-encrypted artifacts to and from
// a remote store.
type signingSyncRemoteBackend interface {
	Fetch(ctx context.Context, store signingpkg.ArtifactStore) error
	Publish(ctx context.Context, store signingpkg.ArtifactStore) error
	Locator() string
}

type signingSyncRemoteTransport struct {
	kind    string
	label   string
	backend signingSyncRemoteBackend
	stderr  io.Writer
}

func (t signingSyncRemoteTransport) Fetch(ctx context.Context, store *signingpkg.GitStore, _ bool) error {
	fmt.Fprintf(t.stderr, "Fetching encrypted signing artifacts from %s...\n", t.label)
	if err := t.backend.Fetch(ctx, store); err != nil {
		return err
	}
	if backend, ok := t.backend.(*signingpkg.ObjectStorageStore); ok {
		warnStagedRotationObjects(t.stderr, backend)
	}
	return nil
}

// warnStagedRotationObjects names the staged copies of a password rotation that
// did not end, because only the user can tell whether it is still running.
func warnStagedRotationObjects(stderr io.Writer, backend *signingpkg.ObjectStorageStore) {
	rotations := backend.StagedRotationKeys()
	for _, id := range slices.Sorted(maps.Keys(rotations)) {
		fmt.Fprintf(stderr, "Warning: password rotation %s was interrupted or is still running and left %d staged object(s): %s. "+
			"When no rotation is running: if one password opens every artifact, delete the staged objects; if some artifacts already need the new password, copy each staged object over its live key (the name without .asc-rotation-%s) to finish the rotation, then delete it.\n",
			id, len(rotations[id]), strings.Join(rotations[id], ", "), id)
	}
}

func (t signingSyncRemoteTransport) Publish(ctx context.Context, store *signingpkg.GitStore, _ string) error {
	fmt.Fprintf(t.stderr, "Publishing encrypted signing artifacts to %s...\n", t.label)
	return t.backend.Publish(ctx, store)
}

func (t signingSyncRemoteTransport) Locator() string { return t.backend.Locator() }

func (t signingSyncRemoteTransport) Kind() string { return t.kind }

func (t signingSyncRemoteTransport) Storage() *asc.SigningSyncStorage {
	return &asc.SigningSyncStorage{Kind: t.kind, Location: t.backend.Locator()}
}

// newSigningSyncStore creates the local ciphertext working tree for a
// transport. Only git storage uses the repository URL and branch.
func newSigningSyncStore(transport signingSyncTransport, localDir, repoURL, branch string) *signingpkg.GitStore {
	if transport != nil && transport.Kind() != signingSyncStorageGit {
		return &signingpkg.GitStore{LocalDir: localDir}
	}
	return &signingpkg.GitStore{RepoURL: repoURL, LocalDir: localDir, Branch: branch}
}
