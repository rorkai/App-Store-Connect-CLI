package reviews

import (
	"errors"
	"flag"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestReviewSummarySelection(t *testing.T) {
	client := newTestHistoryClient(t, reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		if q.Get("fields[customerReviewSummarizations]") != "text,territory" || q.Get("include") != "territory" || q.Get("fields[territories]") != "currency" {
			t.Errorf("unexpected selection: %s", req.URL.RawQuery)
		}
		return testJSONResponse(http.StatusOK, `{"data":[]}`), nil
	}))
	d, _, _ := newReviewTestDeps(func() (*asc.Client, error) { return client, nil })
	run := func(flags ...string) error {
		return newReviewsSummarizationsCommand(d).ParseAndRun(t.Context(), append([]string{"--app", "app-1", "--platform", "IOS"}, flags...))
	}
	if err := run("--fields", "text,territory", "--include", "territory", "--territory-fields", "currency"); err != nil {
		t.Error(err)
	}
	for _, args := range [][]string{{"--include", "response"}, {"--territory-fields", "name"}} {
		if err := run(args...); !errors.Is(err, flag.ErrHelp) {
			t.Errorf("%v: got %v, want usage error", args, err)
		}
	}
}
