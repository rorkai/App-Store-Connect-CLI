package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

const (
	previewUploadCreateAppPreview = `POST /v1/appPreviews {"data":{"type":"appPreviews","attributes":{"fileSize":13,"fileName":"preview.mov","mimeType":"video/quicktime"},"relationships":{"appPreviewSet":{"data":{"type":"appPreviewSets","id":"set-1"}}}}}` + "\n"
	previewUploadPutBytes         = `PUT upload.example/preview-1 `
	previewUploadCommit           = `PATCH /v1/appPreviews/preview-1 {"data":{"type":"appPreviews","id":"preview-1","attributes":{"sourceFileChecksum":"eaf168573c1b42c40001436e7cd2f1d5","uploaded":true}}}` + "\n"
	previewUploadPoll             = `GET /v1/appPreviews/preview-1 `
)

// TestProductPagesPreviewSetsUploadRequests pins the exact request sequence and
// bodies of localization preview uploads. It catches a treatment preview set
// created under the wrong relationship, a duplicate set when one already
// exists, and any change to what custom product page uploads send.
func TestProductPagesPreviewSetsUploadRequests(t *testing.T) {
	const noSets = `{"data":[]}`
	const iphone65Set = `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`

	tests := []struct {
		name         string
		command      []string
		extraArgs    []string
		setsPath     string
		existingSets string
		wantFirst    []string
		wantLast     []string
		wantIDField  string
		setsPages    int
	}{
		{
			name:         "custom page upload creates the missing set",
			command:      []string{"product-pages", "custom-pages", "localizations", "preview-sets", "upload"},
			setsPath:     "/v1/appCustomProductPageLocalizations/loc-1/appPreviewSets",
			existingSets: noSets,
			wantFirst: []string{
				`POST /v1/appPreviewSets {"data":{"type":"appPreviewSets","attributes":{"previewType":"IPHONE_65"},"relationships":{"appCustomProductPageLocalization":{"data":{"type":"appCustomProductPageLocalizations","id":"loc-1"}}}}}` + "\n",
			},
			wantIDField: "customProductPageLocalizationId",
		},
		{
			name:         "custom page sync replaces the existing set contents",
			command:      []string{"product-pages", "custom-pages", "localizations", "preview-sets", "sync"},
			extraArgs:    []string{"--confirm"},
			setsPath:     "/v1/appCustomProductPageLocalizations/loc-1/appPreviewSets",
			existingSets: iphone65Set,
			wantFirst:    []string{`GET /v1/appPreviewSets/set-1/appPreviews `},
			wantLast:     []string{`DELETE /v1/appPreviews/old-1 `},
			wantIDField:  "customProductPageLocalizationId",
		},
		{
			name:         "treatment upload creates the missing set",
			command:      []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "upload"},
			setsPath:     "/v1/appStoreVersionExperimentTreatmentLocalizations/loc-1/appPreviewSets",
			existingSets: noSets,
			wantFirst: []string{
				`POST /v1/appPreviewSets {"data":{"type":"appPreviewSets","attributes":{"previewType":"IPHONE_65"},"relationships":{"appStoreVersionExperimentTreatmentLocalization":{"data":{"type":"appStoreVersionExperimentTreatmentLocalizations","id":"loc-1"}}}}}` + "\n",
			},
			wantIDField: "experimentTreatmentLocalizationId",
		},
		{
			name:         "treatment upload reuses the existing set",
			command:      []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "upload"},
			setsPath:     "/v1/appStoreVersionExperimentTreatmentLocalizations/loc-1/appPreviewSets",
			existingSets: iphone65Set,
			wantIDField:  "experimentTreatmentLocalizationId",
		},
		{
			name:         "custom page sync finds the set on a later page",
			command:      []string{"product-pages", "custom-pages", "localizations", "preview-sets", "sync"},
			extraArgs:    []string{"--confirm"},
			setsPath:     "/v1/appCustomProductPageLocalizations/loc-1/appPreviewSets",
			existingSets: iphone65Set,
			setsPages:    2,
			wantFirst:    []string{`GET /v1/appPreviewSets/set-1/appPreviews `},
			wantLast:     []string{`DELETE /v1/appPreviews/old-1 `},
			wantIDField:  "customProductPageLocalizationId",
		},
		{
			name:         "treatment upload finds the set on a later page",
			command:      []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "upload"},
			setsPath:     "/v1/appStoreVersionExperimentTreatmentLocalizations/loc-1/appPreviewSets",
			existingSets: iphone65Set,
			setsPages:    2,
			wantIDField:  "experimentTreatmentLocalizationId",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			filePath := writePreviewUploadFile(t)

			var got []string
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				got = append(got, previewUploadRequestLine(t, req))
				switch {
				case req.Method == http.MethodGet && req.URL.Path == tc.setsPath && tc.setsPages == 2 && req.URL.Query().Get("cursor") == "":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-0","attributes":{"previewType":"IPAD_PRO_3GEN_129"}}],"links":{"next":"https://api.appstoreconnect.apple.com`+tc.setsPath+`?cursor=page-2"}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == tc.setsPath:
					return jsonHTTPResponse(http.StatusOK, tc.existingSets), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviewSets":
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appPreviews","id":"old-1"}]}`), nil
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/appPreviews/old-1":
					return jsonHTTPResponse(http.StatusNoContent, ""), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/preview-1","length":13,"offset":0}]}}}`), nil
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					return jsonHTTPResponse(http.StatusOK, `{}`), nil
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/appPreviews/preview-1":
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"uploaded":true}}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviews/preview-1":
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"COMPLETE"}}}}`), nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			}))

			args := append([]string{}, tc.command...)
			args = append(args, "--localization-id", "loc-1", "--path", filePath, "--device-type", "IPHONE_65", "--output", "json")
			args = append(args, tc.extraArgs...)

			root := RootCommand("1.2.3")
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				if err := root.Run(context.Background()); err != nil {
					t.Fatalf("Run() error: %v", err)
				}
			})
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}

			want := []string{"GET " + tc.setsPath + " "}
			if tc.setsPages == 2 {
				want = append(want, "GET "+tc.setsPath+"?cursor=page-2 ")
			}
			want = append(want, tc.wantFirst...)
			want = append(want, previewUploadCreateAppPreview, previewUploadPutBytes, previewUploadCommit, previewUploadPoll)
			want = append(want, tc.wantLast...)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}

			var parsed map[string]any
			if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
				t.Fatalf("failed to parse stdout JSON: %v (stdout=%q)", err, stdout)
			}
			if parsed[tc.wantIDField] != "loc-1" || parsed["setId"] != "set-1" || parsed["previewType"] != "IPHONE_65" {
				t.Fatalf("unexpected receipt: %s", stdout)
			}
			if results, ok := parsed["results"].([]any); !ok || len(results) != 1 {
				t.Fatalf("expected one upload result, got %#v", parsed["results"])
			}
		})
	}
}

// TestProductPagesExperimentTreatmentLocalizationPreviewSetsUploadFailureRollsBackSet
// catches an empty set left behind on the treatment after a failed upload, and
// a failed upload that exits without printing which file failed.
func TestProductPagesExperimentTreatmentLocalizationPreviewSetsUploadFailureRollsBackSet(t *testing.T) {
	setupAuth(t)
	filePath := writePreviewUploadFile(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/appStoreVersionExperimentTreatmentLocalizations/tloc-1/appPreviewSets"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.POST("/v1/appPreviewSets").JSONBody(`{"data":{"type":"appPreviewSets","attributes":{"previewType":"IPHONE_65"},"relationships":{"appStoreVersionExperimentTreatmentLocalization":{"data":{"type":"appStoreVersionExperimentTreatmentLocalizations","id":"tloc-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}}`))
	reg.Register(asctest.POST("/v1/appPreviews").JSONBody(`{"data":{"type":"appPreviews","attributes":{"fileSize":13,"fileName":"preview.mov","mimeType":"video/quicktime"},"relationships":{"appPreviewSet":{"data":{"type":"appPreviewSets","id":"set-1"}}}}}`),
		asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"not allowed"}]}`))
	reg.Register(asctest.GET("/v1/appPreviewSets/set-1/appPreviews"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	deletedSet := false
	reg.Register(asctest.DELETE("/v1/appPreviewSets/set-1"), func(req *http.Request) (*http.Response, error) {
		deletedSet = true
		return asctest.JSON(http.StatusNoContent, "")(req)
	})

	stdout, _, runErr := runCommand(t, []string{
		"product-pages", "experiments", "treatments", "localizations", "preview-sets", "upload",
		"--localization-id", "tloc-1", "--path", filePath, "--device-type", "IPHONE_65", "--output", "json",
	})

	if runErr == nil || !strings.HasPrefix(runErr.Error(), "experiments treatments localizations preview-sets upload: ") {
		t.Fatalf("Run() error = %v, want the command-prefixed upload failure", runErr)
	}
	if !deletedSet {
		t.Fatal("expected the set created by this run to be deleted")
	}
	var parsed struct {
		SetID    string `json:"setId"`
		Failures []struct {
			FileName string `json:"fileName"`
		} `json:"failures"`
	}
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("failed to parse stdout JSON: %v (stdout=%q)", err, stdout)
	}
	if parsed.SetID != "set-1" || len(parsed.Failures) != 1 || parsed.Failures[0].FileName != "preview.mov" {
		t.Fatalf("unexpected failure receipt: %s", stdout)
	}
}

// Catches a rerun after a processing timeout leaving the same video in the set
// twice: these upload commands have no --skip-existing, so they must roll back.
// sync replaces the whole set on a rerun and keeps what it uploaded until then.
func TestProductPagesPreviewSetsRerunAfterProcessingTimeoutLeavesOneCopy(t *testing.T) {
	customPage := []string{"product-pages", "custom-pages", "localizations", "preview-sets"}
	for _, tc := range []struct {
		name                      string
		args                      []string
		wantTimeout, wantComplete []string
	}{
		{"custom page upload", append(slices.Clone(customPage), "upload"), []string{"old"}, []string{"old", "new-2"}},
		{"custom page sync", append(slices.Clone(customPage), "sync", "--confirm"), []string{"old", "new-1"}, []string{"new-2"}},
		{"treatment upload", []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "upload"}, []string{"old"}, []string{"old", "new-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_UPLOAD_TIMEOUT", "5m")
			members, created, state := []string{"old"}, 0, "PROCESSING"
			preview := func(id string) string {
				return fmt.Sprintf(`{"type":"appPreviews","id":%q,"attributes":{"videoDeliveryState":{"state":%q},"uploadOperations":[{"method":"PUT","url":"https://upload.example/part","length":13,"offset":0}]}}`, id, state)
			}
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				id := strings.TrimPrefix(req.URL.Path, "/v1/appPreviews/")
				switch {
				case req.URL.Host == "upload.example":
					return jsonHTTPResponse(http.StatusOK, ""), nil
				case strings.HasSuffix(req.URL.Path, "Localizations/loc-1/appPreviewSets"):
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`), nil
				case req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
					items := make([]string, len(members))
					for i, member := range members {
						items[i] = preview(member)
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`]}`), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
					created++
					members = append(members, fmt.Sprintf("new-%d", created))
					return jsonHTTPResponse(http.StatusCreated, `{"data":`+preview(members[len(members)-1])+`}`), nil
				case req.Method == http.MethodDelete && slices.Contains(members, id):
					members = slices.DeleteFunc(members, func(member string) bool { return member == id })
					return jsonHTTPResponse(http.StatusNoContent, ""), nil
				case (req.Method == http.MethodPatch || req.Method == http.MethodGet) && slices.Contains(members, id):
					return jsonHTTPResponse(http.StatusOK, `{"data":`+preview(id)+`}`), nil
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				return jsonHTTPResponse(http.StatusBadRequest, `{}`), nil
			})
			installDefaultTransport(t, transport)
			args := append(slices.Clone(tc.args), "--localization-id", "loc-1", "--path", writePreviewUploadFile(t), "--device-type", "IPHONE_65", "--output", "json")
			run := func() (err error) {
				d, _, _ := newTestDeps(t, stubClient(t, transport))
				root := rootcmd.RootCommandWithDeps("1.2.3", d)
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				synctest.Test(t, func(*testing.T) { err = root.Run(context.Background()) })
				return err
			}

			err := run()
			if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(members, tc.wantTimeout) {
				t.Fatalf("after the timeout: error %v, previews %v, want a timeout and %v", err, members, tc.wantTimeout)
			}
			if kept := strings.Contains(err.Error(), "may still finish processing"); kept != slices.Contains(members, "new-1") {
				t.Fatalf("error %q does not match the previews left in the set %v", err, members)
			}
			state = "COMPLETE"
			if err := run(); err != nil || !slices.Equal(members, tc.wantComplete) {
				t.Fatalf("after the rerun: error %v, previews %v, want %v", err, members, tc.wantComplete)
			}
		})
	}
}

func writePreviewUploadFile(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "preview.mov")
	if err := os.WriteFile(path, []byte("preview-bytes"), 0o600); err != nil {
		t.Fatalf("write preview: %v", err)
	}
	return path
}

func previewUploadRequestLine(t *testing.T, req *http.Request) string {
	t.Helper()

	if req.URL.Host == "upload.example" {
		return fmt.Sprintf("%s %s%s ", req.Method, req.URL.Host, req.URL.Path)
	}
	body := ""
	if req.Body != nil {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		body = string(data)
	}
	return fmt.Sprintf("%s %s %s", req.Method, req.URL.RequestURI(), body)
}
