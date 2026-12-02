package rootfs

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

// FileIdentity is an opaque, descriptor-backed identity captured beneath a
// Root. Its descriptor is retained until the owning Root is closed, preventing
// inode or file-ID reuse while a transaction carries the identity through
// publication and rollback. Callers must not construct or copy one manually;
// use Root.CaptureFile or an identity-returning publication method.
//
// An identity is only valid with the Root that created it and while that Root
// remains open. The snapshot accessors are intentionally read-only; mutation
// methods validate the retained descriptor before acting on a pathname.
type FileIdentity struct {
	owner             *rootIdentity
	file              *os.File
	info              os.FileInfo
	data              []byte
	removalDigest     *[sha256.Size]byte
	path              string
	multipleHardLinks bool
	metadata          fileIdentityMetadata
	metadataCaptured  bool
}

// ReleaseFileIdentity releases a token superseded by a completed operation.
// Only its owning Root may release it. Repeated release is harmless; subsequent
// identity-checked use of the released token fails. It never changes a pathname.
func (r Root) ReleaseFileIdentity(identity *FileIdentity) error {
	if err := r.selectedIdentity.begin(); err != nil {
		return err
	}
	defer r.selectedIdentity.end()
	if identity == nil {
		return ErrFileIdentityChanged
	}
	if identity.owner != r.selectedIdentity {
		return ErrFileIdentityMismatch
	}
	return r.selectedIdentity.releaseFile(identity.file)
}

// Info returns the captured file metadata snapshot. The snapshot is useful for
// reporting and comparison only; it does not replace the retained descriptor
// used by identity-checked mutations.
func (identity *FileIdentity) Info() os.FileInfo {
	if identity == nil {
		return nil
	}
	return identity.info
}

// Data returns a copy of the bytes captured with the file identity.
func (identity *FileIdentity) Data() []byte {
	if identity == nil {
		return nil
	}
	if identity.removalDigest != nil {
		panic("rootfs: removal-only identity has no byte snapshot")
	}
	return bytes.Clone(identity.data)
}

// Mode returns the captured permission bits.
func (identity *FileIdentity) Mode() os.FileMode {
	if identity == nil || identity.info == nil {
		return 0
	}
	return identity.info.Mode().Perm()
}

type rootIdentity struct {
	mu            sync.RWMutex
	pinned        *os.Root
	retainedFiles []*os.File
	cleanup       runtime.Cleanup
	hasCleanup    bool
	closing       bool
	inFlight      int
	condition     *sync.Cond
	closed        bool
}

func (identity *rootIdentity) begin() error {
	if identity == nil {
		return ErrFileIdentityClosed
	}
	identity.mu.Lock()
	defer identity.mu.Unlock()
	if identity.closed || identity.closing {
		return ErrFileIdentityClosed
	}
	identity.inFlight++
	return nil
}

func (identity *rootIdentity) end() {
	if identity == nil {
		return
	}
	identity.mu.Lock()
	if identity.inFlight > 0 {
		identity.inFlight--
	}
	if identity.inFlight == 0 && identity.condition != nil {
		identity.condition.Broadcast()
	}
	identity.mu.Unlock()
}

func (identity *rootIdentity) isPinned() bool {
	if identity == nil {
		return false
	}
	identity.mu.RLock()
	defer identity.mu.RUnlock()
	return identity.pinned != nil
}

// pin retains one descriptor for the selected directory. Keeping that
// descriptor open prevents the original inode or file ID from being recycled
// while Root values still refer to it. The cleanup is attached to the shared
// identity rather than a Root copy so the descriptor is closed exactly once.
func (identity *rootIdentity) pin(candidate *os.Root) bool {
	if candidate == nil {
		return false
	}
	if identity == nil {
		_ = candidate.Close()
		return false
	}
	identity.mu.Lock()
	defer identity.mu.Unlock()
	if identity.closed {
		_ = candidate.Close()
		return false
	}
	if identity.pinned == nil {
		identity.pinned = candidate
		identity.cleanup = runtime.AddCleanup(identity, closePinnedRoot, candidate)
		identity.hasCleanup = true
		return true
	}
	selectedInfo, selectedErr := identity.pinned.Stat(".")
	candidateInfo, candidateErr := candidate.Stat(".")
	_ = candidate.Close()
	return selectedErr == nil && candidateErr == nil && os.SameFile(selectedInfo, candidateInfo)
}

