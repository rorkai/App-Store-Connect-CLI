package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestIntroductoryOfferAmbiguousConflict(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			run := runSubscriptionPricingCommand(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/subscriptionIntroductoryOffers":
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"Conflict","detail":"Check the offer."}]}`)
				case "GET /v1/subscriptions/123/introductoryOffers":
					fmt.Fprint(w, `{"data":[
       {"type":"subscriptionIntroductoryOffers","id":"first","attributes":{"targetSubscriptionPlanType":"MONTHLY"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},
       {"type":"subscriptionIntroductoryOffers","id":"second","attributes":{"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}
     ],"links":{}}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}, strings.Fields("--error-format "+format+" subscriptions offers introductory create --subscription-id 123 --territory USA --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1")...)
			if run.exitCode != ExitConflict || run.stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q", run.exitCode, run.stdout, run.stderr)
			}
			if run.context.DiagnosticCode != "resource_conflict" || run.context.FailureParameter != "--territory" {
				t.Fatalf("lost territory conflict diagnostic: %+v", run.context)
			}
			hint := run.stderr
			if format == "json" {
				var envelope struct{ Error struct{ Hint string } }
				if err := json.Unmarshal([]byte(run.stderr), &envelope); err != nil {
					t.Fatal(err)
				}
				hint = envelope.Error.Hint
			}
			if !strings.Contains(hint, "subscriptions offers introductory list") || strings.Contains(hint, "delete") {
				t.Fatalf("expected a read-only way to inspect both offers, got %q", hint)
			}
		})
	}
}
