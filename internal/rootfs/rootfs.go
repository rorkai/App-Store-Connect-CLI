// Package rootfs provides rooted filesystem operations for paths that are not
// fully trusted, such as filenames, directory components, or manifest entries
// that come from a repository checkout or a remote API response.
//
// Every operation is anchored to a trusted root chosen by the operator (for
// example a --out-dir flag, a manifest directory, or the resolved .asc
// directory). Paths are validated lexically so absolute paths, volume or
// UNC-style changes, and parent traversal are rejected, and filesystem access
// refuses to follow symlinks for any component below the root. Writes stage
// through unpredictable, exclusive, no-follow temporary files so a
// pre-created symlink cannot redirect them.
//
// Roots created with AllowingInternalSymlinks relax only the parent-component
// rule, accepting a symlinked directory whose target stays inside the root; a
// symlinked final component is always refused.
package rootfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrEscapesRoot reports a path that does not stay beneath the trusted root.
	ErrEscapesRoot = errors.New("path escapes trusted root")
	// ErrSymlink reports a path component that is a symlink below the trusted root.
	ErrSymlink = errors.New("refusing to follow symlink")
	// ErrFileIdentityChanged reports that a path no longer names the captured
	// descriptor-backed file identity.
	ErrFileIdentityChanged = errors.New("file identity changed")
	// ErrFileIdentityMismatch reports that an identity belongs to another root.
	ErrFileIdentityMismatch = errors.New("file identity belongs to another root")
	// ErrFileIdentityClosed reports that the Root which owns an identity has
	// already been closed.
	ErrFileIdentityClosed = errors.New("file identity is closed")
	// ErrFileIdentityMutationUnsupported reports that the host cannot couple a
	// pathname mutation to a retained file descriptor or handle. Strict
	// identity operations fail before moving or replacing any entry when this
	// capability is unavailable.
	ErrFileIdentityMutationUnsupported = errors.New("identity-coupled file mutation unsupported")
	// ErrQuarantineCleanupUncertain reports that a quarantined entry could not
	// be proven safe to remove. Callers must preserve the quarantine path from
	// the wrapped error for operator recovery.
	ErrQuarantineCleanupUncertain = errors.New("quarantine cleanup uncertain")
	// ErrStagingCleanupUncertain reports that a private transaction staging
	// entry could not be proven safe to remove. The staging name is retained in
	// the wrapped error for operator recovery.
	ErrStagingCleanupUncertain = errors.New("staging cleanup uncertain")
	// ErrFileIdentityDataTooLarge reports that retaining a complete identity
	// snapshot would exceed the bounded memory contract for identity methods.
	ErrFileIdentityDataTooLarge = errors.New("file identity data exceeds size limit")
	// ErrFilePublicationUncertain reports that publication succeeded but the
	// exact installed identity could not be retained. Callers must assume the
	// published pathname may survive and avoid path-based rollback.
	ErrFilePublicationUncertain = errors.New("file publication identity unavailable")
	// ErrFileIdentityRemoved reports that an identity-checked target was removed
	// or was already absent when checked. It can accompany a later durability or
	// parent-close failure. The expected target is no longer present, so callers
	// may continue rollback while surfacing any uncertainty to the operator.
	ErrFileIdentityRemoved = errors.New("file identity is no longer present")
)

const (
	temporaryFilePattern           = ".asc-tmp-*"
	backupFilePattern              = ".asc-tmp-backup-*"
	rollbackFilePattern            = ".asc-tmp-rollback-*"
	fileIdentityDataLimit    int64 = 8 << 20
	fileIdentityCaptureLimit int64 = 16 << 20
)

