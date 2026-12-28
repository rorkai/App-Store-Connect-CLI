package shared

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OutputPathsAlias reports whether two output paths name the same file, even
// when neither file exists yet. Case folding, Unicode normalization, and
// symlinked parents depend on the filesystem, so a temporary directory next to
// the outputs answers instead of a comparison of the spellings.
func OutputPathsAlias(first, second string) (bool, error) {
	firstParent, firstName := existingOutputParent(first)
	secondParent, secondName := existingOutputParent(second)
	for path, name := range map[string]string{first: firstName, second: secondName} {
		if name == "." || !filepath.IsLocal(name) {
			return false, fmt.Errorf("output path %q must be a file", path)
		}
	}
	firstInfo, err := os.Stat(firstParent)
	if err != nil {
		return false, err
	}
	secondInfo, err := os.Stat(secondParent)
	if err != nil {
		return false, err
	}
	if !os.SameFile(firstInfo, secondInfo) {
		return false, nil
	}
	if firstName == secondName {
		return true, nil
	}
	probe, err := os.MkdirTemp(firstParent, ".asc-output-paths-*")
	if err != nil {
		// The outputs cannot be written there either, and the caller asked
		// for first, not for the temporary directory.
		if pathErr, ok := errors.AsType[*os.PathError](err); ok {
			err = &os.PathError{Op: "open", Path: first, Err: pathErr.Err}
		}
		return false, err
	}
	defer func() { _ = os.RemoveAll(probe) }()
	root, err := os.OpenRoot(probe)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(filepath.Dir(firstName), 0o700); err != nil {
		return false, err
	}
	probeFile, err := root.OpenFile(firstName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	if err := probeFile.Close(); err != nil {
		return false, err
	}
	_, err = root.Lstat(secondName)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// existingOutputParent splits path into its nearest existing directory and the
// rest of the path below that directory. The directory keeps its spelling,
// because ".." after a symlink is resolved by the filesystem. A ".." that leads
// out of a missing directory is taken back into the directory, so the rest of
// the path stays below it unless the path itself ends in "..".
func existingOutputParent(path string) (string, string) {
	given, name := path, ""
	for {
		parent, base := filepath.Split(path)
		name = filepath.Join(base, name)
		leaves := strings.HasPrefix(name, ".."+string(filepath.Separator)) && filepath.Base(name) != ".."
		if parent == "" {
			if leaves && name != given {
				return existingOutputParent(name)
			}
			return ".", name
		}
		trimmed := strings.TrimRightFunc(parent, func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) })
		_, err := os.Stat(parent)
		if err == nil && leaves && parent+name != given {
			return existingOutputParent(parent + name)
		}
		if err == nil || trimmed == filepath.VolumeName(parent) {
			return parent, name
		}
		path = trimmed
	}
}
