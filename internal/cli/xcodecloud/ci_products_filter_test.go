package xcodecloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestProductsForConfiguredAppFilterTypeWithinApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "123456789")
	const product = `{"type":"ciProducts","id":"product-1","attributes":{"name":"Example","productType":"APP"}}`
	const single = `{"data":[` + product + `],"meta":{"paging":{"total":1}}}`
	for _, tc := range []struct {
		name, productType, body string
		want                    int
		wantErr                 string
	}{
		{"match", "APP", single, 1, ""},
		{"excluded", "FRAMEWORK", single, 0, ""},
		{"continuation", "APP", `{"data":[` + product + `],"links":{"next":"https://api.appstoreconnect.apple.com/v1/ciProducts?cursor=next"}}`, 0, "multiple products"},
		{"mixed products", "APP", `{"data":[` + product + `,{"type":"ciProducts","id":"product-2","attributes":{"productType":"FRAMEWORK"}}]}`, 0, "multiple products"},
		{"missing type", "APP", `{"data":[{"type":"ciProducts","id":"product-1"}]}`, 0, "missing productType"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/ciProducts", "filter[app]=123456789", "fields[ciProducts]=name,productType"),
				asctest.JSON(http.StatusOK, tc.body))
			client := newDoctorLogTestClient(t, reg)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			var out bytes.Buffer
			d.IO.Out = &out
			cmd := newXcodeCloudProductsListCommand(d)
			if err := cmd.Parse([]string{"--product-type", tc.productType, "--fields", "name", "--output", "json"}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || out.Len() != 0 {
					t.Fatalf("expected %q without output, got %v, stdout %q", tc.wantErr, err, out.String())
				}
				return
			}
			if err != nil {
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
