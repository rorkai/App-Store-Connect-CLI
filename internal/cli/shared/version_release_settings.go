package shared

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// VersionReleaseSettings are the release settings a command makes sure an App
// Store version has. The zero value asks for nothing.
type VersionReleaseSettings struct {
	ReleaseType         string
	EarliestReleaseDate string
	PhasedRelease       bool
}

// Requested reports whether any setting was asked for.
func (s VersionReleaseSettings) Requested() bool { return s != VersionReleaseSettings{} }

// Args returns the flags that ask for the same settings. None needs quoting.
func (s VersionReleaseSettings) Args() []string {
	args := s.VersionArgs()
	if s.PhasedRelease {
		args = append(args, "--phased-release")
	}
	return args
}

// VersionArgs returns the flags of the settings `asc versions create` and
// `asc versions update` take.
func (s VersionReleaseSettings) VersionArgs() []string {
	var args []string
	if s.ReleaseType != "" {
		args = append(args, "--release-type", s.ReleaseType)
	}
	if s.EarliestReleaseDate != "" {
		args = append(args, "--earliest-release-date", s.EarliestReleaseDate)
	}
	return args
}

// String describes the settings in a sentence, such as "release type MANUAL
// and a phased release".
func (s VersionReleaseSettings) String() string {
	var parts []string
	if s.ReleaseType != "" {
		part := "release type " + s.ReleaseType
		if s.EarliestReleaseDate != "" {
			part += " from " + s.EarliestReleaseDate
		}
		parts = append(parts, part)
	}
	if s.PhasedRelease {
		parts = append(parts, "a phased release")
	}
	return strings.Join(parts, " and ")
}

// VersionReleaseFlags holds the flags BindVersionReleaseFlags registered.
type VersionReleaseFlags struct {
	fs                  *flag.FlagSet
	releaseType         *string
	earliestReleaseDate *string
	phasedRelease       *bool
}

// BindVersionReleaseFlags registers --release-type, --earliest-release-date
// and --phased-release on fs.
func BindVersionReleaseFlags(fs *flag.FlagSet) VersionReleaseFlags {
	return VersionReleaseFlags{
		fs:                  fs,
		releaseType:         fs.String("release-type", "", "Release type to set on the version: MANUAL, AFTER_APPROVAL, SCHEDULED"),
		earliestReleaseDate: fs.String("earliest-release-date", "", "Earliest release date as a full hour (ISO 8601, e.g., 2026-02-01T08:00:00+00:00); required with --release-type SCHEDULED"),
		phasedRelease:       fs.Bool("phased-release", false, "Create a phased release for the version if it has none"),
	}
}

// Settings validates the flags of command.
func (f VersionReleaseFlags) Settings(d *Deps, command string) (VersionReleaseSettings, error) {
	var none VersionReleaseSettings
	releaseType, err := NormalizeAppStoreVersionReleaseType(*f.releaseType)
	if err != nil {
		return none, WithDiagnostic(d.UsageErr(fmt.Errorf("%s: %w", command, err)), DiagnosticInvalidInput, "--release-type")
	}
	// An empty value, as from an unset variable, must not fall back to the
	// settings the version happens to have.
	for _, given := range []struct{ name, value string }{{"release-type", *f.releaseType}, {"earliest-release-date", *f.earliestReleaseDate}} {
		if given.value == "" && FlagProvided(f.fs, given.name) {
			return none, WithDiagnostic(d.InvalidUsageErrorf("%s: --%s cannot be empty", command, given.name), DiagnosticInvalidInput, "--"+given.name)
		}
	}
	if !*f.phasedRelease && FlagProvided(f.fs, "phased-release") {
		return none, WithDiagnostic(d.InvalidUsageErrorf("%s: --phased-release does not take false; leave it out to keep the version's phased release as it is", command), DiagnosticInvalidInput, "--phased-release")
	}
	date, err := ValidateEarliestReleaseDate(d, command, *f.earliestReleaseDate)
	if err != nil {
		return none, err
	}
	switch {
	case releaseType == "SCHEDULED" && date == "":
		return none, d.RequiredFlagError("--earliest-release-date", "--earliest-release-date is required with --release-type SCHEDULED")
	case date != "" && releaseType == "":
		return none, d.RequiredFlagError("--release-type", "--earliest-release-date requires --release-type SCHEDULED")
	case date != "" && releaseType != "SCHEDULED":
		return none, WithDiagnostic(d.InvalidUsageErrorf("%s: --earliest-release-date requires --release-type SCHEDULED, got --release-type %s", command, releaseType), DiagnosticConflictingInput, "--earliest-release-date")
	}
	if when, ok := ParseRFC3339Date(date); ok && !when.After(d.Now()) {
		return none, WithDiagnostic(d.InvalidUsageErrorf("%s: --earliest-release-date must be in the future, got %q", command, date), DiagnosticInvalidInput, "--earliest-release-date")
	}
	return VersionReleaseSettings{ReleaseType: releaseType, EarliestReleaseDate: date, PhasedRelease: *f.phasedRelease}, nil
}

