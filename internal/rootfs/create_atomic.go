package rootfs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

// CreateNewFile writes data to a new file beneath the root and fails when the
// destination already exists. It publishes the file as CreateNewFrom does.
func (r Root) CreateNewFile(name string, data []byte, perm os.FileMode) error {
	_, err := r.CreateNewFrom(name, bytes.NewReader(data), perm)
	return err
}

// CreateNewFileAtomic atomically publishes complete data as a new file beneath
// the root. It returns ErrRenameNoReplaceUnsupported instead of falling back
// when the filesystem cannot provide atomic no-replace rename semantics.
func (r Root) CreateNewFileAtomic(name string, data []byte, perm os.FileMode) error {
	r.requireNativeNoReplace = true
	_, _, err := r.createNewFromWithInfo(name, bytes.NewReader(data), perm, false, nil, nil, false)
	return err
}

// CreateNewFileAtomicWithInfo is the identity-retaining compatibility adapter.
// It preserves the existing contract by keeping the published descriptor
// alive until Root.Close while returning its metadata snapshot. New
// transaction code should use CreateNewFileAtomicWithIdentity so the retained
// identity is explicit in the type system.
func (r Root) CreateNewFileAtomicWithInfo(name string, data []byte, perm os.FileMode) (os.FileInfo, error) {
	if err := r.selectedIdentity.begin(); err != nil {
		return nil, err
	}
	defer r.selectedIdentity.end()
	r.requireNativeNoReplace = true
	_, publishedInfo, err := r.createNewFromWithInfo(name, bytes.NewReader(data), perm, true, nil, nil, false)
	return publishedInfo, err
}

// CreateNewFileAtomicWithIdentity is the token-returning form of
// CreateNewFileAtomic. The returned descriptor-backed identity is retained
// until Root.Close. A successful call returns it after rooted observations
// prove that the staged inode is the installed destination. If publication
// succeeds but a later observation or durability step fails, the same identity
// is returned alongside the error so a caller can conditionally remove only
// the exact file created by this operation.
func (r Root) CreateNewFileAtomicWithIdentity(name string, data []byte, perm os.FileMode) (*FileIdentity, error) {
	if err := r.selectedIdentity.begin(); err != nil {
		return nil, err
	}
	defer r.selectedIdentity.end()
	if runtime.GOOS == "windows" {
		return nil, ErrFileIdentityMutationUnsupported
	}
	if int64(len(data)) > fileIdentityDataLimit {
		return nil, fmt.Errorf("%d bytes exceeds %d-byte identity limit: %w", len(data), fileIdentityDataLimit, ErrFileIdentityDataTooLarge)
	}
	r.requireNativeNoReplace = true
	var identity *FileIdentity
	_, publishedInfo, err := r.createNewFromWithInfo(name, bytes.NewReader(data), perm, true, data, &identity, true)
	if identity != nil && publishedInfo != nil && !os.SameFile(identity.Info(), publishedInfo) {
		return identity, errors.Join(err, ErrFileIdentityChanged)
	}
	return identity, err
}

// publishOverReservation publishes a complete staged file on filesystems that
// have neither no-replace rename nor hard links, such as exFAT. An empty file
// created with O_EXCL claims the name, so an existing file is never replaced,
// and an ordinary rename then swaps in the staged file. An interruption can
// leave the empty file, but never part of the contents.
func publishOverReservation(parent *os.Root, stagedName, base string, perm os.FileMode) error {
	reservation, err := secureopen.OpenNewFileNoFollowInRoot(parent, base, perm)
	if err != nil {
		return err
	}
	err = reservation.Close()
	if err == nil {
		err = parent.Rename(stagedName, base)
	}
	if err != nil {
		if info, statErr := parent.Lstat(base); statErr == nil && info.Mode().IsRegular() && info.Size() == 0 {
			_ = parent.Remove(base)
		}
	}
	return err
}

func unsupportedVolumeError(path string, err error) error {
	return fmt.Errorf("the volume that holds %q cannot create a new file in one step; choose a folder on another volume: %w", path, err)
}

