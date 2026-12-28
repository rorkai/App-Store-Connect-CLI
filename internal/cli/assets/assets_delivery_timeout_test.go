package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// A preview that App Store Connect is still processing when the wait runs out
// exists and is not ready; a wait that never read a state proves nothing.
func TestWaitForAssetDeliveryStateTimeoutReportsObservedState(t *testing.T) {
	for _, tc := range []struct {
		name, state  string
		wantNotReady bool
	}{
		{name: "still processing", state: "UPLOAD_COMPLETE", wantNotReady: true},
		{name: "no state read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				_, err := waitForAssetDeliveryState(ctx, "preview-1", func(context.Context) (*asc.AssetDeliveryState, error) {
					if tc.state == "" {
						return nil, nil
					}
					return &asc.AssetDeliveryState{State: tc.state}, nil
				})
				diagnostic, ok := shared.DiagnosticFromError(err)
				if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, asc.ErrUploadDeadline) || (ok && diagnostic.Code == shared.DiagnosticStateNotReady) != tc.wantNotReady {
					t.Fatalf("error %v, diagnostic %+v (ok=%v), want deadline+uploadDeadline and state_not_ready=%v", err, diagnostic, ok, tc.wantNotReady)
				}
			})
		})
	}
}

func TestWaitForAssetDeliveryStateCanceledDoesNotReportTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := waitForAssetDeliveryState(ctx, "preview-1", func(ctx context.Context) (*asc.AssetDeliveryState, error) {
		return nil, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if errors.Is(err, asc.ErrUploadDeadline) {
		t.Fatalf("canceled wait must not be marked as upload deadline: %v", err)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		t.Fatalf("canceled wait must not carry timeout diagnostic: %+v", diagnostic)
	}
}

func TestWaitForAssetDeliveryStateRequestTimeoutIsNotUploadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, err := waitForAssetDeliveryState(context.Background(), "preview-1", func(context.Context) (*asc.AssetDeliveryState, error) {
			return nil, context.DeadlineExceeded
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if errors.Is(err, asc.ErrUploadDeadline) {
			t.Fatalf("request timeout with active upload context must not be marked as upload deadline: %v", err)
		}
	})
}

// Catches one failed status check ending the wait: the upload then deletes the
// previews it already delivered.
func TestWaitForPreviewDeliverySurvivesTransientStatusFailure(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	checks := 0
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		checks++
		if checks == 1 {
			writeAssetsTestJSON(w, http.StatusServiceUnavailable, `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE"}]}`)
			return
		}
		writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
	}))
	synctest.Test(t, func(t *testing.T) {
		state, err := waitForPreviewDelivery(context.Background(), client, "preview-1", false)
		if err != nil || state != "COMPLETE" {
			t.Fatalf("waitForPreviewDelivery() = %q, %v; want COMPLETE after a retried status check", state, err)
		}
	})
}