// NormalizeAppStoreVersionReleaseType returns a --release-type value in the
// form App Store Connect takes.
func NormalizeAppStoreVersionReleaseType(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if value != "" && trimmed == "" {
		return "", fmt.Errorf("--release-type must be one of: MANUAL, AFTER_APPROVAL, SCHEDULED")
	}

	normalized := strings.ToUpper(trimmed)
	switch normalized {
	case "", "MANUAL", "AFTER_APPROVAL", "SCHEDULED":
		return normalized, nil
	case "AUTOMATIC", "AUTO", "IMMEDIATE", "IMMEDIATELY":
		return "", fmt.Errorf("--release-type must be one of: MANUAL, AFTER_APPROVAL, SCHEDULED (use AFTER_APPROVAL for automatic release upon approval)")
	default:
		return "", fmt.Errorf("--release-type must be one of: MANUAL, AFTER_APPROVAL, SCHEDULED")
	}
}

// ValidateEarliestReleaseDate checks an --earliest-release-date value of
// command.
func ValidateEarliestReleaseDate(d *Deps, command, raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	date, ok := ParseRFC3339Date(value)
	if !ok {
		return "", WithDiagnostic(d.InvalidUsageErrorf("%s: --earliest-release-date must be an RFC3339 timestamp (e.g., 2026-02-01T08:00:00+00:00), got %q", command, raw), DiagnosticInvalidInput, "--earliest-release-date")
	}
	// App Store Connect takes hours only. Whether it counts them in the given
	// time zone or in UTC is not known, which matters for half-hour offsets, so
	// refuse only a time that is not a full hour in either.
	if date.Second() != 0 || date.Nanosecond() != 0 || (date.Minute() != 0 && date.UTC().Minute() != 0) {
		return "", WithDiagnostic(d.InvalidUsageErrorf("%s: --earliest-release-date must be a full hour, without minutes or seconds (e.g., 2026-02-01T08:00:00+00:00), got %q", command, raw), DiagnosticInvalidInput, "--earliest-release-date")
	}
	return value, nil
}

// PhasedReleaseRefusedError is App Store Connect refusing to create a phased
// release; the same request again is refused the same way.
type PhasedReleaseRefusedError struct {
	versionID string
	err       error
}

func (e *PhasedReleaseRefusedError) Error() string {
	return fmt.Sprintf("App Store Connect refused a phased release for version %s: %v", e.versionID, e.err)
}

func (e *PhasedReleaseRefusedError) Unwrap() error { return e.err }

const phasedReleaseRefusedHint = "This command stopped before any review submission. Check the version with asc versions view --version-id VERSION_ID, or run the command again without --phased-release to go on without one."