func (identity *rootIdentity) matches(candidate os.FileInfo) bool {
	if identity == nil || candidate == nil {
		return false
	}
	identity.mu.RLock()
	defer identity.mu.RUnlock()
	if identity.pinned == nil {
		return false
	}
	selected, err := identity.pinned.Stat(".")
	return err == nil && os.SameFile(selected, candidate)
}

// retainFile keeps a published file descriptor attached to the selected root
// until Root.Close. FileInfo alone does not keep an inode alive, so a caller
// that needs to conditionally roll back a publication can use the returned
// identity without reopening the path and racing identity reuse.
func (identity *rootIdentity) retainFile(file *os.File) bool {
	if identity == nil || file == nil {
		return false
	}
	identity.mu.Lock()
	defer identity.mu.Unlock()
	if identity.closed {
		_ = file.Close()
		return false
	}
	identity.retainedFiles = append(identity.retainedFiles, file)
	return true
}

// releaseFile drops a previously retained descriptor and closes it. Capture
// uses it when a check after retention rejects the identity, so a refused
// capture does not pin a descriptor that no caller holds a handle to until the
// whole Root closes. A descriptor already claimed by close is left alone.
func (identity *rootIdentity) releaseFile(file *os.File) error {
	if identity == nil || file == nil {
		return nil
	}
	identity.mu.Lock()
	for index, retained := range identity.retainedFiles {
		if retained != file {
			continue
		}
		identity.retainedFiles = append(identity.retainedFiles[:index], identity.retainedFiles[index+1:]...)
		identity.mu.Unlock()
		return file.Close()
	}
	identity.mu.Unlock()
	return nil
}

func (identity *rootIdentity) retainIdentity(file *os.File, info os.FileInfo, data []byte, path string) (*FileIdentity, error) {
	return identity.retainIdentityWithMetadata(file, info, data, path, fileIdentityMetadata{}, false)
}

func (identity *rootIdentity) retainIdentityWithMetadata(file *os.File, info os.FileInfo, data []byte, path string, metadata fileIdentityMetadata, metadataCaptured bool) (*FileIdentity, error) {
	return identity.retainIdentityWithMetadataLimited(file, info, data, path, metadata, metadataCaptured, fileIdentityDataLimit)
}

func (identity *rootIdentity) retainIdentityWithMetadataLimited(file *os.File, info os.FileInfo, data []byte, path string, metadata fileIdentityMetadata, metadataCaptured bool, limit int64) (*FileIdentity, error) {
	if file == nil || info == nil {
		if file != nil {
			_ = file.Close()
		}
		return nil, fmt.Errorf("%w: descriptor or metadata is unavailable", ErrFileIdentityChanged)
	}
	if int64(len(data)) > limit {
		_ = file.Close()
		return nil, fmt.Errorf("%w: %d bytes exceeds %d-byte limit", ErrFileIdentityDataTooLarge, len(data), limit)
	}
	multipleHardLinks, err := hasMultipleHardLinks(file, info)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("inspect retained file links: %w", err)
	}
	if !identity.retainFile(file) {
		return nil, ErrFileIdentityClosed
	}
	return &FileIdentity{
		owner:             identity,
		file:              file,
		info:              info,
		data:              bytes.Clone(data),
		path:              filepath.Clean(path),
		multipleHardLinks: multipleHardLinks,
		metadata:          metadata,
		metadataCaptured:  metadataCaptured,
	}, nil
}

