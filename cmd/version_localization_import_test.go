package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunVersionLocalizationImportPreservesRejection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locales.json")
	if err := os.WriteFile(path, []byte(`{"en-US":{"name":"Premium"},"fr-FR":{"name":"Premium FR"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	run := runSubscriptionPricingCommand(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/subscriptionVersions/ver-1/localizations":
			fmt.Fprint(w, `{"data":[{"type":"subscriptionLocalizations","id":"loc-en","attributes":{"locale":"en-US","name":"Premium"}}]}`)
		case "POST /v2/subscriptionLocalizations":
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"Conflict","detail":"rejected text"}]}`)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}, "--error-format=json", "subscriptions", "versions", "localizations", "import", "--version-id", "ver-1", "--file", path, "--confirm", "--output", "json")
	if run.exitCode != ExitError || run.context.OutcomeKind != telemetry.OutcomeConflict || run.context.HTTPStatus != http.StatusConflict {
		t.Fatalf("exit %d, outcome %s, status %d", run.exitCode, run.context.OutcomeKind, run.context.HTTPStatus)
	}
	var envelope struct{ Error jsonError }
	if err := json.Unmarshal([]byte(run.stderr), &envelope); err != nil || envelope.Error.HTTPStatus != http.StatusConflict || strings.Contains(run.stderr, "rejected text") || !strings.Contains(run.stdout, "rejected text") {
		t.Fatalf("stdout=%q stderr=%q", run.stdout, run.stderr)
	}
}

func TestRunVersionLocalizationImportMultiLocalePreservesFirstFailure(t *testing.T) {
	t.Setenv("ASC_READ_ONLY", "")
	path := filepath.Join(t.TempDir(), "locales.json")
	if err := os.WriteFile(path, []byte(`{"fr-FR":{"name":"Premium FR"},"de-DE":{"name":"Premium DE"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	postCalls := 0
	run := runSubscriptionPricingCommand(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/subscriptionVersions/ver-1/localizations":
			fmt.Fprint(w, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionVersions/ver-1/localizations"}}`)
		case "POST /v2/subscriptionLocalizations":
			postCalls++
			if postCalls == 1 {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"Conflict","detail":"first locale conflict"}]}`)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Server Error","detail":"second locale error"}]}`)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}, "--error-format=json", "subscriptions", "versions", "localizations", "import", "--version-id", "ver-1", "--file", path, "--confirm", "--output", "json")
	if run.exitCode != ExitError || run.context.OutcomeKind != telemetry.OutcomeConflict || run.context.HTTPStatus != http.StatusConflict {
		t.Fatalf("exit %d, outcome %s, status %d", run.exitCode, run.context.OutcomeKind, run.context.HTTPStatus)
	}
	var envelope struct{ Error jsonError }
	if err := json.Unmarshal([]byte(run.stderr), &envelope); err != nil || envelope.Error.HTTPStatus != http.StatusConflict {
		t.Fatalf("stderr=%q", run.stderr)
	}
	if !strings.Contains(run.stdout, `"failed":2`) || !strings.Contains(run.stdout, "first locale conflict") || !strings.Contains(run.stdout, "second locale error") {
		t.Fatalf("stdout=%q, want both failures in receipt", run.stdout)
	}
}

// Every locale of an import into a live version is refused, so the failure must
// name the way forward like the single-locale commands do.
func TestRunVersionLocalizationImportUnmodifiableVersionPointsAtANewVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locales.json")
	if err := os.WriteFile(path, []byte(`{"en-US":{"name":"Premium"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		command, listPath, createPath, code, want string
	}{
		{"iap", "/v1/inAppPurchaseVersions/ver-1/localizations", "/v2/inAppPurchaseLocalizations", "IAP_VERSION_UNMODIFIABLE", "asc iap versions create --iap-id IAP_ID"},
		{"subscriptions", "/v1/subscriptionVersions/ver-1/localizations", "/v2/subscriptionLocalizations", "SUBSCRIPTION_VERSION_UNMODIFIABLE", "asc subscriptions versions create --subscription-id SUBSCRIPTION_ID"},
		{"subscriptions groups", "/v1/subscriptionGroupVersions/ver-1/localizations", "/v2/subscriptionGroupLocalizations", "SUBSCRIPTION_GROUP_VERSION_UNMODIFIABLE", "asc subscriptions groups versions create --group-id GROUP_ID"},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(test.command+"/"+format, func(t *testing.T) {
				args := append([]string{"--error-format=" + format}, strings.Fields(test.command)...)
				args = append(args, "versions", "localizations", "import", "--version-id", "ver-1", "--file", path, "--confirm", "--output", "json")
				run := runSubscriptionPricingCommand(t, func(w http.ResponseWriter, req *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch req.Method + " " + req.URL.Path {
					case "GET " + test.listPath:
						fmt.Fprint(w, `{"data":[],"links":{}}`)
					case "POST " + test.createPath:
						w.WriteHeader(http.StatusConflict)
						fmt.Fprintf(w, `{"errors":[{"status":"409","code":"STATE_ERROR.%s","title":"Version unmodifiable","detail":"Apple conflict detail."}]}`, test.code)
					default:
						t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
						w.WriteHeader(http.StatusBadRequest)
					}
				}, args...)
				if run.exitCode == ExitSuccess || strings.Count(run.stderr, test.want) != 1 {
					t.Fatalf("exit %d, stderr = %q, want one %q", run.exitCode, run.stderr, test.want)
				}
			})
		}
	}
}
