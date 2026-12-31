package cmdtest

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestTerritoryAvailabilitiesListPagination(t *testing.T) {
	const baseURL = "https://api.appstoreconnect.apple.com/v2/appAvailabilities/availability-1/territoryAvailabilities?fields%5BterritoryAvailabilities%5D=available%2CreleaseDate%2CpreOrderEnabled%2CpreOrderPublishDate%2CcontentStatuses%2Cterritory&include=territory"
	const nextURL = baseURL + "&cursor=Mg"
	const path = "/v2/appAvailabilities/availability-1/territoryAvailabilities"

	for _, command := range [][]string{
		{"pricing", "availability", "territory-availabilities"},
		{"pre-orders", "list"},
	} {
		commandName := strings.Join(command, " ")
		withArgs := func(args ...string) []string {
			return append(append([]string{}, command...), args...)
		}

		tests := []struct {
			name       string
			args       []string
			queries    [][]string
			bodies     []string
			wantOutIDs []string
		}{
			{
				name:       "paginate",
				args:       withArgs("--availability", "availability-1", "--paginate"),
				queries:    [][]string{{territoryAvailabilitiesFields, "include=territory", "limit=200"}, {territoryAvailabilitiesFields, "include=territory", "cursor=Mg"}},
				bodies:     []string{`{"data":[{"type":"territoryAvailabilities","id":"ta-1"}],"links":{"next":"` + nextURL + `"}}`, `{"data":[{"type":"territoryAvailabilities","id":"ta-2"}],"links":{"next":""}}`},
				wantOutIDs: []string{"ta-1", "ta-2"},
			},
			{
				name:       "limit",
				args:       withArgs("--availability", "availability-1", "--limit", "175"),
				queries:    [][]string{{territoryAvailabilitiesFields, "include=territory", "limit=175"}},
				bodies:     []string{`{"data":[{"type":"territoryAvailabilities","id":"ta-175"}],"links":{"next":""}}`},
				wantOutIDs: []string{"ta-175"},
			},
			{
				name:       "next",
				args:       withArgs("--next", nextURL),
				queries:    [][]string{{territoryAvailabilitiesFields, "include=territory", "cursor=Mg"}},
				bodies:     []string{`{"data":[{"type":"territoryAvailabilities","id":"ta-next"}],"links":{"next":""}}`},
				wantOutIDs: []string{"ta-next"},
			},
		}

		for _, test := range tests {
			t.Run(commandName+"/"+test.name, func(t *testing.T) {
				reg := asctest.NewRegistry(t)
				for i, query := range test.queries {
					reg.Register(asctest.GET(path, query...), asctest.JSON(http.StatusOK, test.bodies[i]))
				}

				stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), test.args...)
				if err != nil {
					t.Fatalf("run error: %v", err)
				}

				if stderr != "" {
					t.Fatalf("expected empty stderr, got %q", stderr)
				}
				if requestCount := len(reg.Requests()); requestCount != len(test.bodies) {
					t.Fatalf("requests = %d, want %d", requestCount, len(test.bodies))
				}
				for _, id := range test.wantOutIDs {
					if !strings.Contains(stdout, `"id":"`+id+`"`) {
						t.Fatalf("expected %s in output, got %q", id, stdout)
					}
				}
			})
		}

		runUsageExitCases(t, []usageExitCase{
			{
				name:    commandName + "/RejectsInvalidLimit",
				args:    withArgs("--availability", "availability-1", "--limit", "201"),
				wantErr: "Error: " + commandName + ": --limit must be between 1 and 200",
				deps:    true,
			},
			{
				name:    commandName + "/RejectsInvalidNextURL",
				args:    withArgs("--next", "http://api.appstoreconnect.apple.com/v2/appAvailabilities/availability-1/territoryAvailabilities?cursor=AQ"),
				wantErr: "Error: " + commandName + ": --next must be an App Store Connect URL",
				deps:    true,
			},
		})
	}
}

