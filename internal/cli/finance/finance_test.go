package finance

import (
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestFinanceReportsWaitsForPreparation(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", t.TempDir()+"/config.json")
	t.Setenv("ASC_TIMEOUT", "")
	t.Setenv("ASC_UPLOAD_TIMEOUT", "1m")
	t.Setenv("ASC_MAX_RETRIES", "0")
	token, err := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()}).SigningString()
	if err != nil {
		t.Fatal(err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/financeReports", "filter[vendorNumber]=12345678", "filter[reportType]=FINANCIAL", "filter[regionCode]=US", "filter[reportDate]=2025-12"),
		func(req *http.Request) (*http.Response, error) {
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(31 * time.Second):
				return asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"Unexpected error"}]}`)(req)
			}
		})

	synctest.Test(t, func(t *testing.T) {
		d := shared.DefaultDeps()
		d.Now = func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }
		d.ClientWithTimeout = func(timeout time.Duration) (*asc.Client, error) {
			return asc.NewClientFromBearerToken(t.Context(), token+".test", nil, timeout)
		}
		d.Client = func() (*asc.Client, error) { return d.ClientWithTimeout(0) }
		cmd := newFinanceReportsCommand(d)
		if err := cmd.FlagSet.Parse([]string{"--vendor", "12345678", "--report-type", "FINANCIAL", "--region", "US", "--date", "2025-12"}); err != nil {
			t.Fatal(err)
		}
		err := cmd.Exec(t.Context(), nil)
		if api, ok := errors.AsType[*asc.APIError](err); !ok || api.HTTPStatusCode() != http.StatusInternalServerError || api.Code != "UNEXPECTED_ERROR" {
			t.Fatalf("expected the delayed API error, got %v", err)
		}
	})
}
