package cmd

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/extensions"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/extension"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// runExtension runs the extension args name, either as the first command word
// when no built-in command has that name, or through `extensions exec`. The
// extension receives every later argument unchanged. handled is false when
// args belong to a built-in command or name no extension.
func runExtension(root *ffcli.Command, d *shared.Deps, args []string) (code int, handled bool, err error) {
	index := 0
	for index < len(args) && strings.HasPrefix(args[index], "-") {
		next, consumed := consumeFlagToken(root.FlagSet, args[index], args, index)
		if args[index] == "--" || !consumed {
			return 0, false, nil
		}
		index = next
	}
	if index >= len(args) {
		return 0, false, nil
	}
	name, rest := args[index], args[index+1:]
	explicit := findDirectSubcommand(root, name) != nil
	if explicit {
		if name != "extensions" || len(rest) < 2 || rest[0] != "exec" {
			return 0, false, nil
		}
		name, rest = rest[1], rest[2:]
	}
	ext, ok := extension.Find(name)
	if !ok {
		return 0, false, nil
	}

	rootFlags := flag.NewFlagSet("asc", flag.ContinueOnError)
	rootFlags.SetOutput(io.Discard)
	root.FlagSet.VisitAll(func(f *flag.Flag) { rootFlags.Var(f.Value, f.Name, f.Usage) })
	if rootFlags.Parse(args[:index]) != nil || versionRequested {
		return 0, false, nil
	}
	var env []string
	var unsupported string
	rootFlags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case shared.RootProfileFlagName:
		case readonly.FlagName:
			if readonly.Enabled() {
				env = append(env, readonly.EnvVar+"=1")
			}
		case noTelemetryFlagName:
			if f.Value.String() == "true" {
				env = append(env, "DO_NOT_TRACK=1")
			}
		default:
			if unsupported == "" {
				unsupported = f.Name
			}
		}
	})
	if unsupported != "" {
		return ExitUsage, true, fmt.Errorf("--%s is not supported with extension %q", unsupported, name)
	}
	if !explicit {
		if _, err := extensions.ReadMetadata(context.Background(), ext); err != nil {
			return ExitError, true, fmt.Errorf("extension %q cannot run: %w; asc extensions exec %s runs it anyway", name, err, name)
		}
	}
	code, err = extensions.Run(d, ext, rest, env)
	if err != nil {
		return ExitError, true, fmt.Errorf("run extension %q: %w", name, err)
	}
	return code, true, nil
}