func TestPricingAvailabilityTerritoryAvailabilitiesByAppOrAvailability(t *testing.T) {
	const territoryURL = "https://api.appstoreconnect.apple.com/v2/appAvailabilities/availability-1/territoryAvailabilities?fields%5BterritoryAvailabilities%5D=available%2CreleaseDate%2CpreOrderEnabled%2CpreOrderPublishDate%2CcontentStatuses%2Cterritory&include=territory&limit=200"

	tests := []struct {
		name         string
		args         []string
		wantRequests []string
	}{
		{
			name:         "availability",
			args:         []string{"--availability", "availability-1"},
			wantRequests: []string{territoryURL},
		},
		{
			name: "app",
			args: []string{"--app", "app-1"},
			wantRequests: []string{
				"https://api.appstoreconnect.apple.com/v1/apps/app-1/appAvailabilityV2",
				territoryURL,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_APP_ID", "")

			reg := asctest.NewRegistry(t)
			reg.Install()
			if tt.name == "app" {
				reg.Register(asctest.GET("/v1/apps/app-1/appAvailabilityV2"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"appAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":true}}}`))
			}
			reg.Register(asctest.GET("/v2/appAvailabilities/availability-1/territoryAvailabilities", territoryAvailabilitiesFields, "include=territory", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"territoryAvailabilities","id":"ta-1","attributes":{"available":true,"preOrderEnabled":true,"preOrderPublishDate":"2026-11-01"}}],"links":{"next":""}}`))

			stdout, stderr, err := runCommand(t, append([]string{"pricing", "availability", "territory-availabilities"}, tt.args...))
			if err != nil {
				t.Fatalf("run error: %v", err)
			}

			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			var requests []string
			for _, req := range reg.Requests() {
				requests = append(requests, req.URL.String())
			}
			if strings.Join(requests, "\n") != strings.Join(tt.wantRequests, "\n") {
				t.Fatalf("requests = %q, want %q", requests, tt.wantRequests)
			}
			if !strings.Contains(stdout, `"preOrderPublishDate":"2026-11-01"`) {
				t.Fatalf("expected preOrderPublishDate in output, got %q", stdout)
			}
		})
	}
}

func TestPricingAvailabilityTerritoryAvailabilitiesRejectsAppUsageBeforeLookup(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name:       "availability",
			args:       []string{"--app", "app-1", "--availability", "availability-1"},
			wantStderr: "Error: --app and --availability are mutually exclusive",
		},
		{
			name:       "limit",
			args:       []string{"--app", "app-1", "--limit", "201"},
			wantStderr: "Error: pricing availability territory-availabilities: --limit must be between 1 and 200",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			asctest.NewRegistry(t).Install()

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			var runErr error
			stdout, stderr := captureOutput(t, func() {
				args := append([]string{"pricing", "availability", "territory-availabilities"}, tt.args...)
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})

			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("expected %q in stderr, got %q", tt.wantStderr, stderr)
			}
		})
	}
}

func TestPricingAvailabilityTerritoryAvailabilitiesAppAvailabilityNotFoundHint(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		hint string
	}{
		{name: "availability not configured", body: appAvailabilityNotConfiguredBody, hint: "Hint: App app-1 has no availability yet. Create it with asc pricing availability create --app app-1 --territory TERRITORIES --available true --available-in-new-territories TRUE_OR_FALSE.\n"},
		{name: "app missing", body: appNotFoundBody, hint: "Hint: Verify the app ID with asc apps list --output json.\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/app-1/appAvailabilityV2"), asctest.JSON(http.StatusNotFound, test.body))

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "pricing", "availability", "territory-availabilities", "--app", "app-1")
			if code != cmd.ExitNotFound || stdout != "" {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			if !strings.HasSuffix(stderr, test.hint) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want one hint line %q", stderr, test.hint)
			}
		})
	}
}

