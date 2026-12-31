package cmdtest

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSandboxListNormalizesTerritoryFilter(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v2/sandboxTesters"), asctest.JSON(http.StatusOK, `{
		"data":[
			{"type":"sandboxTesters","id":"tester-usa","attributes":{"email":"usa@example.com","territory":"USA"}},
			{"type":"sandboxTesters","id":"tester-fra","attributes":{"email":"fra@example.com","territory":"FRA"}}
		]
	}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "sandbox", "list", "--territory", "United States")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertEmptyStderr(t, stderr)
	if !strings.Contains(stdout, `"id":"tester-usa"`) {
		t.Fatalf("expected USA tester in output, got %q", stdout)
	}
	if strings.Contains(stdout, `"id":"tester-fra"`) {
		t.Fatalf("did not expect FRA tester in output, got %q", stdout)
	}
}

func TestSandboxListAllowsEmptyTerritoryFilter(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v2/sandboxTesters"), asctest.JSON(http.StatusOK, `{
		"data":[
			{"type":"sandboxTesters","id":"tester-usa","attributes":{"territory":"USA"}},
			{"type":"sandboxTesters","id":"tester-fra","attributes":{"territory":"FRA"}}
		]
	}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "sandbox", "list", "--territory=")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertEmptyStderr(t, stderr)
	if !strings.Contains(stdout, `"id":"tester-usa"`) || !strings.Contains(stdout, `"id":"tester-fra"`) {
		t.Fatalf("expected unfiltered tester output, got %q", stdout)
	}
}

func TestSandboxListKeepsFiltersAcrossPagination(t *testing.T) {
	tests := []struct {
		name        string
		filterArgs  []string
		initialNext string
		firstData   string
		secondData  string
		wantID      string
		droppedID   string
	}{
		{
			name:       "territory",
			filterArgs: []string{"--territory", "United States"},
			firstData:  `{"type":"sandboxTesters","id":"tester-usa","attributes":{"territory":"USA"}}`,
			secondData: `{"type":"sandboxTesters","id":"tester-fra","attributes":{"territory":"FRA"}}`,
			wantID:     "tester-usa",
			droppedID:  "tester-fra",
		},
		{
			name:       "email",
			filterArgs: []string{"--email", "usa@example.com"},
			firstData:  `{"type":"sandboxTesters","id":"tester-usa","attributes":{"email":"usa@example.com"}}`,
			secondData: `{"type":"sandboxTesters","id":"tester-other","attributes":{"email":"other@example.com"}}`,
			wantID:     "tester-usa",
			droppedID:  "tester-other",
		},
		{
			name:        "territory from next URL",
			filterArgs:  []string{"--territory", "USA"},
			initialNext: "https://api.appstoreconnect.apple.com/v2/sandboxTesters?cursor=page-1",
			firstData:   `{"type":"sandboxTesters","id":"tester-usa","attributes":{"territory":"USA"}}`,
			secondData:  `{"type":"sandboxTesters","id":"tester-fra","attributes":{"territory":"FRA"}}`,
			wantID:      "tester-usa",
			droppedID:   "tester-fra",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, requests := runSandboxListFilterPagination(t, tt.filterArgs, tt.initialNext, tt.firstData, tt.secondData)

			assertEmptyStderr(t, stderr)
			if len(requests) != 2 {
				t.Fatalf("expected two paginated requests, got %d (%v)", len(requests), requests)
			}
			if tt.initialNext != "" && requests[0] != tt.initialNext {
				t.Fatalf("expected initial request to use --next URL %q, got %q", tt.initialNext, requests[0])
			}
			if !strings.Contains(stdout, `"id":"`+tt.wantID+`"`) {
				t.Fatalf("expected %s in output, got %q", tt.wantID, stdout)
			}
			if strings.Contains(stdout, `"id":"`+tt.droppedID+`"`) {
				t.Fatalf("did not expect %s in output, got %q", tt.droppedID, stdout)
			}
		})
	}
}

func runSandboxListFilterPagination(t *testing.T, filterArgs []string, initialNext, firstData, secondData string) (string, string, []string) {
	t.Helper()

	secondURL := "https://api.appstoreconnect.apple.com/v2/sandboxTesters?cursor=page-2"
	firstQuery := "limit=200"
	if initialNext != "" {
		firstQuery = "cursor=page-1"
	}
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v2/sandboxTesters", firstQuery), asctest.JSON(http.StatusOK, `{"data":[`+firstData+`],"links":{"next":"`+secondURL+`"}}`))
	reg.Register(asctest.GET("/v2/sandboxTesters", "cursor=page-2"), asctest.JSON(http.StatusOK, `{"data":[`+secondData+`]}`))

	args := append([]string{"sandbox", "list"}, filterArgs...)
	args = append(args, "--paginate", "--output", "json")
	if initialNext != "" {
		args = append(args, "--next", initialNext)
	}

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	requests := []string{}
	for _, req := range reg.Requests() {
		requests = append(requests, req.URL.String())
	}
	return stdout, stderr, requests
}

func TestSandboxListFilterCorrectsTheTotal(t *testing.T) {
	for _, tc := range []struct {
		name, links, paging string
		args, query         []string
		want                map[string]any
	}{
		{name: "every tester read", links: `{}`, paging: `"total":2`, args: []string{"--paginate"}, query: []string{"limit=200"}, want: map[string]any{"limit": 200.0, "total": 1.0}},
		{name: "next link", links: `{"next":"https://api.appstoreconnect.apple.com/v2/sandboxTesters?cursor=2"}`, paging: `"total":2`, want: map[string]any{"limit": 200.0}},
		{name: "next cursor", links: `{}`, paging: `"total":2,"nextCursor":"c2"`, want: map[string]any{"limit": 200.0, "nextCursor": "c2"}},
		{name: "total above the page", links: `{}`, paging: `"total":5`, want: map[string]any{"limit": 200.0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v2/sandboxTesters", tc.query...), asctest.JSON(http.StatusOK, `{"data":[
				{"type":"sandboxTesters","id":"tester-usa","attributes":{"territory":"USA"}},
				{"type":"sandboxTesters","id":"tester-fra","attributes":{"territory":"FRA"}}
			],"links":`+tc.links+`,"meta":{"paging":{"limit":200,`+tc.paging+`}}}`))
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), append([]string{"sandbox", "list", "--territory", "USA"}, tc.args...)...)
			var out struct {
				Meta struct {
					Paging map[string]any `json:"paging"`
				} `json:"meta"`
			}
			if err != nil || json.Unmarshal([]byte(stdout), &out) != nil || !reflect.DeepEqual(out.Meta.Paging, tc.want) {
				t.Fatalf("stdout=%s stderr=%s err=%v, want paging %v", stdout, stderr, err, tc.want)
			}
		})
	}
}
