package rootfs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

// WriteFileIfSame atomically replaces name with data only when the original
// destination still matches expected and expectedData. Existing metadata is
// copied from the expected file when preserveMetadata is true. The original
// destination is quarantined before the replacement is published, and both
// quarantine and publication use no-replace rooted operations so a concurrent
// writer's complete file is preserved.
func (r Root) WriteFileIfSame(
	name string,
	data []byte,
	perm os.FileMode,
	expected os.FileInfo,
	expectedData []byte,
	preserveMetadata bool,
) error {
	identity, err := r.compatibilityIdentity(name, expected, expectedData)
	if err != nil {
		return err
	}
	_, err = r.writeFileIfSame(name, data, perm, identity, preserveMetadata, false, nil, false, false)
	return err
}

// WriteFileIfSameWithInfo is the identity-retaining compatibility form of
// WriteFileIfSame. It preserves the existing contract by keeping the
// publication descriptor alive until Root.Close while returning its metadata
// snapshot. New transaction code should use ReplaceFileIfSame so the retained
// identity is explicit in the type system.
func (r Root) WriteFileIfSameWithInfo(
	name string,
	data []byte,
	perm os.FileMode,
	expected os.FileInfo,
	expectedData []byte,
	preserveMetadata bool,
) (os.FileInfo, error) {
	if err := r.selectedIdentity.begin(); err != nil {
		return nil, err
	}
	defer r.selectedIdentity.end()
	identity, err := r.compatibilityIdentity(name, expected, expectedData)
	if err != nil {
		return nil, err
	}
	publishedInfo, err := r.writeFileIfSame(name, data, perm, identity, preserveMetadata, true, nil, false, false)
	return publishedInfo, err
}

// ReplaceFileIfSame atomically stages data and conditionally replaces name
// using an identity captured by this Root. The returned identity is retained
// until Root.Close and remains available when publication succeeded but a
// later cleanup or durability step failed. It requires the platform's native
// no-replace rename; it never silently substitutes the hard-link fallback used
// by the legacy os.FileInfo adapter. If native publication is unavailable, the
// original is restored when possible or its quarantine is retained and the
// unsupported error is returned.
func (r Root) ReplaceFileIfSame(
	name string,
	expected *FileIdentity,
	data []byte,
	perm os.FileMode,
	preserveMetadata bool,
) (*FileIdentity, error) {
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
	resolved, err := r.Resolve(name)
	if err != nil {
		return nil, err
	}
	if err := expected.validate(r.selectedIdentity, resolved); err != nil {
		return nil, err
	}
	var installed *FileIdentity
	_, err = r.writeFileIfSame(name, data, perm, expected, preserveMetadata, true, &installed, true, true)
	return installed, err
}

// compatibilityIdentity adapts the historical metadata-and-bytes API to the
// shared write helper without retaining a descriptor or imposing the strict
// identity API's bounded snapshot contract. Strict transaction callers must
// obtain a descriptor-backed token from CaptureFile or a publication method.
func (r Root) compatibilityIdentity(name string, expected os.FileInfo, expectedData []byte) (*FileIdentity, error) {
	resolved, err := r.Resolve(name)
	if err != nil {
		return nil, err
	}
	return &FileIdentity{
		info: expected,
		data: expectedData,
		path: filepath.Clean(resolved),
	}, nil
}

