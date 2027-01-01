package cmd

import (
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
)

const noTelemetryFlagName = "no-telemetry"

// noTelemetryRequested reports whether args turn telemetry off for this
// invocation. Any `--no-telemetry` before `--` counts, wherever it sits, so a
// misplaced flag that fails to parse still sends nothing. A later
// `--no-telemetry=false` does not undo it: it can be literal search text. A
// `--` that is the value of a root flag, as in `--profile --`, ends nothing.
func noTelemetryRequested(root *ffcli.Command, args []string) bool {
	isValue := false
	for _, token := range args {
		if token == "--" && !isValue {
			break
		}
		isValue = !isValue && takesRootFlagValue(root, token)
		if !strings.HasPrefix(token, "-") {
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(token, "-"), "=")
		if name != noTelemetryFlagName {
			continue
		}
		enabled, err := strconv.ParseBool(strings.TrimSpace(value))
		if !hasValue || err != nil || enabled {
			return true
		}
	}
	return false
}

func takesRootFlagValue(root *ffcli.Command, token string) bool {
	if !strings.HasPrefix(token, "-") {
		return false
	}
	f := root.FlagSet.Lookup(strings.TrimLeft(token, "-"))
	return f != nil && !isBoolFlag(f)
}
