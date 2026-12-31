package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestExcludeTerritoriesLeavesThemOutOfTheRequest(t *testing.T) {
	linkages := func(ids ...string) string {
		var items []string
		for _, id := range ids {
			items = append(items, `{"type":"territories","id":"`+id+`"}`)
		}
		return `{"data":[` + strings.Join(items, ",") + `]}`
	}
	for _, test := range []struct {
		name    string
		args    []string
		path    string
		body    string
		wantErr string
	}{
		{
			name: "app create",
			args: []string{"pricing", "availability", "create", "--app", "app-1", "--all-territories", "--exclude-territories", "France", "--available", "true", "--available-in-new-territories", "true"},
			path: "/v2/appAvailabilities",
			body: `{"data":{"type":"appAvailabilities","attributes":{"availableInNewTerritories":true},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"territoryAvailabilities":{"data":[{"type":"territoryAvailabilities","id":"${local-usa}"},{"type":"territoryAvailabilities","id":"${local-can}"},{"type":"territoryAvailabilities","id":"${local-fra}"}]}}},` +
				`"included":[` + appAvailabilityInclude("USA", true) + `,` + appAvailabilityInclude("CAN", true) + `,` + appAvailabilityInclude("FRA", false) + `]}`,
		},
		{
			name: "in-app purchase",
			args: []string{"iap", "pricing", "availability", "set", "--iap-id", "8000000001", "--all-territories", "--exclude-territories", "FR", "--available-in-new-territories"},
			path: "/v1/inAppPurchaseAvailabilities",
			body: `{"data":{"type":"inAppPurchaseAvailabilities","attributes":{"availableInNewTerritories":true},"relationships":{"inAppPurchase":{"data":{"type":"inAppPurchases","id":"8000000001"}},"availableTerritories":` + linkages("USA", "CAN") + `}}}`,
		},
		{
			name: "subscription",
			args: []string{"subscriptions", "pricing", "availability", "edit", "--subscription-id", "8000000001", "--all-territories", "--exclude-territories", "FR", "--available-in-new-territories"},
			path: "/v1/subscriptionAvailabilities",
			body: `{"data":{"type":"subscriptionAvailabilities","attributes":{"availableInNewTerritories":true},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"availableTerritories":` + linkages("USA", "CAN") + `}}}`,
		},
		{
			name:    "territory that is not in the catalog",
			args:    []string{"iap", "pricing", "availability", "set", "--iap-id", "8000000001", "--all-territories", "--exclude-territories", "FRA,DEU", "--available-in-new-territories"},
			wantErr: "does not list DEU; nothing was changed",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/territories", "limit=200"), asctest.JSON(http.StatusOK, territoryCatalogFirstPage))
			reg.Register(asctest.GET("/v1/territories", "cursor=next"), asctest.JSON(http.StatusOK, territoryCatalogSecondPage))
			if test.wantErr == "" {
				reg.Register(asctest.POST(test.path).JSONBody(test.body), asctest.JSON(http.StatusCreated, `{"data":{"type":"`+test.path[strings.LastIndex(test.path, "/")+1:]+`","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`))
			}
			_, _, err := runCommand(t, test.args)
			if test.wantErr == "" && err != nil || test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func appAvailabilityInclude(territory string, available bool) string {
	return fmt.Sprintf(`{"type":"territoryAvailabilities","id":"${local-%[3]s}","attributes":{"available":%[2]t},"relationships":{"territory":{"data":{"type":"territories","id":"%[1]s"}}}}`, territory, available, strings.ToLower(territory))
}

func TestPricingAvailabilityEditLeavesExcludedTerritoriesUnchanged(t *testing.T) {
	setupAuth(t)
	territories := func(usa bool) string {
		return fmt.Sprintf(`{"data":[`+
			`{"type":"territoryAvailabilities","id":"ta-usa","attributes":{"available":%t},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},`+
			`{"type":"territoryAvailabilities","id":"ta-chn","attributes":{"available":true},"relationships":{"territory":{"data":{"type":"territories","id":"CHN"}}}},`+
			`{"type":"territoryAvailabilities","id":"ta-fra","attributes":{"available":false},"relationships":{"territory":{"data":{"type":"territories","id":"FRA"}}}}`+
			`],"links":{}}`, usa)
	}
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/app-1/appAvailabilityV2"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":false}}}`))
	registerTerritoryAvailabilitiesRead(reg, territories(false))
	reg.Register(asctest.PATCH("/v1/territoryAvailabilities/ta-usa").JSONBody(`{"data":{"type":"territoryAvailabilities","id":"ta-usa","attributes":{"available":true}}}`),
		asctest.JSON(http.StatusOK, `{"data":{"type":"territoryAvailabilities","id":"ta-usa","attributes":{"available":true}}}`))
	registerTerritoryAvailabilitiesRead(reg, territories(true))

	_, stderr, err := runCommand(t, []string{"pricing", "availability", "edit", "--app", "app-1", "--all-territories", "--exclude-territories", "CHN,FRA", "--available", "true"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if want := "asc pricing availability edit --app app-1 --territory CHN --available false\n"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want the command that turns CHN off", stderr)
	}
}

func TestIAPSetupRefusesAvailabilityThatStillHasAnExcludedTerritory(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	fake := newExistingIAPSetupCatalog(t)
	fake.catalog = []string{"USA", "CAN", "CHN"}
	fake.territories = []string{"USA", "CAN", "CHN"}
	fake.availableInNew = true
	asctest.SwapDefaultTransport(t, fake)

	_, _, err := runCommand(t, []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins", "--review-note", "Buy from the shop",
		"--all-territories", "--exclude-territories", "CHN", "--available-in-new-territories", "--no-verify", "--output", "json",
	})
	if err == nil || !strings.Contains(err.Error(), "--all-territories --exclude-territories CHN --available-in-new-territories") {
		t.Fatalf("error = %v, want the command that takes CHN out", err)
	}
	if len(fake.writes) != 0 {
		t.Fatalf("writes = %v, want none", fake.writes)
	}
}
