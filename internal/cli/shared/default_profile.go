package shared

import (
	"fmt"
	"io"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

// TrackDefaultProfile reads the default profile of each config file a login may
// update. Call it before storing the credentials and call the function it
// returns after, to print how the login changed the default. storePath resolves
// the updated file, and local selects ./.asc/config.json instead.
func TrackDefaultProfile(local bool, storePath func() (string, error), defaultName func(*config.Config) string) func(w io.Writer, name string) {
	candidates := []func() (string, error){config.Path, config.DefaultWritePath}
	if local {
		storePath = config.LocalPath
		candidates = []func() (string, error){config.LocalPath}
	}
	saved := map[string]string{}
	for _, candidate := range candidates {
		path, err := candidate()
		if err != nil {
			continue
		}
		if cfg, err := config.LoadAt(path); err == nil {
			saved[path] = strings.TrimSpace(defaultName(cfg))
		}
	}
	return func(w io.Writer, name string) {
		// Storing a key can remove the last profile of a repo config, and the
		// default is then saved in another file than before.
		path, err := storePath()
		if err != nil {
			path = ""
		}
		PrintDefaultProfileChange(w, saved[path], name)
	}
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
