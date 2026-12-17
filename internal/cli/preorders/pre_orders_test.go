package preorders

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func TestPreOrdersGetCommand_MissingApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersGetCommand(d)
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --app is missing, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: --app is required (or set ASC_APP_ID)\n")
}

func TestPreOrdersListCommand_MissingAvailability(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersListCommand(d)

	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --availability is missing, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: --availability is required\n")
}

func TestPreOrdersEnableCommand_MissingFlags(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "missing app", args: []string{"--territory", "USA", "--release-date", "2026-01-20"}, wantStderr: "Error: --app is required (or set ASC_APP_ID)\n"},
		{name: "missing territory", args: []string{"--app", "APP", "--release-date", "2026-01-20"}, wantStderr: "Error: --territory is required\n"},
		{name: "missing release date", args: []string{"--app", "APP", "--territory", "USA"}, wantStderr: "Error: --release-date is required\n"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, stdout, stderr := newTestDeps(nil)
			cmd := newPreOrdersEnableCommand(d)
			if err := cmd.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", err)
			}
			assertOutput(t, stdout, stderr, test.wantStderr)
		})
	}
}

func TestPreOrdersEnableCommand_InvalidDate(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersEnableCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--app", "APP", "--territory", "USA", "--release-date", "invalid"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if err == nil {
		t.Fatal("expected error for invalid release date")
	}
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp for invalid release date, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: pre-orders enable: --release-date must be in YYYY-MM-DD format\n")
}

func TestPreOrdersUpdateCommand_MissingID(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersUpdateCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--release-date", "2026-02-01"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --territory-availability is missing, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: --territory-availability is required\n")
}

func TestPreOrdersUpdateCommand_MissingAllAttributes(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersUpdateCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--territory-availability", "ta-1"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when no attributes are provided, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: at least one update flag is required (--release-date, --pre-order-enabled, --available)\n")
}

func TestPreOrdersUpdateCommand_InvalidDate(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersUpdateCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--territory-availability", "ta-1", "--release-date", "invalid"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if err == nil {
		t.Fatal("expected error for invalid release date")
	}
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp for invalid release date, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: pre-orders update: --release-date must be in YYYY-MM-DD format\n")
}

func TestPreOrdersDisableCommand_MissingID(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersDisableCommand(d)

	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --territory-availability is missing, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: --territory-availability is required\n")
}

func TestPreOrdersEndCommand_MissingIDs(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersEndCommand(d)

	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --territory-availability is missing, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: --territory-availability is required\n")
}

func TestPreOrdersEndCommand_RequiresConfirmationBeforeClient(t *testing.T) {
	clientRequested := false
	d, stdout, stderr := newTestDeps(func() (*asc.Client, error) {
		clientRequested = true
		return nil, errors.New("client must not be created")
	})

	cmd := newPreOrdersEndCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--territory-availability", "ta-1"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --confirm is missing, got %v", err)
	}
	if clientRequested {
		t.Fatal("expected missing confirmation to fail before client creation")
	}
	assertOutput(t, stdout, stderr, "Error: --confirm is required\n")
}

func TestPreOrdersCommand_DefaultOutputJSON(t *testing.T) {
	commands := []*struct {
		name string
		cmd  func(*shared.Deps) *ffcli.Command
	}{
		{"get", newPreOrdersGetCommand},
		{"list", newPreOrdersListCommand},
		{"enable", newPreOrdersEnableCommand},
		{"update", newPreOrdersUpdateCommand},
		{"disable", newPreOrdersDisableCommand},
		{"end", newPreOrdersEndCommand},
	}

	for _, tc := range commands {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _ := newTestDeps(nil)
			cmd := tc.cmd(d)
			f := cmd.FlagSet.Lookup("output")
			if f == nil {
				t.Fatal("expected --output flag to be defined")
				return
			}
			if f.DefValue != "json" {
				t.Errorf("expected --output default to be 'json', got %q", f.DefValue)
			}
		})
	}
}

func TestPreOrdersUpdateCommand_PreOrderEnabledAlone(t *testing.T) {
	d, stdout, stderr := newTestDeps(failingTransportClient(t))
	cmd := newPreOrdersUpdateCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--territory-availability", "ta-1", "--pre-order-enabled", "true"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if errors.Is(err, flag.ErrHelp) {
		t.Fatal("did not expect flag.ErrHelp when --pre-order-enabled is set")
	}
	if !errors.Is(err, errTestTransport) {
		t.Fatalf("expected the transport error, got %v", err)
	}
	assertOutput(t, stdout, stderr, "")
}

