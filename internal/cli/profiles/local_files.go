package profiles

import (
	"bytes"
	"os"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func writeProfileFile(path string, content []byte, force bool) error {
	if !force {
		return shared.WriteProfileFile(path, content)
	}
	perm := os.FileMode(0o644)
	if info, err := os.Lstat(path); err == nil {
		perm &= info.Mode().Perm()
	}
	_, err := shared.WriteFileNoSymlinkOverwrite(path, bytes.NewReader(content), perm, ".asc-profile-*", ".asc-profile-backup-*")
	return err
}
