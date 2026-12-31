package rootfs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// OpenFile opens an existing regular file through a rooted traversal. Paths
// below the current working directory or OS temporary directory use that
// trusted anchor; other paths use their filesystem root. Unlike a
// final-component O_NOFOLLOW open, this rejects symlinks in parent components
// below the selected root.
func OpenFile(path string) (*os.File, error) {
	return openAnchoredFile(trustedAnchorFor(path))
}

// OpenFileIn is OpenFile with workingDir in place of the current working
// directory as the trusted anchor. A relative path still resolves against the
// current working directory, so callers resolve it against workingDir first.
func OpenFileIn(workingDir, path string) (*os.File, error) {
	return openAnchoredFile(trustedAnchorIn(workingDir, path))
}

func openAnchoredFile(root Root, relative string, err error) (*os.File, error) {
	if err != nil {
		return nil, err
	}
	file, openErr := root.OpenFile(relative)
	closeErr := root.Close()
	if openErr != nil || closeErr != nil {
		if file != nil {
			closeErr = errors.Join(closeErr, file.Close())
		}
		if openErr == nil {
			return nil, closeErr
		}
		if closeErr == nil {
			return nil, openErr
		}
		return nil, errors.Join(openErr, closeErr)
	}
	return file, nil
}

// CheckCreateNewFile checks a destination through the same rooted traversal as
// CreateNewFileAtomic without creating it. Missing parents are accepted.
func CheckCreateNewFile(path string) error {
	root, relative, err := trustedAnchorFor(path)
	if err != nil {
		return err
	}
	return errors.Join(root.CheckCreateNewFile(relative), root.Close())
}

// CreateNewFileAtomic publishes a new regular file through the same rooted
// traversal as OpenFile. It fails if the destination exists.
func CreateNewFileAtomic(path string, data []byte, perm os.FileMode) error {
	root, relative, err := trustedAnchorFor(path)
	if err != nil {
		return err
	}
	return errors.Join(root.CreateNewFileAtomic(relative, data, perm), root.Close())
}

// CreateNewFileFromIn publishes reader's complete contents as a new regular
// file through the same rooted traversal as OpenFileIn. It fails if the
// destination exists.
func CreateNewFileFromIn(workingDir, path string, reader io.Reader, perm os.FileMode, beforePublish func() error) (int64, error) {
	root, relative, err := trustedAnchorIn(workingDir, path)
	if err != nil {
		return 0, err
	}
	root.beforePublish = beforePublish
	written, err := root.CreateNewFrom(relative, reader, perm)
	return written, errors.Join(err, root.Close())
}

// CheckContainedPath verifies an operator-supplied path through the same
// rooted traversal used by OpenFile without opening the target. It rejects a
// symlink in any component below the selected trusted anchor.
func CheckContainedPath(path string) error {
	root, relative, err := trustedAnchorFor(path)
	if err != nil {
		return err
	}
	return errors.Join(root.CheckContained(relative), root.Close())
}

// ChmodFileIfSame changes the mode of an existing regular file only when it
// still has the identity captured in expected. This closes the gap for callers
// that inspect a file before deciding whether its mode needs repair.
func ChmodFileIfSame(path string, expected os.FileInfo, mode os.FileMode) error {
	root, relative, err := trustedAnchorFor(path)
	if err != nil {
		return err
	}
	return errors.Join(root.ChmodFileIfSame(relative, expected, mode), root.Close())
}

// trustedAnchorFor selects the trusted root for an operator-supplied path and
// returns the path relative to it. Paths below the current working directory
// or OS temporary directory use that anchor; other paths use their filesystem
// root.
func trustedAnchorFor(path string) (Root, string, error) {
	return trustedAnchorIn(workingDirectory(), path)
}

func trustedAnchorIn(workingDir, path string) (Root, string, error) {
	if path == "" {
		return Root{}, "", fmt.Errorf("%w: path is empty", ErrEscapesRoot)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return Root{}, "", fmt.Errorf("resolve path %q: %w", path, err)
	}
	volumeRoot := filepath.VolumeName(absolute) + string(filepath.Separator)
	rootPath := volumeRoot
	candidates := []string{workingDir, os.TempDir()}
	candidates = append(candidates, trustedPathAliases()...)
	for _, candidate := range candidates {
		candidate, err = filepath.Abs(candidate)
		if err != nil {
			continue
		}
		candidate = filepath.Clean(candidate)
		if _, err := relativeWithinRoot(candidate, absolute); err == nil && len(candidate) > len(rootPath) {
			rootPath = candidate
		}
	}
	root, err := New(rootPath)
	if err != nil {
		return Root{}, "", err
	}
	relative, err := filepath.Rel(root.Path(), absolute)
	if err != nil {
		return Root{}, "", fmt.Errorf("%w: resolve %q below %q: %w", ErrEscapesRoot, path, root.Path(), err)
	}
	return root, relative, nil
}

func workingDirectory() string {
	path, err := os.Getwd()
	if err != nil {
		return ""
	}
	return path
}
