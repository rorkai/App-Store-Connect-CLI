package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSubscriptionsPricePointsListFiltersSeveralTerritories(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/pricePoints", "filter[territory]=USA,CAN"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-1","attributes":{"customerPrice":"4.99"}}],"links":{}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "subscriptions", "pricing", "price-points", "list", "--subscription-id", "8000000001", "--territory", "US,Canada", "--output", "json")
	if code != 0 || !strings.Contains(stdout, `"id":"pp-1"`) {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestSubscriptionsIntroductoryOffersListTableShowsTheTerritory(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/introductoryOffers", "include=territory"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-1","attributes":{"duration":"ONE_WEEK","offerMode":"FREE_TRIAL","numberOfPeriods":1},"relationships":{"territory":{"data":{"type":"territories","id":"NOR"}}}}],"included":[{"type":"territories","id":"NOR"}],"links":{}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "subscriptions", "offers", "introductory", "list", "--subscription-id", "8000000001", "--output", "markdown")
	if code != 0 || !strings.Contains(strings.ReplaceAll(stdout, " ", ""), "|offer-1|NOR|") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestSubscriptionsPricingSummaryLeavesOutAPriceThatHasNotStarted(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/subscriptions/8000000001"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"name":"Pro","productId":"pro"}}}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/prices", "filter[territory]=USA", "filter[planType]=UPFRONT", "include=subscriptionPricePoint,territory", "fields[subscriptionPricePoints]=customerPrice,proceeds,proceedsYear2", "fields[territories]=currency", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"startDate":"2999-01-02"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-1"}}}}],"included":[{"type":"subscriptionPricePoints","id":"pp-1","attributes":{"customerPrice":"4.99","proceeds":"3.49"}},{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "subscriptions", "pricing", "summary", "--subscription-id", "8000000001", "--output", "json")
	if code != 0 || strings.Contains(stdout, "currentPrice") || strings.Contains(stdout, "proceeds") || !strings.Contains(stderr, "has no current price in USA; 4.99 USD starts on 2999-01-02.") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}
