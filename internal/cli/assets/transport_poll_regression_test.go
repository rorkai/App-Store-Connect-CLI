package assets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestScreenshotUploadSurvivesTransientSettlementRead(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Cleanup(asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond))
	root := t.TempDir()
	path := writeAssetsTestPNG(t, root, "01-home.png")
	size := fileSize(t, path)
	reads := 0
	var writes []string
	transport := assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			writes = append(writes, req.Method)
		}
		switch req.Method + " " + req.URL.Path {
		case "POST /v1/appScreenshots":
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"screenshot-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/upload","length":%d,"offset":0}]}}}`, size))
		case "PUT /upload":
			return assetsJSONResponse(http.StatusOK, "{}")
		case "PATCH /v1/appScreenshots/screenshot-1":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"screenshot-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
		case "GET /v1/appScreenshots/screenshot-1":
			reads++
			if reads == 1 {
				return nil, io.ErrUnexpectedEOF
			}
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, "screenshot-1", path))
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	client := newAssetsUploadTestClient(t)
	synctest.Test(t, func(t *testing.T) {
		result, pending, err := uploadScreenshotAsset(context.Background(), nil, client, "set-1", root, path)
		if err != nil || reads != 2 || result.AssetID != "screenshot-1" || result.State != "COMPLETE" || pending.AssetID != "" {
			t.Fatalf("result=%+v pending=%+v reads=%d err=%v, want completed upload after two reads", result, pending, reads, err)
		}
		if !slices.Equal(writes, []string{http.MethodPost, http.MethodPut, http.MethodPatch}) {
			t.Fatalf("write methods = %v, want one reserve, upload, and commit", writes)
		}
	})
}

func TestScreenshotUploadKeepsUploadedStateWhenDeliveryLagsCommit(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Cleanup(asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond))
	root := t.TempDir()
	path := writeAssetsTestPNG(t, root, "01-home.png")
	size := fileSize(t, path)
	awaiting := `{"data":{"type":"appScreenshots","id":"screenshot-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`
	transport := assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "POST /v1/appScreenshots":
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"screenshot-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/upload","length":%d,"offset":0}]}}}`, size))
		case "PUT /upload":
			return assetsJSONResponse(http.StatusOK, "{}")
		case "PATCH /v1/appScreenshots/screenshot-1", "GET /v1/appScreenshots/screenshot-1":
			return assetsJSONResponse(http.StatusOK, awaiting)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	client := newAssetsUploadTestClient(t)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, pending, err := uploadScreenshotAsset(ctx, nil, client, "set-1", root, path)
		if err == nil || pending.AssetID != "screenshot-1" || !pending.hasUploadedBytes() {
			t.Fatalf("pending=%+v err=%v, want resumable uploaded asset after settlement timeout", pending, err)
		}
	})
}

func TestScreenshotUploadRecoversLostCommitResponse(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	root := t.TempDir()
	path := writeAssetsTestPNG(t, root, "01-home.png")
	size := fileSize(t, path)
	checksum, err := computeFileChecksumInRoot(root, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, id, state, checksum    string
		commitBody                   string
		commitStatus                 int
		rejectTransfer               bool
		noWait, resume               bool
		readableCommit, lateMismatch bool
		wantState                    string
	}{
		{name: "malformed success receipt", id: "screenshot-1", state: "COMPLETE", checksum: checksum, commitStatus: http.StatusOK, commitBody: "{", wantState: "COMPLETE"},
		{name: "empty success receipt", id: "screenshot-1", state: "COMPLETE", checksum: checksum, commitStatus: http.StatusNoContent, wantState: "COMPLETE"},
		{name: "rejected transfer", rejectTransfer: true},
		{name: "rejected commit", commitStatus: http.StatusConflict, commitBody: `{"errors":[{"code":"ENTITY_ERROR","title":"Commit rejected"}]}`},
		{name: "server error after applied commit", id: "screenshot-1", state: "UPLOAD_COMPLETE", checksum: checksum, commitStatus: http.StatusServiceUnavailable, noWait: true, wantState: "UPLOAD_COMPLETE"},
		{name: "confirmed", id: "screenshot-1", state: "COMPLETE", checksum: checksum, wantState: "COMPLETE"},
		{name: "no wait", id: "screenshot-1", state: "UPLOAD_COMPLETE", noWait: true, wantState: "UPLOAD_COMPLETE"},
		{name: "resume", id: "screenshot-1", state: "COMPLETE", checksum: checksum, resume: true, wantState: "COMPLETE"},
		{name: "different checksum after recovery", id: "screenshot-1", state: "UPLOAD_COMPLETE", lateMismatch: true},
		{name: "different checksum after fresh commit", id: "screenshot-1", state: "COMPLETE", readableCommit: true, lateMismatch: true},
		{name: "different checksum without waiting", id: "screenshot-1", state: "UPLOAD_COMPLETE", readableCommit: true, lateMismatch: true, noWait: true},
		{name: "different checksum after resume commit", id: "screenshot-1", state: "COMPLETE", resume: true, readableCommit: true, lateMismatch: true},
		{name: "different checksum", id: "screenshot-1", state: "COMPLETE", checksum: "different"},
		{name: "different asset", id: "screenshot-2", state: "COMPLETE", checksum: checksum},
		{name: "not committed", id: "screenshot-1", state: "AWAITING_UPLOAD", checksum: checksum},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			transport := assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				methods = append(methods, req.Method)
				switch req.Method + " " + req.URL.Path {
				case "POST /v1/appScreenshots":
					return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"screenshot-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/upload","length":%d,"offset":0}]}}}`, size))
				case "PUT /upload":
					if tc.rejectTransfer {
						return assetsJSONResponse(http.StatusBadRequest, "{}")
					}
					return assetsJSONResponse(http.StatusOK, "{}")
				case "PATCH /v1/appScreenshots/screenshot-1":
					if tc.commitStatus != 0 {
						return assetsJSONResponse(tc.commitStatus, tc.commitBody)
					}
					if tc.readableCommit {
						return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"screenshot-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
					}
					resp, _ := assetsJSONResponse(http.StatusOK, "")
					resp.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
					return resp, nil
				case "DELETE /v1/appScreenshots/screenshot-1":
					return assetsJSONResponse(http.StatusNoContent, "")
				case "GET /v1/appScreenshots/screenshot-1":
					if tc.resume && len(methods) == 1 {
						return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"screenshot-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`)
					}
					state, remoteChecksum := tc.state, tc.checksum
					if tc.lateMismatch && (tc.readableCommit || len(methods) == 5) {
						remoteChecksum = "0123456789abcdef0123456789abcdef"
						if !tc.noWait {
							state = "COMPLETE"
						}
					}
					return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":%q}}}}`, tc.id, remoteChecksum, state))
				default:
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
			})
			previous := http.DefaultTransport
			http.DefaultTransport = transport
			t.Cleanup(func() { http.DefaultTransport = previous })

			ctx := withScreenshotNoWait(context.Background(), tc.noWait)
			client := newAssetsUploadTestClient(t)
			var result asc.AssetUploadResultItem
			var pending screenshotPendingAsset
			var err error
			wantMethods := []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodGet}
			if tc.resume {
				wantMethods = []string{http.MethodGet, http.MethodPatch, http.MethodGet}
				result, pending, err = reconcilePendingScreenshotAsset(ctx, nil, client, screenshotPendingAsset{
					AssetID: "screenshot-1", FileName: "01-home.png", FilePath: path, Checksum: checksum, State: "UPLOADED",
				}, root)
			} else {
				result, pending, err = uploadScreenshotAsset(ctx, nil, client, "set-1", root, path)
			}
			if tc.rejectTransfer {
				// The reservation was never committed, so the upload deletes it and the file stays resumable.
				wantMethods = []string{http.MethodPost, http.MethodPut, http.MethodDelete}
				if asc.UploadPhaseOf(err) != asc.UploadPhaseTransfer || pending.AssetID != "" {
					t.Fatalf("pending=%+v err=%v, want failed transfer with its reservation deleted", pending, err)
				}
			} else if tc.commitStatus == http.StatusConflict {
				wantMethods = []string{http.MethodPost, http.MethodPut, http.MethodPatch}
				if !errors.Is(err, asc.ErrConflict) || asc.UploadPhaseOf(err) != asc.UploadPhaseCommit || pending.AssetID != "screenshot-1" || pending.State != "UPLOADED" {
					t.Fatalf("pending=%+v err=%v, want API conflict and resumable upload", pending, err)
				}
			} else if tc.lateMismatch {
				if !tc.readableCommit {
					wantMethods = append(wantMethods, http.MethodGet)
				}
				if asc.UploadPhaseOf(err) != asc.UploadPhaseProcessing || !strings.Contains(err.Error(), "pending screenshot source checksum does not match") ||
					pending.AssetID != "screenshot-1" || pending.Checksum != checksum || result.AssetID != "" {
					t.Fatalf("result=%+v pending=%+v err=%v, want checksum mismatch and resumable upload", result, pending, err)
				}
			} else if tc.wantState != "" {
				if err != nil || pending.AssetID != "" || result.AssetID != "screenshot-1" || result.State != tc.wantState {
					t.Fatalf("result=%+v pending=%+v err=%v, want completed upload", result, pending, err)
				}
			} else if !errors.Is(err, io.ErrUnexpectedEOF) || pending.AssetID != "screenshot-1" || pending.State != "UPLOADED" {
				t.Fatalf("pending=%+v err=%v, want original commit error and resumable upload", pending, err)
			}
			if !slices.Equal(methods, wantMethods) {
				t.Fatalf("methods = %v, want %v", methods, wantMethods)
			}
		})
	}
}
