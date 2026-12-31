package shared

import (
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/suggest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// includeCommands names the command that reads a related resource callers ask
// --include for on commands whose Apple endpoint does not offer it. Keys are
// includeKey spellings.
var includeCommands = map[string]string{
	"ageratingdeclaration":     "asc age-rating view --app APP_ID",
	"appencryptiondeclaration": "asc encryption declarations list --app APP_ID",
	"apppreview":               "asc video-previews list --version-id VERSION_ID",
	"apppreviewset":            "asc video-previews list --version-id VERSION_ID",
	"appscreenshot":            "asc screenshots list --version-id VERSION_ID",
	"appscreenshotset":         "asc screenshots list --version-id VERSION_ID",
	"betabuildreview":          "asc testflight review submissions list --build-id BUILD_ID",
	"screenshot":               "asc screenshots list --version-id VERSION_ID",
	"screenshotset":            "asc screenshots list --version-id VERSION_ID",
}

var includeWordBoundary = &lazyregexp.Regexp{Expr: `([a-z0-9])([A-Z])`}

// includeKey spells an --include value without its case and plural ending.
func includeKey(value string) string {
	key := strings.ToLower(value)
	if stem, ok := strings.CutSuffix(key, "ies"); ok {
		return stem + "y"
	}
	return strings.TrimSuffix(key, "s")
}

// allowedInclude returns the allowed spelling of an --include value that
// differs from it only in case, or in case and in being singular or plural.
func allowedInclude(value string, allowed []string) (string, bool) {
	if i := slices.IndexFunc(allowed, func(name string) bool { return strings.EqualFold(name, value) }); i >= 0 {
		return allowed[i], true
	}
	if i := slices.IndexFunc(allowed, func(name string) bool { return includeKey(name) == includeKey(value) }); i >= 0 {
		return allowed[i], true
	}
	return "", false
}

// explainInclude adds to err the allowed name a refused --include value is
// close to, or else the command that reads that resource.
func explainInclude(err *InvalidFlagValueError, value string) *InvalidFlagValueError {
	words := func(name string) string {
		return strings.ToLower(includeWordBoundary.ReplaceAllString(name, "$1-$2"))
	}
	names := make(map[string]string, len(err.Allowed))
	candidates := make([]string, 0, len(err.Allowed))
	for _, name := range err.Allowed {
		// `app` is a different resource than `appScreenshots`.
		if strings.HasPrefix(words(value), words(name)) || strings.Contains("-"+words(value)+"-", "-"+words(name)+"-") {
			continue
		}
		names[words(name)] = name
		candidates = append(candidates, words(name))
	}
	if near := suggest.Commands(words(value), candidates); len(near) > 0 {
		err.Message = err.Error() + "; did you mean " + names[near[0]] + "?"
		err.Hint = JSONHint("Did you mean " + names[near[0]] + "?")
	} else if command := includeCommands[includeKey(value)]; command != "" {
		err.Message = err.Error() + "; read it with " + command
		err.Hint = JSONHint("Read it with " + command + ".")
	}
	return err
}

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

	for i, item := range values {
		if slices.Contains(allowed, item) {
			continue
		}
		invalid := &InvalidFlagValueError{Flag: flagName, Allowed: allowed, List: true}
		if flagName != "--include" {
			return nil, invalid
		}
		name, ok := allowedInclude(item, allowed)
		if !ok {
			return nil, explainInclude(invalid, item)
		}
		values[i] = name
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
