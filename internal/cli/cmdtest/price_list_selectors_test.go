package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestPricingScheduleManualPricesByApp(t *testing.T) {
	for _, test := range []struct {
		name       string
		args       []string
		env        string
		register   func(*asctest.Registry)
		wantOut    string
		wantStderr string
		wantCode   int
	}{
		{
			name: "app",
			args: []string{"--app", "app-1"},
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/apps/app-1/appPriceSchedule"), asctest.JSON(http.StatusOK, `{"data":{"type":"appPriceSchedules","id":"schedule-1"}}`))
				reg.Register(asctest.GET("/v1/appPriceSchedules/schedule-1/manualPrices"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appPrices","id":"price-1"}],"links":{}}`))
			},
			wantOut: `"id":"price-1"`,
		},
		{
			name: "schedule with an app in the environment",
			args: []string{"--schedule", "schedule-2"},
			env:  "app-1",
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/appPriceSchedules/schedule-2/manualPrices"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appPrices","id":"price-2"}],"links":{}}`))
			},
			wantOut: `"id":"price-2"`,
		},
		{name: "both", args: []string{"--app", "app-1", "--schedule", "schedule-1"}, wantCode: cmd.ExitUsage, wantStderr: "--app and --schedule are mutually exclusive"},
		{name: "next page", args: []string{"--app", "app-1", "--next", "https://api.appstoreconnect.apple.com/v1/appPriceSchedules/schedule-1/manualPrices?cursor=AQ"}, wantCode: cmd.ExitUsage, wantStderr: "--next cannot be combined with --app"},
		{name: "neither", wantCode: cmd.ExitUsage, wantStderr: "--app or --schedule is required"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", test.env)
			reg := asctest.NewRegistry(t)
			if test.register != nil {
				test.register(reg)
			}
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"pricing", "schedule", "manual-prices"}, test.args...)...)
			if code != test.wantCode || !strings.Contains(stdout, test.wantOut) || !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}

func TestIAPAvailableTerritoriesByIAP(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/inAppPurchaseAvailability"), asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchaseAvailabilities","id":"avail-1"}}`))
	reg.Register(asctest.GET("/v1/inAppPurchaseAvailabilities/avail-1/availableTerritories", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}],"links":{}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "iap", "pricing", "availabilities", "available-territories", "--iap-id", "9000000001")
	if code != 0 || !strings.Contains(stdout, `"id":"USA"`) {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}