// EnsureVersionReleaseSettings makes sure versionID has settings, changing only
// what differs, and keeps a phased release that already exists. current is the
// version as just read or created, or nil to read it. With created, the create
// request already carried the release type and date. With dryRun it only reports
// what would change. The result is set even when an error follows a
// change.
func EnsureVersionReleaseSettings(ctx context.Context, d *Deps, client *asc.Client, versionID string, current *asc.AppStoreVersionResponse, created bool, settings VersionReleaseSettings, dryRun bool) (*asc.AppStoreVersionReleaseSettings, error) {
	result := &asc.AppStoreVersionReleaseSettings{
		ReleaseType:         settings.ReleaseType,
		EarliestReleaseDate: settings.EarliestReleaseDate,
		Changes:             []string{},
	}
	if settings.ReleaseType != "" {
		readVersion := func(parent context.Context) (*asc.AppStoreVersionResponse, error) {
			return RetryReadWithFreshTimeoutWith(parent, d, func(requestCtx context.Context) (*asc.AppStoreVersionResponse, error) {
				return client.GetAppStoreVersion(requestCtx, versionID)
			})
		}
		if created {
			_, result.Changes = settings.versionUpdate(asc.AppStoreVersionAttributes{})
		}
		if current == nil || settings.unreported(current.Data.Attributes) {
			var err error
			if current, err = readVersion(ctx); err != nil {
				return result, fmt.Errorf("read the release settings of version %s: %w", versionID, err)
			}
		}
		attrs, changes := settings.versionUpdate(current.Data.Attributes)
		if dryRun {
			result.Changes = changes
		} else if len(changes) > 0 {
			updated, _, err := RunReconciledMutationWith(ctx, d,
				func(requestCtx context.Context) (*asc.AppStoreVersionResponse, error) {
					return client.UpdateAppStoreVersion(requestCtx, versionID, attrs)
				},
				func(readbackCtx context.Context) (*asc.AppStoreVersionResponse, bool, error) {
					version, readErr := readVersion(readbackCtx)
					if readErr != nil {
						return nil, false, readErr
					}
					_, missing := settings.versionUpdate(version.Data.Attributes)
					return version, len(missing) == 0, nil
				},
			)
			if err != nil {
				return result, fmt.Errorf("set the release settings of version %s: %w", versionID, err)
			}
			if !created {
				result.Changes = changes
			}
			if settings.unreported(updated.Data.Attributes) {
				if updated, err = readVersion(ctx); err != nil {
					return result, fmt.Errorf("read the release settings of version %s after setting them: %w", versionID, err)
				}
			}
			if _, missing := settings.versionUpdate(updated.Data.Attributes); len(missing) > 0 {
				return result, fmt.Errorf("version %s has releaseType %q and earliestReleaseDate %q in App Store Connect after setting release type %s, so this command stopped before any review submission", versionID, updated.Data.Attributes.ReleaseType, updated.Data.Attributes.EarliestReleaseDate, strings.Join(settings.VersionArgs()[1:], " "))
			}
		}
	}
	if !settings.PhasedRelease {
		return result, nil
	}

	readPhased := func(parent context.Context) (*asc.AppStoreVersionPhasedReleaseResponse, bool, error) {
		phased, err := RetryReadWithFreshTimeoutWith(parent, d, func(requestCtx context.Context) (*asc.AppStoreVersionPhasedReleaseResponse, error) {
			return client.GetAppStoreVersionPhasedRelease(requestCtx, versionID)
		})
		if asc.IsNotFound(err) {
			return nil, false, nil
		}
		return phased, err == nil && phased.Data != nil, err
	}
	phased, exists, err := readPhased(ctx)
	if err != nil {
		return result, fmt.Errorf("read the phased release of version %s: %w", versionID, err)
	}
	if !exists {
		if !dryRun {
			phased, _, err = RunReconciledMutationWith(ctx, d, func(requestCtx context.Context) (*asc.AppStoreVersionPhasedReleaseResponse, error) {
				return client.CreateAppStoreVersionPhasedRelease(requestCtx, versionID, "")
			}, readPhased)
			if apiErr, ok := errors.AsType[*asc.APIError](err); ok && (apiErr.StatusCode == http.StatusConflict || apiErr.StatusCode == http.StatusUnprocessableEntity) {
				return result, WithRecoveryTemplate(&PhasedReleaseRefusedError{versionID: versionID, err: err}, phasedReleaseRefusedHint, "VERSION_ID", versionID, "asc ", NextCommandPrefix()+" ")
			}
			if err != nil {
				return result, fmt.Errorf("create a phased release for version %s: %w", versionID, err)
			}
			if phased.Data == nil {
				return result, fmt.Errorf("create a phased release for version %s: App Store Connect returned no phased release", versionID)
			}
		}
		result.Changes = append(result.Changes, "phasedRelease")
	}
	if phased != nil && phased.Data != nil {
		result.PhasedRelease = &asc.AppStoreVersionPhasedReleaseReceipt{ID: phased.Data.ID, State: phased.Data.Attributes.PhasedReleaseState}
	}
	return result, nil
}

// unreported reports whether current leaves out a requested attribute, as the
// answer to a write may.
func (s VersionReleaseSettings) unreported(current asc.AppStoreVersionAttributes) bool {
	return (s.ReleaseType != "" && current.ReleaseType == "") || (s.EarliestReleaseDate != "" && current.EarliestReleaseDate == "")
}

// versionUpdate returns the update that gives a version with current the
// settings, and the names of the attributes that differ.
func (s VersionReleaseSettings) versionUpdate(current asc.AppStoreVersionAttributes) (asc.AppStoreVersionUpdateAttributes, []string) {
	var update asc.AppStoreVersionUpdateAttributes
	changes := []string{}
	if s.ReleaseType != "" && s.ReleaseType != current.ReleaseType {
		update.ReleaseType = &s.ReleaseType
		changes = append(changes, "releaseType")
	}
	if s.EarliestReleaseDate != "" {
		want, _ := ParseRFC3339Date(s.EarliestReleaseDate)
		have, ok := ParseRFC3339Date(current.EarliestReleaseDate)
		differs := !ok || !have.Equal(want)
		if differs {
			changes = append(changes, "earliestReleaseDate")
		}
		// A release type and its date are set together.
		if differs || update.ReleaseType != nil {
			update.EarliestReleaseDate = &s.EarliestReleaseDate
		}
	}
	return update, changes
}