// Catches a processing wait that runs out deleting the uploaded previews: with
// --replace the set would end up empty, and a rerun would upload them again.
// Also catches a plain upload keeping them, which a rerun then uploads twice, and
// a hint that leaves an earlier preview without its poster frame.
func TestVideoPreviewsUploadKeepsPreviewsStillProcessingAtTheDeadline(t *testing.T) {
	t.Setenv("ASC_UPLOAD_TIMEOUT", "5m")
	dir := t.TempDir()
	for _, name := range []string{"01.mov", "02.mov"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	type preview struct{ id, checksum, state string }
	previews := []preview{{id: "old", checksum: "old", state: "COMPLETE"}}
	created := 0
	render := func(p preview) string {
		return fmt.Sprintf(`{"type":"appPreviews","id":%q,"attributes":{"sourceFileChecksum":%q,"videoDeliveryState":{"state":%q},"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part","offset":0,"length":6}]}}`, p.id, p.checksum, p.state)
	}
	originalTransport := http.DefaultTransport
	http.DefaultTransport = assetsHandlerTransport(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/appPreviews/")
		index := slices.IndexFunc(previews, func(p preview) bool { return p.id == id })
		switch {
		case r.URL.Path == "/part":
		case r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/appPreviewSets/set-1/"):
			items := make([]string, len(previews))
			for i, p := range previews {
				items[i] = render(p)
			}
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(items, ",")+`]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/appPreviews":
			created++
			previews = append(previews, preview{id: fmt.Sprintf("new-%d", created), state: "AWAITING_UPLOAD"})
			writeAssetsTestJSON(w, http.StatusCreated, `{"data":`+render(previews[len(previews)-1])+`}`)
		case r.Method == http.MethodPatch && index >= 0:
			var body asc.AppPreviewUpdateRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode commit: %v", err)
			}
			previews[index].checksum = *body.Data.Attributes.SourceFileChecksum
			previews[index].state = map[bool]string{true: "COMPLETE", false: "PROCESSING"}[created%2 == 1]
			writeAssetsTestJSON(w, http.StatusOK, `{"data":`+render(previews[index])+`}`)
		case r.Method == http.MethodGet && index >= 0:
			writeAssetsTestJSON(w, http.StatusOK, `{"data":`+render(previews[index])+`}`)
		case r.Method == http.MethodDelete && index >= 0:
			previews = slices.Delete(previews, index, index+1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	upload := func(flags ...string) (result asc.AppPreviewUploadResult, err error) {
		client := newAssetsUploadTestClient(t)
		d, stdout, _ := newAssetsTestDeps(func() (*asc.Client, error) { return client, nil })
		cmd := assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{})
		if err := cmd.FlagSet.Parse(append([]string{"--version-localization", "LOC_ID", "--path", dir, "--device-type", "IPHONE_65", "--output", "json"}, flags...)); err != nil {
			t.Fatal(err)
		}
		synctest.Test(t, func(*testing.T) { err = cmd.Exec(context.Background(), nil) })
		if decodeErr := json.Unmarshal(stdout.Bytes(), &result); decodeErr != nil {
			t.Fatalf("decode %q: %v (command error %v)", stdout, decodeErr, err)
		}
		return result, err
	}

	result, err := upload()
	if !errors.Is(err, context.DeadlineExceeded) || len(previews) != 1 || len(result.Results) != 2 || result.Results[0].State != "rolled-back" || result.Results[1].State != "rolled-back" {
		t.Fatalf("plain upload: error %v, set %+v, receipt %+v; want both new previews removed", err, previews, result)
	}
	if hinted, ok := errors.AsType[*shared.HintedError](err); ok {
		t.Fatalf("plain upload hint = %q, want none that says the previews are still there", hinted.Hint)
	}

	result, err = upload("--replace", "--confirm", "--time-code", "00:00:07:00")
	diagnostic, _ := shared.DiagnosticFromError(err)
	if !errors.Is(err, context.DeadlineExceeded) || diagnostic.Code != shared.DiagnosticStateNotReady {
		t.Fatalf("error = %v, diagnostic %+v, want a state_not_ready timeout", err, diagnostic)
	}
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if !ok || !strings.Contains(hinted.Hint, `asc video-previews list --version-localization LOC_ID`) || !strings.Contains(hinted.Hint, "--skip-existing") {
		t.Fatalf("hint = %+v, want the status command and --skip-existing", hinted)
	}
	if command := "asc video-previews delete --id old --confirm"; !strings.Contains(hinted.Hint, command) {
		t.Fatalf("hint = %q, want %q: the rerun leaves the old preview in the set", hinted.Hint, command)
	}
	for _, id := range []string{"new-3", "new-4"} {
		if command := "asc video-previews set-poster-frame --id " + id + " --time-code 00:00:07:00"; !strings.Contains(hinted.Hint, command) {
			t.Fatalf("hint = %q, want %q: the --skip-existing rerun sets no frame on this preview", hinted.Hint, command)
		}
	}
	if len(previews) != 3 || len(result.Results) != 2 || result.Results[0].State != "COMPLETE" || result.Results[1].State != "PROCESSING" || len(result.Failures) != 1 {
		t.Fatalf("set = %+v, receipt = %+v; want the old preview and both new ones kept", previews, result)
	}

	previews = previews[1:] // the old preview, deleted as the hint says
	if result, err = upload("--skip-existing"); err != nil || created != 4 || len(result.Results) != 2 || !result.Results[0].Skipped || !result.Results[1].Skipped {
		t.Fatalf("rerun: error %v, %d reservations, receipt %+v; want both files skipped", err, created, result)
	}
}
