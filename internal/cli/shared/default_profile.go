package shared

import (
	"fmt"
	"io"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

// DefaultProfile returns the default profile saved in the config file that a
// login is about to update. storePath resolves that file, and local selects
// ./.asc/config.json instead.
func DefaultProfile(local bool, storePath func() (string, error), defaultName func(*config.Config) string) string {
	if local {
		storePath = config.LocalPath
	}
	path, err := storePath()
	if err != nil {
		return ""
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(defaultName(cfg))
}

// PrintDefaultProfileChange names the profile that a login made the default and
// the one it replaced. It prints nothing when the default stayed the same.
func PrintDefaultProfileChange(w io.Writer, previous, name string) {
	name = strings.TrimSpace(name)
	switch previous {
	case name:
	case "":
		fmt.Fprintf(w, "Default profile set to '%s'\n", SanitizeTerminal(name))
	default:
		fmt.Fprintf(w, "Default profile set to '%s' (was '%s')\n", SanitizeTerminal(name), SanitizeTerminal(previous))
	}
}
