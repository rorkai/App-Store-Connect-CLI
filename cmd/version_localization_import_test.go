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
