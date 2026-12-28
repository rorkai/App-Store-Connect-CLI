package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSandboxViewByEmailStopsOnRepeatedNextURL(t *testing.T) {
	const repeatedNext = "https://api.appstoreconnect.apple.com/v2/sandboxTesters?cursor=repeat"
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v2/sandboxTesters", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":"`+repeatedNext+`"}}`))
	reg.Register(asctest.GET("/v2/sandboxTesters", "cursor=repeat"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":"`+repeatedNext+`"}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "sandbox", "view", "--email", "tester@example.com")
	if code == 0 {
		t.Fatal("expected repeated pagination failure")
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if requests := len(reg.Requests()); requests != 2 {
		t.Fatalf("expected repeated next URL to stop before third request, got %d", requests)
	}
	if !strings.Contains(stderr, "detected repeated pagination URL") {
		t.Fatalf("expected repeated pagination error, got %q", stderr)
	}
}

func TestSandboxUnknownTesterExitsNotFound(t *testing.T) {
	notFound := asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'sandboxTesters' with id 'missing'"}]}`)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v2/sandboxTesters/missing"), notFound)
	reg.Register(asctest.GET("/v2/sandboxTesters", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))

	for _, args := range [][]string{
		{"sandbox", "update", "--id", "missing", "--territory", "USA"},
		{"sandbox", "view", "--id", "missing"},
	} {
		_, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
		if code != cmd.ExitNotFound {
			t.Errorf("%v exit code = %d, want %d; stderr=%q", args, code, cmd.ExitNotFound, stderr)
		}
		if !strings.Contains(stderr, "asc sandbox list") {
			t.Errorf("%v stderr = %q, want it to say how to find a tester", args, stderr)
		}
	}
}

func TestSandboxUsageErrors(t *testing.T) {
	for _, test := range []usageExitCase{
		{
			name:    "ViewMissingIDAndEmail",
			args:    []string{"sandbox", "view"},
			wantErr: "--id or --email is required",
		},
		{
			name:    "UpdateMissingIDAndEmail",
			args:    []string{"sandbox", "update", "--territory", "USA"},
			wantErr: "--id or --email is required",
		},
		{
			name:    "ViewIDAndEmail",
			args:    []string{"sandbox", "view", "--id", "tester-1", "--email", "other@example.com"},
			wantErr: "--id and --email are mutually exclusive",
		},
		{
			name:    "UpdateIDAndEmail",
			args:    []string{"sandbox", "update", "--id", "tester-1", "--email", "other@example.com", "--territory", "USA"},
			wantErr: "--id and --email are mutually exclusive",
		},
		{
			name:    "ClearHistoryIDAndEmail",
			args:    []string{"sandbox", "clear-history", "--id", "tester-1", "--email", "other@example.com", "--confirm"},
			wantErr: "--id and --email are mutually exclusive",
		},
		{
			name:    "UpdateMissingUpdateFields",
			args:    []string{"sandbox", "update", "--id", "tester-1"},
			wantErr: "at least one update flag is required (--territory, --subscription-renewal-rate, --interrupt-purchases)",
		},
		{
			name:    "ClearHistoryMissingConfirm",
			args:    []string{"sandbox", "clear-history", "--id", "tester-1"},
			wantErr: "--confirm is required",
		},
		{
			name:    "ClearHistoryMissingIDAndEmail",
			args:    []string{"sandbox", "clear-history", "--confirm"},
			wantErr: "--id or --email is required",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, nil, test.args, test.wantErr)
		})
	}
}
