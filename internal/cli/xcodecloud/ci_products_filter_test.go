package xcodecloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestProductsForConfiguredAppFilterTypeWithinApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "123456789")
	for _, tc := range []struct {
		productType string
		want        int
	}{
		{"APP", 1},
		{"FRAMEWORK", 0},
	} {
		t.Run(tc.productType, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/ciProducts", "filter[app]=123456789", "fields[ciProducts]=name,productType"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"ciProducts","id":"product-1","attributes":{"name":"Example","productType":"APP"}}],"meta":{"paging":{"total":1}}}`))
			client := newDoctorLogTestClient(t, reg)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			var out bytes.Buffer
			d.IO.Out = &out
			cmd := newXcodeCloudProductsListCommand(d)
			if err := cmd.Parse([]string{"--product-type", tc.productType, "--fields", "name", "--output", "json"}); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			var resp asc.CiProductsResponse
			if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			total, ok := asc.ParsePagingTotalOK(resp.Meta)
			if !ok || total != tc.want || len(resp.Data) != tc.want || bytes.Contains(out.Bytes(), []byte(`"productType"`)) {
				t.Fatalf("expected %d products with only name selected, got %s", tc.want, out.String())
			}
		})
	}
}
