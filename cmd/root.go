package cmd

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"sync"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/suggest"
)

var versionRequested bool

// rootGettingStartedSamples teaches the discovery loop on the first help
// screen: sign in, find the right command, diagnose credentials, locate an
// app, then inspect it. Every sample is a copy-paste-valid long-form
// invocation, and placeholders stay bare uppercase so shells do not read them
// as redirection.
const rootGettingStartedSamples = `  Sign in with an API key from ` + auth.APIKeysURL + `:
    ` + auth.LoginCommandExample + `
  Find the command, with examples:
    asc search "upload a build" --output json
  Diagnose local auth configuration:
    asc auth doctor
  List your apps and their IDs:
    asc apps list --paginate --output table
  Show a one-screen release overview:
    asc status --app APP_ID

  Add --help to any command; replace placeholders like APP_ID with real values.
  Any flag that takes a value accepts @env:NAME or @file:PATH; escape a literal @ as @@.
  --output and the root --profile, --report, --report-file, --error-format are read literally.`

// rootLongHelp renders the GETTING STARTED block shown between USAGE and the
// grouped command listing.
func rootLongHelp(d *shared.Deps) string {
	return d.Bold("GETTING STARTED") + "\n" + rootGettingStartedSamples
}

// RootCommand returns the root command
func RootCommand(version string) *ffcli.Command {
	return RootCommandWithDeps(version, shared.DefaultDeps())
}

// RootCommandWithDeps returns the root command with the commands that take
// dependencies built on d.
func RootCommandWithDeps(version string, d *shared.Deps) *ffcli.Command {
	catalog := registry.NewCatalogWithDeps(version, d)
	root := newRootCommand(version, d, catalog.All())
	catalog.SetCompletionRootFlagSet(root.FlagSet)
	return root
}

// RootCommandForArgs returns the root command with only the subcommand tree
// required to parse and execute args.
func RootCommandForArgs(version string, d *shared.Deps, args []string) *ffcli.Command {
	return rootCommandForArgs(version, d, args)
}

func rootCommandForArgs(version string, d *shared.Deps, args []string) *ffcli.Command {
	catalog := registry.NewCatalogWithDeps(version, d)
	root := newBaseRootCommand(version, d, catalog.MetadataCommands())
	catalog.SetCompletionRootFlagSet(root.FlagSet)
	// Command discovery must understand the same liberal `--bool false` form
	// as final parsing. Otherwise the separated value looks positional and the
	// lazy catalog can materialize the wrong command tree.
	commandName := getCommandName(root, normalizeSpacedBooleanFlags(root, args))
	parts := strings.Fields(commandName)
	if len(parts) < 2 {
		return root
	}

	if subcommand := catalog.MaterializeInto(root.Subcommands, parts[1]); subcommand != nil {
		shared.WrapCommandOutputValidation(subcommand, d)
	}
	return root
}

func newRootCommand(version string, d *shared.Deps, subcommands []*ffcli.Command) *ffcli.Command {
	root := newBaseRootCommand(version, d, subcommands)
	for _, subcommand := range subcommands {
		shared.WrapCommandOutputValidation(subcommand, d)
	}
	return root
}

func newBaseRootCommand(version string, d *shared.Deps, subcommands []*ffcli.Command) *ffcli.Command {
	versionRequested = false
	root := &ffcli.Command{
		Name:        "asc",
		ShortUsage:  "asc <subcommand> [flags]",
		ShortHelp:   "asc is a fast, lightweight CLI for App Store Connect from Rork.",
		LongHelp:    rootLongHelp(d),
		FlagSet:     d.NewFlagSet("asc", flag.ExitOnError),
		UsageFunc:   rootUsageFunc(d),
		Subcommands: subcommands,
	}

	for _, subcommand := range subcommands {
		shared.WrapCommandOutputValidation(subcommand, d)
	}

	root.FlagSet.BoolVar(&versionRequested, "version", false, "Print version and exit")
	root.FlagSet.Bool(noTelemetryFlagName, false, "Send no telemetry for this invocation (DO_NOT_TRACK=1 has the same effect)")
	root.FlagSet.String(errorFormatFlagName, "text", "Error format: text, json (use before the subcommand)")
	shared.BindRootFlags(root.FlagSet)

	var (
		rootSubcommandNames     []string
		rootSubcommandNamesOnce sync.Once
	)

	root.Exec = func(ctx context.Context, args []string) error {
		if versionRequested {
			fmt.Fprintln(d.IO.Out, version)
			return nil
		}
		if len(args) > 0 {
			rootSubcommandNamesOnce.Do(func() {
				rootSubcommandNames = make([]string, 0, len(root.Subcommands))
				for _, sub := range root.Subcommands {
					if shouldHideRootCommand(sub) {
						continue
					}
					rootSubcommandNames = append(rootSubcommandNames, sub.Name)
				}
			})
			unknown := shared.SanitizeTerminal(args[0])
			fmt.Fprintf(d.IO.ErrOut, "Unknown command: %s\n\n", unknown)
			if suggestions := suggest.Commands(args[0], rootSubcommandNames); len(suggestions) > 0 {
				for i, suggestion := range suggestions {
					suggestions[i] = shared.SanitizeTerminal(suggestion)
				}
				fmt.Fprintf(d.IO.ErrOut, "Did you mean: %s\n\n", strings.Join(suggestions, ", "))
			}
		}
		return flag.ErrHelp
	}

	return root
}
