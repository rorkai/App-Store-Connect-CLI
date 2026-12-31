package shared

import (
	"flag"
	"fmt"
	"slices"
	"strings"
)

// ExcludeTerritoriesFlag is --exclude-territories, which takes territories out
// of an --all-territories selection.
type ExcludeTerritoriesFlag struct {
	list *OnceCSVValue
	fs   *flag.FlagSet
}

// BindExcludeTerritoriesFlag registers --exclude-territories.
func BindExcludeTerritoriesFlag(fs *flag.FlagSet) *ExcludeTerritoriesFlag {
	list := BindOnceCSVFlag(fs, "exclude-territories", "Territories to leave out of --all-territories (comma-separated; accepts alpha-2, alpha-3, or exact English country names)")
	ReplacingListFlags(fs, "exclude-territories")
	return &ExcludeTerritoriesFlag{list: list, fs: fs}
}

// Resolve returns the territory IDs to leave out.
func (f *ExcludeTerritoriesFlag) Resolve(d *Deps, allTerritories bool) ([]string, error) {
	if !f.list.Provided() {
		return nil, nil
	}
	if err := d.RejectBlankFlags(f.fs, "exclude-territories"); err != nil {
		return nil, err
	}
	if !allTerritories {
		return nil, WithDiagnostic(d.InvalidUsageError("--exclude-territories requires --all-territories"), DiagnosticConflictingInput, "--exclude-territories")
	}
	ids, err := NormalizeASCTerritoryFlagCSV("--exclude-territories", f.list.String())
	if err != nil {
		return nil, d.UsageErr(err)
	}
	return ids, nil
}

// ExcludeTerritoryIDs returns all without excluded. A territory to leave out
// that all does not have is an error, and so is leaving out every territory.
func ExcludeTerritoryIDs(all, excluded []string) ([]string, error) {
	if len(excluded) == 0 {
		return all, nil
	}
	unknown := slices.DeleteFunc(slices.Clone(excluded), func(id string) bool { return slices.Contains(all, id) })
	if len(unknown) > 0 {
		return nil, excludeTerritoriesError(fmt.Errorf("--exclude-territories: App Store Connect does not list %s; nothing was changed", strings.Join(unknown, ", ")))
	}
	remaining := slices.DeleteFunc(slices.Clone(all), func(id string) bool { return slices.Contains(excluded, id) })
	if len(remaining) == 0 {
		return nil, excludeTerritoriesError(fmt.Errorf("--exclude-territories leaves no territory; nothing was changed"))
	}
	return remaining, nil
}

// StillAvailableExcluded returns the excluded territories that available has.
func StillAvailableExcluded(excluded []string, available map[string]struct{}) []string {
	var found []string
	for _, id := range excluded {
		if _, ok := available[id]; ok {
			found = append(found, id)
		}
	}
	return found
}

func excludeTerritoriesError(err error) error {
	return WithDiagnostic(NewValidationError(err), DiagnosticInvalidInput, "--exclude-territories")
}