// Root is a trusted directory anchor for rooted filesystem operations.
type Root struct {
	path             string
	openPath         string
	selectedIdentity *rootIdentity
	pendingCreation  *rootCreation
	// internalSymlinks tolerates symlinked components below the root when they
	// resolve back inside the root.
	internalSymlinks bool
	// afterValidationForTest makes path-swap regressions deterministic. It is
	// intentionally unexported and unset outside package tests.
	afterValidationForTest func()
	// afterChmodOpenForTest runs after ChmodFile has opened and verified the
	// retained descriptor but before it changes that descriptor's mode.
	afterChmodOpenForTest func()
	// beforeOpenRootForTest makes trusted-root path-swap regressions
	// deterministic. It is intentionally unexported and unset outside tests.
	beforeOpenRootForTest func()
	// beforeCreateRootForTest makes missing-root ancestor replacement races
	// deterministic. It is intentionally unexported and unset outside tests.
	beforeCreateRootForTest func()
	// renameNoReplaceForTest makes unsupported-filesystem regressions
	// deterministic. It is intentionally unexported and unset outside tests.
	renameNoReplaceForTest func(root *os.Root, oldName, newName string) error
	// linkForTest makes filesystems without hard links deterministic. It is
	// intentionally unexported and unset outside tests.
	linkForTest func(root *os.Root, oldName, newName string) error
	// removeStagedFileForTest injects a cleanup failure after a legacy hard-link
	// fallback has already published the complete destination. Compatibility
	// callers receive the published metadata while the staged entry is preserved.
	removeStagedFileForTest func(root *os.Root, name string) error
	// syncDirectoryForTest injects a post-publication directory-sync result so
	// callers can verify that a sync failure still returns the installed
	// identity for conditional rollback.
	syncDirectoryForTest func(root *os.Root) error
	// afterPublicationOpenForTest runs after the published file has been
	// reopened no-follow but before its directory entry is checked again. It
	// makes the post-publication identity window deterministic in rootfs tests.
	afterPublicationOpenForTest func(root *os.Root, name string)
	// afterConditionalContentVerificationForTest runs after a strict
	// conditional publication has verified the published bytes and before its
	// final rooted-entry observation. It makes same-inode data and metadata
	// mutations in that final identity window deterministic in rootfs tests.
	afterConditionalContentVerificationForTest func(root *os.Root, name string)
	// afterPublicationContentVerificationForTest runs after a strict create
	// publication has verified the published bytes and before its final rooted
	// entry observation. It makes same-inode data and metadata mutations in that
	// final identity window deterministic in rootfs tests.
	afterPublicationContentVerificationForTest func(root *os.Root, name string)
	// beforeConditionalFinalRootedCheckForTest runs after the strict conditional
	// writer's final descriptor and content validation but before its last rooted
	// pathname observation.
	beforeConditionalFinalRootedCheckForTest func(root *os.Root, name string)
	// beforePublicationFinalRootedCheckForTest runs after strict create's final
	// descriptor and content validation but before its last rooted pathname
	// observation.
	beforePublicationFinalRootedCheckForTest func(root *os.Root, name string)
	// beforePublicationOpenForTest runs after the initial publication Lstat and
	// before the no-follow reopen. It makes a replacement during that interval
	// deterministic without weakening the production API.
	beforePublicationOpenForTest func(root *os.Root, name string)
	// openPublishedFileForTest injects a transient result from the rooted
	// published-file reopen without changing production callers.
	openPublishedFileForTest func(root *os.Root, name string) (*os.File, error)
	// statPublishedFileForTest injects a transient descriptor Stat result after
	// publication without changing production callers.
	statPublishedFileForTest func(file *os.File) (os.FileInfo, error)
	// closePublishedFileForTest injects a post-verification close result without
	// widening the production API. Tests close the descriptor themselves before
	// returning the injected error so the branch remains leak-free.
	closePublishedFileForTest func(file *os.File) error
	// postPublicationLstatForTest replaces the first published-entry Lstat in
	// tests so transient identity-observation failures can be exercised without
	// widening the production API.
	postPublicationLstatForTest func(root *os.Root, name string) (os.FileInfo, error)
	// conditionalMutation hooks make the compare-and-publish/remove tests
	// deterministic without widening the production API with callbacks.
	afterIdentityCaptureReadForTest           func()
	afterIdentityCheckReadForTest             func()
	beforeConditionalQuarantineForTest        func(root *os.Root, name string)
	afterConditionalQuarantineForTest         func(root *os.Root, quarantineName, name string)
	beforeConditionalQuarantineRemovalForTest func(root *os.Root, quarantineName string)
	// openExpectedFileForTest injects failures while a conditional operation
	// verifies the original or quarantined file.
	openExpectedFileForTest func(root *os.Root, name string, expected os.FileInfo, expectedData []byte) (*os.File, os.FileInfo, error)
	// postConditionalQuarantineLstatForTest injects an error while checking
	// the original destination after it has been quarantined. It makes the
	// cleanup/recovery contract deterministic without widening the public API.
	postConditionalQuarantineLstatForTest  func(root *os.Root, name string) (os.FileInfo, error)
	beforeConditionalPublishForTest        func(root *os.Root, name string)
	afterConditionalPublicationForTest     func(root *os.Root, name string)
	afterConditionalPublicationOpenForTest func(root *os.Root, name string, file *os.File)
	// simulateWindowsCloseForTest closes the staging descriptor before
	// publication and skips Unix descriptor retention, exercising the
	// pre-identity failure contract without requiring a Windows runner.
	simulateWindowsCloseForTest bool
	// beforePublish runs once a new file is complete on disk and stops its
	// publication when it returns an error.
	beforePublish func() error
	// privateNewFiles creates the files this root writes without the access
	// list of their directory.
	privateNewFiles bool
	// closeStagingFileForTest injects a staging-descriptor close result without
	// widening the production API. It is intentionally unset outside tests.
	closeStagingFileForTest func(file *os.File) error
	// copyReplacementMetadataForTest injects a metadata-copy result so tests
	// can prove quarantine restore runs after the source descriptor is closed.
	copyReplacementMetadataForTest func(destination, source *os.File, info os.FileInfo) error
	// requireNativeNoReplace preserves CreateNewFileAtomic's strict contract
	// while CreateNewFrom may use the atomic hard-link fallback.
	requireNativeNoReplace bool
}

