package registry

import (
	"flag"
	"regexp"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
)

var kebabCaseFlagName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func TestCommandTreeEnforcesUsageAndFlagContracts(t *testing.T) {
	t.Parallel()

	// Existing intentional short/non-kebab flags allowlisted so no new ones slip in.
	allowedShortFlags := map[string]bool{
		"h": true,
		"v": true,
	}

	var (
		nilUsage         []string
		emptyName        []string
		duplicateSubs    []string
		emptyFlagUsage   []string
		nonLongFormFlags []string
		visitedCommands  int
	)

	var walk func(cmd *ffcli.Command, path string)
	walk = func(cmd *ffcli.Command, path string) {
		if cmd == nil {
			return
		}
		visitedCommands++

		name := strings.TrimSpace(cmd.Name)
		fullPath := strings.TrimSpace(path + " " + name)
		if name == "" {
			emptyName = append(emptyName, path)
		}

		if cmd.UsageFunc == nil {
			nilUsage = append(nilUsage, fullPath)
		} else {
			usage := cmd.UsageFunc(cmd)
			if strings.Count(usage, "\nSUBCOMMANDS\n") > 1 {
				duplicateSubs = append(duplicateSubs, fullPath)
			}
		}

		if cmd.FlagSet != nil {
			cmd.FlagSet.VisitAll(func(f *flag.Flag) {
				if strings.TrimSpace(f.Usage) == "" {
					emptyFlagUsage = append(emptyFlagUsage, fullPath+" --"+f.Name)
				}
				if len(f.Name) == 1 && !allowedShortFlags[f.Name] {
					nonLongFormFlags = append(nonLongFormFlags, fullPath+" -"+f.Name)
				}
				if len(f.Name) > 1 && !kebabCaseFlagName.MatchString(f.Name) {
					nonLongFormFlags = append(nonLongFormFlags, fullPath+" --"+f.Name)
				}
			})
		}

		for _, sub := range cmd.Subcommands {
			walk(sub, fullPath)
		}
	}

	for _, cmd := range Subcommands("test") {
		walk(cmd, "asc")
	}

	if visitedCommands == 0 {
		t.Fatal("walked 0 commands; contract test would pass vacuously")
	}
	if len(emptyName) > 0 {
		t.Errorf("commands with empty Name:\n%s", strings.Join(emptyName, "\n"))
	}
	if len(nilUsage) > 0 {
		t.Errorf("commands missing UsageFunc (%d):\n%s", len(nilUsage), strings.Join(nilUsage, "\n"))
	}
	if len(duplicateSubs) > 0 {
		t.Errorf("commands with duplicate SUBCOMMANDS sections (%d):\n%s", len(duplicateSubs), strings.Join(duplicateSubs, "\n"))
	}
	if len(emptyFlagUsage) > 0 {
		t.Errorf("flags missing Usage description (%d):\n%s", len(emptyFlagUsage), strings.Join(emptyFlagUsage, "\n"))
	}
	if len(nonLongFormFlags) > 0 {
		t.Errorf("flags violating long-form kebab-case (%d):\n%s", len(nonLongFormFlags), strings.Join(nonLongFormFlags, "\n"))
	}
}
