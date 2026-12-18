package shared

import (
	"slices"
	"strings"
)

// HasInclude returns true when include is present in values.
func HasInclude(values []string, include string) bool {
	return slices.Contains(values, include)
}

// NormalizeSelection validates comma-separated values against an allow-list.
// A blank value selects nothing; separators without values are invalid.
func NormalizeSelection(value string, allowed []string, flagName string) ([]string, error) {
	values, err := SplitSelectionCSV(value, InvalidFlagValueError{Flag: flagName, Allowed: allowed, List: true})
	if err != nil || len(values) == 0 {
		return nil, err
	}

	allowedSet := make(map[string]struct{}, len(allowed))
	for _, item := range allowed {
		allowedSet[item] = struct{}{}
	}
	for _, item := range values {
		if _, ok := allowedSet[item]; !ok {
			return nil, &InvalidFlagValueError{Flag: flagName, Allowed: allowed, List: true}
		}
	}

	return values, nil
}

// SplitSelectionCSV splits a comma-separated allow-list flag value. A blank
// value selects nothing; a value of only separators returns invalid with a
// "must not be empty" message instead of silently selecting nothing.
func SplitSelectionCSV(value string, invalid InvalidFlagValueError) ([]string, error) {
	values := SplitCSV(value)
	if len(values) == 0 && strings.TrimSpace(value) != "" {
		invalid.Message = invalid.Flag + " must not be empty"
		return nil, &invalid
	}
	return values, nil
}