func (r Root) writeFileIfSame(
	name string,
	data []byte,
	perm os.FileMode,
	expected *FileIdentity,
	preserveMetadata bool,
	retainPublishedIdentity bool,
	identityOut **FileIdentity,
	requireNativeNoReplace bool,
	strictIdentity bool,
) (_ os.FileInfo, resultErr error) {
	if expected != nil && expected.removalDigest != nil {
		return nil, ErrFileIdentityMutationUnsupported
	}
	if strictIdentity && int64(len(data)) > fileIdentityDataLimit {
		return nil, fmt.Errorf("%d bytes exceeds %d-byte identity limit: %w", len(data), fileIdentityDataLimit, ErrFileIdentityDataTooLarge)
	}
	resolved, err := r.Resolve(name)
	if err != nil {
		return nil, err
	}
	if strictIdentity {
		if err := expected.validate(r.selectedIdentity, resolved); err != nil {
			return nil, err
		}
	}
	var publishedInfo os.FileInfo
	var retainedPublishedInfo os.FileInfo
	parent, base, err := r.openConditionalFileParent(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		closeErr := parent.Close()
		if resultErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()

	var quarantine *os.File
	quarantineClosed := false
	quarantineExpected := func() (string, *os.File, os.FileInfo, error) {
		if strictIdentity {
			return r.quarantineExpectedIdentityFile(parent, base, expected)
		}
		return r.quarantineExpectedFile(parent, base, expected.info, expected.data)
	}
	// closeQuarantine releases the retained quarantine descriptor exactly once
	// so cleanup helpers that reopen the quarantine path cannot race their own
	// still-open handle.
	closeQuarantine := func() error {
		if quarantineClosed {
			return nil
		}
		quarantineClosed = true
		return quarantine.Close()
	}
	// takeLiveQuarantine transfers descriptor ownership to a cleanup helper that
	// verifies the live inode instead of reopening the path. The helper closes
	// the descriptor on every outcome.
	takeLiveQuarantine := func() *os.File {
		if quarantineClosed {
			return nil
		}
		quarantineClosed = true
		return quarantine
	}
	removeQuarantine := func(quarantineName string) error {
		if strictIdentity {
			return errors.Join(closeQuarantine(), r.removeExpectedIdentityQuarantine(parent, quarantineName, expected))
		}
		return r.removeExpectedQuarantine(parent, quarantineName, expected.info, expected.data, takeLiveQuarantine())
	}
	restoreQuarantine := func(quarantineName string) error {
		closeErr := closeQuarantine()
		if strictIdentity {
			return errors.Join(closeErr, r.restoreExpectedQuarantine(parent, quarantineName, base, expected, nil))
		}
		return errors.Join(closeErr, r.restoreOrRemoveQuarantine(parent, quarantineName, base, expected.info, expected.data))
	}

	var (
		quarantineName string
		quarantineInfo os.FileInfo
	)
	quarantineName, quarantine, quarantineInfo, err = quarantineExpected()
	if err != nil {
		if strictIdentity && errors.Is(err, os.ErrNotExist) {
			return nil, errors.Join(ErrFileIdentityChanged, err)
		}
		return nil, err
	}
	defer func() {
		if !quarantineClosed {
			resultErr = errors.Join(resultErr, quarantine.Close())
		}
	}()

	// The destination must remain absent after the expected file was moved.
	// If a replacement appeared, leave it untouched and discard only the
	// transaction's quarantined copy.
	if _, err := r.lstatAfterConditionalQuarantine(parent, base); err == nil {
		changedErr := fmt.Errorf("destination changed while preparing replacement")
		if strictIdentity {
			changedErr = fmt.Errorf("%w: destination changed while preparing replacement", ErrFileIdentityChanged)
		}
		cleanupErr := removeQuarantine(quarantineName)
		if cleanupErr == nil {
			cleanupErr = r.syncConditionalParentDirectory(parent)
		}
		return nil, errors.Join(
			changedErr,
			cleanupErr,
		)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(err, restoreQuarantine(quarantineName))
	}

	temporary, temporaryName, err := secureopen.CreateTempNoFollowInRoot(parent, ".", temporaryFilePattern, perm)
	if err != nil {
		return nil, errors.Join(err, restoreQuarantine(quarantineName))
	}
	var temporaryInfo os.FileInfo
	var temporaryMetadata fileIdentityMetadata
	temporaryDone := false
	temporaryClosed := false
	temporaryRetained := false
	defer func() {
		if strictIdentity && !temporaryDone {
			stagingInfo := temporaryInfo
			var stagingErr error
			if stagingInfo == nil && !temporaryClosed && !temporaryRetained {
				stagingInfo, stagingErr = temporary.Stat()
			}
			if stagingInfo == nil {
				resultErr = errors.Join(resultErr, stagingCleanupUncertain(temporaryName, "observe staging identity before removal", stagingErr))
			} else {
				resultErr = errors.Join(resultErr, r.removeStagingIfSame(parent, temporaryName, stagingInfo))
			}
		}
		if !temporaryClosed && !temporaryRetained {
			resultErr = errors.Join(resultErr, temporary.Close())
		}
		if !temporaryDone {
			if !strictIdentity {
				if err := parent.Remove(temporaryName); err != nil && !errors.Is(err, os.ErrNotExist) {
					resultErr = errors.Join(resultErr, fmt.Errorf("remove staging file: %w", err))
				}
			}
		}
	}()

	if preserveMetadata {
		copyMetadata := copyReplacementMetadata
		if r.copyReplacementMetadataForTest != nil {
			copyMetadata = r.copyReplacementMetadataForTest
		}
		if err := copyMetadata(temporary, quarantine, quarantineInfo); err != nil {
			return nil, errors.Join(err, restoreQuarantine(quarantineName))
		}
	} else if err := temporary.Chmod(perm); err != nil {
		return nil, errors.Join(err, restoreQuarantine(quarantineName))
	}
	// Keep the quarantined inode open past staging on Unix so the eventual
	// identity-checked removal can verify the live descriptor rather than
	// reopening the quarantine path. Windows must release the handle before it
	// can rename or unlink the entry.
	if runtime.GOOS == "windows" || r.simulateWindowsCloseForTest {
		if err := closeQuarantine(); err != nil {
			return nil, errors.Join(err, restoreQuarantine(quarantineName))
		}
	}
	written, err := io.Copy(temporary, bytes.NewReader(data))
	if err != nil {
		return nil, errors.Join(err, restoreQuarantine(quarantineName))
	}
	if written != int64(len(data)) {
		return nil, errors.Join(io.ErrShortWrite, restoreQuarantine(quarantineName))
	}
	if preserveMetadata {
		if err := restoreReplacementMode(temporary, quarantineInfo); err != nil {
			return nil, errors.Join(err, restoreQuarantine(quarantineName))
		}
	}
	if err := temporary.Sync(); err != nil {
		return nil, errors.Join(err, restoreQuarantine(quarantineName))
	}
	temporaryInfo, err = temporary.Stat()
	if err != nil {
		return nil, errors.Join(err, restoreQuarantine(quarantineName))
	}
	if !temporaryInfo.Mode().IsRegular() {
		return nil, errors.Join(fmt.Errorf("staging file is not regular"), restoreQuarantine(quarantineName))
	}
	if strictIdentity {
		temporaryMetadata, err = captureFileIdentityMetadata(temporary)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("capture staged file identity metadata: %w", err), restoreQuarantine(quarantineName))
		}
	}
	// Ordinary non-identity writes do not return a publication identity, so
	// close the staging descriptor before publication. If that close fails,
	// the quarantine can still be restored. The identity-returning path keeps
	// the descriptor through publication on Unix; Windows still requires a
	// pre-publication close for rename compatibility.
	if !retainPublishedIdentity || runtime.GOOS == "windows" || r.simulateWindowsCloseForTest {
		if r.closeStagingFileForTest != nil {
			temporaryClosed = true
			if err := r.closeStagingFileForTest(temporary); err != nil {
				return nil, errors.Join(err, restoreQuarantine(quarantineName))
			}
		} else if err := temporary.Close(); err != nil {
			temporaryClosed = true
			return nil, errors.Join(err, restoreQuarantine(quarantineName))
		} else {
			temporaryClosed = true
		}
	}
	if r.beforeConditionalPublishForTest != nil {
		r.beforeConditionalPublishForTest(parent, base)
	}
	var published bool
	var publicationCleanupErr error
	renameNoReplace := secureopen.RenameNoReplaceInRoot
	if r.renameNoReplaceForTest != nil {
		renameNoReplace = r.renameNoReplaceForTest
	}
	if requireNativeNoReplace {
		publicationCleanupErr = renameNoReplace(parent, temporaryName, base)
		published = publicationCleanupErr == nil
	} else {
		published, publicationCleanupErr = r.renameOrLinkNoReplace(parent, temporaryName, base)
	}
	if !published {
		return nil, errors.Join(publicationCleanupErr, restoreQuarantine(quarantineName))
	}
	temporaryDone = true
	quarantineLeftAfterPublication := func(err error) error {
		if publicationCleanupErr != nil {
			err = errors.Join(err, publicationCleanupErr)
		}
		return errors.Join(
			err,
			fmt.Errorf("quarantined file %q was left in place after publication uncertainty", quarantineName),
		)
	}
	retainedData := data
	if !strictIdentity {
		retainedData = nil
	}
	// On Unix the staged descriptor can remain open through publication. Keep
	// that descriptor attached to the selected root before any later rooted
	// observation, so every post-publication failure can return a token for the
	// exact inode that this operation installed. Windows closes the staging
	// handle before rename, so the no-follow destination reopen below is its
	// first available identity reference.
	retainStagingIdentity := func() error {
		if !retainPublishedIdentity || temporaryRetained || temporaryClosed || runtime.GOOS == "windows" || r.simulateWindowsCloseForTest {
			return nil
		}
		installed, retainErr := r.selectedIdentity.retainIdentityWithMetadata(temporary, temporaryInfo, retainedData, resolved, temporaryMetadata, strictIdentity)
		if retainErr != nil {
			temporaryClosed = true
			return fmt.Errorf("retain staged file identity: %w", retainErr)
		}
		temporaryRetained = true
		if identityOut != nil {
			*identityOut = installed
		}
		return nil
	}
	if err := retainStagingIdentity(); err != nil {
		if strictIdentity {
			err = errors.Join(ErrFilePublicationUncertain, err)
		}
		return nil, quarantineLeftAfterPublication(err)
	}
	postPublicationIdentityFailure := func(err error) (os.FileInfo, error) {
		if strictIdentity && errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrFileIdentityChanged) {
			err = errors.Join(ErrFileIdentityChanged, err)
		}
		if retainPublishedIdentity && !temporaryRetained {
			if retainErr := retainStagingIdentity(); retainErr != nil {
				err = errors.Join(err, retainErr)
			}
		}
		if strictIdentity && retainPublishedIdentity && !temporaryRetained {
			err = errors.Join(ErrFilePublicationUncertain, err)
		}
		if temporaryRetained {
			return temporaryInfo, quarantineLeftAfterPublication(err)
		}
		if retainedPublishedInfo != nil {
			return retainedPublishedInfo, quarantineLeftAfterPublication(err)
		}
		return nil, quarantineLeftAfterPublication(err)
	}
	if r.afterConditionalPublicationForTest != nil {
		r.afterConditionalPublicationForTest(parent, base)
	}
	// Capture the identity through a no-follow descriptor before cleaning up the
	// quarantine. The descriptor is retained for the identity form so a caller
	// can couple a later rollback to this exact installed inode.
	openPublishedFile := secureopen.OpenExistingNoFollowInRoot
	if r.openPublishedFileForTest != nil {
		openPublishedFile = r.openPublishedFileForTest
	}
	publishedFile, err := openPublishedFile(parent, base)
	if err != nil {
		return postPublicationIdentityFailure(fmt.Errorf("open published file for identity verification: %w", err))
	}
	if r.afterConditionalPublicationOpenForTest != nil {
		r.afterConditionalPublicationOpenForTest(parent, base, publishedFile)
	}
	publishedStat, err := publishedFile.Stat()
	if err != nil {
		_ = publishedFile.Close()
		return postPublicationIdentityFailure(fmt.Errorf("stat published file for identity verification: %w", err))
	}
	if !publishedStat.Mode().IsRegular() {
		_ = publishedFile.Close()
		return postPublicationIdentityFailure(fmt.Errorf("published file is not regular"))
	}
	var publishedMetadata fileIdentityMetadata
	if strictIdentity {
		publishedMetadata, err = captureFileIdentityMetadata(publishedFile)
		if err != nil {
			_ = publishedFile.Close()
			return postPublicationIdentityFailure(fmt.Errorf("capture published file identity metadata: %w", err))
		}
	}
	if (strictIdentity && !sameFileIdentitySnapshot(temporaryInfo, publishedStat)) ||
		(!strictIdentity && !os.SameFile(temporaryInfo, publishedStat)) {
		_ = publishedFile.Close()
		changedErr := fmt.Errorf("published file identity changed during publication")
		if strictIdentity {
			changedErr = fmt.Errorf("%w: published file identity changed during publication", ErrFileIdentityChanged)
		}
		return postPublicationIdentityFailure(changedErr)
	}
	if strictIdentity && !sameFileIdentityMetadata(temporaryMetadata, publishedMetadata) {
		_ = publishedFile.Close()
		return postPublicationIdentityFailure(fmt.Errorf("%w: published file ACL or extended attributes changed during publication", ErrFileIdentityChanged))
	}
	var publishedContentErr error
	var strictPublishedLinks bool
	if strictIdentity {
		if _, seekErr := publishedFile.Seek(0, io.SeekStart); seekErr != nil {
			publishedContentErr = fmt.Errorf("seek published file for content verification: %w", seekErr)
		} else if publishedData, readErr := io.ReadAll(io.LimitReader(publishedFile, int64(len(data))+1)); readErr != nil {
			publishedContentErr = fmt.Errorf("read published file for content verification: %w", readErr)
		} else if !bytes.Equal(publishedData, data) {
			publishedContentErr = fmt.Errorf("%w: published file contents changed during publication", ErrFileIdentityChanged)
		}
	}
	if strictIdentity && r.afterConditionalContentVerificationForTest != nil {
		r.afterConditionalContentVerificationForTest(parent, base)
	}
	closePublishedFile := true
	defer func() {
		if closePublishedFile {
			resultErr = errors.Join(resultErr, publishedFile.Close())
		}
	}()
	if retainPublishedIdentity && !strictIdentity {
		if !temporaryRetained {
			installed, retainErr := r.selectedIdentity.retainIdentity(publishedFile, publishedStat, retainedData, resolved)
			if retainErr != nil {
				_ = publishedFile.Close()
				closePublishedFile = false
				return nil, quarantineLeftAfterPublication(fmt.Errorf("retain published file identity: %w", retainErr))
			}
			closePublishedFile = false
			retainedPublishedInfo = publishedStat
			if identityOut != nil {
				*identityOut = installed
			}
		}
	}
	publishedInfo = publishedStat
	latestInfo, err := parent.Lstat(base)
	if err != nil {
		return postPublicationIdentityFailure(fmt.Errorf("recheck published file: %w", err))
	}
	var latestMetadata fileIdentityMetadata
	if strictIdentity {
		latestMetadata, err = captureFileIdentityMetadata(publishedFile)
		if err != nil {
			return postPublicationIdentityFailure(fmt.Errorf("capture published file identity metadata after publication: %w", err))
		}
	}
	latestMatches := os.SameFile(publishedStat, latestInfo)
	if strictIdentity {
		latestMatches = sameFileIdentitySnapshot(publishedStat, latestInfo)
	}
	if latestInfo.Mode()&os.ModeSymlink != 0 || !latestInfo.Mode().IsRegular() || !latestMatches {
		changedErr := fmt.Errorf("published file identity changed after publication")
		if strictIdentity {
			changedErr = fmt.Errorf("%w: published file identity changed after publication", ErrFileIdentityChanged)
		}
		return postPublicationIdentityFailure(changedErr)
	}
	if strictIdentity && !sameFileIdentityMetadata(publishedMetadata, latestMetadata) {
		return postPublicationIdentityFailure(fmt.Errorf("%w: published file ACL or extended attributes changed after publication", ErrFileIdentityChanged))
	}
	if strictIdentity {
		// The final entry check must validate the complete retained snapshot, not
		// only the inode. A same-inode writer can change bytes, permissions, size,
		// timestamps, or link state after the first content read. Re-stat and
		// re-read the descriptor, while returning the already-retained staging
		// identity on any failed post-publication observation.
		finalPublishedInfo, statErr := publishedFile.Stat()
		if statErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("stat published file after content verification: %w", statErr))
		}
		finalLinks, linksErr := hasMultipleHardLinks(publishedFile, finalPublishedInfo)
		if linksErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("inspect published file links after content verification: %w", linksErr))
		}
		finalPublishedMetadata, metadataErr := captureFileIdentityMetadata(publishedFile)
		if metadataErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("%w: capture published file identity metadata after content verification: %w", ErrFileIdentityChanged, metadataErr))
		}
		stagedLinks, linksErr := hasMultipleHardLinks(temporary, temporaryInfo)
		if linksErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("inspect staged file links after content verification: %w", linksErr))
		}
		if !sameFileIdentitySnapshot(publishedStat, finalPublishedInfo) ||
			!sameFileIdentitySnapshot(finalPublishedInfo, latestInfo) || finalLinks != stagedLinks ||
			!sameFileIdentityMetadata(publishedMetadata, finalPublishedMetadata) ||
			!sameFileIdentityMetadata(finalPublishedMetadata, latestMetadata) {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file metadata changed after content verification", ErrFileIdentityChanged))
		}
		if _, seekErr := publishedFile.Seek(0, io.SeekStart); seekErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("seek published file after content verification: %w", seekErr))
		}
		finalData, readErr := io.ReadAll(io.LimitReader(publishedFile, int64(len(data))+1))
		if readErr != nil {
			return postPublicationIdentityFailure(fmt.Errorf("read published file after content verification: %w", readErr))
		}
		if publishedContentErr != nil || !bytes.Equal(finalData, data) {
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
			return postPublicationIdentityFailure(fmt.Errorf("%w: capture final published file identity metadata: %w", ErrFileIdentityChanged, metadataErr))
		}
		if !sameFileIdentityMetadata(finalPublishedMetadata, finalRootedMetadata) {
			return postPublicationIdentityFailure(fmt.Errorf("%w: published file ACL or extended attributes changed after final content verification", ErrFileIdentityChanged))
		}
		strictPublishedLinks = finalLinks
		publishedInfo = finalPublishedInfo
	}
	if publishedContentErr != nil {
		return publishedInfo, quarantineLeftAfterPublication(publishedContentErr)
	}
	if temporaryRetained {
		if err := publishedFile.Close(); err != nil {
			closePublishedFile = false
			return publishedInfo, quarantineLeftAfterPublication(fmt.Errorf("close published file after identity verification: %w", err))
		}
		closePublishedFile = false
	} else if !retainPublishedIdentity {
		closePublished := func() error { return publishedFile.Close() }
		if r.closePublishedFileForTest != nil {
			closePublished = func() error { return r.closePublishedFileForTest(publishedFile) }
		}
		if err := closePublished(); err != nil {
			closePublishedFile = false
			// Publication already succeeded. Discard only this transaction's
			// quarantined inode and report the close failure alongside the
			// installed metadata so a caller can keep its receipt.
			cleanupErr := removeQuarantine(quarantineName)
			if cleanupErr == nil {
				cleanupErr = r.syncConditionalParentDirectory(parent)
			}
			return publishedInfo, errors.Join(fmt.Errorf("close published file after identity verification: %w", err), cleanupErr)
		}
		closePublishedFile = false
	}
	// The published destination is complete, so only the transaction's
	// quarantined inode is removed. A concurrent replacement at base is never
	// targeted by this cleanup.
	if err := removeQuarantine(quarantineName); err != nil {
		return publishedInfo, errors.Join(err, publicationCleanupErr)
	}
	if err := r.syncConditionalParentDirectory(parent); err != nil {
		return publishedInfo, errors.Join(err, publicationCleanupErr)
	}
	if strictIdentity {
		if r.beforeConditionalFinalRootedCheckForTest != nil {
			r.beforeConditionalFinalRootedCheckForTest(parent, base)
		}
		finalRootedInfo, finalErr := parent.Lstat(base)
		if finalErr != nil {
			return publishedInfo, errors.Join(
				fmt.Errorf("%w: final rooted published-file check: %w", ErrFileIdentityChanged, finalErr),
				publicationCleanupErr,
			)
		}
		rootedLinks, linksErr := hasMultipleHardLinks(temporary, finalRootedInfo)
		if linksErr != nil {
			return publishedInfo, errors.Join(
				fmt.Errorf("%w: inspect final rooted published-file links: %w", ErrFileIdentityChanged, linksErr),
				publicationCleanupErr,
			)
		}
		finalMetadata, metadataErr := captureFileIdentityMetadata(temporary)
		if metadataErr != nil {
			return publishedInfo, errors.Join(
				fmt.Errorf("%w: capture final published file identity metadata: %w", ErrFileIdentityChanged, metadataErr),
				publicationCleanupErr,
			)
		}
		if finalRootedInfo.Mode()&os.ModeSymlink != 0 || !finalRootedInfo.Mode().IsRegular() ||
			!sameFileIdentitySnapshot(publishedInfo, finalRootedInfo) || rootedLinks != strictPublishedLinks ||
			!sameFileIdentityMetadata(temporaryMetadata, finalMetadata) {
			return publishedInfo, errors.Join(
				fmt.Errorf("%w: published file metadata changed before conditional write completed", ErrFileIdentityChanged),
				publicationCleanupErr,
			)
		}
	}
	return publishedInfo, publicationCleanupErr
}
