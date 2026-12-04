package cmdtest

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// A rerun of a single-territory introductory offer create meets a 409 for a
// territory that already has an offer. The command keeps failing and names the
// existing offer with the commands that inspect or replace it.
func TestSubscriptionsIntroductoryOffersCreateConflictNamesTheExistingOffer(t *testing.T) {
	const conflictBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"There is a problem with the request entity","detail":"Apple conflict detail."}]}`
	const offers = `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-gb","relationships":{"territory":{"data":{"type":"territories","id":"GBR"}}}},{"type":"subscriptionIntroductoryOffers","id":"offer-us","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}]}`
	args := []string{
		"subscriptions", "offers", "introductory", "create", "--subscription-id", "8000000001", "--territory", "USA",
		"--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1",
	}

	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	for range 3 {
		reg.Register(asctest.POST("/v1/subscriptionIntroductoryOffers"), asctest.JSON(http.StatusConflict, conflictBody))
		reg.Register(asctest.GET("/v1/subscriptions/8000000001/introductoryOffers", "include=territory", "limit=200"), asctest.JSON(http.StatusOK, offers))
	}

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)

	if code != cmd.ExitConflict || stdout != "" {
		t.Fatalf("exit code = %d, stdout = %q, want %d and empty (stderr %q)", code, stdout, cmd.ExitConflict, stderr)
	}
	want := "Hint: Subscription 8000000001 already has introductory offer offer-us in USA. See it with `asc subscriptions offers introductory view --subscription-id 8000000001 --id offer-us`; to replace it, delete it with `asc subscriptions offers introductory delete --id offer-us --confirm` and rerun.\n"
	if !strings.Contains(stderr, "Apple conflict detail.") || !strings.HasSuffix(stderr, want) || strings.Count(stderr, "Hint:") != 1 {
		t.Fatalf("stderr = %q, want Apple's detail and to end with the one hint %q", stderr, want)
	}

	out, machineErr, machineCode := runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, args...)...)
	if machineCode != cmd.ExitConflict {
		t.Fatalf("JSON exit code = %d, want %d", machineCode, cmd.ExitConflict)
	}
	checkCatalogCommandHint(t, out, machineErr, cmd.ExitConflict, http.StatusConflict,
		"asc subscriptions offers introductory delete --id OFFER_ID --confirm", []string{"8000000001", "offer-us"})

	_, _, runErr := runRootWithDeps(t, stubClient(t, reg), args...)
	diagnostic, ok := shared.DiagnosticFromError(runErr)
	if !errors.Is(runErr, asc.ErrConflict) || !ok || diagnostic.Code != shared.DiagnosticResourceConflict || diagnostic.Parameter != "--territory" {
		t.Fatalf("run error = %v, diagnostic = %+v (ok=%t), want a resource_conflict on --territory", runErr, diagnostic, ok)
	}
}
