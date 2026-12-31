package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestEULANormalizesTerritories(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		request asctest.Matcher
		status  int
	}{
		{
			name:    "create",
			args:    []string{"eula", "create", "--app", "app-1", "--agreement-text", "Terms", "--territory", "US,France"},
			request: asctest.POST("/v1/endUserLicenseAgreements").JSONBody(`{"data":{"type":"endUserLicenseAgreements","attributes":{"agreementText":"Terms"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"territories":{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"}]}}}}`),
			status:  http.StatusCreated,
		},
		{
			name:    "update",
			args:    []string{"eula", "update", "--id", "eula-1", "--territory", "US,France"},
			request: asctest.PATCH("/v1/endUserLicenseAgreements/eula-1").JSONBody(`{"data":{"type":"endUserLicenseAgreements","id":"eula-1","relationships":{"territories":{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"}]}}}}`),
			status:  http.StatusOK,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(test.request, asctest.JSON(test.status, `{"data":{"type":"endUserLicenseAgreements","id":"eula-1","attributes":{"agreementText":"Terms"}}}`))

			if _, _, err := runRootWithDeps(t, stubClient(t, reg), test.args...); err != nil {
				t.Fatalf("run error: %v", err)
			}
		})
	}
}

func TestEULAAllTerritories(t *testing.T) {
	const territories = `"territories":{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"}]}`
	for _, test := range []struct {
		args    []string
		request asctest.Matcher
		status  int
	}{
		{
			[]string{"eula", "create", "--app", "app-1", "--agreement-text", "Terms"},
			asctest.POST("/v1/endUserLicenseAgreements").JSONBody(`{"data":{"type":"endUserLicenseAgreements","attributes":{"agreementText":"Terms"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}},` + territories + `}}}`),
			http.StatusCreated,
		},
		{
			[]string{"eula", "update", "--id", "eula-1"},
			asctest.PATCH("/v1/endUserLicenseAgreements/eula-1").JSONBody(`{"data":{"type":"endUserLicenseAgreements","id":"eula-1","relationships":{` + territories + `}}}`),
			http.StatusOK,
		},
	} {
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET("/v1/territories", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"}],"links":{}}`))
		reg.Register(test.request, asctest.JSON(test.status, `{"data":{"type":"endUserLicenseAgreements","id":"eula-1","attributes":{"agreementText":"Terms"}}}`))
		args := append(test.args, "--all-territories")
		if _, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...); err != nil {
			t.Fatalf("%v: %v, stderr %q", args, err, stderr)
		}
		_, stderr, err := runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), append(args, "--territory", "US")...)
		if err == nil || !strings.Contains(stderr, "--territory and --all-territories are mutually exclusive") {
			t.Fatalf("%v with --territory: %v, stderr %q", args, err, stderr)
		}
	}
}

func TestEULAViewReportsAppWithoutCustomEULA(t *testing.T) {
	const body = `{"data":null,"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/100000001/endUserLicenseAgreement"}}`
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/100000001/endUserLicenseAgreement"), asctest.JSON(http.StatusOK, body))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "eula", "view", "--app", "100000001", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	assertJSONDocumentEqual(t, []byte(stdout), []byte(body))
}
