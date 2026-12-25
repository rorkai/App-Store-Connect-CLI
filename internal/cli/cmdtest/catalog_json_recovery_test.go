package cmdtest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func checkCatalogCommandHint(t *testing.T, stdout, stderr string, code, status int, want string, private []string) {
	t.Helper()
	var envelope struct {
		Error struct {
			ExitCode   int    `json:"exit_code"`
			HTTPStatus int    `json:"http_status"`
			Hint       string `json:"hint"`
		} `json:"error"`
	}
	err := json.Unmarshal([]byte(stderr), &envelope)
	if stdout != "" || err != nil || envelope.Error.ExitCode != code || envelope.Error.HTTPStatus != status {
		t.Fatalf("stdout=%q, stderr=%q, decode error=%v", stdout, stderr, err)
	}
	if !strings.Contains(envelope.Error.Hint, want) {
		t.Errorf("JSON hint %q missing %q", envelope.Error.Hint, want)
	}
	for _, raw := range private {
		if strings.Contains(stderr, raw) {
			t.Errorf("JSON stderr contains private data: %q", stderr)
		}
	}
}

// A list that holds fewer rows than App Store Connect counted is a failed
// request, not an unclassified command failure.
func TestIncompleteCatalogAndPriceListsNameErrorType(t *testing.T) {
	csv := filepath.Join(t.TempDir(), "prices.csv")
	if err := os.WriteFile(csv, []byte("territory,price,price_point_id\nUSA,9.99,point-new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path  string
		query []string
		args  []string
	}{
		{"/v1/apps/123/subscriptionGroups", []string{"limit=200"}, []string{"catalog", "plan", "--app", "123", "--file", catalogFile(t, `{"groups":[{"referenceName":"Pro"}]}`)}},
		{"/v1/subscriptions/8000000001/prices", []string{"fields[subscriptionPrices]=startDate,preserved,planType,territory,subscriptionPricePoint", "filter[planType]=UPFRONT", "include=territory,subscriptionPricePoint", "limit=200"}, []string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csv, "--auto-start-date=false", "--confirm"}},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(tc.path, tc.query...), asctest.JSON(http.StatusOK, `{"data":[],"links":{},"meta":{"paging":{"total":1,"limit":200}}}`))
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, tc.args...)...)
			if code != cmd.ExitError || stdout != "" || !strings.Contains(stderr, `"type":"request_failed"`) {
				t.Errorf("exit=%d stdout=%q stderr=%q, want exit 1 and request_failed", code, stdout, stderr)
			}
		})
	}
}
