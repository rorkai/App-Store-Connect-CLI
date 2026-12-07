package extensions

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/extension"
)

// NewCommand returns the extensions command group built on d. isBuiltin
// reports whether a top-level built-in command has the given name.
func NewCommand(d *shared.Deps, isBuiltin func(string) bool) *ffcli.Command {
	fs := d.NewFlagSet("extensions", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "extensions",
		ShortUsage: "asc extensions <subcommand> [flags]",
		ShortHelp:  "List and run asc extensions.",
		LongHelp: `List and run asc extensions.

An extension is an executable named asc-<name> in ~/.asc/extensions/<name>/,
next to asc, or on PATH. "asc <name>" runs it when no built-in command has
that name. It receives ASC_PATH, ASC_EXTENSION=1 and an
ASC_BEARER_TOKEN_COMMAND that prints App Store Connect tokens, never the
private key.

Examples:
  asc extensions list
  asc extensions exec NAME --help`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newListCommand(d, isBuiltin),
			newExecCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func newListCommand(d *shared.Deps, isBuiltin func(string) bool) *ffcli.Command {
	fs := d.NewFlagSet("extensions list", flag.ExitOnError)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc extensions list [flags]",
		ShortHelp:  "List the extensions asc can run.",
		LongHelp: `List the extensions asc can run.

Each extension is asked for its metadata once; asc caches the answer until
the executable changes. An extension whose metadata cannot be read, or whose
name a built-in command already uses, is listed with that status.

Examples:
  asc extensions list
  asc extensions list --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return d.UsageError(fmt.Sprintf("unexpected argument %q", args[0]))
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageError(err.Error())
			}
			result := &asc.ExtensionsListResult{Extensions: []asc.InstalledExtension{}}
			for _, ext := range extension.Discover() {
				item := asc.InstalledExtension{Name: ext.Name, Source: string(ext.Source), Path: ext.Path, Status: "ok"}
				metadata, err := ReadMetadata(ctx, ext)
				if err != nil {
					item.Status = "broken"
					item.Error = err.Error()
				} else {
					item.Version = metadata.Version
					item.Vendor = metadata.Vendor
					item.ShortHelp = metadata.ShortHelp
				}
				if isBuiltin(ext.Name) {
					item.Status = "shadowed"
					item.Error = fmt.Sprintf("the built-in asc %s runs instead; use asc extensions exec %s", ext.Name, ext.Name)
				}
				result.Extensions = append(result.Extensions, item)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func newExecCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("extensions exec", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "exec",
		ShortUsage: "asc extensions exec <name> [args...]",
		ShortHelp:  "Run an extension, even one a built-in command shadows.",
		LongHelp: `Run an extension, even one a built-in command shadows.

Every argument after the name goes to the extension unchanged, and asc exits
with the extension's exit code.

Examples:
  asc extensions exec NAME
  asc extensions exec NAME --help`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return d.UsageError("extension name is required")
			}
			ext, ok := extension.Find(args[0])
			if !ok {
				return d.UsageError(fmt.Sprintf("no extension named %q; run asc extensions list", args[0]))
			}
			code, err := Run(d, ext, args[1:], nil)
			if err != nil {
				return fmt.Errorf("extensions exec: %w", err)
			}
			if code != 0 {
				return shared.NewProcessExitError(code)
			}
			return nil
		},
	}
}

// ReadMetadata returns ext's metadata, asking it in the environment Run gives it.
func ReadMetadata(ctx context.Context, ext extension.Extension) (extension.Metadata, error) {
	return extension.ReadMetadata(ctx, ext, Environment(os.Environ(), ascPath(), shared.ResolveProfileName()))
}

// Run runs ext with args and d's streams, in the environment of this process
// plus extraEnv, and returns the extension's exit code.
func Run(d *shared.Deps, ext extension.Extension, args, extraEnv []string) (int, error) {
	env := append(Environment(os.Environ(), ascPath(), shared.ResolveProfileName()), extraEnv...)
	stdin, stdout, stderr := d.IO.ChildStreams()
	return extension.Run(ext, args, env, stdin, stdout, stderr)
}

func ascPath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return path
}

// Environment returns base without App Store Connect API key material, plus
// ASC_PATH, ASC_EXTENSION and, unless base already carries a bearer token,
// an ASC_BEARER_TOKEN_COMMAND that runs ascPath for profile. asc refuses
// ASC_PROFILE together with a bearer token command, so the profile travels
// in that command instead.
func Environment(base []string, ascPath, profile string) []string {
	tokenCommand := ""
	if token, command := bearerTokenVariables(base); token == "" && command == "" {
		tokenCommand = bearerTokenCommand(ascPath, profile)
	}
	env := make([]string, 0, len(base)+4)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch key = strings.ToUpper(key); {
		case key == "ASC_KEY_ID", key == "ASC_ISSUER_ID", strings.HasPrefix(key, "ASC_PRIVATE_KEY"),
			key == "ASC_PATH", key == "ASC_EXTENSION", key == "ASC_PROFILE":
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "ASC_PATH="+ascPath, "ASC_EXTENSION=1")
	if tokenCommand != "" {
		return append(env, "ASC_BEARER_TOKEN_COMMAND="+tokenCommand)
	}
	if profile != "" {
		env = append(env, "ASC_PROFILE="+profile)
	}
	return env
}

func bearerTokenVariables(env []string) (token, command string) {
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "ASC_BEARER_TOKEN":
			token = strings.TrimSpace(value)
		case "ASC_BEARER_TOKEN_COMMAND":
			command = strings.TrimSpace(value)
		}
	}
	return token, command
}

func bearerTokenCommand(ascPath, profile string) string {
	quotedPath, ok := shared.ShellQuote(ascPath)
	if ascPath == "" || !ok {
		return ""
	}
	command := quotedPath + " auth token --confirm"
	if profile == "" {
		return command
	}
	quotedProfile, ok := shared.ShellQuote(profile)
	if !ok {
		return ""
	}
	return command + " --name " + quotedProfile
}