// New returns a Root anchored at path. The root itself is operator-selected and
// may live outside the current repository; only paths below it are constrained.
func New(path string) (Root, error) {
	return newRoot(path, false)
}

// NewExisting selects an existing directory with the same anchoring as New.
// A missing directory returns os.ErrNotExist without retaining a pending root.
func NewExisting(path string) (Root, error) {
	return newRoot(path, true)
}

func newRoot(path string, requireExisting bool) (Root, error) {
	if path == "" {
		return Root{}, fmt.Errorf("%w: trusted root path is empty", ErrEscapesRoot)
	}
	if strings.ContainsRune(path, 0) {
		return Root{}, fmt.Errorf("%w: trusted root path contains a NUL byte", ErrEscapesRoot)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return Root{}, fmt.Errorf("resolve trusted root %q: %w", path, err)
	}
	absolute = filepath.Clean(absolute)
	lexicalBase, physicalBase, suffix, err := resolveRootSelection(absolute)
	if err != nil {
		return Root{}, fmt.Errorf("resolve trusted root %q: %w", path, err)
	}
	openPath := filepath.Join(append([]string{physicalBase}, suffix...)...)
	selectedExists := len(suffix) == 0
	if requireExisting && !selectedExists {
		return Root{}, &os.PathError{Op: "open", Path: path, Err: os.ErrNotExist}
	}
	root := Root{path: absolute, openPath: openPath, selectedIdentity: &rootIdentity{}}
	if !selectedExists {
		base, err := openAbsoluteRootNoFollow(physicalBase)
		if err != nil {
			return Root{}, fmt.Errorf("open trusted root ancestor %q: %w", lexicalBase, err)
		}
		baseInfo, statErr := base.Stat(".")
		if statErr != nil {
			_ = base.Close()
			return Root{}, fmt.Errorf("stat trusted root ancestor %q: %w", lexicalBase, statErr)
		}
		selectedAtPath, statErr := os.Stat(lexicalBase)
		if statErr != nil {
			_ = base.Close()
			return Root{}, fmt.Errorf("stat selected root ancestor %q: %w", lexicalBase, statErr)
		}
		if !os.SameFile(baseInfo, selectedAtPath) {
			_ = base.Close()
			return Root{}, symlinkError(lexicalBase)
		}
		baseIdentity := &rootIdentity{}
		if !baseIdentity.pin(base) {
			return Root{}, symlinkError(lexicalBase)
		}
		root.pendingCreation = &rootCreation{
			lexicalBase:  lexicalBase,
			physicalBase: physicalBase,
			suffix:       append([]string(nil), suffix...),
			baseIdentity: baseIdentity,
		}
		return root, nil
	}
	selected, err := openAbsoluteRootNoFollow(openPath)
	if err != nil {
		return Root{}, fmt.Errorf("open trusted root %q: %w", path, err)
	}
	identity, statErr := selected.Stat(".")
	if statErr != nil {
		_ = selected.Close()
		return Root{}, fmt.Errorf("stat trusted root %q: %w", path, statErr)
	}
	selectedAtPath, err := os.Stat(absolute)
	if err != nil {
		_ = selected.Close()
		return Root{}, fmt.Errorf("stat selected root %q: %w", path, err)
	}
	if !os.SameFile(identity, selectedAtPath) {
		_ = selected.Close()
		return Root{}, symlinkError(absolute)
	}
	if !root.selectedIdentity.pin(selected) {
		return Root{}, symlinkError(absolute)
	}
	return root, nil
}

