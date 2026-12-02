package rootfs

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

// OpenFile opens an existing regular file beneath the root without following
// symlinks in the final component or in any component below the root.
func (r Root) OpenFile(name string) (*os.File, error) {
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
	info, err := parent.Lstat(base)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, symlinkError(resolved)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", resolved)
	}
	if r.afterValidationForTest != nil {
		r.afterValidationForTest()
	}
	file, err := secureopen.OpenExistingNoFollowInRoot(parent, base)
	if err != nil {
		return nil, err
	}
	openedInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !openedInfo.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("%q is not a regular file", resolved)
	}
	return file, nil
}

// ChmodFile changes the mode of an existing regular file beneath the root. The
// mode is applied through a retained descriptor, so replacing the checked
// pathname cannot redirect the mutation. Symlinked components and non-regular
// files are rejected. Some platforms cannot securely open a file that denies
// its owner read access; those platforms fail closed instead of falling back to
// a pathname-based chmod.
func (r Root) ChmodFile(name string, mode os.FileMode) error {
	return r.chmodFile(name, nil, mode)
}

// ChmodFileIfSame changes the mode of an existing regular file beneath the
// root only when it still has the identity captured in expected.
func (r Root) ChmodFileIfSame(name string, expected os.FileInfo, mode os.FileMode) error {
	if expected == nil {
		return errors.New("expected file identity is required")
	}
	return r.chmodFile(name, expected, mode)
}

func (r Root) chmodFile(name string, expected os.FileInfo, mode os.FileMode) error {
	resolved, err := r.Resolve(name)
	if err != nil {
		return err
	}
	parent, base, err := r.openParentRooted(resolved)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := r.checkParentComponents(resolved); err != nil {
		return err
	}
	info, err := parent.Lstat(base)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return symlinkError(resolved)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", resolved)
	}
	if expected != nil && !os.SameFile(expected, info) {
		return fmt.Errorf("%w: %q", ErrFileIdentityChanged, resolved)
	}
	if r.afterValidationForTest != nil {
		r.afterValidationForTest()
	}

	file, err := openChmodFile(parent, base)
	if err != nil {
		return err
	}
	defer file.Close()

	openedInfo, err := file.Stat()
	if err != nil {
		return err
	}
	if openedInfo.Mode()&os.ModeSymlink != 0 {
		return symlinkError(resolved)
	}
	if !openedInfo.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", resolved)
	}
	if !os.SameFile(info, openedInfo) {
		return fmt.Errorf("%w: %q", ErrFileIdentityChanged, resolved)
	}
	if r.afterChmodOpenForTest != nil {
		r.afterChmodOpenForTest()
	}
	return chmodFileDescriptor(file, mode)
}

// OpenDir opens an existing directory beneath the root without following
// symlinks in the final component or in any component below the root.
func (r Root) OpenDir(name string) (*os.File, error) {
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
	info, err := parent.Lstat(base)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, symlinkError(resolved)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", resolved)
	}
	file, err := secureopen.OpenExistingNoFollowInRoot(parent, base)
	if err != nil {
		return nil, err
	}
	openedInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !openedInfo.IsDir() {
		_ = file.Close()
		return nil, fmt.Errorf("%q is not a directory", resolved)
	}
	return file, nil
}

// ReadFile reads a regular file beneath the root without following symlinks.
func (r Root) ReadFile(name string) ([]byte, error) {
	file, err := r.OpenFile(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

// ReadFileLimited reads at most limit bytes from a regular file beneath the
// root. It rejects, rather than truncates, files that exceed the limit.
func (r Root) ReadFileLimited(name string, limit int64) ([]byte, error) {
	if limit < 0 {
		return nil, fmt.Errorf("read limit must not be negative")
	}
	file, err := r.OpenFile(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if limit == math.MaxInt64 {
		return io.ReadAll(file)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%q exceeds the %d-byte size limit", name, limit)
	}
	return data, nil
}

// ReadFileOptional reads a regular file beneath the root and reports whether it
// exists. A missing file is not an error; a symlinked path still is.
func (r Root) ReadFileOptional(name string) ([]byte, bool, error) {
	data, err := r.ReadFile(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

// MkdirAll creates name and any missing parents beneath the root, rejecting any
// existing component that is a symlink or not a directory.
func (r Root) MkdirAll(name string, perm os.FileMode) error {
	resolved, err := r.Resolve(name)
	if err != nil {
		return err
	}
	if err := r.ensureRootDir(perm); err != nil {
		return err
	}
	rooted, relative, err := r.openRooted(resolved, true)
	if err != nil {
		return err
	}
	defer rooted.Close()
	if err := r.validateDirectoryComponents(resolved); err != nil {
		return err
	}
	if err := rooted.MkdirAll(relative, perm); err != nil {
		return err
	}
	return r.validateDirectoryComponents(resolved)
}
