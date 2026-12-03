package cloudkit

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func flagWasSet(fs *flag.FlagSet, name string) bool {
	if fs == nil {
		return false
	}
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func boolString(v bool) string {
	return strconv.FormatBool(v)
}

func normalizeEnvironment(raw string) (string, error) {
	env := strings.ToLower(strings.TrimSpace(raw))
	switch env {
	case "development", "production":
		return env, nil
	default:
		return "", fmt.Errorf("--environment must be development or production")
	}
}

func checkRootedRegularFile(path string, maxBytes int64) error {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		if errors.Is(err, rootfs.ErrSymlink) {
			return fmt.Errorf("file %q must not be a symlink: %w", path, rootfs.ErrSymlink)
		}
		return err
	}
	info, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil {
		return statErr
	}
	if closeErr != nil {
		return closeErr
	}
	if info.IsDir() {
		return fmt.Errorf("%q must point to a file", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return fmt.Errorf("file %q exceeds maximum size of %d bytes", path, maxBytes)
	}
	return nil
}

func readRootedFileLimited(path string, maxBytes int64) ([]byte, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		if errors.Is(err, rootfs.ErrSymlink) {
			return nil, fmt.Errorf("file %q must not be a symlink: %w", path, rootfs.ErrSymlink)
		}
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%q must point to a file", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("file %q exceeds maximum size of %d bytes", path, maxBytes)
	}
	reader := io.Reader(file)
	if maxBytes > 0 {
		reader = io.LimitReader(file, maxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %q exceeds maximum size of %d bytes", path, maxBytes)
	}
	return data, nil
}

func checkOutputPathAvailable(path string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	absPath = filepath.Clean(absPath)
	root, err := rootfs.NewExisting(filepath.Dir(absPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if errors.Is(err, rootfs.ErrSymlink) {
			return fmt.Errorf("output path %q must not traverse a symlink: %w", path, rootfs.ErrSymlink)
		}
		return err
	}
	defer root.Close()
	file, err := root.OpenFile(filepath.Base(absPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if errors.Is(err, rootfs.ErrSymlink) {
			return fmt.Errorf("output file %q must not be a symlink: %w", path, rootfs.ErrSymlink)
		}
		return err
	}
	_ = file.Close()
	return fmt.Errorf("output file %q already exists (use --overwrite to replace)", path)
}

func writeRootedFile(path string, data []byte, perm os.FileMode, overwrite bool) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	absPath = filepath.Clean(absPath)
	root, err := rootfs.New(filepath.Dir(absPath))
	if err != nil {
		if errors.Is(err, rootfs.ErrSymlink) {
			return "", fmt.Errorf("output path %q must not traverse a symlink: %w", path, rootfs.ErrSymlink)
		}
		return "", err
	}
	defer root.Close()
	base := filepath.Base(absPath)
	if overwrite {
		err = root.WriteFile(base, data, perm)
	} else {
		err = root.CreateNewFileAtomic(base, data, perm)
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("output file %q already exists (use --overwrite to replace)", path)
		}
	}
	if err != nil {
		if errors.Is(err, rootfs.ErrSymlink) {
			return "", fmt.Errorf("output file %q must not be a symlink: %w", path, rootfs.ErrSymlink)
		}
		return "", err
	}
	return absPath, nil
}

func rejectUnexpectedArgs(d *shared.Deps, args []string) error {
	if len(args) > 0 {
		return d.UsageErrorf("unexpected argument %q", args[0])
	}
	return nil
}
