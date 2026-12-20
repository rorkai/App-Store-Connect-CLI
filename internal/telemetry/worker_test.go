package telemetry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func flushSpool(store spoolStore, deliver eventSender) error {
	return flushSpoolWhileEnabled(store, deliver, func() (bool, error) { return true, nil })
}

func TestFlushSpoolRemovesSuccessfullyDeliveredEvents(t *testing.T) {
	store := testSpoolStore(filepath.Join(t.TempDir(), spoolFileName))
	for _, id := range []string{"event-01", "event-02"} {
		if err := store.append(testSpoolRecord(id)); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}

	var delivered []string
	err := flushSpool(store, func(event Event, endpoint string) error {
		delivered = append(delivered, event.EventID+"@"+endpoint)
		return nil
	})
	if err != nil {
		t.Fatalf("flushSpool() error = %v", err)
	}
	if len(delivered) != 2 {
		t.Fatalf("delivered events = %v, want 2", delivered)
	}
	assertSpoolEventIDs(t, store)
}

func TestFlushSpoolRetainsOnlyFailedEndpointRecords(t *testing.T) {
	const (
		live = "https://live.example.test/events"
		dead = "https://dead.example.test/events"
		down = "https://down.example.test/events"
	)
	tests := []struct {
		name         string
		records      []spoolRecord
		failing      map[string]bool
		wantAttempts int
		wantKept     []string
	}{
		{
			name:         "transient failure keeps the record and the endpoint's later records",
			records:      endpointSpoolRecords(live, "event-", 3),
			failing:      map[string]bool{"event-01": true},
			wantAttempts: 2,
			wantKept:     []string{"event-01", "event-02"},
		},
		{
			name:         "unreachable endpoint does not block newer events for other endpoints",
			records:      append(endpointSpoolRecords(dead, "dead-", 20), endpointSpoolRecords(live, "live-", 1)...),
			failing:      map[string]bool{dead: true},
			wantAttempts: 2,
			wantKept:     endpointSpoolEventIDs("dead-", 20),
		},
		{
			name:         "every endpoint failing makes one attempt per endpoint",
			records:      append(endpointSpoolRecords(dead, "dead-", 20), endpointSpoolRecords(down, "down-", 20)...),
			failing:      map[string]bool{dead: true, down: true},
			wantAttempts: 2,
			wantKept:     append(endpointSpoolEventIDs("dead-", 20), endpointSpoolEventIDs("down-", 20)...),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := testSpoolStore(filepath.Join(t.TempDir(), spoolFileName))
			for _, record := range test.records {
				if err := store.append(record); err != nil {
					t.Fatalf("append %s: %v", record.Event.EventID, err)
				}
			}

			attempts := 0
			err := flushSpool(store, func(event Event, endpoint string) error {
				attempts++
				if test.failing[event.EventID] || test.failing[endpoint] {
					return errors.New("endpoint unavailable")
				}
				return nil
			})
			if err != nil {
				t.Fatalf("flushSpool() error = %v", err)
			}
			if attempts != test.wantAttempts {
				t.Fatalf("delivery attempts = %d, want %d", attempts, test.wantAttempts)
			}
			assertSpoolEventIDs(t, store, test.wantKept...)
		})
	}
}

func endpointSpoolRecords(endpoint, prefix string, count int) []spoolRecord {
	records := make([]spoolRecord, 0, count)
	for _, id := range endpointSpoolEventIDs(prefix, count) {
		record := testSpoolRecord(id)
		record.Endpoint = endpoint
		records = append(records, record)
	}
	return records
}

func endpointSpoolEventIDs(prefix string, count int) []string {
	ids := make([]string, 0, count)
	for i := range count {
		ids = append(ids, fmt.Sprintf("%s%02d", prefix, i))
	}
	return ids
}

func TestFlushSpoolDoesNotRetryPermanentCollectorRejections(t *testing.T) {
	store := testSpoolStore(filepath.Join(t.TempDir(), spoolFileName))
	for _, id := range []string{"permanent", "accepted", "retryable"} {
		if err := store.append(testSpoolRecord(id)); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}

	var firstAttempt []string
	err := flushSpool(store, func(event Event, _ string) error {
		firstAttempt = append(firstAttempt, event.EventID)
		switch event.EventID {
		case "permanent":
			return &permanentDeliveryError{statusCode: 400}
		case "retryable":
			return errors.New("endpoint unavailable")
		default:
			return nil
		}
	})
	if err != nil {
		t.Fatalf("first flushSpool() error = %v", err)
	}
	if len(firstAttempt) != 3 {
		t.Fatalf("first-attempt events = %v, want all three records", firstAttempt)
	}
	assertSpoolEventIDs(t, store, "retryable")

	var secondAttempt []string
	err = flushSpool(store, func(event Event, _ string) error {
		secondAttempt = append(secondAttempt, event.EventID)
		return nil
	})
	if err != nil {
		t.Fatalf("second flushSpool() error = %v", err)
	}
	if len(secondAttempt) != 1 || secondAttempt[0] != "retryable" {
		t.Fatalf("second-attempt events = %v, want only retryable record", secondAttempt)
	}
	assertSpoolEventIDs(t, store)
}