// Path returns the absolute trusted root path.
func (r Root) Path() string {
	return r.path
}

// Close releases the selected directory descriptor shared by this Root and all
// of its copies. Close is idempotent; no copied Root may be used afterward.
func (r Root) Close() error {
	var pendingErr error
	if r.pendingCreation != nil {
		r.pendingCreation.mu.Lock()
		pendingErr = r.pendingCreation.baseIdentity.close()
		r.pendingCreation.mu.Unlock()
	}
	return errors.Join(r.selectedIdentity.close(), pendingErr)
}

// OpenRoot opens the trusted root without following symlinks introduced after
// New selected it. New records the physical target of a pre-existing trusted
// symlink layout, while later path substitutions cannot change the selected
// directory identity. Every physical component and the final root are reopened
// from parent directory handles.
func (r Root) OpenRoot() (*os.Root, error) {
	if r.beforeOpenRootForTest != nil {
		r.beforeOpenRootForTest()
	}
	if !r.selectedIdentity.isPinned() {
		if r.pendingCreation != nil {
			if r.pendingCreation.suffixMissing() {
				return nil, &os.PathError{Op: "open", Path: r.path, Err: os.ErrNotExist}
			}
		}
		return nil, symlinkError(r.path)
	}
	opened, err := openAbsoluteRootNoFollow(r.openPath)
	if err != nil {
		return nil, err
	}
	identity, err := opened.Stat(".")
	if err != nil || !r.selectedIdentity.matches(identity) {
		_ = opened.Close()
		if err != nil {
			return nil, err
		}
		return nil, symlinkError(r.path)
	}
	return opened, nil
}

// AllowingInternalSymlinks returns a copy of the root that accepts a symlinked
// directory component below the root when that component resolves back inside
// the root, and still rejects one that escapes.
//
// Use it only where symlinked directories inside the root are an established,
// supported layout. A symlinked final component is still refused.
func (r Root) AllowingInternalSymlinks() Root {
	r.internalSymlinks = true
	return r
}