func TestPricingAvailabilityTerritoryAvailabilitiesFilters(t *testing.T) {
	const path = "/v2/appAvailabilities/availability-1/territoryAvailabilities"
	row := func(territory, attributes string) string {
		return `{"type":"territoryAvailabilities","id":"ta-` + hex.EncodeToString([]byte(territory)) + `","attributes":` + attributes + `,"relationships":{"territory":{"data":{"type":"territories","id":"` + territory + `"}}}}`
	}
	territory := func(id string) string { return `{"type":"territories","id":"` + id + `"}` }
	const meta = `"meta":{"paging":{"total":4,"limit":200}}`
	pages := []string{
		`{"data":[` + row("USA", `{"available":true}`) + `,` + row("CHN", `{"available":false}`) + `],"included":[` + territory("USA") + `,` + territory("CHN") + `],"links":{"next":"https://api.appstoreconnect.apple.com` + path + `?cursor=Mg"},` + meta + `}`,
		`{"data":[` + row("XKS", `{"available":false}`) + `,` + row("FRA", `{}`) + `],"included":[` + territory("XKS") + `,` + territory("FRA") + `],"links":{},` + meta + `}`,
	}

	onePage := `{"data":[` + row("CHN", `{"available":false}`) + `,` + row("USA", `{"available":true}`) + `,{"type":"territoryAvailabilities","id":"ta-1","attributes":{"available":false}}],"included":[` + territory("CHN") + `,` + territory("USA") + `],"links":{},"meta":{"paging":{"total":3,"limit":200}}}`

	for _, test := range []struct {
		name       string
		args       []string
		onePage    bool
		wantRows   []string
		wantTable  bool
		wantCode   int
		wantStderr string
	}{
		{name: "territory", args: []string{"--territory", "XK,US"}, wantRows: []string{"USA", "XKS"}},
		{name: "available leaves out a row without a value", args: []string{"--available", "false", "--paginate"}, wantRows: []string{"CHN", "XKS"}},
		{name: "one page has a total", args: []string{"--available", "true"}, onePage: true, wantRows: []string{"USA"}},
		{name: "both", args: []string{"--territory", "CHN", "--available", "true"}},
		{name: "table names the territory", args: []string{"--territory", "CHN", "--output", "table"}, wantTable: true},
		{name: "territory without a row", args: []string{"--territory", "USA,DEU"}, wantCode: cmd.ExitNotFound, wantStderr: "has no row for DEU"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			first := asctest.GET(path, territoryAvailabilitiesFields, "include=territory", "limit=200")
			if test.onePage {
				reg.Register(first, asctest.JSON(http.StatusOK, onePage))
			} else {
				reg.Register(first, asctest.JSON(http.StatusOK, pages[0]))
				reg.Register(asctest.GET(path, "cursor=Mg"), asctest.JSON(http.StatusOK, pages[1]))
			}

			args := append([]string{"pricing", "availability", "territory-availabilities", "--availability", "availability-1"}, test.args...)
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != test.wantCode || !strings.Contains(stderr, test.wantStderr) || (test.wantCode == 0 && stderr != "") {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
			if test.wantCode != 0 {
				return
			}
			if test.wantTable {
				if header, _, _ := strings.Cut(stdout, "CHN"); !strings.Contains(header, "Territory") || header == stdout {
					t.Fatalf("table = %q, want a Territory column with CHN", stdout)
				}
				return
			}
			var got struct {
				Data []struct {
					Relationships asc.TerritoryAvailabilityRelationships `json:"relationships"`
				} `json:"data"`
				Included []asc.ResourceData `json:"included"`
				Meta     json.RawMessage    `json:"meta"`
			}
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("decode %q: %v", stdout, err)
			}
			var rows, included []string
			for _, item := range got.Data {
				rows = append(rows, item.Relationships.Territory.Data.ID)
			}
			for _, item := range got.Included {
				included = append(included, item.ID)
			}
			if !slices.Equal(rows, test.wantRows) || !slices.Equal(included, test.wantRows) || test.onePage && asc.ParsePagingTotal(got.Meta) != len(test.wantRows) {
				t.Fatalf("rows = %v, included = %v, meta = %s, want %v", rows, included, got.Meta, test.wantRows)
			}
		})
	}
}