// CreateNewFrom atomically publishes reader's complete contents as a new file
// beneath the root. It stages an unpredictable no-follow file in the same
// directory, syncs it, then uses an atomic no-replace rename, a hard link, or,
// where the filesystem has neither, publishOverReservation. On platforms that
// permit it, the staging handle remains open through publication identity
// verification so an immediate replacement cannot reuse the staged inode. A
// read, write, sync, close, or publish failure leaves an existing destination
// intact.
func (r Root) CreateNewFrom(name string, reader io.Reader, perm os.FileMode) (int64, error) {
	written, _, err := r.createNewFromWithInfo(name, reader, perm, false, nil, nil, false)
	return written, err
}

// WithBeforePublish returns r with check run once each new file is complete on
// disk. An error from check stops the file from being published.
func (r Root) WithBeforePublish(check func() error) Root {
	r.beforePublish = check
	return r
}

// WithPrivateNewFiles returns r with the files that CreateNewFile, WriteFile and
// their streaming forms write without the access list of their directory. Mode 0600
// alone does not keep out other accounts that such an entry names. The file mode
// must be owner-only.
func (r Root) WithPrivateNewFiles() Root {
	r.privateNewFiles = true
	return r
}

func (r Root) createStagingFile(parent *os.Root, pattern string, perm os.FileMode) (*os.File, string, error) {
	creator := secureopen.OpenNewFileNoFollowInRoot
	if r.privateNewFiles {
		creator = secureopen.OpenNewFileWithoutInheritedAccess
	}
	return secureopen.CreateTempNoFollowInRootWithCreator(parent, ".", pattern, perm, creator)
}

