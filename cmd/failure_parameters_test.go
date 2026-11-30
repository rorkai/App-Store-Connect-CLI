package cmd

import (
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

// failureParametersPath is the telemetry allowlist of flag names. Regenerate
// it with ASC_UPDATE_FAILURE_PARAMETERS=1 after adding a flag.
const failureParametersPath = "../internal/telemetry/failure_parameters.txt"

func TestRegisteredFlagsAreTelemetryFailureParameters(t *testing.T) {
	registered := map[string]struct{}{}
	var visit func(*ffcli.Command)
	visit = func(command *ffcli.Command) {
		if command.FlagSet != nil {
			command.FlagSet.VisitAll(func(f *flag.Flag) { registered["--"+f.Name] = struct{}{} })
		}
		for _, child := range command.Subcommands {
			visit(child)
		}
	}
	visit(RootCommand("1.0.0"))

	var missing []string
	for name := range registered {
		event, ok := telemetry.BuildEventWithContext("asc builds list", "1.0.0", 0, ExitUsage, telemetry.EventContext{
			ErrorKind:        telemetry.ErrorKindInvalidValue,
			FailureParameter: name,
		})
		if !ok {
			t.Fatal("BuildEventWithContext() returned no event")
		}
		if event.FailureParameter == nil || *event.FailureParameter != name {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	if len(missing) == 0 {
		return
	}
	if os.Getenv("ASC_UPDATE_FAILURE_PARAMETERS") != "1" {
		t.Fatalf("registered flags dropped from telemetry failure_parameter; run with ASC_UPDATE_FAILURE_PARAMETERS=1:\n%s", strings.Join(missing, "\n"))
	}
	path := filepath.FromSlash(failureParametersPath)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	names := append(strings.Fields(string(data)), missing...)
	slices.Sort(names)
	names = slices.Compact(names)
	if err := os.WriteFile(path, []byte(strings.Join(names, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
