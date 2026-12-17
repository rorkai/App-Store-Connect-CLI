package rootfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

type rootCreation struct {
	mu           sync.Mutex
	lexicalBase  string
	physicalBase string
	suffix       []string
	baseIdentity *rootIdentity
}

func resolveRootSelection(absolute string) (string, string, []string, error) {
	candidate := absolute
	reversedSuffix := make([]string, 0)
	for {
		_, err := os.Lstat(candidate)
		if err == nil {
			physical, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				return "", "", nil, fmt.Errorf("resolve existing ancestor %q: %w", candidate, err)
			}
			resolvedInfo, err := os.Stat(physical)
			if err != nil {
				return "", "", nil, fmt.Errorf("stat existing ancestor %q: %w", candidate, err)
			}
			if !resolvedInfo.IsDir() {
				return "", "", nil, &os.PathError{Op: "inspect trusted root ancestor", Path: candidate, Err: syscall.ENOTDIR}
			}
			suffix := make([]string, len(reversedSuffix))
			for index := range reversedSuffix {
				suffix[len(reversedSuffix)-1-index] = reversedSuffix[index]
			}
			return candidate, physical, suffix, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", nil, fmt.Errorf("inspect trusted root ancestor %q: %w", candidate, err)
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return "", "", nil, fmt.Errorf("no existing ancestor for trusted root %q", absolute)
		}
		component := filepath.Base(candidate)
		if err := validateMissingRootComponent(component); err != nil {
			return "", "", nil, err
		}
		reversedSuffix = append(reversedSuffix, component)
		candidate = parent
	}
}

// suffixMissing reports whether a component of the pending suffix is absent,
// walking from the selected base without following symlinks. A symlink,
// non-directory, or identity change on the way reports false.
func (creation *rootCreation) suffixMissing() bool {
	creation.mu.Lock()
	defer creation.mu.Unlock()
	current, err := openAbsoluteRootNoFollow(creation.physicalBase)
	if err != nil {
		return false
	}
	defer func() { _ = current.Close() }()
	baseInfo, err := current.Stat(".")
	if err != nil || !creation.baseIdentity.matches(baseInfo) {
		return false
	}
	for _, component := range creation.suffix {
		before, err := current.Lstat(component)
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		if err != nil || !before.IsDir() {
			return false
		}
		next, err := current.OpenRoot(component)
		if err != nil {
			return false
		}
		_ = current.Close()
		current = next
		after, err := current.Stat(".")
		if err != nil || !os.SameFile(before, after) {
			return false
		}
	}
	return false
}

func validateMissingRootComponent(component string) error {
	if component == "" || component == "." || component == ".." ||
		filepath.Clean(component) != component || filepath.IsAbs(component) ||
		filepath.VolumeName(component) != "" || strings.ContainsRune(component, 0) {
		return fmt.Errorf("%w: unsafe missing trusted-root component %q", ErrEscapesRoot, component)
	}
	return nil
}

func openAbsoluteRootNoFollow(absolute string) (*os.Root, error) {
	workingDir := workingDirectory()
	if workingDir != "" {
		physicalWorkingDir, err := filepath.EvalSymlinks(workingDir)
		if err == nil {
			workingDir = filepath.Clean(physicalWorkingDir)
		} else {
			workingDir = ""
		}
	}
	return openAbsoluteRootNoFollowFrom(
		absolute,
		workingDir,
		func() (*os.Root, error) { return os.OpenRoot(".") },
		os.OpenRoot,
	)
}

func openAbsoluteRootNoFollowFrom(
	absolute string,
	workingDir string,
	openWorkingDir func() (*os.Root, error),
	openVolumeRoot func(string) (*os.Root, error),
) (*os.Root, error) {
	absolute = filepath.Clean(absolute)
	volume := filepath.VolumeName(absolute)
	anchor := volume + string(filepath.Separator)
	relative := strings.TrimPrefix(absolute, anchor)

	var current *os.Root
	if workingDir != "" {
		workingDir = filepath.Clean(workingDir)
		if workingRelative, err := relativeWithinRoot(workingDir, absolute); err == nil {
			current, err = openWorkingDir()
			if err != nil {
				return nil, err
			}
			openedInfo, openedErr := current.Stat(".")
			selectedInfo, selectedErr := os.Stat(workingDir)
			if openedErr != nil || selectedErr != nil || !os.SameFile(openedInfo, selectedInfo) {
				_ = current.Close()
				if openedErr != nil {
					return nil, openedErr
				}
				if selectedErr != nil {
					return nil, selectedErr
				}
				return nil, symlinkError(workingDir)
			}
			anchor = workingDir
			relative = workingRelative
		}
	}
	if current == nil {
		var err error
		current, err = openVolumeRoot(anchor)
		if err != nil {
			return nil, err
		}
	}
	if relative == "" || relative == "." {
		return current, nil
	}
	for _, component := range strings.Split(relative, string(filepath.Separator)) {
		if component == "" || component == "." {
			continue
		}
		before, err := current.Lstat(component)
		if err != nil {
			_ = current.Close()
			return nil, err
		}
		if before.Mode()&os.ModeSymlink != 0 {
			_ = current.Close()
			return nil, symlinkError(absolute)
		}
		if !before.IsDir() {
			_ = current.Close()
			return nil, fmt.Errorf("%q is not a directory", absolute)
		}
		next, err := current.OpenRoot(component)
		if err != nil {
			_ = current.Close()
			return nil, err
		}
		after, err := next.Stat(".")
		if err != nil || !os.SameFile(before, after) {
			_ = next.Close()
			_ = current.Close()
			if err != nil {
				return nil, err
			}
			return nil, symlinkError(absolute)
		}
		_ = current.Close()
		current = next
	}
	return current, nil
}

