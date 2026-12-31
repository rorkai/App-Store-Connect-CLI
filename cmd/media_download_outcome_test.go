package cmd

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

// Catches a media download that ends in a bare "1 file(s) failed": the exit
// error must carry the cause that the result on stdout shows for the file.
func TestRunMediaDownloadFailuresKeepTheirCause(t *testing.T) {
	const screenshotAsset = `"imageAsset":{"templateUrl":"%s/media/{w}x{h}.{f}","width":10,"height":20}`
	for _, test := range []struct {
		name, command, attributes string
		mediaStatus               int
		existing                  bool
		wantOutcome               telemetry.OutcomeKind
		wantCode                  shared.DiagnosticCode
		wantParameter, wantHint   string
	}{
		{"output file exists", "screenshots", screenshotAsset, http.StatusOK, true, telemetry.OutcomeExpectedNegative, shared.DiagnosticResourceConflict, "--output", "--overwrite"},
		{"screenshot not processed yet", "screenshots", "", http.StatusOK, false, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "", "asc screenshots list"},
		{"preview not processed yet", "video-previews", "", http.StatusOK, false, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "", "asc video-previews list"},
		{"media server refuses the link", "screenshots", screenshotAsset, http.StatusForbidden, false, telemetry.OutcomeAPIClientError, "", "", "refused the download link"},
		{"media server blocked by the operating system", "screenshots", screenshotAsset, 0, false, telemetry.OutcomeTransportError, "", "", "the connection was blocked"},
		{"media server drops the connection", "screenshots", screenshotAsset, http.StatusOK, false, telemetry.OutcomeTransportError, "", "", "Check your network connection"},
		{"output folder cannot be written", "screenshots", screenshotAsset, http.StatusOK, false, telemetry.OutcomeExpectedNegative, shared.DiagnosticFilePermissionDenied, "--output", "path you can write to"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var serverURL string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if strings.HasPrefix(req.URL.Path, "/media/") {
					if test.name == "media server drops the connection" {
						w.Header().Set("Content-Length", "100")
					}
					w.WriteHeader(test.mediaStatus)
					_, _ = w.Write([]byte("media"))
					return
				}
				attributes := test.attributes
				if attributes != "" {
					attributes = fmt.Sprintf(attributes, serverURL)
				}
				resourceType := strings.Split(req.URL.Path, "/")[2]
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"data":{"type":%q,"id":"MEDIA_ID","attributes":{%s}}}`, resourceType, attributes)
			}))
			serverURL = server.URL
			t.Cleanup(server.Close)
			resetReportFlags(t)
			t.Setenv("ASC_MAX_RETRIES", "0")
			useOutcomeTestClient(t, server.URL)
			if test.mediaStatus == 0 {
				transport := http.DefaultTransport
				t.Cleanup(func() { http.DefaultTransport = transport })
				http.DefaultTransport = metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					if strings.HasPrefix(req.URL.Path, "/media/") {
						return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EPERM)}
					}
					return transport.RoundTrip(req)
				})
			}
			output := filepath.Join(t.TempDir(), "media.png")
			if test.wantCode == shared.DiagnosticFilePermissionDenied {
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("needs folder permission bits")
				}
				if err := os.Chmod(filepath.Dir(output), 0o500); err != nil {
					t.Fatal(err)
				}
			}
			if test.existing {
				if err := os.WriteFile(output, []byte("mine"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			gotExit, gotContext := captureOutcomeTelemetry(t)
			stdout, stderr := captureCommandOutput(t, func() {
				Run([]string{test.command, "download", "--id", "MEDIA_ID", "--output", output}, "1.2.3")
			})
			assertOutcome(t, *gotExit, *gotContext, ExitError, test.wantOutcome, test.wantCode, test.wantParameter)
			if !strings.Contains(stdout, `"failed":1`) || !strings.Contains(stderr, "failed\nHint: ") || !strings.Contains(stderr, test.wantHint) || strings.Contains(stderr, "API key") {
				t.Fatalf("stdout = %q, stderr = %q, want the receipt and a hint with %q", stdout, stderr, test.wantHint)
			}
		})
	}
}
