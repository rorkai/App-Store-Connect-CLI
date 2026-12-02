package telemetry

import (
	"errors"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func setActivityDay(t *testing.T, day string) {
	t.Helper()
	at, err := time.Parse(time.DateOnly, day)
	if err != nil {
		t.Fatal(err)
	}
	original := activityClock
	activityClock = func() time.Time { return at.Add(23 * time.Hour) }
	t.Cleanup(func() { activityClock = original })
}

func mustActivityPath(t *testing.T) string {
	t.Helper()
	path, err := activityPath()
	if err != nil {
		t.Fatalf("activityPath() error = %v", err)
	}
	return path
}

func assertMarkers(t *testing.T, index int, firstRun, todayOnVersion, onVersion, todayForOutcome bool) {
	t.Helper()
	wire := spooledWire(t, index)
	want := map[string]any{
		"schema_version":          float64(10),
		"install_id":              nil,
		"first_run":               firstRun,
		"first_today_on_version":  todayOnVersion,
		"first_on_version":        onVersion,
		"first_today_for_outcome": todayForOutcome,
	}
	for key, value := range want {
		if wire[key] != value {
			t.Fatalf("event %d %s = %v, want %v (event %v)", index, key, wire[key], value, wire)
		}
	}
}

func emitLeaf(commandPath, version string) {
	EmitWithContext(commandPath, version, time.Millisecond, 0, EventContext{InvocationShape: InvocationShapeLeaf})
}

func TestEmitCountsUpgradesAndDailyActivityWithoutAnIdentifier(t *testing.T) {
	enableTelemetryForTest(t)
	captureNotice(t)
	if _, _, err := markNoticeShown(); err != nil {
		t.Fatalf("markNoticeShown() error = %v", err)
	}
	setActivityDay(t, "2026-12-01")

	emitLeaf("asc builds list", "7.10.0")
	emitLeaf("asc builds list", "7.10.0")
	emitLeaf("asc apps list", "7.10.0")
	setActivityDay(t, "2026-12-02")
	emitLeaf("asc builds list", "7.10.0")
	emitLeaf("asc builds list", "7.11.0 (commit: abc1234, date: 2026-12-02T00:00:00Z)")

	assertMarkers(t, 0, false, true, true, true)
	assertMarkers(t, 1, false, false, false, false)
	assertMarkers(t, 2, false, false, false, true)
	assertMarkers(t, 3, false, true, false, true)
	assertMarkers(t, 4, false, true, true, false)

	got, _ := loadActivity(mustActivityPath(t))
	want := activityState{
		Day:           "2026-12-02",
		Versions:      []string{"7.10.0", "7.11.0"},
		TodayVersions: []string{"7.10.0", "7.11.0"},
		TodayOutcomes: []string{"asc builds list|success"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("activity = %+v, want only versions and today's pairs %+v", got, want)
	}
	if runtime.GOOS != "windows" {
		if mode := statMode(t, mustActivityPath(t)); mode != 0o600 {
			t.Fatalf("activity mode = %v, want 0600", mode)
		}
	}
}

func TestEmitCountsANewInstallAsFirstRunNotAnUpgrade(t *testing.T) {
	enableTelemetryForTest(t)
	captureNotice(t)
	setActivityDay(t, "2026-12-01")

	emitLeaf("asc builds list", "7.10.0")

	assertMarkers(t, 0, true, true, false, true)
}

func TestEmitWritesNoActivityWhenTelemetryIsOffOrNotLocal(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T)
		spool bool
	}{
		{name: "telemetry disable", setup: func(t *testing.T) {
			if err := SetEnabled(false); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "DO_NOT_TRACK", setup: func(t *testing.T) { t.Setenv("DO_NOT_TRACK", "1") }},
		{name: "--no-telemetry", setup: func(t *testing.T) {
			SetProcessOptOut(true)
			t.Cleanup(func() { SetProcessOptOut(false) })
		}},
		{name: "CI", setup: func(t *testing.T) { t.Setenv("CI", "true") }, spool: true},
		{name: "ephemeral", setup: func(t *testing.T) { t.Setenv("ASC_TELEMETRY_EPHEMERAL", "1") }, spool: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			enableTelemetryForTest(t)
			captureNotice(t)
			tt.setup(t)

			emitLeaf("asc builds list", "7.10.0")

			if _, err := os.Stat(mustActivityPath(t)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("activity stat error = %v, want not exist", err)
			}
			if !tt.spool {
				if records := readDefaultSpool(t); len(records) != 0 {
					t.Fatalf("spool records = %d, want none", len(records))
				}
				return
			}
			assertMarkers(t, 0, false, false, false, false)
		})
	}
}

