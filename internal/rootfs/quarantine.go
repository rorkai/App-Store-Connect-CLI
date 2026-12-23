package rootfs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

func (r Root) openConditionalFileParent(name string) (*os.Root, string, error) {
	resolved, err := r.Resolve(name)
	if err != nil {
		return nil, "", err
	}
	if resolved == r.path {
		return nil, "", fmt.Errorf("%w: %q is the trusted root itself", ErrEscapesRoot, name)
	}
	if err := r.checkParentComponents(resolved); err != nil {
		return nil, "", err
	}
	return r.openParentRooted(resolved)
}

func (r Root) openExpectedIdentityRootedFile(parent *os.Root, name string, expected *FileIdentity) (*os.File, os.FileInfo, error) {
	if err := expected.validateOwner(r.selectedIdentity); err != nil {
		return nil, nil, err
	}
	file, err := secureopen.OpenExistingNoFollowInRoot(parent, name)
	if err != nil {
		return nil, nil, err
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("expected file is not regular")
	}
	if !os.SameFile(expected.info, info) {
		return nil, nil, ErrFileIdentityChanged
	}
	// Compare the complete mode, not only the 0777 bits: a setuid, setgid or
	// sticky change alters neither the permission bits nor the modification
	// time, and copyReplacementMetadata does not carry those bits onto a
	// replacement.
	if info.Mode() != expected.info.Mode() {
		return nil, nil, fmt.Errorf("%w: file mode changed", ErrFileIdentityChanged)
	}
	if !info.ModTime().Equal(expected.info.ModTime()) {
		return nil, nil, fmt.Errorf("%w: file modification time changed", ErrFileIdentityChanged)
	}
	// A chown changes neither the permission bits nor the modification time,
	// and preserveMetadata later copies the observed ownership onto the
	// replacement, so ownership must be compared explicitly.
	if !sameFileOwnership(expected.info, info) {
		return nil, nil, fmt.Errorf("%w: file ownership changed", ErrFileIdentityChanged)
	}
	var initialMetadata fileIdentityMetadata
	if expected.metadataCaptured {
		initialMetadata, err = captureFileIdentityMetadata(file)
		if err != nil {
			return nil, nil, errors.Join(ErrFileIdentityChanged, fmt.Errorf("capture current file identity metadata: %w", err))
		}
		if !sameFileIdentityMetadata(expected.metadata, initialMetadata) {
			return nil, nil, fmt.Errorf("%w: file ACL or extended attributes changed", ErrFileIdentityChanged)
		}
	}
	currentMultipleLinks, err := hasMultipleHardLinks(file, info)
	if err != nil {
		return nil, nil, fmt.Errorf("inspect current file links: %w", err)
	}
	if currentMultipleLinks != expected.multipleHardLinks {
		return nil, nil, fmt.Errorf("%w: file hard-link state changed", ErrFileIdentityChanged)
	}
	readExpected := func() ([]byte, error) {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if expected.removalDigest != nil {
			return nil, verifyFileDigest(file, expected.info.Size(), *expected.removalDigest)
		}
		return io.ReadAll(io.LimitReader(file, int64(len(expected.data))+1))
	}
	contents, err := readExpected()
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(contents, expected.data) {
		return nil, nil, fmt.Errorf("%w: file contents changed", ErrFileIdentityChanged)
	}
	if r.afterIdentityCheckReadForTest != nil {
		r.afterIdentityCheckReadForTest()
	}
	middleInfo, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	middleMetadata := initialMetadata
	if expected.metadataCaptured {
		middleMetadata, err = captureFileIdentityMetadata(file)
		if err != nil {
			return nil, nil, errors.Join(ErrFileIdentityChanged, fmt.Errorf("recapture current file identity metadata: %w", err))
		}
	}
	verifiedContents, err := readExpected()
	if err != nil {
		return nil, nil, err
	}
	finalInfo, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	finalMetadata := middleMetadata
	if expected.metadataCaptured {
		finalMetadata, err = captureFileIdentityMetadata(file)
		if err != nil {
			return nil, nil, errors.Join(ErrFileIdentityChanged, fmt.Errorf("recapture final file identity metadata: %w", err))
		}
	}
	finalMultipleLinks, err := hasMultipleHardLinks(file, finalInfo)
	if err != nil {
		return nil, nil, fmt.Errorf("reinspect current file links: %w", err)
	}
	if !sameFileIdentitySnapshot(info, middleInfo) || !sameFileIdentitySnapshot(middleInfo, finalInfo) ||
		!bytes.Equal(verifiedContents, expected.data) || finalMultipleLinks != expected.multipleHardLinks ||
		(expected.metadataCaptured && (!sameFileIdentityMetadata(expected.metadata, middleMetadata) ||
			!sameFileIdentityMetadata(middleMetadata, finalMetadata))) {
		return nil, nil, fmt.Errorf("%w: file changed during identity verification", ErrFileIdentityChanged)
	}
	closeOnError = false
	return file, finalInfo, nil
}