func (identity *FileIdentity) validateOwner(owner *rootIdentity) error {
	if identity == nil {
		return fmt.Errorf("%w: identity is unavailable", ErrFileIdentityChanged)
	}
	if identity.owner != owner {
		return ErrFileIdentityMismatch
	}
	if owner == nil {
		return ErrFileIdentityClosed
	}
	owner.mu.RLock()
	closed := owner.closed
	owner.mu.RUnlock()
	if closed {
		return ErrFileIdentityClosed
	}
	if identity.file == nil || identity.info == nil {
		return fmt.Errorf("%w: identity descriptor is unavailable", ErrFileIdentityChanged)
	}
	current, err := identity.file.Stat()
	if err != nil {
		return errors.Join(ErrFileIdentityChanged, fmt.Errorf("stat captured identity: %w", err))
	}
	if !os.SameFile(identity.info, current) {
		return ErrFileIdentityChanged
	}
	currentMultipleLinks, err := hasMultipleHardLinks(identity.file, current)
	if err != nil {
		return errors.Join(ErrFileIdentityChanged, fmt.Errorf("inspect retained file links: %w", err))
	}
	if currentMultipleLinks != identity.multipleHardLinks {
		return fmt.Errorf("%w: file hard-link state changed", ErrFileIdentityChanged)
	}
	if identity.metadataCaptured {
		currentMetadata, err := captureFileIdentityMetadata(identity.file)
		if err != nil {
			return errors.Join(ErrFileIdentityChanged, fmt.Errorf("capture current file identity metadata: %w", err))
		}
		if !sameFileIdentityMetadata(identity.metadata, currentMetadata) {
			return fmt.Errorf("%w: file ACL or extended attributes changed", ErrFileIdentityChanged)
		}
	}
	return nil
}

func (identity *FileIdentity) validate(owner *rootIdentity, path string) error {
	if err := identity.validateOwner(owner); err != nil {
		return err
	}
	if filepath.Clean(path) != identity.path {
		return fmt.Errorf("%w: identity path does not match %q", ErrFileIdentityChanged, path)
	}
	return nil
}

func closePinnedRoot(root *os.Root) {
	_ = root.Close()
}

