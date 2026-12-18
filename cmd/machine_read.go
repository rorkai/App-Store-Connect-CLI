package cmd

import (
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// MachineReadInvocation reports whether a program reads this invocation's
// output in a way an extra stderr line would break: shell completion scripts
// and the --error-format json stderr envelope.
func MachineReadInvocation(args []string) bool {
	d := shared.DefaultDeps()
	if requestedErrorFormat(d, args) == "json" {
		return true
	}
	root := newRootCommand("", d, registry.NewCatalogWithDeps("", d).MetadataCommands())
	return topLevelCommand(root, normalizeSpacedBooleanFlags(root, args)) == "completion"
}