func (r Root) quarantineExpectedIdentityFile(parent *os.Root, base string, expected *FileIdentity) (quarantineName string, quarantined *os.File, quarantineInfo os.FileInfo, resultErr error) {
	file, _, err := r.openExpectedIdentityRootedFile(parent, base, expected)
	if err != nil {
		return "", nil, nil, err
	}
	// Keep the original descriptor live through the rename. If the pathname
	// was replaced after the initial verification, RenameNoReplace must not
	// accidentally quarantine the replacement and then lose it when the
	// expected identity check fails.
	fileClosed := false
	defer func() {
		if !fileClosed {
			resultErr = errors.Join(resultErr, file.Close())
		}
	}()
	if r.beforeConditionalQuarantineForTest != nil {
		r.beforeConditionalQuarantineForTest(parent, base)
	}
	if runtime.GOOS == "windows" {
		if err := file.Close(); err != nil {
			fileClosed = true
			return "", nil, nil, err
		}
		fileClosed = true
	}
	quarantineName, err = r.renameToFreshQuarantine(parent, base)
	if err != nil {
		return "", nil, nil, err
	}
	if !fileClosed {
		if err := file.Close(); err != nil {
			fileClosed = true
			return "", nil, nil, errors.Join(err, r.restoreExpectedQuarantine(parent, quarantineName, base, expected, err))
		}
		fileClosed = true
	}
	if r.afterConditionalQuarantineForTest != nil {
		r.afterConditionalQuarantineForTest(parent, quarantineName, base)
	}
	quarantined, quarantineInfo, err = r.openExpectedIdentityRootedFile(parent, quarantineName, expected)
	if err != nil {
		return "", nil, nil, errors.Join(err, r.restoreQuarantineIfBaseAbsent(parent, quarantineName, base, err))
	}
	return quarantineName, quarantined, quarantineInfo, nil
}

