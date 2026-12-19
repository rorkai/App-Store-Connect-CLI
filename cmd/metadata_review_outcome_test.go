package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunMetadataReviewPlanFailuresAreClassified(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plan.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}

	runLocalInputOutcomeCase(t, localInputOutcomeCase{
		name:             "malformed plan",
		args:             []string{"metadata", "status", "--review-dir", dir},
		wantStderrPrefix: "Error: metadata plan: parse " + filepath.Join(dir, "plan.json") + ": invalid character 'b'",
		wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
		wantParameter:    "--review-dir",
	})

	t.Run("malformed approval", func(t *testing.T) {
		reviewDir := writeGeneratedMetadataPlan(t)
		approvalPath := filepath.Join(reviewDir, "approved.json")
		if err := os.WriteFile(approvalPath, []byte("{bad"), 0o600); err != nil {
			t.Fatal(err)
		}

		runLocalInputOutcomeCase(t, localInputOutcomeCase{
			name:             "malformed approval",
			args:             []string{"metadata", "status", "--review-dir", reviewDir},
			wantStderrPrefix: "Error: metadata approve: parse " + approvalPath + ": invalid character 'b'",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--review-dir",
		})

		resetReportFlags(t)
		jsonStdout, jsonStderr := captureCommandOutput(t, func() {
			if code := Run([]string{"--error-format", "json", "metadata", "status", "--review-dir", reviewDir}, "5.15.0"); code != ExitError {
				t.Fatalf("json exit code = %d, want %d", code, ExitError)
			}
		})
		var envelope struct{ Error jsonError }
		if err := json.Unmarshal([]byte(jsonStderr), &envelope); err != nil {
			t.Fatalf("decode json stderr %q: %v", jsonStderr, err)
		}
		if jsonStdout != "" || envelope.Error.Type != string(shared.DiagnosticFileInvalidFormat) ||
			!strings.Contains(envelope.Error.Hint, "Remove REVIEW_DIR/approved.json") ||
			strings.Contains(jsonStderr, reviewDir) {
			t.Fatalf("stdout=%q stderr=%q", jsonStdout, jsonStderr)
		}
	})

	for _, test := range []struct {
		name       string
		planHash   any
		wantStderr string
	}{
		{name: "mismatched planHash", planHash: "0000000000000000000000000000000000000000000000000000000000000000", wantStderr: "Error: metadata plan artifact planHash does not match its contents; rerun asc metadata plan"},
		{name: "missing planHash", planHash: nil, wantStderr: "Error: metadata plan artifact is missing planHash"},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			reviewDir := writeGeneratedMetadataPlan(t)
			planPath := filepath.Join(reviewDir, "plan.json")
			raw, err := os.ReadFile(planPath)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if test.planHash == nil {
				delete(doc, "planHash")
			} else {
				doc["planHash"] = test.planHash
			}
			tampered, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(planPath, tampered, 0o600); err != nil {
				t.Fatal(err)
			}

			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			gotExit, gotContext := captureOutcomeTelemetry(t)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run([]string{"metadata", "status", "--review-dir", reviewDir}, "5.15.0"); code != ExitUsage {
					t.Fatalf("exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" || !strings.HasPrefix(stderr, test.wantStderr) {
				t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
			}
			if *gotExit != ExitUsage ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
				gotContext.ErrorKind != telemetry.ErrorKindInvalidValue ||
				gotContext.DiagnosticCode != string(shared.DiagnosticFileInvalidFormat) ||
				gotContext.FailureParameter != "--review-dir" {
				t.Fatalf("exit=%d context=%+v, want usage_error/invalid_value/file_invalid_format/--review-dir", *gotExit, *gotContext)
			}

			resetReportFlags(t)
			_, jsonStderr := captureCommandOutput(t, func() {
				if code := Run([]string{"--error-format", "json", "metadata", "status", "--review-dir", reviewDir}, "5.15.0"); code != ExitUsage {
					t.Fatalf("json exit code = %d, want %d", code, ExitUsage)
				}
			})
			var envelope struct{ Error jsonError }
			if err := json.Unmarshal([]byte(jsonStderr), &envelope); err != nil {
				t.Fatalf("decode json stderr %q: %v", jsonStderr, err)
			}
			if !strings.HasPrefix(envelope.Error.Hint, "Generate a fresh plan with asc metadata plan") {
				t.Fatalf("json hint = %q, want the regenerate-plan recovery", envelope.Error.Hint)
			}
		})
	}
}

func writeGeneratedMetadataPlan(t *testing.T) string {
	t.Helper()
	resetReportFlags(t)
	tempDir := t.TempDir()
	metaDir := filepath.Join(tempDir, "metadata")
	reviewDir := filepath.Join(tempDir, "review")
	if err := os.MkdirAll(filepath.Join(metaDir, "app-info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metaDir, "app-info", "en-US.json"), []byte(`{"name":"Local Name"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/v1/apps/123456789/appStoreVersions":
			fmt.Fprint(w, `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{}}`)
		case "/v1/apps/123456789/appInfos":
			fmt.Fprint(w, `{"data":[{"type":"appInfos","id":"ai-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`)
		case "/v1/appInfos/ai-1/appInfoLocalizations":
			fmt.Fprint(w, `{"data":[{"type":"appInfoLocalizations","id":"ail-1","attributes":{"locale":"en-US","name":"Remote Name"}}],"links":{}}`)
		case "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations":
			fmt.Fprint(w, `{"data":[{"type":"appStoreVersionLocalizations","id":"vl-1","attributes":{"locale":"en-US","description":"Desc"}}],"links":{}}`)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	useOutcomeTestClient(t, server.URL)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"metadata", "plan", "--app", "123456789", "--version", "1.2.3", "--dir", metaDir, "--review-dir", reviewDir}, "5.15.0"); code != ExitSuccess {
			t.Fatalf("metadata plan exit code = %d, want %d", code, ExitSuccess)
		}
	})
	if stdout == "" || stderr != "" {
		t.Fatalf("metadata plan stdout=%q stderr=%q", stdout, stderr)
	}
	return reviewDir
}
