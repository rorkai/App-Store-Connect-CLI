package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func TestVersionInfoString(t *testing.T) {
	prevVersion, prevCommit, prevDate := version, commit, date
	t.Cleanup(func() {
		version = prevVersion
		commit = prevCommit
		date = prevDate
	})

	version = "v1.2.3"
	commit = "abc123"
	date = "2026-02-10T00:00:00Z"

	got := versionInfoString()
	if !strings.Contains(got, "v1.2.3") || !strings.Contains(got, "abc123") || !strings.Contains(got, "2026-02-10T00:00:00Z") {
		t.Fatalf("unexpected version info string: %q", got)
	}
}

func TestRunVersionFlagReturnsSuccess(t *testing.T) {
	code := run([]string{"--version"})
	if code != cmd.ExitSuccess {
		t.Fatalf("expected exit success (%d), got %d", cmd.ExitSuccess, code)
	}
}

// Web sessions, StoreKit and media downloads use the default transport. Without
// the check, a request on a connection that stopped answering waits for minutes.
func TestRunChecksDefaultTransportConnections(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	transport := original.(*http.Transport).Clone()
	http.DefaultTransport = transport

	run([]string{"--version"})
	if transport.HTTP2 == nil || transport.HTTP2.SendPingTimeout <= 0 {
		t.Fatalf("default transport HTTP2 settings = %+v, want idle connections checked", transport.HTTP2)
	}
}

func TestRunHandlesInternalTelemetryWorkerBeforeCLI(t *testing.T) {
	t.Setenv("ASC_INTERNAL_TELEMETRY_WORKER", "1")
	t.Setenv("HOME", t.TempDir())

	code := run([]string{"--asc-internal-telemetry-worker"})
	if code != cmd.ExitSuccess {
		t.Fatalf("internal telemetry worker exit code = %d, want %d", code, cmd.ExitSuccess)
	}
}
