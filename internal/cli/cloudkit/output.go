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

func normalizeDatabase(raw string) (string, error) {
	db := strings.ToLower(strings.TrimSpace(raw))
	switch db {
	case "public", "private", "shared":
		return db, nil
	default:
		return "", fmt.Errorf("--database must be public, private, or shared")
	}
}

func checkRootedRegularFile(path string) error {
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
	return nil
}

func readRootedFile(path string) ([]byte, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		if errors.Is(err, rootfs.ErrSymlink) {
			return nil, fmt.Errorf("file %q must not be a symlink: %w", path, rootfs.ErrSymlink)
		}
		return nil, err
	}
	data, readErr := io.ReadAll(file)
	closeErr := file.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return data, nil
}

func writeRootedFile(path string, data []byte, perm os.FileMode) (string, error) {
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
	if err := root.WriteFile(filepath.Base(absPath), data, perm); err != nil {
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
