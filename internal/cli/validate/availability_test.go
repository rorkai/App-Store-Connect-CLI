package validate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestFetchAvailableTerritoryDetailsRejectsRepeatedPaginationURL(t *testing.T) {
	const repeatedNext = "https://api.appstoreconnect.apple.com/v2/appAvailabilities/avail-1/territoryAvailabilities?cursor=AQ"
	requests := 0
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if requests > 6 {
			return nil, fmt.Errorf("pagination did not stop after %d requests", requests-1)
		}
		switch req.URL.Path {
		case "/v1/apps/app-1/appAvailabilityV2":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"appAvailabilities","id":"avail-1"}}`)
		case "/v2/appAvailabilities/avail-1/territoryAvailabilities":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"territoryAvailabilities","id":"ta-1","attributes":{"available":true},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":"`+repeatedNext+`"}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	_, _, _, err := fetchAvailableTerritoryDetails(context.Background(), client, "app-1")
	if !errors.Is(err, asc.ErrRepeatedPaginationURL) {
		t.Fatalf("fetchAvailableTerritoryDetails() error = %v, want %v", err, asc.ErrRepeatedPaginationURL)
	}
}