func TestPreOrdersUpdateCommand_AvailableAlone(t *testing.T) {
	d, stdout, stderr := newTestDeps(failingTransportClient(t))
	cmd := newPreOrdersUpdateCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--territory-availability", "ta-1", "--available", "false"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if errors.Is(err, flag.ErrHelp) {
		t.Fatal("did not expect flag.ErrHelp when --available is set")
	}
	if !errors.Is(err, errTestTransport) {
		t.Fatalf("expected the transport error, got %v", err)
	}
	assertOutput(t, stdout, stderr, "")
}

func TestPreOrdersUpdateCommand_DisablePreOrderRejectsReleaseDate(t *testing.T) {
	d, stdout, stderr := newTestDeps(nil)
	cmd := newPreOrdersUpdateCommand(d)

	if err := cmd.FlagSet.Parse([]string{
		"--territory-availability", "ta-1",
		"--pre-order-enabled", "false",
		"--release-date", "2026-06-01",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp for conflicting flags, got %v", err)
	}
	assertOutput(t, stdout, stderr, "Error: --release-date cannot be set when disabling pre-orders (releaseDate must be null)\n")
}

func TestPreOrdersUpdateCommand_DisablePreOrderAlone(t *testing.T) {
	d, stdout, stderr := newTestDeps(failingTransportClient(t))
	cmd := newPreOrdersUpdateCommand(d)

	if err := cmd.FlagSet.Parse([]string{
		"--territory-availability", "ta-1",
		"--pre-order-enabled", "false",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if errors.Is(err, flag.ErrHelp) {
		t.Fatal("did not expect flag.ErrHelp when --pre-order-enabled false is set")
	}
	if !errors.Is(err, errTestTransport) {
		t.Fatalf("expected the transport error, got %v", err)
	}
	assertOutput(t, stdout, stderr, "")
}

var errTestTransport = errors.New("test transport unavailable")

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errTestTransport
}

// failingTransportClient returns a client factory whose requests fail with
// errTestTransport without leaving the process.
func failingTransportClient(t *testing.T) func() (*asc.Client, error) {
	t.Helper()
	return transportClient(t, failingTransport{})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(req *http.Request, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func transportClient(t *testing.T, rt http.RoundTripper) func() (*asc.Client, error) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return func() (*asc.Client, error) {
		return asc.NewClientWithHTTPClient("KEY", "ISSUER", path, &http.Client{Transport: rt})
	}
}

func TestPreOrdersEnable_DeduplicatesTerritoriesAndPatchesConcurrentlyWithFreshTimeouts(t *testing.T) {
	synctest.Test(t, testPreOrdersEnable_DeduplicatesTerritoriesAndPatchesConcurrentlyWithFreshTimeouts)
}

func testPreOrdersEnable_DeduplicatesTerritoriesAndPatchesConcurrentlyWithFreshTimeouts(t *testing.T) {
	var (
		mu              sync.Mutex
		patchCounts     = make(map[string]int)
		inFlight        int
		maxInFlight     int
		allStarted      = make(chan struct{})
		closeAllStarted sync.Once
	)

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appAvailabilityV2":
			return jsonResponse(req, `{"data":{"type":"appAvailabilities","id":"availability-1","relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}},"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v2/appAvailabilities/availability-1/territoryAvailabilities":
			return jsonResponse(req, `{
				"data":[
					{"type":"territoryAvailabilities","id":"ta-us","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},
					{"type":"territoryAvailabilities","id":"ta-fr","relationships":{"territory":{"data":{"type":"territories","id":"FRA"}}}},
					{"type":"territoryAvailabilities","id":"ta-de","relationships":{"territory":{"data":{"type":"territories","id":"DEU"}}}}
				],
				"links":{"next":""}
			}`), nil
		case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/territoryAvailabilities/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/territoryAvailabilities/")
			mu.Lock()
			patchCounts[id]++
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			if inFlight >= 3 {
				closeAllStarted.Do(func() { close(allStarted) })
			}
			mu.Unlock()

			select {
			case <-allStarted:
			case <-req.Context().Done():
				mu.Lock()
				inFlight--
				mu.Unlock()
				return nil, req.Context().Err()
			}

			mu.Lock()
			inFlight--
			mu.Unlock()

			return jsonResponse(req, fmt.Sprintf(`{"data":{"type":"territoryAvailabilities","id":%q,"attributes":{"available":true,"preOrderEnabled":true,"releaseDate":"2026-06-01"}}}`, id)), nil
		default:
			return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		}
	})

	d, stdout, stderr := newTestDeps(transportClient(t, rt))
	var timeoutCalls atomic.Int32
	d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) {
		timeoutCalls.Add(1)
		return context.WithTimeout(ctx, 5*time.Second)
	}

	cmd := newPreOrdersEnableCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "app-1",
		"--territory", "US,United States,FRA,DEU,France,USA",
		"--release-date", "2026-06-01",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}

	if got := timeoutCalls.Load(); got != 4 {
		t.Fatalf("timeout calls = %d, want 4 (1 discovery + 3 fresh per-territory patches)", got)
	}

	mu.Lock()
	gotMaxInFlight := maxInFlight
	gotPatchCounts := make(map[string]int, len(patchCounts))
	for k, v := range patchCounts {
		gotPatchCounts[k] = v
	}
	mu.Unlock()

	if gotMaxInFlight != 3 {
		t.Fatalf("max concurrent patches = %d, want 3", gotMaxInFlight)
	}
	if len(gotPatchCounts) != 3 {
		t.Fatalf("patched territory count = %d, want 3 (%v)", len(gotPatchCounts), gotPatchCounts)
	}
	for _, id := range []string{"ta-us", "ta-fr", "ta-de"} {
		if gotPatchCounts[id] != 1 {
			t.Fatalf("patch count for %s = %d, want 1", id, gotPatchCounts[id])
		}
	}

	var resp asc.TerritoryAvailabilitiesResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode stdout JSON: %v", err)
	}
	wantIDs := []string{"ta-us", "ta-fr", "ta-de"}
	if len(resp.Data) != len(wantIDs) {
		t.Fatalf("response items = %d, want %d", len(resp.Data), len(wantIDs))
	}
	for i, wantID := range wantIDs {
		if resp.Data[i].ID != wantID {
			t.Fatalf("response item[%d].ID = %q, want %q", i, resp.Data[i].ID, wantID)
		}
	}
}

func TestPreOrdersEnable_PartialFailureReportsUpdatedAndFailedTerritories(t *testing.T) {
	errPatchFailed := errors.New("territory patch failed")

	runEnable := func(t *testing.T, failByID map[string]error) (string, error) {
		t.Helper()
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appAvailabilityV2":
				return jsonResponse(req, `{"data":{"type":"appAvailabilities","id":"availability-1","relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}},"links":{}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v2/appAvailabilities/availability-1/territoryAvailabilities":
				return jsonResponse(req, `{
					"data":[
						{"type":"territoryAvailabilities","id":"ta-us","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},
						{"type":"territoryAvailabilities","id":"ta-fr","relationships":{"territory":{"data":{"type":"territories","id":"FRA"}}}},
						{"type":"territoryAvailabilities","id":"ta-de","relationships":{"territory":{"data":{"type":"territories","id":"DEU"}}}}
					],
					"links":{"next":""}
				}`), nil
			case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/territoryAvailabilities/"):
				id := strings.TrimPrefix(req.URL.Path, "/v1/territoryAvailabilities/")
				if err := failByID[id]; err != nil {
					return nil, err
				}
				if id == "ta-us" {
					// Finish the first territory last so completion order differs from input order.
					time.Sleep(time.Second)
				}
				return jsonResponse(req, fmt.Sprintf(`{"data":{"type":"territoryAvailabilities","id":%q,"attributes":{"available":true,"preOrderEnabled":true,"releaseDate":"2026-06-01"}}}`, id)), nil
			default:
				return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			}
		})

		d, stdout, _ := newTestDeps(transportClient(t, rt))
		cmd := newPreOrdersEnableCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--app", "app-1",
			"--territory", "US,FRA,DEU",
			"--release-date", "2026-06-01",
		}); err != nil {
			t.Fatalf("failed to parse flags: %v", err)
		}
		err := cmd.Exec(context.Background(), []string{})
		return stdout.String(), err
	}
	runCase := func(t *testing.T, failByID map[string]error) (stdout string, err error) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) { stdout, err = runEnable(t, failByID) })
		return stdout, err
	}

	t.Run("reports updated and failed territories", func(t *testing.T) {
		stdout, err := runCase(t, map[string]error{"ta-fr": errPatchFailed})
		if err == nil {
			t.Fatal("expected partial failure error, got nil")
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty on failure", stdout)
		}
		if !errors.Is(err, errPatchFailed) {
			t.Fatalf("expected error to wrap %v, got %v", errPatchFailed, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "updated 2 territories (USA, DEU)") {
			t.Fatalf("error %q missing updated territories summary", msg)
		}
		if !strings.Contains(msg, "failed 1 territories (FRA:") {
			t.Fatalf("error %q missing failed territories summary", msg)
		}
	})

	t.Run("preserves read-only refusal cause", func(t *testing.T) {
		stdout, err := runCase(t, map[string]error{
			"ta-fr": errPatchFailed,
			"ta-de": readonly.ErrRefused,
		})
		if err == nil {
			t.Fatal("expected partial failure error, got nil")
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty on failure", stdout)
		}
		if !errors.Is(err, readonly.ErrRefused) {
			t.Fatalf("expected error to preserve readonly.ErrRefused, got %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "updated 1 territories (USA)") {
			t.Fatalf("error %q missing updated territory summary", msg)
		}
		if !strings.Contains(msg, "failed 2 territories (FRA:") || !strings.Contains(msg, "DEU:") {
			t.Fatalf("error %q missing failed territories summary", msg)
		}
	})
}

func newTestDeps(client func() (*asc.Client, error)) (*shared.Deps, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	return &shared.Deps{
		Client:    client,
		IO:        &shared.IO{Out: &stdout, ErrOut: &stderr},
		Timeout:   shared.ContextWithTimeout,
		LookupEnv: os.LookupEnv,
	}, &stdout, &stderr
}

func assertOutput(t *testing.T, stdout, stderr *bytes.Buffer, wantStderr string) {
	t.Helper()
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	if got := stderr.String(); got != wantStderr {
		t.Fatalf("stderr = %q, want %q", got, wantStderr)
	}
}

func TestPreOrdersCommand_FlagDefinitions(t *testing.T) {
	d, _, _ := newTestDeps(nil)
	getCmd := newPreOrdersGetCommand(d)
	for _, name := range []string{"app", "output", "pretty"} {
		if getCmd.FlagSet.Lookup(name) == nil {
			t.Errorf("get: expected flag --%s to be defined", name)
		}
	}

	listCmd := newPreOrdersListCommand(d)
	for _, name := range []string{"availability", "output", "pretty"} {
		if listCmd.FlagSet.Lookup(name) == nil {
			t.Errorf("list: expected flag --%s to be defined", name)
		}
	}

	enableCmd := newPreOrdersEnableCommand(d)
	for _, name := range []string{"app", "territory", "release-date", "output", "pretty"} {
		if enableCmd.FlagSet.Lookup(name) == nil {
			t.Errorf("enable: expected flag --%s to be defined", name)
		}
	}
	if enableCmd.FlagSet.Lookup("available-in-new-territories") != nil {
		t.Error("enable: removed --available-in-new-territories flag should not be defined")
	}

	updateCmd := newPreOrdersUpdateCommand(d)
	for _, name := range []string{"territory-availability", "release-date", "pre-order-enabled", "available", "output", "pretty"} {
		if updateCmd.FlagSet.Lookup(name) == nil {
			t.Errorf("update: expected flag --%s to be defined", name)
		}
	}

	disableCmd := newPreOrdersDisableCommand(d)
	for _, name := range []string{"territory-availability", "output", "pretty"} {
		if disableCmd.FlagSet.Lookup(name) == nil {
			t.Errorf("disable: expected flag --%s to be defined", name)
		}
	}

	endCmd := newPreOrdersEndCommand(d)
	for _, name := range []string{"territory-availability", "confirm", "output", "pretty"} {
		if endCmd.FlagSet.Lookup(name) == nil {
			t.Errorf("end: expected flag --%s to be defined", name)
		}
	}
}