// renameToFreshQuarantine chooses an unpredictable, initially absent name and
// moves source to it with the platform's no-replace primitive. Unlike the
// older compatibility path, it never creates and then path-removes a
// placeholder. A collision is retried atomically; any other failure leaves the
// source entry untouched and is returned to the caller.
func (r Root) renameToFreshQuarantine(parent *os.Root, source string) (string, error) {
	renameNoReplace := secureopen.RenameNoReplaceInRoot
	if r.renameNoReplaceForTest != nil {
		renameNoReplace = r.renameNoReplaceForTest
	}
	for range 10_000 {
		name, err := randomRootedName(rollbackFilePattern)
		if err != nil {
			return "", err
		}
		err = renameNoReplace(parent, source, name)
		if err == nil {
			return name, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("failed to choose an unused quarantine name")
}

func randomRootedName(pattern string) (string, error) {
	prefix := pattern
	suffix := ""
	if index := strings.LastIndex(pattern, "*"); index >= 0 {
		prefix = pattern[:index]
		suffix = pattern[index+1:]
	}
	var randomBytes [12]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return "", err
	}
	return filepath.Join(".", prefix+hex.EncodeToString(randomBytes[:])+suffix), nil
}

// restoreQuarantineIfBaseAbsent repairs the only recoverable pre-publication
// race: a different file was moved from the caller-visible name into the
// quarantine before its identity could be verified. If the original name is
// still absent, rooted no-replace rename puts that entry back without deleting
// a concurrent recreation. If the name was recreated, or either observation is
// uncertain, the quarantine remains in place as evidence.
func (r Root) restoreQuarantineIfBaseAbsent(parent *os.Root, quarantineName, base string, cause error) error {
	_, err := parent.Lstat(base)
	if err == nil {
		return r.leaveQuarantineAfterUncertainty(quarantineName, cause)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return errors.Join(r.leaveQuarantineAfterUncertainty(quarantineName, cause), fmt.Errorf("inspect destination before quarantine recovery: %w", err))
	}
	if err := secureopen.RenameNoReplaceInRoot(parent, quarantineName, base); err != nil {
		if errors.Is(err, os.ErrExist) {
			return r.leaveQuarantineAfterUncertainty(quarantineName, cause)
		}
		return errors.Join(r.leaveQuarantineAfterUncertainty(quarantineName, cause), fmt.Errorf("restore quarantined entry: %w", err))
	}
	if err := r.syncConditionalParentDirectory(parent); err != nil {
		return errors.Join(cause, fmt.Errorf("sync restored quarantined entry: %w", err))
	}
	return nil
}

// restoreExpectedQuarantine validates the retained identity before recovering
// a strict operation that failed before publication. A mismatching quarantine
// is treated as a moved concurrent entry and is restored with no-replace
// semantics when the original name is still absent; it is never removed.
func (r Root) restoreExpectedQuarantine(parent *os.Root, quarantineName, base string, expected *FileIdentity, cause error) error {
	if err := expected.validateOwner(r.selectedIdentity); err != nil {
		return r.leaveQuarantineAfterUncertainty(quarantineName, errors.Join(cause, err))
	}
	file, _, err := r.openExpectedIdentityRootedFile(parent, quarantineName, expected)
	if err == nil {
		if closeErr := file.Close(); closeErr != nil {
			err = closeErr
		}
	}
	if err != nil {
		cause = errors.Join(cause, err)
	}
	return r.restoreQuarantineIfBaseAbsent(parent, quarantineName, base, cause)
}

func (r Root) quarantineExpectedFile(parent *os.Root, base string, expected os.FileInfo, expectedData []byte) (quarantineName string, quarantined *os.File, quarantineInfo os.FileInfo, resultErr error) {
	file, _, err := r.openExpectedRootedFile(parent, base, expected, expectedData)
	if err != nil {
		return "", nil, nil, err
	}
	// Keep the original descriptor live through the rename. If the pathname
	// was replaced after the initial verification, RenameNoReplace must not
	// accidentally quarantine the replacement and then lose it when the
	// expected identity check fails.
	fileClosed := false
	defer func() {
		if !fileClosed {
			resultErr = errors.Join(resultErr, file.Close())
		}
	}()
	if r.beforeConditionalQuarantineForTest != nil {
		r.beforeConditionalQuarantineForTest(parent, base)
	}
	// Windows may deny a pathname rename while the opened handle is live even
	// when the caller requested delete sharing. The publication primitive keeps
	// its staged handle through validation where the platform permits it; for
	// this rollback quarantine, close before rename on Windows and validate the
	// moved entry immediately afterward.
	if runtime.GOOS == "windows" {
		if err := file.Close(); err != nil {
			fileClosed = true
			return "", nil, nil, err
		}
		fileClosed = true
	}
	quarantineFile, quarantineName, err := secureopen.CreateTempNoFollowInRoot(parent, ".", rollbackFilePattern, 0o600)
	if err != nil {
		return "", nil, nil, err
	}
	if err := quarantineFile.Close(); err != nil {
		return "", nil, nil, errors.Join(err, parent.Remove(quarantineName))
	}
	if err := parent.Remove(quarantineName); err != nil {
		return "", nil, nil, err
	}
	if err := secureopen.RenameNoReplaceInRoot(parent, base, quarantineName); err != nil {
		return "", nil, nil, err
	}
	if !fileClosed {
		if err := file.Close(); err != nil {
			fileClosed = true
			return "", nil, nil, errors.Join(err, r.restoreQuarantineEntry(parent, quarantineName, base))
		}
		fileClosed = true
	}
	if r.afterConditionalQuarantineForTest != nil {
		r.afterConditionalQuarantineForTest(parent, quarantineName, base)
	}
	quarantined, quarantineInfo, err = r.openExpectedRootedFile(parent, quarantineName, expected, expectedData)
	if err != nil {
		return "", nil, nil, errors.Join(err, r.restoreQuarantineEntry(parent, quarantineName, base))
	}
	return quarantineName, quarantined, quarantineInfo, nil
}

func openExpectedRootedFile(parent *os.Root, name string, expected os.FileInfo, expectedData []byte) (*os.File, os.FileInfo, error) {
	if expected == nil {
		return nil, nil, fmt.Errorf("expected file identity is unavailable")
	}
	file, err := secureopen.OpenExistingNoFollowInRoot(parent, name)
	if err != nil {
		return nil, nil, err
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("expected file is not regular")
	}
	if !os.SameFile(expected, info) {
		return nil, nil, fmt.Errorf("file identity changed")
	}
	if info.Mode().Perm() != expected.Mode().Perm() {
		return nil, nil, fmt.Errorf("file permissions changed")
	}
	contents, err := io.ReadAll(io.LimitReader(file, int64(len(expectedData))+1))
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(contents, expectedData) {
		return nil, nil, fmt.Errorf("file contents changed")
	}
	closeOnError = false
	return file, info, nil
}

func (r Root) openExpectedRootedFile(parent *os.Root, name string, expected os.FileInfo, expectedData []byte) (*os.File, os.FileInfo, error) {
	if r.openExpectedFileForTest != nil {
		return r.openExpectedFileForTest(parent, name, expected, expectedData)
	}
	return openExpectedRootedFile(parent, name, expected, expectedData)
}

func (r Root) removeExpectedQuarantine(parent *os.Root, quarantineName string, expected os.FileInfo, expectedData []byte, live *os.File) error {
	var (
		file *os.File
		info os.FileInfo
		err  error
	)
	if live != nil {
		file = live
		info, err = live.Stat()
		if err != nil {
			_ = live.Close()
			return fmt.Errorf("stat live quarantined file before removal: %w", err)
		}
	} else {
		file, info, err = r.openExpectedRootedFile(parent, quarantineName, expected, expectedData)
		if err != nil {
			return fmt.Errorf("verify quarantined file before removal: %w", err)
		}
	}
	if r.beforeConditionalQuarantineRemovalForTest != nil {
		r.beforeConditionalQuarantineRemovalForTest(parent, quarantineName)
	}
	latest, err := parent.Lstat(quarantineName)
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("recheck quarantined file before removal: %w", err)
	}
	if !os.SameFile(info, latest) || latest.Mode() != info.Mode() || latest.Mode() != expected.Mode() {
		_ = file.Close()
		return fmt.Errorf("quarantined file identity changed before removal")
	}
	if live != nil {
		if _, err := live.Seek(0, io.SeekStart); err != nil {
			_ = live.Close()
			return fmt.Errorf("rewind live quarantined file before removal: %w", err)
		}
		contents, err := io.ReadAll(io.LimitReader(live, int64(len(expectedData))+1))
		if err != nil {
			_ = live.Close()
			return fmt.Errorf("re-read live quarantined file before removal: %w", err)
		}
		if !bytes.Equal(contents, expectedData) {
			_ = live.Close()
			return fmt.Errorf("live quarantined file contents changed before removal")
		}
	}
	if err := file.Close(); err != nil {
		return err
	}
	// There is no portable compare-and-unlink primitive for the final Lstat
	// and path-based Remove. The unpredictable quarantine name and the
	// identity/content recheck make replacement observable and preserve a
	// mismatch, but a hostile replacement in this final interval remains a
	// residual concurrency limitation of the supported platforms.
	if err := parent.Remove(quarantineName); err != nil {
		return fmt.Errorf("remove quarantined file: %w", err)
	}
	return nil
}

