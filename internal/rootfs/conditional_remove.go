package rootfs

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
)

// RemoveFileIfSame is the compatibility adapter for callers that still have a
// metadata snapshot. New transaction code must use RemoveFileIfSameIdentity;
// this historical path keeps its snapshot and fallback semantics unchanged.
func (r Root) RemoveFileIfSame(name string, expected os.FileInfo, expectedData []byte) error {
	identity, err := r.compatibilityIdentity(name, expected, expectedData)
	if err != nil {
		return err
	}
	return r.removeFileIfSameLegacy(name, identity.info, identity.data)
}

func (r Root) removeFileIfSameLegacy(name string, expected os.FileInfo, expectedData []byte) (resultErr error) {
	parent, base, err := r.openConditionalFileParent(name)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := parent.Close()
		if resultErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()

	quarantineName, quarantine, _, err := r.quarantineExpectedFile(parent, base, expected, expectedData)
	if err != nil {
		return err
	}
	if _, err := r.lstatAfterConditionalQuarantine(parent, base); err == nil {
		cleanupErr := r.removeExpectedQuarantine(parent, quarantineName, expected, expectedData, quarantine)
		if cleanupErr == nil {
			cleanupErr = r.syncConditionalParentDirectory(parent)
		}
		return errors.Join(
			fmt.Errorf("destination was replaced while removing the expected file"),
			cleanupErr,
		)
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = quarantine.Close()
		return errors.Join(err, r.restoreOrRemoveQuarantine(parent, quarantineName, base, expected, expectedData))
	}
	if err := r.removeExpectedQuarantine(parent, quarantineName, expected, expectedData, quarantine); err != nil {
		return err
	}
	if err := r.syncConditionalParentDirectory(parent); err != nil {
		return err
	}
	return nil
}

// RemoveFileIfSHA256Same removes a regular file only when its recorded size and
// SHA-256 still match. Hashing uses bounded memory, retaining a descriptor through
// the existing quarantine and recovery checks. The digest identity never escapes
// this operation. As with RemoveFileIfSameIdentity, Windows is unsupported.
func (r Root) RemoveFileIfSHA256Same(name string, expectedSize int64, expectedDigest [sha256.Size]byte) (resultErr error) {
	if err := r.selectedIdentity.begin(); err != nil {
		return err
	}
	defer r.selectedIdentity.end()
	if runtime.GOOS == "windows" {
		return ErrFileIdentityMutationUnsupported
	}
	if expectedSize < 0 || expectedSize == math.MaxInt64 {
		return fmt.Errorf("invalid expected file size")
	}
	identity, err := r.captureFile(name, expectedSize, &expectedDigest)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, r.selectedIdentity.releaseFile(identity.file)) }()
	return r.removeFileIfSameIdentity(name, identity)
}

// RemoveFileIfSameIdentity removes name only when the descriptor-backed
// identity captured by the same Root still matches. The matching file is first
// moved to an unpredictable quarantine name in the same rooted directory. A
// replacement observed before quarantine is rejected, and a replacement that
// appears after quarantine is never removed through the original destination
// name. ErrFileIdentityChanged leaves the current destination untouched when
// the race is observable. ErrQuarantineCleanupUncertain means the quarantined
// entry could not be safely verified or removed; callers must keep the wrapped
// quarantine evidence for recovery.
func (r Root) RemoveFileIfSameIdentity(name string, expected *FileIdentity) (resultErr error) {
	if err := r.selectedIdentity.begin(); err != nil {
		return err
	}
	defer r.selectedIdentity.end()
	if expected != nil && expected.removalDigest != nil {
		return ErrFileIdentityMutationUnsupported
	}
	return r.removeFileIfSameIdentity(name, expected)
}

func (r Root) removeFileIfSameIdentity(name string, expected *FileIdentity) (resultErr error) {
	if runtime.GOOS == "windows" {
		return ErrFileIdentityMutationUnsupported
	}
	resolved, err := r.Resolve(name)
	if err != nil {
		return err
	}
	if err := expected.validate(r.selectedIdentity, resolved); err != nil {
		return err
	}
	parent, base, err := r.openConditionalFileParent(name)
	if err != nil {
		return err
	}
	removed := false
	defer func() {
		if closeErr := parent.Close(); closeErr != nil {
			if removed {
				resultErr = errors.Join(resultErr, ErrFileIdentityRemoved, closeErr)
			} else {
				resultErr = errors.Join(resultErr, closeErr)
			}
		}
	}()

	quarantineName, quarantine, _, err := r.quarantineExpectedIdentityFile(parent, base, expected)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrFileIdentityRemoved, ErrFileIdentityChanged, err)
		}
		return err
	}
	if err := quarantine.Close(); err != nil {
		return errors.Join(err, r.restoreExpectedQuarantine(parent, quarantineName, base, expected, err))
	}
	if _, err := r.lstatAfterConditionalQuarantine(parent, base); err == nil {
		cleanupErr := r.removeExpectedIdentityQuarantine(parent, quarantineName, expected)
		if cleanupErr == nil {
			cleanupErr = r.syncConditionalParentDirectory(parent)
		}
		return errors.Join(
			fmt.Errorf("%w: destination was replaced while removing the expected file", ErrFileIdentityChanged),
			cleanupErr,
		)
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.Join(err, r.restoreExpectedQuarantine(parent, quarantineName, base, expected, err))
	}
	if cleanupErr := r.removeExpectedIdentityQuarantine(parent, quarantineName, expected); cleanupErr != nil {
		// Cleanup deliberately leaves the quarantine in place when its final
		// identity check is uncertain. A fresh observation of the canonical
		// pathname distinguishes a removed receipt, which permits callers to
		// roll back earlier writes, from a replacement that must be preserved.
		_, destinationErr := parent.Lstat(base)
		switch {
		case destinationErr == nil:
			return errors.Join(
				fmt.Errorf("%w: destination was replaced while cleaning up the expected file", ErrFileIdentityChanged),
				cleanupErr,
			)
		case errors.Is(destinationErr, os.ErrNotExist):
			return errors.Join(ErrFileIdentityRemoved, cleanupErr)
		default:
			return errors.Join(
				cleanupErr,
				fmt.Errorf("verify destination after quarantine cleanup: %w", destinationErr),
			)
		}
	}
	removed = true
	syncErr := r.syncConditionalParentDirectory(parent)
	_, finalErr := parent.Lstat(base)
	if finalErr == nil {
		// A concurrent writer recreated the caller-visible path after the
		// expected identity was quarantined. Preserve that entry and keep earlier
		// transaction writes in place because it may be a completed receipt.
		removed = false
		return errors.Join(
			fmt.Errorf("%w: destination was replaced while removing the expected file", ErrFileIdentityChanged),
			syncErr,
		)
	}
	if !errors.Is(finalErr, os.ErrNotExist) {
		removed = false
		return errors.Join(fmt.Errorf("verify destination absence after identity removal: %w", finalErr), syncErr)
	}
	if syncErr != nil {
		return errors.Join(ErrFileIdentityRemoved, syncErr)
	}
	return nil
}
