package apps

import (
	"flag"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func normalizeSparseField(fs *flag.FlagSet, value string, allowed []string, flagName string) ([]string, error) {
	values, err := shared.NormalizeSelection(value, allowed, flagName)
	if err != nil {
		return nil, err
	}
	if shared.FlagProvided(fs, strings.TrimPrefix(flagName, "--")) && len(values) == 0 {
		return nil, &shared.InvalidFlagValueError{Flag: flagName, Allowed: allowed, List: true, Message: flagName + " must not be empty"}
	}
	return values, nil
}

func addInclude(values []string, include string) []string {
	if !shared.HasInclude(values, include) {
		values = append(values, include)
	}
	return values
}
