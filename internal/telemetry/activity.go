package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	activityFileName     = "telemetry-activity.json"
	maxActivityFileBytes = 256 * 1024
	maxActivityVersions  = 256
	maxActivityOutcomes  = 4096
)

// activityState holds only what the schema v9 counting markers need: the
// current UTC day, the asc versions this installation has run, the versions
// run today, and today's command path and outcome pairs. It never holds an
// identifier, and today's lists are dropped when the day changes.
type activityState struct {
	Day           string   `json:"day,omitempty"`
	Versions      []string `json:"versions,omitempty"`
	TodayVersions []string `json:"today_versions,omitempty"`
	TodayOutcomes []string `json:"today_outcomes,omitempty"`
}

type countingMarkers struct {
	firstTodayOnVersion  bool
	firstOnVersion       bool
	firstTodayForOutcome bool
}

var (
	activityClock    = time.Now
	activityLockWait = 100 * time.Millisecond
)

func activityPath() (string, error) {
	statePath, err := StatePath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(statePath), activityFileName), nil
}

// recordActivity computes the counting markers for one local event and
// records it. existingInstall reports state from an earlier asc, so the first
// event of an installation that predates this file still counts as an
// upgrade. When another process holds the lock past activityLockWait, the
// markers come from an unlocked read and nothing is written: a lost race can
// only count an event twice, and never fails or holds up the command.
func recordActivity(version, commandPath string, outcome OutcomeKind, existingInstall bool) countingMarkers {
	path, err := activityPath()
	if err != nil {
		debugf("telemetry activity unavailable: %v", err)
		return countingMarkers{}
	}
	release, _, _ := strings.Cut(strings.TrimSpace(version), " ")
	day := activityClock().UTC().Format(time.DateOnly)
	pair := commandPath + "|" + string(outcome)

	unlock, err := lockTelemetryFile(path, activityLockWait, "activity")
	if err != nil {
		debugf("telemetry activity not recorded: %v", err)
		st, known := loadActivity(path)
		markers, _ := advanceActivity(&st, day, release, pair, existingInstall && known)
		return markers
	}
	defer unlock()

	st, known := loadActivity(path)
	markers, changed := advanceActivity(&st, day, release, pair, existingInstall && known)
	if changed {
		if err := saveActivity(path, st); err != nil {
			debugf("telemetry activity not recorded: %v", err)
		}
	}
	return markers
}

func advanceActivity(st *activityState, day, version, pair string, existingInstall bool) (countingMarkers, bool) {
	changed := false
	if st.Day != day {
		st.Day = day
		st.TodayVersions = nil
		st.TodayOutcomes = nil
		changed = true
	}
	seenVersion := slices.Contains(st.Versions, version)
	markers := countingMarkers{
		firstTodayOnVersion:  !slices.Contains(st.TodayVersions, version),
		firstOnVersion:       !seenVersion && (existingInstall || len(st.Versions) > 0),
		firstTodayForOutcome: !slices.Contains(st.TodayOutcomes, pair),
	}
	if markers.firstTodayOnVersion {
		st.TodayVersions = appendBounded(st.TodayVersions, version, maxActivityVersions)
		changed = true
	}
	if !seenVersion {
		st.Versions = appendBounded(st.Versions, version, maxActivityVersions)
		changed = true
	}
	if markers.firstTodayForOutcome {
		if len(st.TodayOutcomes) >= maxActivityOutcomes {
			markers.firstTodayForOutcome = false
		} else {
			st.TodayOutcomes = append(st.TodayOutcomes, pair)
			changed = true
		}
	}
	return markers, changed
}

func appendBounded(values []string, value string, limit int) []string {
	values = append(values, value)
	if len(values) > limit {
		values = values[len(values)-limit:]
	}
	return values
}

// loadActivity returns an empty state for a missing, oversized, or corrupt
// file, so a damaged file costs at most one double count. known is false when
// a file exists but cannot be read, so its lost versions are not taken for an
// upgrade.
func loadActivity(path string) (st activityState, known bool) {
	file, err := openTelemetryFileForRead(path)
	if err != nil {
		return activityState{}, errors.Is(err, os.ErrNotExist)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxActivityFileBytes+1))
	if err != nil || len(data) > maxActivityFileBytes {
		return activityState{}, false
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return activityState{}, false
	}
	return st, true
}

func saveActivity(path string, st activityState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("telemetry: failed to encode activity: %w", err)
	}
	return writeTelemetryFile(path, append(data, '\n'), 0)
}

// removeActivity deletes the counting state and its lock file when telemetry
// is turned off. The lock file holds no data, so failing to remove it, such as
// while another process holds it, does not fail the opt-out.
func removeActivity() error {
	path, err := activityPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("telemetry: failed to remove activity: %w", err)
	}
	if err := os.Remove(path + ".lock"); err != nil && !errors.Is(err, os.ErrNotExist) {
		debugf("telemetry activity lock not removed: %v", err)
	}
	return nil
}
