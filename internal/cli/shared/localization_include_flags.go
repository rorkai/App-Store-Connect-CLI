package shared

import (
	"flag"
	"io"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/diagnosticoutput"
)

const maxPlacementsLimit = 50

// LocalizationIncludeFlags holds the --include and --placements-limit flags of
// a localization read.
type LocalizationIncludeFlags struct {
	fs              *flag.FlagSet
	allowed         []string
	include         *OnceCSVValue
	placementsLimit *int
}

// BindLocalizationIncludeFlags registers --include and --placements-limit.
func BindLocalizationIncludeFlags(fs *flag.FlagSet, usage string, allowed []string) *LocalizationIncludeFlags {
	return &LocalizationIncludeFlags{
		fs:              fs,
		allowed:         allowed,
		include:         BindOnceCSVFlag(fs, "include", usage+", comma-separated: "+strings.Join(allowed, ", ")),
		placementsLimit: fs.Int("placements-limit", 0, "Maximum included placements (1-50); requires --include placements"),
	}
}

// Provided reports whether --include was set.
func (f *LocalizationIncludeFlags) Provided() bool {
	return f.include.Provided()
}

// Resolve validates the flags and returns the include list and placements limit.
func (f *LocalizationIncludeFlags) Resolve() ([]string, int, error) {
	return f.resolveTo(diagnosticoutput.Writer(os.Stderr))
}

// ResolveWith is Resolve with the "Error:" line written to d's stderr.
func (f *LocalizationIncludeFlags) ResolveWith(d *Deps) ([]string, int, error) {
	return f.resolveTo(d.IO.ErrOut)
}

func (f *LocalizationIncludeFlags) resolveTo(stderr io.Writer) ([]string, int, error) {
	includeHint := JSONHint("Pass a comma-separated --include list from: " + strings.Join(f.allowed, ", ") + ".")
	include, err := NormalizeSelection(f.include.String(), f.allowed, "--include")
	if err != nil {
		return nil, 0, WithDiagnostic(WithJSONRecoveryHint(invalidUsageErrorTo(stderr, err.Error()), includeHint), DiagnosticInvalidInput, "--include")
	}
	if f.include.Provided() && len(include) == 0 {
		return nil, 0, WithDiagnostic(WithJSONRecoveryHint(invalidUsageErrorTo(stderr, "--include must not be empty"), includeHint), DiagnosticInvalidInput, "--include")
	}
	limitProvided := false
	f.fs.Visit(func(fl *flag.Flag) {
		limitProvided = limitProvided || fl.Name == "placements-limit"
	})
	if limitProvided {
		if *f.placementsLimit < 1 || *f.placementsLimit > maxPlacementsLimit {
			return nil, 0, invalidUsageErrorTo(stderr, "--placements-limit must be between 1 and 50")
		}
		if !HasInclude(include, "placements") {
			return nil, 0, usageErrorTo(stderr, "--placements-limit requires --include placements")
		}
	}
	return include, *f.placementsLimit, nil
}
