package reviews

import (
	"errors"
	"flag"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestReviewSummaryFilters(t *testing.T) {
	client := newTestHistoryClient(t, reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		if q.Get("filter[platform]") != "IOS" || q.Get("filter[territory]") != "USA" {
			t.Errorf("unexpected summary filters: %s", req.URL.RawQuery)
		}
		return testJSONResponse(http.StatusOK, `{"data":[]}`), nil
	}))
	d, _, _ := newReviewTestDeps(func() (*asc.Client, error) { return client, nil })
	run := func(platform, territory string) error {
		return newReviewsSummarizationsCommand(d).ParseAndRun(t.Context(), []string{"--app", "app-1", "--platform", platform, "--territory", territory})
	}
	if err := run("IOS", "US"); err != nil {
		t.Fatal(err)
	}
	if err := run("IOS,IOS", "USA,USA"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][2]string{{"IOS,MAC_OS", "USA"}, {"IOS", "USA,GBR"}} {
		if err := run(args[0], args[1]); !errors.Is(err, flag.ErrHelp) {
			t.Errorf("filters %v: got %v, want usage error", args, err)
		}
	}
}
