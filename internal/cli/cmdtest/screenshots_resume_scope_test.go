package cmdtest

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestRunScreenshotsResumeRequiresIndependentScopeAndLiveMembership(t *testing.T) {
	for _, tc := range []struct {
		name                                         string
		pending, upload, drift, ownerDrift, unscoped bool
		change                                       string
		pagination, nextURL                          string
		relative                                     bool
		wantWrites                                   int
	}{
		{name: "scoped reorder", wantWrites: 1},
		{name: "scoped pending commit", pending: true, wantWrites: 2},
		{name: "unscoped receipt", unscoped: true},
		{name: "wrong selected app", change: "app"},
		{name: "changed receipt localization", change: "localization"},
		{name: "changed receipt display", change: "display"},
		{name: "changed receipt set", change: "set"},
		{name: "foreign pending asset", pending: true, change: "pending"},
		{name: "foreign order member", change: "order"},
		{name: "omitted order member", change: "omitted"},
		{name: "duplicate order member", change: "duplicate"},
		{name: "membership drift before reorder", drift: true},
		{name: "membership drift before pending read", pending: true, drift: true},
		{name: "membership drift before reservation", upload: true, drift: true},
		{name: "ownership drift before reorder", ownerDrift: true},
		{name: "owned absolute pagination", pagination: "all", wantWrites: 1},
		{name: "owned relative pagination", pagination: "all", relative: true, wantWrites: 1},
		{name: "foreign localization continuation", pagination: "sets", nextURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/other/appScreenshotSets?cursor=outside"},
		{name: "foreign inventory continuation", pagination: "inventory", nextURL: "https://api.appstoreconnect.apple.com/v1/appScreenshotSets/other/appScreenshots?cursor=outside"},
		{name: "foreign ordering continuation", pagination: "order", nextURL: "https://api.appstoreconnect.apple.com/v1/appScreenshotSets/other/relationships/appScreenshots?cursor=outside"},
		{name: "inventory changed collection", pagination: "inventory", nextURL: "https://api.appstoreconnect.apple.com/v1/appScreenshotSets/set-1/relationships/appScreenshots?cursor=outside"},
		{name: "ordering changed collection", pagination: "order", nextURL: "https://api.appstoreconnect.apple.com/v1/appScreenshotSets/set-1/appScreenshots?cursor=outside"},
		{name: "encoded collection alias", pagination: "inventory", nextURL: "https://api.appstoreconnect.apple.com/v1/appScreenshotSets/%73et-1/appScreenshots?cursor=outside"},
		{name: "query-only continuation", pagination: "sets", nextURL: "?cursor=outside"},
		{name: "untrusted continuation origin", pagination: "inventory", nextURL: "https://invalid.example/v1/appScreenshotSets/set-1/appScreenshots?cursor=outside"},
		{name: "continuation userinfo", pagination: "order", nextURL: "https://wrong@api.appstoreconnect.apple.com/v1/appScreenshotSets/set-1/relationships/appScreenshots?cursor=outside"},
		{name: "alternate supported origin sets", pagination: "sets", nextURL: "https://api.enterprise.developer.apple.com/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets?cursor=outside"},
		{name: "alternate supported origin inventory", pagination: "inventory", nextURL: "https://api.enterprise.developer.apple.com/v1/appScreenshotSets/set-1/appScreenshots?cursor=outside"},
		{name: "alternate supported origin ordering", pagination: "order", nextURL: "https://api.enterprise.developer.apple.com/v1/appScreenshotSets/set-1/relationships/appScreenshots?cursor=outside"},
		{name: "continuation fragment", pagination: "order", nextURL: "https://api.appstoreconnect.apple.com/v1/appScreenshotSets/set-1/relationships/appScreenshots?cursor=outside#foreign"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			dir := t.TempDir()
			file := writeCmdtestScreenshotPNG(t, dir, "01-home.png")
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			checksum := fmt.Sprintf("%x", md5.Sum(data))
			members := []string{"two", "one"}
			ordered := []string{"one", "two"}
			if tc.pending {
				members = []string{"pending", "one"}
				ordered = []string{"one"}
			}
			if tc.upload {
				members = []string{"one"}
				ordered = []string{"one"}
			}
			record := map[string]any{"versionLocalizationId": "LOC_123", "displayType": "APP_IPHONE_65", "setId": "set-1", "orderedIds": ordered}
			if tc.pending || tc.upload {
				record["rootPath"] = dir
				record["files"] = []string{file}
				record["pendingFiles"] = []string{file}
			}
			if tc.pending {
				assetID := "pending"
				if tc.change == "pending" {
					assetID = "foreign"
				}
				record["pendingAssets"] = []map[string]string{{"assetId": assetID, "fileName": filepath.Base(file), "filePath": file, "checksum": checksum, "state": "UPLOADED"}}
			}
			switch tc.change {
			case "localization":
				record["versionLocalizationId"] = "other-localization"
			case "display":
				record["displayType"] = "APP_IPAD_PRO_3GEN_129"
			case "set":
				record["setId"] = "other-set"
			case "order":
				record["orderedIds"] = []string{"one", "foreign"}
			case "omitted":
				record["orderedIds"] = []string{"one"}
			case "duplicate":
				record["orderedIds"] = []string{"one", "one", "two"}
			}
			payload, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			artifact := filepath.Join(dir, "resume.json")
			if err := os.WriteFile(artifact, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			writes, detailReads, inventoryReads, ownerReads := 0, 0, 0, 0
			pageReads, offScopeReads := 0, 0
			committed := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method != http.MethodGet {
					writes++
				}
				if r.URL.Query().Get("cursor") == "outside" {
					offScopeReads++
					if err := json.NewEncoder(w).Encode(map[string]any{"data": []any{}}); err != nil {
						t.Error(err)
					}
					return
				}
				collection := func(kind string, data []map[string]any) map[string]any {
					response := map[string]any{"data": data}
					if tc.pagination != "all" && tc.pagination != kind {
						return response
					}
					if r.URL.Query().Get("cursor") == "page-2" {
						pageReads++
						if kind != "sets" {
							response["data"] = data[1:]
						}
						return response
					}
					next := tc.nextURL
					if next == "" {
						next = r.URL.Path + "?cursor=page-2&limit=1"
						if !tc.relative {
							next = "https://api.appstoreconnect.apple.com" + next
						}
						if kind == "sets" {
							response["data"] = []map[string]any{}
						} else {
							response["data"] = data[:1]
						}
					}
					response["links"] = map[string]string{"next": next}
					return response
				}
				var response any
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/appStoreVersionLocalizations/LOC_123":
					q := r.URL.Query()
					if q.Get("include") != "appStoreVersion" || q.Get("fields[appStoreVersionLocalizations]") != "appStoreVersion" || q.Get("fields[appStoreVersions]") != "app" {
						t.Errorf("unexpected localization query: %s", r.URL)
					}
					response = map[string]any{"data": map[string]any{"type": "appStoreVersionLocalizations", "id": "LOC_123", "relationships": map[string]any{"appStoreVersion": map[string]any{"data": map[string]string{"type": "appStoreVersions", "id": "VERSION_123"}}}}}
				case "GET /v1/appStoreVersions/VERSION_123":
					ownerReads++
					appID := "100"
					if tc.ownerDrift && ownerReads > 1 {
						appID = "200"
					}
					response = map[string]any{"data": map[string]any{"type": "appStoreVersions", "id": "VERSION_123", "attributes": map[string]string{"platform": "IOS"}, "relationships": map[string]any{"app": map[string]any{"data": map[string]string{"type": "apps", "id": appID}}}}}
				case "GET /v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					response = collection("sets", []map[string]any{{"type": "appScreenshotSets", "id": "set-1", "attributes": map[string]string{"screenshotDisplayType": "APP_IPHONE_65"}}})
				case "GET /v1/appScreenshotSets/set-1/appScreenshots":
					inventoryReads++
					if tc.drift && inventoryReads > 1 && !slices.Contains(members, "intruder") {
						members = append(members, "intruder")
					}
					resources := make([]map[string]any, 0, len(members))
					for _, id := range members {
						item := map[string]any{"type": "appScreenshots", "id": id}
						if id == "pending" && committed {
							item["attributes"] = map[string]any{"sourceFileChecksum": checksum, "assetDeliveryState": map[string]string{"state": "COMPLETE"}}
						}
						resources = append(resources, item)
					}
					response = collection("inventory", resources)
				case "GET /v1/appScreenshotSets/set-1/relationships/appScreenshots":
					resources := make([]map[string]any, 0, len(members))
					for _, id := range members {
						resources = append(resources, map[string]any{"type": "appScreenshots", "id": id})
					}
					response = collection("order", resources)
				case "GET /v1/appScreenshots/pending":
					detailReads++
					state := "AWAITING_UPLOAD"
					if committed {
						state = "COMPLETE"
					}
					response = map[string]any{"data": map[string]any{"type": "appScreenshots", "id": "pending", "attributes": map[string]any{"sourceFileChecksum": checksum, "assetDeliveryState": map[string]string{"state": state}}}}
				case "PATCH /v1/appScreenshots/pending":
					committed = true
					response = map[string]any{"data": map[string]any{"type": "appScreenshots", "id": "pending", "attributes": map[string]any{"sourceFileChecksum": checksum, "assetDeliveryState": map[string]string{"state": "COMPLETE"}}}}
				case "PATCH /v1/appScreenshotSets/set-1/relationships/appScreenshots":
					var body struct{ Data []struct{ ID string } }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					ids := make([]string, 0, len(body.Data))
					for _, item := range body.Data {
						ids = append(ids, item.ID)
					}
					expected := []string{"one", "two"}
					if tc.pending {
						expected = []string{"one", "pending"}
					}
					if !slices.Equal(ids, expected) {
						t.Errorf("unexpected proposed order: %v", ids)
					}
					w.WriteHeader(http.StatusNoContent)
					return
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			args := []string{"screenshots", "upload", "--resume", artifact, "--output", "json"}
			if !tc.unscoped {
				appID := "100"
				if tc.change == "app" {
					appID = "200"
				}
				args = append(args, "--app", appID, "--version-localization", "LOC_123", "--device-type", "IPHONE_65")
			}
			stdout, stderr, runErr := runRootWithDeps(t, stubServerClient(t, server), args...)
			if (runErr == nil) != (tc.wantWrites > 0) || writes != tc.wantWrites {
				t.Fatalf("writes=%d want=%d stdout=%s stderr=%s err=%v", writes, tc.wantWrites, stdout, stderr, runErr)
			}
			if offScopeReads != 0 {
				t.Fatalf("sent %d off-scope continuation reads", offScopeReads)
			}
			if tc.pagination == "all" && pageReads != 6 {
				t.Fatalf("continuation reads = %d, want 6", pageReads)
			}
			if tc.nextURL != "" && !strings.Contains(stderr+fmt.Sprint(runErr), "screenshot pagination") {
				t.Fatalf("missing pagination refusal: %s %v", stderr, runErr)
			}
			if tc.wantWrites == 0 && detailReads != 0 {
				t.Fatalf("denied resume read %d pending asset details", detailReads)
			}
			if tc.unscoped && !strings.Contains(stderr+fmt.Sprint(runErr), "--resume requires --app") {
				t.Fatalf("missing scope diagnostic: %s %v", stderr, runErr)
			}
		})
	}
}

// A resumed upload that deletes its own failed reservation keeps every sibling
// upload going, reports the transfer failure, and leaves that file resumable,
// even while App Store Connect still lists the deleted reservation for a read.
// A screenshot this run never created still stops the siblings.
func TestRunScreenshotsResumeTransferFailureKeepsSiblingUploads(t *testing.T) {
	for _, tc := range []struct {
		name           string
		deletedLingers bool
		foreignAppears bool
	}{
		{name: "deleted reservation leaves the set at once"},
		{name: "deleted reservation is still listed for one more read", deletedLingers: true},
		{name: "foreign screenshot appears after the delete", deletedLingers: true, foreignAppears: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			dir := t.TempDir()
			first := writeCmdtestScreenshotPNG(t, dir, "01-home.png")
			second := writeCmdtestScreenshotPNG(t, dir, "02-settings.png")
			third := writeCmdtestScreenshotPNG(t, dir, "03-profile.png")
			record := map[string]any{
				"versionLocalizationId": "LOC_123", "displayType": "APP_IPHONE_65", "setId": "set-1", "orderedIds": []string{"new-1"},
				"rootPath": dir, "files": []string{first, second, third}, "pendingFiles": []string{second, third},
			}
			payload, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			artifact := filepath.Join(dir, "resume.json")
			if err := os.WriteFile(artifact, payload, 0o600); err != nil {
				t.Fatal(err)
			}

			var mu sync.Mutex
			live := []string{"new-1"}
			files := map[string]string{"new-1": first}
			created, deletes := 0, 0
			failTransfer := true
			thirdDeleted := make(chan struct{})
			lingering := ""
			asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123":
					return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"LOC_123","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"VERSION_123"}}}}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123":
					return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
				case req.Method == http.MethodGet && (req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" || req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots"):
					items := make([]map[string]any, 0, len(live))
					for _, id := range live {
						item := map[string]any{"type": "appScreenshots", "id": id}
						if req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" {
							item["attributes"] = map[string]any{"sourceFileChecksum": asctest.FileMD5(t, files[id]), "assetDeliveryState": map[string]string{"state": "COMPLETE"}}
						}
						items = append(items, item)
					}
					if lingering != "" && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots" {
						live = slices.DeleteFunc(live, func(member string) bool { return member == lingering })
						lingering = ""
					}
					body, err := json.Marshal(map[string]any{"data": items})
					if err != nil {
						t.Fatal(err)
					}
					return screenshotsUploadJSONResponse(http.StatusOK, string(body))
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
					var body struct {
						Data struct {
							Attributes struct{ FileName string } `json:"attributes"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					created++
					id := fmt.Sprintf("new-%d", created+1)
					files[id] = filepath.Join(dir, body.Data.Attributes.FileName)
					live = append(live, id)
					return screenshotsUploadJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/%s","length":%d,"offset":0}]}}}`, id, id, cmdtestFileSize(t, files[id])))
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					file := filepath.Base(files[strings.TrimPrefix(req.URL.Path, "/")])
					if failTransfer && file == "03-profile.png" {
						return screenshotsUploadJSONResponse(http.StatusInternalServerError, `{}`)
					}
					if failTransfer && file == "02-settings.png" {
						// Let the sibling's reservation be deleted before this upload commits.
						mu.Unlock()
						<-thirdDeleted
						mu.Lock()
					}
					return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
				case req.Method == http.MethodDelete && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
					id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
					if filepath.Base(files[id]) != "03-profile.png" {
						t.Errorf("deleted %s", id)
					}
					deletes++
					if tc.deletedLingers {
						lingering = id
					} else {
						live = slices.DeleteFunc(live, func(member string) bool { return member == id })
					}
					if tc.foreignAppears {
						files["foreign-1"] = first
						live = append(live, "foreign-1")
					}
					close(thirdDeleted)
					return screenshotsUploadJSONResponse(http.StatusNoContent, "")
				case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
					id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
					return screenshotsUploadJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, id, files[id]))
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
					return screenshotsUploadJSONResponse(http.StatusNoContent, "")
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
			}))

			resume := func(path string) (int, string, string) {
				var code int
				stdout, stderr := captureOutput(t, func() {
					code = cmd.Run([]string{"screenshots", "upload", "--resume", path, "--app", "100", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--output", "json"}, "1.2.3")
				})
				return code, stdout, stderr
			}
			type receipt struct {
				FailureArtifactPath string `json:"failureArtifactPath"`
				Results             []struct {
					FileName string `json:"fileName"`
					AssetID  string `json:"assetId"`
				} `json:"results"`
			}

			code, stdout, stderr := resume(artifact)
			var partial receipt
			if err := json.Unmarshal([]byte(stdout), &partial); err != nil || partial.FailureArtifactPath == "" {
				t.Fatalf("stdout %q (err %v), want a resume receipt; stderr %q", stdout, err, stderr)
			}
			if tc.foreignAppears {
				if code == cmd.ExitSuccess || !strings.Contains(stderr, "membership changed") || len(partial.Results) != 0 {
					t.Fatalf("exit %d, results %+v, stderr %q; want the foreign screenshot to stop the sibling upload", code, partial.Results, stderr)
				}
				return
			}
			if code != cmd.ExitHTTPInternalServer || deletes != 1 || strings.Contains(stderr, "membership changed") || len(partial.Results) != 1 || partial.Results[0].AssetID != "new-2" {
				t.Fatalf("exit %d, deletes %d, results %+v; want the transfer failure with the sibling uploaded; stderr %q", code, deletes, partial.Results, stderr)
			}
			next, err := os.ReadFile(partial.FailureArtifactPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(next), "03-profile.png") || strings.Contains(string(next), `"pendingAssets"`) {
				t.Fatalf("receipt %s, want only the failed file pending", next)
			}

			failTransfer = false
			code, stdout, stderr = resume(partial.FailureArtifactPath)
			var done receipt
			if err := json.Unmarshal([]byte(stdout), &done); err != nil || code != cmd.ExitSuccess || len(done.Results) == 0 || done.Results[len(done.Results)-1].AssetID != "new-4" {
				t.Fatalf("exit %d, stdout %q (err %v), stderr %q; want the failed file uploaded on the next resume", code, stdout, err, stderr)
			}
		})
	}
}
