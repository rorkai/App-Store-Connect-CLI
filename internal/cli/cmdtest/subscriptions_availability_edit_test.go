package cmdtest

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSubscriptionsAvailabilityEditKeepsNewTerritoriesSetting(t *testing.T) {
	const missing = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'subscriptionAvailabilities' with id '8000000001'"}]}`
	current := func(value bool) string {
		return fmt.Sprintf(`{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":%t}}}`, value)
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
		{name: "current setting not reported", status: http.StatusOK, body: `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{}}}`, usage: true},
		{name: "explicitly off", flags: []string{"--available-in-new-territories=false"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			reg.Install()
			if test.status != 0 {
				reg.Register(asctest.GET("/v1/subscriptions/8000000001/subscriptionAvailability"), asctest.JSON(test.status, test.body))
			}
			if test.status == http.StatusNotFound && test.body != missing {
				reg.Register(asctest.GET("/v1/subscriptions/8000000001"), asctest.JSON(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{}}}`))
			}
			if !test.usage {
				reg.Register(asctest.POST("/v1/subscriptionAvailabilities").JSONBody(fmt.Sprintf(`{"data":{"type":"subscriptionAvailabilities","attributes":{"availableInNewTerritories":%t},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"availableTerritories":{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"}]}}}}`, test.want)),
					asctest.JSON(http.StatusCreated, current(test.want)))
			}

			args := append([]string{"subscriptions", "pricing", "availability", "edit", "--subscription-id", "8000000001", "--territories", "US,France"}, test.flags...)
			if _, _, err := runCommand(t, args); errors.Is(err, flag.ErrHelp) != test.usage || (err != nil) != test.usage {
				t.Fatalf("error = %v, want a usage error: %t", err, test.usage)
			}
		})
	}
}
