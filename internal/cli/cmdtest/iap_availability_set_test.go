package cmdtest

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestIAPAvailabilitySetKeepsNewTerritoriesSetting(t *testing.T) {
	const missing = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'inAppPurchaseAvailabilities' with id '8000000001'"}]}`
	current := func(value bool) string {
		return fmt.Sprintf(`{"data":{"type":"inAppPurchaseAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":%t}}}`, value)
	}
	for _, test := range []struct {
		name   string
		flags  []string
		status int
		body   string
		want   bool
		usage  bool
	}{
		{name: "current setting is on", status: http.StatusOK, body: current(true), want: true},
		{name: "no availability yet", status: http.StatusNotFound, body: missing},
		{name: "no availability yet, reported as a plain 404", status: http.StatusNotFound, body: `{"errors":[{"status":"404","code":"NOT_FOUND","title":"not found","detail":"missing"}]}`},
		{name: "current setting not reported", status: http.StatusOK, body: `{"data":{"type":"inAppPurchaseAvailabilities","id":"avail-1","attributes":{}}}`, usage: true},
		{name: "explicitly off", flags: []string{"--available-in-new-territories=false"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			reg.Install()
			if test.status != 0 {
				reg.Register(asctest.GET("/v2/inAppPurchases/8000000001/inAppPurchaseAvailability"), asctest.JSON(test.status, test.body))
			}
			if !test.usage {
				reg.Register(asctest.POST("/v1/inAppPurchaseAvailabilities").JSONBody(fmt.Sprintf(`{"data":{"type":"inAppPurchaseAvailabilities","attributes":{"availableInNewTerritories":%t},"relationships":{"inAppPurchase":{"data":{"type":"inAppPurchases","id":"8000000001"}},"availableTerritories":{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"}]}}}}`, test.want)),
					asctest.JSON(http.StatusCreated, current(test.want)))
			}

			args := append([]string{"iap", "pricing", "availability", "set", "--iap-id", "8000000001", "--territories", "US,France"}, test.flags...)
			if _, _, err := runCommand(t, args); errors.Is(err, flag.ErrHelp) != test.usage || (err != nil) != test.usage {
				t.Fatalf("error = %v, want a usage error: %t", err, test.usage)
			}
		})
	}
}

func TestIAPAvailabilitySetAllTerritoriesSendsEveryCatalogTerritory(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/territories", "limit=200"), asctest.JSON(http.StatusOK, territoryCatalogFirstPage))
	reg.Register(asctest.GET("/v1/territories", "cursor=next"), asctest.JSON(http.StatusOK, territoryCatalogSecondPage))
	reg.Register(asctest.POST("/v1/inAppPurchaseAvailabilities").JSONBody(`{"data":{"type":"inAppPurchaseAvailabilities","attributes":{"availableInNewTerritories":true},"relationships":{"inAppPurchase":{"data":{"type":"inAppPurchases","id":"8000000001"}},"availableTerritories":{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"},{"type":"territories","id":"CAN"}]}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"inAppPurchaseAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`))

	if _, _, err := runCommand(t, []string{
		"iap", "pricing", "availability", "set",
		"--iap-id", "8000000001",
		"--all-territories",
		"--available-in-new-territories",
	}); err != nil {
		t.Fatalf("run error: %v", err)
	}
}