func (r Root) createNewFromWithInfo(name string, reader io.Reader, perm os.FileMode, retainPublishedIdentity bool, identityData []byte, identityOut **FileIdentity, strictIdentity bool) (written int64, _ os.FileInfo, resultErr error) {
	resolved, err := r.prepareWrite(name)
	if err != nil {
		return 0, nil, err
	}
	parent, base, err := r.openParentRooted(resolved)
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		closeErr := parent.Close()
		if resultErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()

	info, err := parent.Lstat(base)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			return 0, nil, symlinkError(resolved)
		}
		return 0, nil, fmt.Errorf("%q already exists: %w", resolved, os.ErrExist)
	case !errors.Is(err, os.ErrNotExist):
		return 0, nil, err
	}
	if r.afterValidationForTest != nil {
		r.afterValidationForTest()
	}

	file, temporaryName, err := r.createStagingFile(parent, temporaryFilePattern, perm)
	if err != nil {
		return 0, nil, err
	}
	published := false
	stagingClosed := false
	stagingRetained := false
	var stagedInfo os.FileInfo
	var stagedMetadata fileIdentityMetadata
	retainedData := identityData
	if !strictIdentity {
		retainedData = nil
	}
	openPublishedFile := secureopen.OpenExistingNoFollowInRoot
	if r.openPublishedFileForTest != nil {
		openPublishedFile = r.openPublishedFileForTest
	}
	statPublishedFile := func(file *os.File) (os.FileInfo, error) {
		if r.statPublishedFileForTest != nil {
			return r.statPublishedFileForTest(file)
		}
		return file.Stat()
	}
	var retainedPublishedInfo os.FileInfo
	closeStaging := func() error {
		if stagingClosed || stagingRetained {
			return nil
		}
		stagingClosed = true
		if r.closeStagingFileForTest != nil {
			return r.closeStagingFileForTest(file)
		}
		return file.Close()
	}
	retainStagingIdentity := func() error {
		if !published || !retainPublishedIdentity || stagingClosed || stagingRetained || runtime.GOOS == "windows" || r.simulateWindowsCloseForTest {
			return nil
		}
		identity, retainErr := r.selectedIdentity.retainIdentityWithMetadata(file, stagedInfo, retainedData, resolved, stagedMetadata, strictIdentity)
		if retainErr != nil {
			stagingClosed = true
			return fmt.Errorf("retain staged file identity: %w", retainErr)
		}
		stagingRetained = true
		if identityOut != nil {
			*identityOut = identity
		}
		return nil
	}
	postPublicationIdentityFailure := func(err error) (int64, os.FileInfo, error) {
		if strictIdentity && errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrFileIdentityChanged) {
			err = errors.Join(ErrFileIdentityChanged, err)
		}
		if retainPublishedIdentity && !stagingRetained {
			if retainErr := retainStagingIdentity(); retainErr != nil {
				err = errors.Join(err, retainErr)
			}
		}
		if strictIdentity && retainPublishedIdentity && !stagingRetained {
			err = errors.Join(ErrFilePublicationUncertain, err)
		}
		if stagingRetained {
			return written, stagedInfo, err
		}
		if retainedPublishedInfo != nil {
			return written, retainedPublishedInfo, err
		}
		return written, nil, err
	}
	retainPublishedDestinationIdentity := func() (os.FileInfo, bool) {
		if strictIdentity || !retainPublishedIdentity || r.selectedIdentity == nil {
			return nil, false
		}
		publishedFile, openErr := openPublishedFile(parent, base)
		if openErr != nil {
			return nil, false
		}
		publishedInfo, statErr := statPublishedFile(publishedFile)
		if statErr != nil || !publishedInfo.Mode().IsRegular() || !os.SameFile(stagedInfo, publishedInfo) {
			_ = publishedFile.Close()
			return nil, false
		}
		identity, retainErr := r.selectedIdentity.retainIdentity(publishedFile, publishedInfo, retainedData, resolved)
		if retainErr != nil {
			_ = publishedFile.Close()
			return nil, false
		}
		if identityOut != nil {
			*identityOut = identity
		}
		retainedPublishedInfo = publishedInfo
		return publishedInfo, true
	}
	defer func() {
		if strictIdentity && !published {
			var stagingErr error
			if stagedInfo == nil && !stagingClosed && !stagingRetained {
				stagedInfo, stagingErr = file.Stat()
			}
			if stagedInfo == nil {
				resultErr = errors.Join(resultErr, stagingCleanupUncertain(temporaryName, "observe staging identity before removal", stagingErr))
			} else {
				resultErr = errors.Join(resultErr, r.removeStagingIfSame(parent, temporaryName, stagedInfo))
			}
		}
		if err := closeStaging(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close staging file: %w", err))
		}
		if !published && !strictIdentity {
			if err := parent.Remove(temporaryName); err != nil && !errors.Is(err, os.ErrNotExist) {
				resultErr = errors.Join(resultErr, fmt.Errorf("remove staging file: %w", err))
			}
		}
	}()
	if err := file.Chmod(perm); err != nil {
		return 0, nil, err
	}
	written, err = io.Copy(file, reader)
	if err != nil {
		return written, nil, err
	}
	if err := file.Sync(); err != nil {
		return written, nil, err
	}
	stagedInfo, err = file.Stat()
	if err != nil {
		return written, nil, err
	}
	if !stagedInfo.Mode().IsRegular() {
		return written, nil, fmt.Errorf("staged file %q is not regular", resolved)
	}
	if strictIdentity {
		stagedMetadata, err = captureFileIdentityMetadata(file)
		if err != nil {
			return written, nil, fmt.Errorf("capture staged file %q identity metadata: %w", resolved, err)
		}
	}
	// Ordinary writes do not return a publication identity, so close the
	// staging descriptor before publication. If that close fails, no durable
	// destination has been installed yet. The identity-returning path keeps
	// the descriptor through publication on Unix so an immediate replacement
	// cannot reuse its inode before identity verification; Windows and the test
	// simulation still require a pre-publication close for rename compatibility.
	if !retainPublishedIdentity || runtime.GOOS == "windows" || r.simulateWindowsCloseForTest {
		if err := closeStaging(); err != nil {
			return written, nil, err
		}
	}
	if r.beforePublish != nil {
		if err := r.beforePublish(); err != nil {
			return written, nil, err
		}
	}
	renameNoReplace := secureopen.RenameNoReplaceInRoot
	if r.renameNoReplaceForTest != nil {
		renameNoReplace = r.renameNoReplaceForTest
	}
	if err := renameNoReplace(parent, temporaryName, base); err != nil {
		if !errors.Is(err, secureopen.ErrRenameNoReplaceUnsupported) {
			return written, nil, err
		}
		if r.requireNativeNoReplace {
			return written, nil, unsupportedVolumeError(resolved, err)
		}
		// A hard link atomically publishes the complete staged inode without an
		// existing destination. The staging descriptor remains open on Unix so
		// the identity check below cannot mistake an immediately recycled inode
		// for the file created by this call.
		link := (*os.Root).Link
		if r.linkForTest != nil {
			link = r.linkForTest
		}
		if linkErr := link(parent, temporaryName, base); linkErr != nil {
			if errors.Is(linkErr, os.ErrExist) {
				return written, nil, linkErr
			}
			if err := publishOverReservation(parent, temporaryName, base, perm); err != nil {
				return written, nil, err
			}
			published = true
			// An empty file can change identity when it is reopened on these
			// filesystems, so the checks below cannot verify this publication.
			return written, nil, r.syncConditionalParentDirectory(parent)
		}
		published = true
		removeStaged := parent.Remove
		if r.removeStagedFileForTest != nil {
			removeStaged = func(path string) error {
				return r.removeStagedFileForTest(parent, path)
			}
		}
		if removeErr := removeStaged(temporaryName); removeErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("publish succeeded but remove staged file: %w", removeErr))
		}
	}
	published = true
	if strictIdentity {
		if err := retainStagingIdentity(); err != nil {
			return postPublicationIdentityFailure(fmt.Errorf("retain published staging file %q: %w", resolved, err))
		}
	}
	createdInfo, err := parent.Lstat(base)
	if r.postPublicationLstatForTest != nil {
		createdInfo, err = r.postPublicationLstatForTest(parent, base)
	}
	if err != nil {
		if publishedInfo, retained := retainPublishedDestinationIdentity(); retained {
			return written, publishedInfo, fmt.Errorf("stat published file %q: %w", resolved, err)
		}
		return postPublicationIdentityFailure(fmt.Errorf("stat published file %q: %w", resolved, err))
	}
	if createdInfo.Mode()&os.ModeSymlink != 0 {
		return postPublicationIdentityFailure(symlinkError(resolved))
	}
	if !createdInfo.Mode().IsRegular() {
		return postPublicationIdentityFailure(fmt.Errorf("published file %q is not regular", resolved))
	}
	createdMatches := os.SameFile(stagedInfo, createdInfo)
	if strictIdentity {
		createdMatches = sameFileIdentitySnapshot(stagedInfo, createdInfo)
	}
	if !createdMatches {
		if strictIdentity {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file %q identity changed during publication", ErrFileIdentityChanged, resolved))
		}
		return postPublicationIdentityFailure(fmt.Errorf("published file %q identity changed during publication", resolved))
	}
	// Reopen the destination through the rooted no-follow primitive and use
	// that handle's identity as the returned receipt. On Unix the staging
	// descriptor remains open through this check; on Windows the destination
	// handle is the first stable reference after the rename. Keeping this
	// descriptor live also prevents an immediate unlink/recreate from reusing
	// the installed file identity before the directory entry is checked again.
	if r.beforePublicationOpenForTest != nil {
		r.beforePublicationOpenForTest(parent, base)
	}
	publishedFile, err := openPublishedFile(parent, base)
	if err != nil {
		if retainedInfo, retained := retainPublishedDestinationIdentity(); retained {
			return written, retainedInfo, fmt.Errorf("open published file %q for identity verification: %w", resolved, err)
		}
		return postPublicationIdentityFailure(fmt.Errorf("open published file %q for identity verification: %w", resolved, err))
	}
	closePublishedFile := true
	defer func() {
		if closePublishedFile {
			_ = publishedFile.Close()
		}
	}()
	publishedInfo, err := statPublishedFile(publishedFile)
	if err != nil {
		_ = publishedFile.Close()
		closePublishedFile = false
		if retainedInfo, retained := retainPublishedDestinationIdentity(); retained {
			return written, retainedInfo, fmt.Errorf("stat opened published file %q: %w", resolved, err)
		}
		return postPublicationIdentityFailure(fmt.Errorf("stat opened published file %q: %w", resolved, err))
	}
	if !publishedInfo.Mode().IsRegular() {
		return postPublicationIdentityFailure(fmt.Errorf("opened published file %q is not regular", resolved))
	}
	var publishedMetadata fileIdentityMetadata
	if strictIdentity {
		publishedMetadata, err = captureFileIdentityMetadata(publishedFile)
		if err != nil {
			return postPublicationIdentityFailure(fmt.Errorf("capture published file %q identity metadata: %w", resolved, err))
		}
	}
	publishedMatches := os.SameFile(stagedInfo, publishedInfo)
	if strictIdentity {
		publishedMatches = sameFileIdentitySnapshot(stagedInfo, publishedInfo)
	}
	if !publishedMatches {
		if strictIdentity {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file %q identity changed before reopen", ErrFileIdentityChanged, resolved))
		}
		return postPublicationIdentityFailure(fmt.Errorf("published file %q identity changed before reopen", resolved))
	}
	if strictIdentity && !sameFileIdentityMetadata(stagedMetadata, publishedMetadata) {
		return postPublicationIdentityFailure(fmt.Errorf("%w: published file %q ACL or extended attributes changed before reopen", ErrFileIdentityChanged, resolved))
	}
	if retainPublishedIdentity && !strictIdentity && !stagingRetained {
		identity, retainErr := r.selectedIdentity.retainIdentity(publishedFile, publishedInfo, retainedData, resolved)
		if retainErr != nil {
			return written, nil, fmt.Errorf("retain published file identity")
		}
		closePublishedFile = false
		retainedPublishedInfo = publishedInfo
		if identityOut != nil {
			*identityOut = identity
		}
	}
	if r.afterPublicationOpenForTest != nil {
		r.afterPublicationOpenForTest(parent, base)
	}
	var publishedContentErr error
	var strictPublishedLinks bool
	if strictIdentity {
		if _, seekErr := publishedFile.Seek(0, io.SeekStart); seekErr != nil {
			publishedContentErr = fmt.Errorf("seek published file %q for content verification: %w", resolved, seekErr)
		} else if publishedData, readErr := io.ReadAll(io.LimitReader(publishedFile, int64(len(identityData))+1)); readErr != nil {
			publishedContentErr = fmt.Errorf("read published file %q for content verification: %w", resolved, readErr)
		} else if !bytes.Equal(publishedData, identityData) {
			publishedContentErr = fmt.Errorf("%w: published file %q contents changed during publication", ErrFileIdentityChanged, resolved)
		}
	}
	if strictIdentity && r.afterPublicationContentVerificationForTest != nil {
		r.afterPublicationContentVerificationForTest(parent, base)
	}
	latestInfo, err := parent.Lstat(base)
	if err != nil {
		return postPublicationIdentityFailure(fmt.Errorf("recheck published file %q: %w", resolved, err))
	}
	if latestInfo.Mode()&os.ModeSymlink != 0 || !latestInfo.Mode().IsRegular() {
		return postPublicationIdentityFailure(fmt.Errorf("recheck published file %q is not regular", resolved))
	}
	var latestMetadata fileIdentityMetadata
	if strictIdentity {
		latestMetadata, err = captureFileIdentityMetadata(publishedFile)
		if err != nil {
			return postPublicationIdentityFailure(fmt.Errorf("capture published file %q identity metadata after reopen: %w", resolved, err))
		}
	}
	latestMatches := os.SameFile(publishedInfo, latestInfo)
	if strictIdentity {
		latestMatches = sameFileIdentitySnapshot(publishedInfo, latestInfo)
	}
	if !latestMatches {
		if strictIdentity {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file %q identity changed after reopen", ErrFileIdentityChanged, resolved))
		}
		return postPublicationIdentityFailure(fmt.Errorf("published file %q identity changed after reopen", resolved))
	}
	if strictIdentity && !sameFileIdentityMetadata(publishedMetadata, latestMetadata) {
		return postPublicationIdentityFailure(fmt.Errorf("%w: published file %q ACL or extended attributes changed after reopen", ErrFileIdentityChanged, resolved))
	}
	if strictIdentity {
		// Revalidate the complete retained snapshot after the final content
		// verification. Same-inode writes can otherwise change bytes or metadata
		// while leaving the final Lstat's SameFile check satisfied.
		finalPublishedInfo, statErr := publishedFile.Stat()
		if statErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: stat published file after content verification: %w", ErrFileIdentityChanged, statErr))
		}
		finalLinks, linksErr := hasMultipleHardLinks(publishedFile, finalPublishedInfo)
		if linksErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: inspect published file links after content verification: %w", ErrFileIdentityChanged, linksErr))
		}
		finalPublishedMetadata, metadataErr := captureFileIdentityMetadata(publishedFile)
		if metadataErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: capture published file %q identity metadata after content verification: %w", ErrFileIdentityChanged, resolved, metadataErr))
		}
		stagedLinks, linksErr := hasMultipleHardLinks(file, stagedInfo)
		if linksErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: inspect staged file links after content verification: %w", ErrFileIdentityChanged, linksErr))
		}
		if !sameFileIdentitySnapshot(publishedInfo, finalPublishedInfo) ||
			!sameFileIdentitySnapshot(finalPublishedInfo, latestInfo) || finalLinks != stagedLinks ||
			!sameFileIdentityMetadata(publishedMetadata, finalPublishedMetadata) ||
			!sameFileIdentityMetadata(finalPublishedMetadata, latestMetadata) {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file metadata changed after content verification", ErrFileIdentityChanged))
		}
		if _, seekErr := publishedFile.Seek(0, io.SeekStart); seekErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: seek published file after content verification: %w", ErrFileIdentityChanged, seekErr))
		}
		finalData, readErr := io.ReadAll(io.LimitReader(publishedFile, int64(len(identityData))+1))
		if readErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: read published file after content verification: %w", ErrFileIdentityChanged, readErr))
		}
		if publishedContentErr != nil || !bytes.Equal(finalData, identityData) {
			if publishedContentErr != nil {
				return postPublicationIdentityFailure(publishedContentErr)
			}
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file contents changed after content verification", ErrFileIdentityChanged))
		}
		finalRootedInfo, rootedErr := parent.Lstat(base)
		if rootedErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: final rooted published-file check: %w", ErrFileIdentityChanged, rootedErr))
		}
		rootedLinks, linksErr := hasMultipleHardLinks(publishedFile, finalRootedInfo)
		if linksErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: inspect final rooted published-file links: %w", ErrFileIdentityChanged, linksErr))
		}
		if finalRootedInfo.Mode()&os.ModeSymlink != 0 || !finalRootedInfo.Mode().IsRegular() ||
			!sameFileIdentitySnapshot(finalPublishedInfo, finalRootedInfo) || rootedLinks != finalLinks {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file changed after final content verification", ErrFileIdentityChanged))
		}
		finalRootedMetadata, metadataErr := captureFileIdentityMetadata(publishedFile)
		if metadataErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: capture final published file %q identity metadata: %w", ErrFileIdentityChanged, resolved, metadataErr))
		}
		if !sameFileIdentityMetadata(finalPublishedMetadata, finalRootedMetadata) {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file %q ACL or extended attributes changed after final content verification", ErrFileIdentityChanged, resolved))
		}
		strictPublishedLinks = finalLinks
		publishedInfo = finalPublishedInfo
	}
	if publishedContentErr != nil {
		return postPublicationIdentityFailure(publishedContentErr)
	}
	if stagingRetained {
		if err := publishedFile.Close(); err != nil {
			closePublishedFile = false
			return postPublicationIdentityFailure(fmt.Errorf("close published file after identity verification: %w", err))
		}
		closePublishedFile = false
	}
	directory, err := parent.Open(".")
	if err != nil {
		return postPublicationIdentityFailure(fmt.Errorf("open parent directory for durability sync: %w", err))
	}
	if err := directory.Sync(); err != nil && !unsupportedDirectorySyncError(err) {
		_ = directory.Close()
		return postPublicationIdentityFailure(fmt.Errorf("sync parent directory after publish: %w", err))
	}
	_ = directory.Close()
	if strictIdentity {
		if r.beforePublicationFinalRootedCheckForTest != nil {
			r.beforePublicationFinalRootedCheckForTest(parent, base)
		}
		finalRootedInfo, finalErr := parent.Lstat(base)
		if finalErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: final rooted published-file check: %w", ErrFileIdentityChanged, finalErr))
		}
		rootedLinks, linksErr := hasMultipleHardLinks(file, finalRootedInfo)
		if linksErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: inspect final rooted published-file links: %w", ErrFileIdentityChanged, linksErr))
		}
		finalRootedMetadata, metadataErr := captureFileIdentityMetadata(file)
		if metadataErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: capture final published file identity metadata: %w", ErrFileIdentityChanged, metadataErr))
		}
		if finalRootedInfo.Mode()&os.ModeSymlink != 0 || !finalRootedInfo.Mode().IsRegular() ||
			!sameFileIdentitySnapshot(publishedInfo, finalRootedInfo) || rootedLinks != strictPublishedLinks ||
			!sameFileIdentityMetadata(stagedMetadata, finalRootedMetadata) {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file changed before create completed", ErrFileIdentityChanged))
		}
	}
	if err := closeStaging(); err != nil {
		return postPublicationIdentityFailure(fmt.Errorf("close staged file after publication: %w", err))
	}
	return written, publishedInfo, nil
}
