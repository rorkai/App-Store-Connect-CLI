package updatenotice

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

type releaseServer struct {
	*httptest.Server
	requests atomic.Int32
}

func newReleaseServer(t *testing.T, handler http.HandlerFunc) *releaseServer {
	t.Helper()
	server := &releaseServer{}
	server.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.requests.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func redirectTo(tag string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/rorkai/App-Store-Connect-CLI/releases/tag/"+tag, http.StatusFound)
	}
}

type testRun struct {
	cfg    Config
	now    time.Time
	stderr *bytes.Buffer
}

func newTestRun(t *testing.T, server *releaseServer) *testRun {
	t.Helper()
	run := &testRun{
		now:    time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
		stderr: &bytes.Buffer{},
	}
	run.cfg = Config{
		Version:     "7.18.0",
		Runtime:     telemetry.RuntimeLocal,
		Source:      telemetry.SourceClaudeCode,
		Getenv:      func(string) string { return "" },
		StatePath:   filepath.Join(t.TempDir(), ".asc", "update-check.json"),
		LatestURL:   server.URL + "/rorkai/App-Store-Connect-CLI/releases/latest",
		Transport:   server.Client().Transport,
		Now:         func() time.Time { return run.now },
		Timeout:     time.Minute,
		Stderr:      run.stderr,
		UpgradeHint: "Upgrade with: brew upgrade asc",
	}
	return run
}

// command starts a check, lets an in-flight request finish as a command
// that outlives it would, and ends the command.
func (r *testRun) command() string {
	r.stderr.Reset()
	check := Start(r.cfg)
	if check != nil && check.done != nil {
		<-check.done
	}
	check.Finish()
	return r.stderr.String()
}

func TestNoticeNamesBothVersionsAndRepeatsOnlyAfterADay(t *testing.T) {
	server := newReleaseServer(t, redirectTo("7.22.0"))
	run := newTestRun(t, server)

	first := run.command()
	want := "asc 7.22.0 is available; you are running 7.18.0.\nUpgrade with: brew upgrade asc\nSet ASC_NO_UPDATE_NOTICE=1 to hide this notice.\n"
	if first != want {
		t.Fatalf("first run stderr = %q, want %q", first, want)
	}

	run.now = run.now.Add(23 * time.Hour)
	if got := run.command(); got != "" {
		t.Fatalf("stderr within a day = %q, want no notice", got)
	}
	if got := server.requests.Load(); got != 1 {
		t.Fatalf("requests within a day = %d, want 1", got)
	}

	run.now = run.now.Add(2 * time.Hour)
	if got := run.command(); got != want {
		t.Fatalf("stderr after a day = %q, want %q", got, want)
	}
	if got := server.requests.Load(); got != 2 {
		t.Fatalf("requests after a day = %d, want 2", got)
	}
}

func TestFailedCheckIsNotRetriedWithinADay(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"server error", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }},
		{"no redirect", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }},
		{"tag is not a release version", redirectTo("nightly")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newReleaseServer(t, tt.handler)
			run := newTestRun(t, server)

			if got := run.command(); got != "" {
				t.Fatalf("stderr after failed check = %q, want nothing", got)
			}
			run.now = run.now.Add(23 * time.Hour)
			if got := run.command(); got != "" {
				t.Fatalf("stderr on second run = %q, want nothing", got)
			}
			if got := server.requests.Load(); got != 1 {
				t.Fatalf("requests = %d, want 1 attempt per day", got)
			}
		})
	}
}

func TestCommandEndCancelsCheckWithoutWaiting(t *testing.T) {
	arrived := make(chan struct{})
	cancelled := make(chan struct{})
	var calls atomic.Int32
	server := newReleaseServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			redirectTo("7.22.0")(w, r)
			return
		}
		close(arrived)
		<-r.Context().Done()
		close(cancelled)
	})
	run := newTestRun(t, server)

	check := Start(run.cfg)
	if check == nil || check.done == nil {
		t.Fatal("Start() began no check, want one in flight")
	}
	<-arrived
	check.Finish()
	<-cancelled
	if got := run.stderr.String(); got != "" {
		t.Fatalf("stderr after cancelled check = %q, want nothing", got)
	}

	if got := run.command(); !strings.Contains(got, "asc 7.22.0 is available") {
		t.Fatalf("next run stderr = %q, want the check retried and the notice printed", got)
	}
}

func TestOnlyANewerReleaseIsNewer(t *testing.T) {
	tests := []struct {
		latest, running string
		want            bool
	}{
		{"7.10.0", "7.9.0", true},
		{"8.0.0", "7.99.99", true},
		{"7.9.1", "7.9.0", true},
		{"7.9.0", "7.10.0", false},
		{"7.18.0", "7.18.0", false},
		{"7.22", "7.18.0", false},
		{"7.22.0-beta", "7.18.0", false},
		{"v7.22.0", "7.18.0", false},
		{"", "7.18.0", false},
	}
	for _, tt := range tests {
		if got := isNewer(tt.latest, tt.running); got != tt.want {
			t.Errorf("isNewer(%q, %q) = %v, want %v", tt.latest, tt.running, got, tt.want)
		}
	}
}

func TestUpgradeHintFollowsInstallMethod(t *testing.T) {
	tests := []struct {
		executable, goos, want string
	}{
		{"/opt/homebrew/Cellar/asc/7.18.0/bin/asc", "darwin", "Upgrade with: brew upgrade asc"},
		{"/home/linuxbrew/.linuxbrew/Cellar/asc/7.18.0/bin/asc", "linux", "Upgrade with: brew upgrade asc"},
		{"/Users/someone/.local/bin/asc", "darwin", "Upgrade with: curl -fsSL https://asccli.sh/install | bash"},
		{`C:\Tools\asc.exe`, "windows", "Download it from https://github.com/rorkai/App-Store-Connect-CLI/releases/latest"},
	}
	for _, tt := range tests {
		if got := UpgradeHint(tt.executable, tt.goos); got != tt.want {
			t.Errorf("UpgradeHint(%q, %q) = %q, want %q", tt.executable, tt.goos, got, tt.want)
		}
	}
}