// removeExpectedIdentityQuarantine is the token-only quarantine cleanup used
// by strict identity operations. The retained descriptor and captured bytes
// are the only expected-state inputs; callers cannot substitute an arbitrary
// FileInfo snapshot after a transaction has started.
//
// POSIX does not expose a portable compare-and-unlink operation. We therefore
// perform a final rooted identity observation and remove only when it still
// names the retained quarantine inode. If the observation is missing,
// mismatched, or otherwise uncertain, no further pathname mutation is made and
// the quarantine is left as recoverable evidence.
func (r Root) removeExpectedIdentityQuarantine(parent *os.Root, quarantineName string, expected *FileIdentity) error {
	if err := expected.validateOwner(r.selectedIdentity); err != nil {
		return quarantineCleanupUncertain(quarantineName, "validate quarantined file identity before removal", err)
	}
	// Hold the verified descriptor through the recheck. Another process may
	// still own an open descriptor to this inode, so a path-based Lstat alone
	// cannot tell an untouched quarantine from one that was written in place
	// after verification.
	file, info, err := r.openExpectedIdentityRootedFile(parent, quarantineName, expected)
	if err != nil {
		return quarantineCleanupUncertain(quarantineName, "verify quarantined file before removal", err)
	}
	uncertain := func(operation string, cause error) error {
		return errors.Join(
			quarantineCleanupUncertain(quarantineName, operation, cause),
			file.Close(),
		)
	}
	if r.beforeConditionalQuarantineRemovalForTest != nil {
		r.beforeConditionalQuarantineRemovalForTest(parent, quarantineName)
	}
	latest, err := parent.Lstat(quarantineName)
	if err != nil {
		return uncertain("recheck quarantined file before removal", err)
	}
	if !sameFileIdentitySnapshot(info, latest) {
		return uncertain("quarantined file identity changed before removal", nil)
	}
	finalInfo, err := file.Stat()
	if err != nil {
		return uncertain("restat quarantined file before removal", err)
	}
	if !sameFileIdentitySnapshot(info, finalInfo) {
		return uncertain("quarantined file metadata changed before removal", nil)
	}
	if expected.metadataCaptured {
		finalMetadata, metadataErr := captureFileIdentityMetadata(file)
		if metadataErr != nil {
			return uncertain("capture quarantined file identity metadata before removal", metadataErr)
		}
		if !sameFileIdentityMetadata(expected.metadata, finalMetadata) {
			return uncertain("quarantined file ACL or extended attributes changed before removal", nil)
		}
	}
	finalMultipleLinks, err := hasMultipleHardLinks(file, finalInfo)
	if err != nil {
		return uncertain("reinspect quarantined file links before removal", err)
	}
	if finalMultipleLinks != expected.multipleHardLinks {
		return uncertain("quarantined file hard-link state changed before removal", nil)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return uncertain("rewind quarantined file before removal", err)
	}
	var contents []byte
	if expected.removalDigest != nil {
		err = verifyFileDigest(file, expected.info.Size(), *expected.removalDigest)
	} else {
		contents, err = io.ReadAll(io.LimitReader(file, int64(len(expected.data))+1))
	}
	if err != nil {
		return uncertain("re-read quarantined file before removal", err)
	}
	if !bytes.Equal(contents, expected.data) {
		return uncertain("quarantined file contents changed before removal", nil)
	}
	// The descriptor must be released before the unlink so the contract holds
	// on platforms that refuse to remove an entry with an open handle. Only the
	// close-to-unlink interval remains, which is the documented portable limit.
	if err := file.Close(); err != nil {
		return quarantineCleanupUncertain(quarantineName, "close quarantined file before removal", err)
	}
	if err := parent.Remove(quarantineName); err != nil {
		return quarantineCleanupUncertain(quarantineName, "remove quarantined file", err)
	}
	return nil
}

