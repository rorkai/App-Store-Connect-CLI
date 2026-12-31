package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSubscriptionsAllTerritories(t *testing.T) {
	const (
		monthlyWarning   = "Warning: monthly-commitment billing is unavailable in USA; left out."
		planTerritories  = "/v1/subscriptionPlanAvailabilities/plan-1/relationships/availableTerritories"
		everyTerritory   = `{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"},{"type":"territories","id":"CAN"}`
		monthlyTerritory = `{"type":"territories","id":"FRA"},{"type":"territories","id":"CAN"}`
	)
	catalog := func(reg *asctest.Registry) {
		reg.Register(asctest.GET("/v1/territories", "limit=200"), asctest.JSON(http.StatusOK, territoryCatalogFirstPage))
		reg.Register(asctest.GET("/v1/territories", "cursor=next"), asctest.JSON(http.StatusOK, territoryCatalogSecondPage))
	}
	createAvailability := func(reg *asctest.Registry, subscriptionID, territories string) {
		reg.Register(asctest.POST("/v1/subscriptionAvailabilities").JSONBody(fmt.Sprintf(`{"data":{"type":"subscriptionAvailabilities","attributes":{"availableInNewTerritories":true},"relationships":{"subscription":{"data":{"type":"subscriptions","id":%q}},"availableTerritories":{"data":[%s]}}}}`, subscriptionID, territories)),
			asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`))
	}
	const editCommand = "subscriptions pricing availability edit --subscription-id 8000000001"
	const planCommand = "subscriptions pricing plan-availability set --subscription-id 8000000001"
	const setupCommand = "subscriptions setup --group-id group-1 --reference-name Pro --product-id com.example.pro --subscription-period ONE_MONTH"

	for _, test := range []struct {
		name       string
		args       string
		stub       func(*asctest.Registry)
		wantStdout string
		wantStderr string
		wantErr    string
	}{
		{
			name: "edit with a spaced value",
			args: editCommand + " --all-territories true --available-in-new-territories",
			stub: func(reg *asctest.Registry) {
				catalog(reg)
				createAvailability(reg, "8000000001", everyTerritory)
			},
		},
		{
			name: "edit applies a spaced false to the flag before it",
			args: editCommand + " --available-in-new-territories --all-territories false --territories FRA",
			stub: func(reg *asctest.Registry) {
				createAvailability(reg, "8000000001", `{"type":"territories","id":"FRA"}`)
			},
		},
		{
			name: "edit monthly leaves out USA",
			args: editCommand + " --billing-mode monthly-commitment --all-territories --confirm",
			stub: func(reg *asctest.Registry) {
				catalog(reg)
				reg.Register(asctest.GET("/v1/subscriptions/8000000001/planAvailabilities"), asctest.JSON(http.StatusOK, `{"data":[]}`))
				reg.Register(asctest.POST("/v1/subscriptionPlanAvailabilities").JSONBody(`{"data":{"type":"subscriptionPlanAvailabilities","attributes":{"planType":"MONTHLY"},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"availableTerritories":{"data":[`+monthlyTerritory+`]}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionPlanAvailabilities","id":"plan-1","attributes":{"planType":"MONTHLY"}}}`))
			},
			wantStderr: monthlyWarning,
		},
		{
			name: "plan set monthly leaves out USA",
			args: planCommand + " --plan-type MONTHLY --all-territories --confirm",
			stub: func(reg *asctest.Registry) {
				catalog(reg)
				reg.Register(asctest.GET("/v1/subscriptions/8000000001/planAvailabilities"), asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPlanAvailabilities","id":"plan-1","attributes":{"planType":"MONTHLY"}}]}`))
				reg.Register(asctest.GET(planTerritories, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+monthlyTerritory+`],"links":{}}`))
			},
			wantStdout: `"excludedTerritories":["USA"]`,
			wantStderr: monthlyWarning,
		},
		{
			name: "plan set applies flags after a spaced value",
			args: planCommand + " --plan-type UPFRONT --all-territories true --available-in-new-territories --confirm",
			stub: func(reg *asctest.Registry) {
				catalog(reg)
				reg.Register(asctest.GET("/v1/subscriptions/8000000001/planAvailabilities"), asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPlanAvailabilities","id":"plan-1","attributes":{"planType":"UPFRONT","availableInNewTerritories":false}}]}`))
				reg.Register(asctest.GET(planTerritories, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+everyTerritory+`],"links":{}}`))
				reg.Register(asctest.PATCH("/v1/subscriptionPlanAvailabilities/plan-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"subscriptionPlanAvailabilities","id":"plan-1","attributes":{"planType":"UPFRONT","availableInNewTerritories":true}}}`))
				reg.Register(asctest.GET(planTerritories, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+everyTerritory+`],"links":{}}`))
				reg.Register(asctest.GET("/v1/subscriptionPlanAvailabilities/plan-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"subscriptionPlanAvailabilities","id":"plan-1","attributes":{"planType":"UPFRONT","availableInNewTerritories":true}}}`))
			},
			wantStdout: `"availableInNewTerritories":true`,
		},
		{
			name: "setup keeps the flag when another one is false",
			args: setupCommand + " --available-in-new-territories --all-territories --family-sharable false --no-verify",
			stub: func(reg *asctest.Registry) {
				catalog(reg)
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/subscriptions", "filter[productId]=com.example.pro", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
				reg.Register(asctest.POST("/v1/subscriptions"), asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro","productId":"com.example.pro"}}}`))
				createAvailability(reg, "sub-1", everyTerritory)
			},
			wantStdout: `"availabilityId":"avail-1"`,
		},
		{
			name: "setup stops at an availability missing a territory",
			args: setupCommand + " --app 123456789 --all-territories --no-verify",
			stub: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/apps/123456789/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Main"}}],"links":{}}`))
				catalog(reg)
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/subscriptions", "filter[productId]=com.example.pro", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro","productId":"com.example.pro","subscriptionPeriod":"ONE_MONTH","familySharable":false}}],"links":{}}`))
				reg.Register(asctest.GET("/v1/subscriptions/sub-1/subscriptionAvailability"), asctest.JSON(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":false}}}`))
				reg.Register(asctest.GET("/v1/subscriptionAvailabilities/avail-1/availableTerritories", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+monthlyTerritory+`],"links":{}}`))
			},
			wantErr: "asc subscriptions pricing availability edit --app 123456789 --subscription-id sub-1 --all-territories --available-in-new-territories=false`",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Install()
			test.stub(reg)

			stdout, stderr, err := runCommand(t, append(strings.Fields(test.args), "--output", "json"))
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("error = %v, want %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("run error: %v; stderr=%q", err, stderr)
			}
			if !strings.Contains(stdout, test.wantStdout) || !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stdout = %q, stderr = %q; want %q and %q", stdout, stderr, test.wantStdout, test.wantStderr)
			}
		})
	}
}
