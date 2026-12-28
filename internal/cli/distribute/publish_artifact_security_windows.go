//go:build windows

package distribute

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

func validateProtectedPublishArtifactPlatform(file *os.File, _ os.FileInfo) error {
	handle := windows.Handle(file.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return fmt.Errorf("inspect artifact link count: %w", err)
	}
	if info.NumberOfLinks != 1 {
		return fmt.Errorf("must not have multiple hard links")
	}
	if err := secureopen.VerifyPrivateFile(file); err != nil {
		return fmt.Errorf("must be accessible only to the current user: %w", err)
	}
	return nil
}

func syncPublishArtifactDirectory(_ *os.Root) error {
	// Windows directory handles cannot be portably flushed through os.Root.
	// The staged file itself is flushed before the atomic no-replace rename.
	return nil
}
