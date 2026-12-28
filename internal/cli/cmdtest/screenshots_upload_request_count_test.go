package cmdtest

import (
	"context"
	"crypto/md5"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// Catches concurrent uploads checking every screenshot with its own request,
// which uses up the hourly request limit when many languages are uploaded.
func TestScreenshotsUploadSharesProcessingChecks(t *testing.T) {
	t.Cleanup(asc.SetMediaPollIntervalsForTest(2*time.Second, 15*time.Second))
	dir := t.TempDir()
	const files = 5
	checksums := make([]string, files)
	for i := range files {
		data, err := os.ReadFile(writeCmdtestScreenshotPNG(t, dir, fmt.Sprintf("%02d.png", i+1)))
		if err != nil {
			t.Fatal(err)
		}
		checksums[i] = fmt.Sprintf("%x", md5.Sum(data))
	}
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		checks := 0
		var committed []time.Time
		screenshot := func(id int) string {
			state := "AWAITING_UPLOAD"
			if at := committed[id]; !at.IsZero() {
				state = "UPLOAD_COMPLETE"
				if time.Since(at) > 9*time.Second {
					state = "COMPLETE"
				}
			}
			return fmt.Sprintf(`{"type":"appScreenshots","id":"shot-%d","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":%q},"uploadOperations":[{"method":"PUT","url":"https://upload.example/shot","length":1,"offset":0}]}}`, id, checksums[id], state)
		}
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			defer mu.Unlock()
			index := 0
			_, _ = fmt.Sscanf(req.URL.Path, "/v1/appScreenshots/shot-%d", &index)
			switch {
			case req.URL.Host == "upload.example":
				return jsonHTTPResponse(http.StatusOK, ""), nil
			case req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
				return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}]}`), nil
			case req.Method == http.MethodGet && (req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" || req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots"):
				if len(committed) > 0 && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" {
					checks++
				}
				items := make([]string, len(committed))
				for i := range committed {
					items[i] = screenshot(i)
				}
				if n := len(items); n == files {
					// The set can list a finished screenshot before its checksum.
					items[n-1] = regexp.MustCompile(`"sourceFileChecksum":"[^"]*",?`).ReplaceAllString(items[n-1], "")
				}
				return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`]}`), nil
			case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
				return jsonHTTPResponse(http.StatusNoContent, ""), nil
			case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
				committed = append(committed, time.Time{})
				return jsonHTTPResponse(http.StatusCreated, `{"data":`+screenshot(len(committed)-1)+`}`), nil
			case req.Method == http.MethodPatch:
				committed[index] = time.Now()
				return jsonHTTPResponse(http.StatusOK, `{"data":`+screenshot(index)+`}`), nil
			case strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/shot-"):
				checks++
				return jsonHTTPResponse(http.StatusOK, `{"data":`+screenshot(index)+`}`), nil
			}
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
		})
		installDefaultTransport(t, transport)
		d, _, _ := newTestDeps(t, stubClient(t, transport))
		root := rootcmd.RootCommandWithDeps("1.2.3", d)
		if err := root.Parse([]string{"screenshots", "upload", "--version-localization", "LOC_123", "--path", dir, "--device-type", "IPHONE_65", "--concurrency", "5", "--output", "json"}); err != nil {
			t.Fatal(err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if checks > 2*files+1 { // one more for the missing checksum
			t.Fatalf("%d requests checked the processing of %d screenshots uploaded together", checks, files)
		}
	})
}