func (r Root) ensureRootDir(perm os.FileMode) error {
	info, err := os.Stat(r.path)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("trusted root %q is not a directory", r.path)
		}
		if r.selectedIdentity.isPinned() {
			return nil
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if r.selectedIdentity.isPinned() {
		return symlinkError(r.path)
	}
	if r.pendingCreation == nil {
		return symlinkError(r.path)
	}
	r.pendingCreation.mu.Lock()
	defer r.pendingCreation.mu.Unlock()
	if r.selectedIdentity.isPinned() {
		return nil
	}
	if r.beforeCreateRootForTest != nil {
		r.beforeCreateRootForTest()
	}
	baseAtPath, err := os.Stat(r.pendingCreation.lexicalBase)
	if err != nil {
		return err
	}
	if !r.pendingCreation.baseIdentity.matches(baseAtPath) {
		return symlinkError(r.pendingCreation.lexicalBase)
	}
	base, err := openAbsoluteRootNoFollow(r.pendingCreation.physicalBase)
	if err != nil {
		return err
	}
	baseInfo, err := base.Stat(".")
	if err != nil || !r.pendingCreation.baseIdentity.matches(baseInfo) {
		_ = base.Close()
		if err != nil {
			return err
		}
		return symlinkError(r.pendingCreation.physicalBase)
	}
	created, err := createMissingRoot(base, r.pendingCreation.suffix, perm, r.pendingCreation.physicalBase)
	if err != nil {
		return err
	}
	selectedAtPath, err := os.Stat(r.path)
	if err != nil {
		created.rollback()
		return err
	}
	openedInfo, err := created.final.Stat(".")
	if err != nil || !os.SameFile(openedInfo, selectedAtPath) {
		created.rollback()
		if err != nil {
			return err
		}
		return symlinkError(r.path)
	}
	if err := r.pendingCreation.baseIdentity.close(); err != nil {
		created.rollback()
		return err
	}
	opened := created.release()
	if !r.selectedIdentity.pin(opened) {
		return symlinkError(r.path)
	}
	return nil
}

type missingRootCreation struct {
	roots      []*os.Root
	suffix     []string
	created    []bool
	final      *os.Root
	terminated bool
}

func (creation *missingRootCreation) rollback() {
	if creation == nil || creation.terminated {
		return
	}
	creation.terminated = true
	for index := len(creation.suffix) - 1; index >= 0; index-- {
		if creation.created[index] {
			_ = creation.roots[index].Remove(creation.suffix[index])
		}
	}
	for _, root := range creation.roots {
		_ = root.Close()
	}
}

func (creation *missingRootCreation) release() *os.Root {
	if creation == nil || creation.terminated {
		return nil
	}
	creation.terminated = true
	for index := 0; index < len(creation.roots)-1; index++ {
		_ = creation.roots[index].Close()
	}
	return creation.final
}

func createMissingRoot(base *os.Root, suffix []string, perm os.FileMode, basePath string) (_ *missingRootCreation, resultErr error) {
	creation := &missingRootCreation{
		roots:   []*os.Root{base},
		suffix:  append([]string(nil), suffix...),
		created: make([]bool, len(suffix)),
	}
	defer func() {
		if resultErr != nil {
			creation.rollback()
		}
	}()
	current := base
	for index, component := range suffix {
		componentPath := filepath.Join(append([]string{basePath}, suffix[:index+1]...)...)
		if err := validateMissingRootComponent(component); err != nil {
			return nil, err
		}
		if _, err := current.Lstat(component); err == nil {
			return nil, symlinkError(componentPath)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := current.Mkdir(component, perm); err != nil {
			return nil, err
		}
		creation.created[index] = true
		before, err := current.Lstat(component)
		if err != nil {
			return nil, err
		}
		if before.Mode()&os.ModeSymlink != 0 || !before.IsDir() {
			return nil, symlinkError(componentPath)
		}
		next, err := current.OpenRoot(component)
		if err != nil {
			return nil, err
		}
		after, err := next.Stat(".")
		if err != nil || !os.SameFile(before, after) {
			_ = next.Close()
			if err != nil {
				return nil, err
			}
			return nil, symlinkError(componentPath)
		}
		creation.roots = append(creation.roots, next)
		current = next
	}
	creation.final = current
	return creation, nil
}