func TestMaintenanceWorkerDeduplicatesActiveFlushes(t *testing.T) {
	clearContextEnv(t)
	clearTelemetryOptOutEnv(t)
	setTelemetryTestHome(t)
	store := testSpoolStore(filepath.Join(t.TempDir(), spoolFileName))
	if err := store.append(testSpoolRecord("event-01")); err != nil {
		t.Fatalf("append event: %v", err)
	}
	workerPath := filepath.Join(t.TempDir(), "telemetry-worker")

	entered := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	var deliveries atomic.Int32
	deliver := func(event Event, _ string) error {
		if event.EventID == "" {
			return errors.New("missing event ID")
		}
		if deliveries.Add(1) == 1 {
			close(entered)
		}
		<-release
		return nil
	}
	go func() {
		firstDone <- runMaintenanceWorker(workerPath, store, deliver)
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first worker did not begin delivery")
	}
	if err := runMaintenanceWorker(workerPath, store, deliver); err != nil {
		t.Fatalf("duplicate worker error = %v", err)
	}
	if got := deliveries.Load(); got != 1 {
		t.Fatalf("deliveries while first worker active = %d, want 1", got)
	}

	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first worker error = %v", err)
	}
}

func TestMaintenanceWorkerWaitsForPreviousWorkerHandoff(t *testing.T) {
	synctest.Test(t, testMaintenanceWorkerWaitsForPreviousWorkerHandoff)
}

func testMaintenanceWorkerWaitsForPreviousWorkerHandoff(t *testing.T) {
	clearContextEnv(t)
	clearTelemetryOptOutEnv(t)
	setTelemetryTestHome(t)
	store := testSpoolStore(filepath.Join(t.TempDir(), spoolFileName))
	if err := store.append(testSpoolRecord("event-01")); err != nil {
		t.Fatalf("append event: %v", err)
	}
	workerPath := filepath.Join(t.TempDir(), "telemetry-worker")
	unlock, err := lockTelemetryFile(workerPath, 0, "worker")
	if err != nil {
		t.Fatalf("lock active worker: %v", err)
	}

	delivered := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- runMaintenanceWorker(workerPath, store, func(Event, string) error {
			delivered <- struct{}{}
			return nil
		})
	}()
	select {
	case <-delivered:
		unlock()
		t.Fatal("handoff worker delivered before active worker released lock")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()

	select {
	case <-delivered:
	case <-time.After(time.Second):
		t.Fatal("handoff worker did not flush after active worker released lock")
	}
	if err := <-done; err != nil {
		t.Fatalf("handoff worker error = %v", err)
	}
}

func TestMaintenanceWorkerPurgesQueueWhenEnvironmentOptsOut(t *testing.T) {
	clearContextEnv(t)
	setTelemetryTestHome(t)
	store, err := defaultSpoolStore()
	if err != nil {
		t.Fatalf("defaultSpoolStore() error = %v", err)
	}
	if err := store.append(testSpoolRecord("event-01")); err != nil {
		t.Fatalf("append event: %v", err)
	}
	t.Setenv("ASC_TELEMETRY_DISABLED", "1")

	err = runMaintenanceWorker(filepath.Join(filepath.Dir(store.path), "telemetry-worker"), store, func(Event, string) error {
		t.Fatal("worker delivered an event after opt-out")
		return nil
	})
	if err != nil {
		t.Fatalf("runMaintenanceWorker() error = %v", err)
	}
	if _, err := os.Stat(store.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool stat error = %v, want not exist after opt-out", err)
	}
}

func TestSetEnabledFalsePurgesQueuedEvents(t *testing.T) {
	clearContextEnv(t)
	setTelemetryTestHome(t)
	store, err := defaultSpoolStore()
	if err != nil {
		t.Fatalf("defaultSpoolStore() error = %v", err)
	}
	if err := store.append(testSpoolRecord("event-01")); err != nil {
		t.Fatalf("append event: %v", err)
	}
	crashTempPath := store.path + ".crash.tmp"
	if err := os.WriteFile(crashTempPath, []byte("queued telemetry"), 0o600); err != nil {
		t.Fatalf("write abandoned temp file: %v", err)
	}

	if err := SetEnabled(false); err != nil {
		t.Fatalf("SetEnabled(false) error = %v", err)
	}
	if _, err := os.Stat(store.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool stat error = %v, want not exist after disable", err)
	}
	if _, err := os.Stat(crashTempPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("crash temp stat error = %v, want not exist after disable", err)
	}
}

func TestInternalWorkerInvocationRequiresMarker(t *testing.T) {
	t.Setenv(internalWorkerEnvVar, "")
	if isMaintenanceWorkerInvocation([]string{internalWorkerArg}) {
		t.Fatal("worker argument was accepted without internal marker")
	}
	t.Setenv(internalWorkerEnvVar, "1")
	if !isMaintenanceWorkerInvocation([]string{internalWorkerArg}) {
		t.Fatal("worker argument and marker were not recognized")
	}
	if isMaintenanceWorkerInvocation([]string{internalWorkerArg, "extra"}) {
		t.Fatal("worker invocation accepted extra arguments")
	}
}