// removeStagingIfSame removes an unpublished private entry only when the
// identity observed through its still-live staging descriptor remains at the
// same random name. It never removes a replacement that appeared at that
// name; instead it returns explicit uncertainty and leaves the entry for
// recovery.
func (r Root) removeStagingIfSame(parent *os.Root, stagingName string, expected os.FileInfo) error {
	if expected == nil {
		return stagingCleanupUncertain(stagingName, "staging identity is unavailable", nil)
	}
	latest, err := parent.Lstat(stagingName)
	if err != nil {
		return stagingCleanupUncertain(stagingName, "recheck staging file before removal", err)
	}
	if !os.SameFile(expected, latest) || latest.Mode().Perm() != expected.Mode().Perm() {
		return stagingCleanupUncertain(stagingName, "staging file identity changed before removal", nil)
	}
	if err := parent.Remove(stagingName); err != nil {
		return stagingCleanupUncertain(stagingName, "remove staging file", err)
	}
	return nil
}

func stagingCleanupUncertain(stagingName, operation string, err error) error {
	message := fmt.Sprintf("staging file %q cleanup uncertain during %s", stagingName, operation)
	if err != nil {
		return errors.Join(ErrStagingCleanupUncertain, fmt.Errorf("%s: %w", message, err))
	}
	return errors.Join(ErrStagingCleanupUncertain, errors.New(message))
}

// leaveQuarantineAfterUncertainty records that the named quarantine was not
// mutated after a failed identity observation. The name is deliberately
// retained in the error so an operator can recover or inspect the entry.
func (r Root) leaveQuarantineAfterUncertainty(quarantineName string, cause error) error {
	message := fmt.Errorf("quarantined file %q was left in place after identity uncertainty", quarantineName)
	if cause == nil {
		return errors.Join(ErrQuarantineCleanupUncertain, message)
	}
	return errors.Join(ErrQuarantineCleanupUncertain, message, cause)
}