func TestDisableDeletesActivity(t *testing.T) {
	enableTelemetryForTest(t)
	captureNotice(t)
	emitLeaf("asc builds list", "7.10.0")
	path := mustActivityPath(t)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("activity stat error = %v, want a file before disable", err)
	}

	if err := SetEnabled(false); err != nil {
		t.Fatalf("SetEnabled(false) error = %v", err)
	}

	for _, leftover := range []string{path, path + ".lock"} {
		if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s stat error = %v, want deleted by disable", leftover, err)
		}
	}
}

func TestRecordActivityDoesNotCountAnUpgradeFromADamagedFile(t *testing.T) {
	for _, tt := range []struct {
		name string
		data []byte
	}{
		{name: "corrupt", data: []byte("{not json")},
		{name: "oversized", data: []byte(`{"versions":["` + strings.Repeat("x", maxActivityFileBytes) + `"]}`)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setTelemetryTestHome(t)
			setActivityDay(t, "2026-12-01")
			path := mustActivityPath(t)
			if err := writeTelemetryFile(path, tt.data, 0); err != nil {
				t.Fatal(err)
			}

			got := recordActivity("7.10.0", "asc builds list", OutcomeSuccess, true)

			want := countingMarkers{firstTodayOnVersion: true, firstTodayForOutcome: true}
			if got != want {
				t.Fatalf("markers = %+v, want %+v", got, want)
			}
			if st, _ := loadActivity(path); !reflect.DeepEqual(st.Versions, []string{"7.10.0"}) {
				t.Fatalf("activity = %+v, want the damaged file replaced", st)
			}
		})
	}
}

func TestRecordActivityWithLockHeldCountsWithoutWriting(t *testing.T) {
	setTelemetryTestHome(t)
	setActivityDay(t, "2026-12-01")
	original := activityLockWait
	activityLockWait = 0
	t.Cleanup(func() { activityLockWait = original })
	path := mustActivityPath(t)
	unlock, err := lockTelemetryFile(path, 0, "activity")
	if err != nil {
		t.Fatalf("lock activity: %v", err)
	}
	defer unlock()

	got := recordActivity("7.10.0", "asc builds list", OutcomeSuccess, true)

	want := countingMarkers{firstTodayOnVersion: true, firstOnVersion: true, firstTodayForOutcome: true}
	if got != want {
		t.Fatalf("markers = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("activity stat error = %v, want nothing written while locked", err)
	}
}

func TestRecordActivityConcurrentWritersKeepOneValidState(t *testing.T) {
	setTelemetryTestHome(t)
	setActivityDay(t, "2026-12-01")
	outcomes := []OutcomeKind{OutcomeSuccess, OutcomeUsageError, OutcomeNotFound, OutcomeAuthError}

	const writers = 16
	results := make([]countingMarkers, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			results[i] = recordActivity("7.10.0", "asc builds list", outcomes[i%len(outcomes)], false)
		})
	}
	wg.Wait()

	firstToday := 0
	for _, markers := range results {
		if markers.firstTodayOnVersion {
			firstToday++
		}
	}
	if firstToday == 0 {
		t.Fatal("no writer marked the first event of the day")
	}
	st, _ := loadActivity(mustActivityPath(t))
	if st.Day != "2026-12-01" || !reflect.DeepEqual(st.Versions, []string{"7.10.0"}) ||
		!reflect.DeepEqual(st.TodayVersions, []string{"7.10.0"}) {
		t.Fatalf("activity = %+v, want one version recorded once", st)
	}
	seen := map[string]int{}
	for _, pair := range st.TodayOutcomes {
		seen[pair]++
	}
	for pair, count := range seen {
		if count != 1 {
			t.Fatalf("pair %q recorded %d times, want once", pair, count)
		}
	}
}