func TestMaintenanceWorkerEnvironmentFiltersWebSession(t *testing.T) {
	environment := maintenanceWorkerEnvironment([]string{
		"ASC_WEB_SESSION=super-secret-token",
		"asc_web_session=case-variant-secret",
		"ASC_WEB_BROKER_TOKEN=broker-secret",
		"ASC_PRIVATE_KEY=pem-secret",
		"ASC_BEARER_TOKEN=jwt-secret",
		"ASC_KEY_ID=key-123",
		"ASC_STOREKIT_PRIVATE_KEY=sk-secret",
		"ASC_TELEMETRY_DEBUG=1",
		"PATH=/usr/bin",
	})

	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		if isSensitiveTelemetryWorkerEnvKey(name) {
			t.Fatalf("maintenance worker environment leaked sensitive var: %q", entry)
		}
	}
	if !slicesContains(environment, "ASC_TELEMETRY_DEBUG=1") {
		t.Fatalf("expected non-sensitive ASC_TELEMETRY_DEBUG to be preserved: %v", environment)
	}
	if got, want := environment[len(environment)-1], internalWorkerEnvVar+"=1"; got != want {
		t.Fatalf("maintenance worker marker = %q, want %q", got, want)
	}
}

func TestMaintenanceWorkerEnvironmentDisablesHeadlessLinuxDBus(t *testing.T) {
	tests := []struct {
		name               string
		goos               string
		env                []string
		wantDBus           string
		wantDBusPresent    bool
		wantKWallet        string
		wantKWalletPresent bool
	}{
		{
			name:               "linux unset injects disabled dbus and kwallet",
			goos:               "linux",
			env:                []string{"PATH=/usr/bin"},
			wantDBus:           "disabled:",
			wantDBusPresent:    true,
			wantKWallet:        "1",
			wantKWalletPresent: true,
		},
		{
			name:               "linux empty replaces with disabled dbus and kwallet",
			goos:               "linux",
			env:                []string{"PATH=/usr/bin", "DBUS_SESSION_BUS_ADDRESS=", "DISABLE_KWALLET="},
			wantDBus:           "disabled:",
			wantDBusPresent:    true,
			wantKWallet:        "1",
			wantKWalletPresent: true,
		},
		{
			name:               "linux autolaunch replaces with disabled dbus",
			goos:               "linux",
			env:                []string{"PATH=/usr/bin", "DBUS_SESSION_BUS_ADDRESS=autolaunch:"},
			wantDBus:           "disabled:",
			wantDBusPresent:    true,
			wantKWallet:        "1",
			wantKWalletPresent: true,
		},
		{
			name:               "linux preserves existing session bus address",
			goos:               "linux",
			env:                []string{"PATH=/usr/bin", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"},
			wantDBus:           "unix:path=/run/user/1000/bus",
			wantDBusPresent:    true,
			wantKWallet:        "1",
			wantKWalletPresent: true,
		},
		{
			name:               "linux preserves existing disable kwallet value",
			goos:               "linux",
			env:                []string{"PATH=/usr/bin", "DISABLE_KWALLET=0"},
			wantDBus:           "disabled:",
			wantDBusPresent:    true,
			wantKWallet:        "0",
			wantKWalletPresent: true,
		},
		{
			name:               "darwin does not inject dbus or kwallet vars",
			goos:               "darwin",
			env:                []string{"PATH=/usr/bin"},
			wantDBusPresent:    false,
			wantKWalletPresent: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := maintenanceWorkerEnvironmentForOS(test.env, test.goos)

			dbusVal, dbusOK := lookupEnvironmentValue(got, dbusSessionBusEnvVar)
			if dbusOK != test.wantDBusPresent || dbusVal != test.wantDBus {
				t.Fatalf("DBUS_SESSION_BUS_ADDRESS = (%q, %v), want (%q, %v) in %v", dbusVal, dbusOK, test.wantDBus, test.wantDBusPresent, got)
			}
			kwalletVal, kwalletOK := lookupEnvironmentValue(got, disableKWalletEnvVar)
			if kwalletOK != test.wantKWalletPresent || kwalletVal != test.wantKWallet {
				t.Fatalf("DISABLE_KWALLET = (%q, %v), want (%q, %v) in %v", kwalletVal, kwalletOK, test.wantKWallet, test.wantKWalletPresent, got)
			}
			if last, want := got[len(got)-1], internalWorkerEnvVar+"=1"; last != want {
				t.Fatalf("maintenance worker marker = %q, want %q", last, want)
			}
		})
	}
}

func slicesContains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// clearTelemetryOptOutEnv removes the environment opt-outs for tests that need
// the worker to deliver events, so they pass even when the invoking shell sets
// ASC_TELEMETRY_DISABLED or DO_NOT_TRACK.
func clearTelemetryOptOutEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ASC_TELEMETRY_DISABLED", "")
	t.Setenv("DO_NOT_TRACK", "")
}