func quarantineCleanupUncertain(quarantineName, operation string, err error) error {
	uncertain := fmt.Sprintf("quarantined file %q cleanup uncertain during %s", quarantineName, operation)
	if err != nil {
		return errors.Join(ErrQuarantineCleanupUncertain, fmt.Errorf("%s: %w", uncertain, err))
	}
	return errors.Join(ErrQuarantineCleanupUncertain, errors.New(uncertain))
}

func (r Root) lstatAfterConditionalQuarantine(parent *os.Root, name string) (os.FileInfo, error) {
	if r.postConditionalQuarantineLstatForTest != nil {
		return r.postConditionalQuarantineLstatForTest(parent, name)
	}
	return parent.Lstat(name)
}

// UnsupportedDirectorySync reports whether err means that the filesystem cannot
// sync a directory, rather than that syncing it failed.
func UnsupportedDirectorySync(err error) bool {
	return unsupportedDirectorySyncError(err)
}

func (r Root) syncConditionalParentDirectory(parent *os.Root) error {
	if r.syncDirectoryForTest != nil {
		return r.syncDirectoryForTest(parent)
	}
	directory, err := parent.Open(".")
	if err != nil {
		return fmt.Errorf("open parent directory for durability sync: %w", err)
	}
	if err := directory.Sync(); err != nil && !unsupportedDirectorySyncError(err) {
		_ = directory.Close()
		return fmt.Errorf("sync parent directory after conditional write: %w", err)
	}
	_ = directory.Close()
	return nil
}

func (r Root) restoreOrRemoveQuarantine(parent *os.Root, quarantineName, base string, expected os.FileInfo, expectedData []byte) error {
	file, _, err := r.openExpectedRootedFile(parent, quarantineName, expected, expectedData)
	if err != nil {
		return err
	}
	closeErr := file.Close()
	if err := secureopen.RenameNoReplaceInRoot(parent, quarantineName, base); err == nil {
		return errors.Join(closeErr, r.syncConditionalParentDirectory(parent))
	} else if errors.Is(err, secureopen.ErrRenameNoReplaceUnsupported) {
		return errors.Join(closeErr, err, fmt.Errorf("quarantined file %q was left in place", quarantineName))
	} else if errors.Is(err, os.ErrExist) {
		// A replacement already occupies the original name. Keep the
		// quarantined entry as a recoverable copy rather than deleting either
		// the replacement or the original transaction state.
		return errors.Join(
			closeErr,
			fmt.Errorf("preserve concurrent replacement: %w", err),
			fmt.Errorf("quarantined file %q was left in place", quarantineName),
		)
	} else {
		return errors.Join(closeErr, err)
	}
}

// restoreQuarantineEntry puts a quarantined directory entry back at its
// original name without validating its contents. It is used only when the
// entry turned out not to be the expected inode, so preserving that entry is
// safer than attempting to remove or otherwise interpret it. A successful
// restore is followed by a parent-directory sync so the recovery is durable.
func (r Root) restoreQuarantineEntry(parent *os.Root, quarantineName, base string) error {
	if err := secureopen.RenameNoReplaceInRoot(parent, quarantineName, base); err == nil {
		return r.syncConditionalParentDirectory(parent)
	} else if errors.Is(err, secureopen.ErrRenameNoReplaceUnsupported) {
		return errors.Join(err, fmt.Errorf("quarantined replacement %q was left in place", quarantineName))
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("preserve concurrent replacement while restoring quarantine: %w", err)
	} else {
		return err
	}
}

func (r Root) renameOrLinkNoReplace(parent *os.Root, temporaryName, name string) (bool, error) {
	renameNoReplace := secureopen.RenameNoReplaceInRoot
	if r.renameNoReplaceForTest != nil {
		renameNoReplace = r.renameNoReplaceForTest
	}
	if err := renameNoReplace(parent, temporaryName, name); err == nil {
		return true, nil
	} else if !errors.Is(err, secureopen.ErrRenameNoReplaceUnsupported) {
		return false, err
	}
	if err := parent.Link(temporaryName, name); err != nil {
		return false, err
	}
	remove := parent.Remove
	if r.removeStagedFileForTest != nil {
		remove = func(path string) error {
			return r.removeStagedFileForTest(parent, path)
		}
	}
	if err := remove(temporaryName); err != nil {
		return true, fmt.Errorf("publish succeeded but remove staged file: %w", err)
	}
	return true, nil
}