func (identity *rootIdentity) close() error {
	if identity == nil {
		return nil
	}
	identity.mu.Lock()
	if identity.closed {
		identity.mu.Unlock()
		return nil
	}
	identity.closing = true
	if identity.condition == nil {
		identity.condition = sync.NewCond(&identity.mu)
	}
	for identity.inFlight > 0 {
		identity.condition.Wait()
	}
	identity.closed = true
	pinned := identity.pinned
	identity.pinned = nil
	retainedFiles := identity.retainedFiles
	identity.retainedFiles = nil
	cleanup := identity.cleanup
	hasCleanup := identity.hasCleanup
	identity.hasCleanup = false
	identity.mu.Unlock()
	if hasCleanup {
		cleanup.Stop()
	}
	var closeErrors []error
	for _, file := range retainedFiles {
		if err := file.Close(); err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	if pinned != nil {
		closeErrors = append(closeErrors, pinned.Close())
	}
	return errors.Join(closeErrors...)
}

// CaptureFile opens and reads a regular file beneath the root while retaining
// the descriptor that supplied its identity. The default snapshot is bounded
// by the general identity memory limit; use CaptureFileLimited when a caller's
// input contract permits the larger explicit capture bound. The returned token
// is bound to this Root and remains valid until
// Root.Close. Callers must use the token for subsequent identity-checked
// mutations instead of retaining an os.FileInfo snapshot returned by os.Stat.
func (r Root) CaptureFile(name string) (*FileIdentity, error) {
	return r.CaptureFileLimited(name, fileIdentityDataLimit)
}

// CaptureFileLimited is CaptureFile with an explicit maximum byte count for
// the retained data snapshot. It refuses, rather than truncates, a regular
// file larger than limit. The explicit limit cannot exceed the capture memory
// bound. Callers should request only the smallest bound their input contract
// requires; general identity-backed mutation and publication remain subject to
// the smaller identity memory limit.
func (r Root) CaptureFileLimited(name string, limit int64) (*FileIdentity, error) {
	if err := r.selectedIdentity.begin(); err != nil {
		return nil, err
	}
	defer r.selectedIdentity.end()
	return r.captureFile(name, limit, nil)
}

func (r Root) captureFile(name string, limit int64, digest *[sha256.Size]byte) (*FileIdentity, error) {
	if limit < 0 {
		return nil, fmt.Errorf("file identity capture limit must not be negative")
	}
	if digest == nil && limit > fileIdentityCaptureLimit {
		return nil, fmt.Errorf("file identity capture limit %d exceeds %d-byte limit: %w", limit, fileIdentityCaptureLimit, ErrFileIdentityDataTooLarge)
	}
	resolved, err := r.Resolve(name)
	if err != nil {
		return nil, err
	}
	parent, base, err := r.openParentRooted(resolved)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err := r.checkParentComponents(resolved); err != nil {
		return nil, err
	}
	file, err := secureopen.OpenExistingNoFollowInRoot(parent, base)
	if err != nil {
		return nil, err
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", resolved)
	}
	if digest != nil && info.Size() != limit {
		return nil, fmt.Errorf("%w: file size differs from recorded export", ErrFileIdentityChanged)
	}
	initialMultipleLinks, err := hasMultipleHardLinks(file, info)
	if err != nil {
		return nil, fmt.Errorf("inspect captured file links: %w", err)
	}
	initialMetadata, err := captureFileIdentityMetadata(file)
	if err != nil {
		return nil, fmt.Errorf("capture file identity metadata: %w", err)
	}
	readSnapshot := func() ([]byte, error) {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if digest != nil {
			if err := verifyFileDigest(file, limit, *digest); err != nil {
				return nil, err
			}
			return nil, nil
		}
		data, err := io.ReadAll(io.LimitReader(file, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > limit {
			return nil, fmt.Errorf("%q exceeds the %d-byte file identity capture limit: %w", resolved, limit, ErrFileIdentityDataTooLarge)
		}
		return data, nil
	}
	data, err := readSnapshot()
	if err != nil {
		return nil, err
	}
	if r.afterIdentityCaptureReadForTest != nil {
		r.afterIdentityCaptureReadForTest()
	}
	middleInfo, err := file.Stat()
	if err != nil {
		return nil, err
	}
	middleMetadata, err := captureFileIdentityMetadata(file)
	if err != nil {
		return nil, fmt.Errorf("recapture file identity metadata: %w", err)
	}
	verifiedData, err := readSnapshot()
	if err != nil {
		return nil, err
	}
	finalInfo, err := file.Stat()
	if err != nil {
		return nil, err
	}
	finalMetadata, err := captureFileIdentityMetadata(file)
	if err != nil {
		return nil, fmt.Errorf("recapture final file identity metadata: %w", err)
	}
	finalMultipleLinks, err := hasMultipleHardLinks(file, finalInfo)
	if err != nil {
		return nil, fmt.Errorf("reinspect captured file links: %w", err)
	}
	rootedInfo, err := parent.Lstat(base)
	if err != nil {
		return nil, errors.Join(ErrFileIdentityChanged, err)
	}
	rootedMetadata, err := captureFileIdentityMetadata(file)
	if err != nil {
		return nil, fmt.Errorf("recapture rooted file identity metadata: %w", err)
	}
	if rootedInfo.Mode()&os.ModeSymlink != 0 || !rootedInfo.Mode().IsRegular() ||
		!sameFileIdentitySnapshot(info, middleInfo) || !sameFileIdentitySnapshot(middleInfo, finalInfo) ||
		!sameFileIdentitySnapshot(finalInfo, rootedInfo) || initialMultipleLinks != finalMultipleLinks ||
		!sameFileIdentityMetadata(initialMetadata, middleMetadata) ||
		!sameFileIdentityMetadata(middleMetadata, finalMetadata) ||
		!sameFileIdentityMetadata(finalMetadata, rootedMetadata) ||
		!bytes.Equal(data, verifiedData) || (digest == nil && finalInfo.Size() != int64(len(verifiedData))) {
		return nil, fmt.Errorf("%w: %q changed during identity capture", ErrFileIdentityChanged, resolved)
	}
	retainedLimit := limit
	if digest != nil {
		retainedLimit = fileIdentityDataLimit
	}
	identity, err := r.selectedIdentity.retainIdentityWithMetadataLimited(file, finalInfo, verifiedData, resolved, finalMetadata, true, retainedLimit)
	if err != nil {
		return nil, err
	}
	if identity.multipleHardLinks != initialMultipleLinks {
		// The descriptor now belongs to the Root's retained set, so the local
		// cleanup must not close it. Release it explicitly instead: no
		// FileIdentity is returned, so nothing else could free it before the
		// Root closes.
		closeOnError = false
		return nil, errors.Join(
			fmt.Errorf("%w: %q hard-link state changed during identity capture", ErrFileIdentityChanged, resolved),
			r.selectedIdentity.releaseFile(file),
		)
	}
	identity.removalDigest = digest
	closeOnError = false
	return identity, nil
}

func sameFileIdentitySnapshot(first, second os.FileInfo) bool {
	if first == nil || second == nil || !os.SameFile(first, second) {
		return false
	}
	return first.Size() == second.Size() && first.Mode() == second.Mode() &&
		first.ModTime().Equal(second.ModTime()) && sameFileOwnership(first, second)
}

// CheckFileIdentity verifies that name still refers to the descriptor-backed
// identity captured by this Root. It performs no mutation and is safe to use
// immediately before issuing a receipt or other assertion that depends on a
// committed publication.
func (r Root) CheckFileIdentity(name string, expected *FileIdentity) error {
	if err := r.selectedIdentity.begin(); err != nil {
		return err
	}
	defer r.selectedIdentity.end()
	resolved, err := r.Resolve(name)
	if err != nil {
		return err
	}
	if err := expected.validate(r.selectedIdentity, resolved); err != nil {
		return err
	}
	parent, base, err := r.openParentRooted(resolved)
	if err != nil {
		return err
	}
	defer parent.Close()
	file, info, err := r.openExpectedIdentityRootedFile(parent, base, expected)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrFileIdentityChanged, err)
		}
		return err
	}
	latest, err := parent.Lstat(base)
	if err != nil {
		return errors.Join(ErrFileIdentityChanged, err, file.Close())
	}
	latestMultipleLinks, latestLinksErr := hasMultipleHardLinks(file, latest)
	if latestLinksErr != nil {
		return errors.Join(ErrFileIdentityChanged, latestLinksErr, file.Close())
	}
	if expected.metadataCaptured {
		latestMetadata, metadataErr := captureFileIdentityMetadata(file)
		if metadataErr != nil {
			return errors.Join(ErrFileIdentityChanged, fmt.Errorf("capture file identity metadata after verification: %w", metadataErr), file.Close())
		}
		if !sameFileIdentityMetadata(expected.metadata, latestMetadata) {
			return errors.Join(ErrFileIdentityChanged, fmt.Errorf("file ACL or extended attributes changed after verification"), file.Close())
		}
	}
	if latest.Mode()&os.ModeSymlink != 0 || !latest.Mode().IsRegular() ||
		!sameFileIdentitySnapshot(info, latest) || latestMultipleLinks != expected.multipleHardLinks {
		return errors.Join(ErrFileIdentityChanged, fmt.Errorf("file identity changed after verification"), file.Close())
	}
	return file.Close()
}

func verifyFileDigest(file *os.File, size int64, expected [sha256.Size]byte) error {
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, size+1))
	if err != nil {
		return err
	}
	if n != size || !bytes.Equal(hash.Sum(nil), expected[:]) {
		return fmt.Errorf("%w: file contents differ from recorded export", ErrFileIdentityChanged)
	}
	return nil
}
