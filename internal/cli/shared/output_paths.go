package shared

import (
	"errors"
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
		return false, err
	}
	defer func() { _ = os.RemoveAll(probe) }()
	probePath := filepath.Join(probe, firstName)
	if err := os.MkdirAll(filepath.Dir(probePath), 0o700); err != nil {
		return false, err
	}
	if err := os.WriteFile(probePath, nil, 0o600); err != nil {
		return false, err
	}
	_, err = os.Lstat(filepath.Join(probe, secondName))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// existingOutputParent splits path into its nearest existing directory and the
// rest of the path below that directory. The directory keeps its spelling,
// because ".." after a symlink is resolved by the filesystem.
func existingOutputParent(path string) (string, string) {
	name := ""
	for {
		parent, base := filepath.Split(path)
		name = filepath.Join(base, name)
		if parent == "" {
			return ".", name
		}
		trimmed := strings.TrimRightFunc(parent, func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) })
		if _, err := os.Stat(parent); err == nil || trimmed == filepath.VolumeName(parent) {
			return parent, name
		}
		path = trimmed
	}
}
