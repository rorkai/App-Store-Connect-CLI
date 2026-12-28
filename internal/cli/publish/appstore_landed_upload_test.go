package publish

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPublishAppStoreNamesCommandsThatContinueWithUploadedBuild(t *testing.T) {
	steps := func(buildNumber, finish string) string {
		return "Continue with `asc versions create --app app-123 --version 1.2.3 --platform IOS --if-exists skip`, then `asc " + finish + " --app app-123 --version 1.2.3 --build-number " + buildNumber + " --platform IOS --wait"
	}
	metadataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(metadataDir, "version", "1.2.3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metadataDir, "version", "1.2.3", "en-US.json"), []byte(`{"description":"Demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	quotedDir, ok := shared.ShellQuote(metadataDir)
	if !ok {
		t.Fatalf("cannot quote %q", metadataDir)
	}
	metadataStep := " If the metadata was not applied yet, do that before the last step; preview it with `asc metadata push --app app-123 --version 1.2.3 --platform IOS --dir " + quotedDir + " --dry-run`, which also shows app info changes when the folder has them."
	refused := &landedUploadError{landed: &shared.LandedBuildUpload{UploadID: "upload-1", State: "COMPLETE", BuildID: "build-9"}, version: "1.2.3", buildNumber: "42", platform: asc.PlatformIOS, err: asc.ErrConflict}
	committed := &committedUploadError{uploadID: "upload-1", version: "1.2.3", buildNumber: "43", err: context.DeadlineExceeded}

	for _, tc := range []struct {
		name      string
		local     bool
		uploadErr error
		args      []string
		want      string
	}{
		{name: "refused duplicate", uploadErr: refused, want: landedUploadLead + steps("42", "versions attach-build") + "`."},
		{name: "refused duplicate with metadata and submit", uploadErr: refused, args: []string{"--metadata-dir", metadataDir, "--submit", "--confirm"}, want: landedUploadLead + steps("42", "review submit") + " --confirm`." + metadataStep},
		{name: "local build committed with another build number", local: true, uploadErr: committed, want: committedUploadLead + steps("43", "versions attach-build") + "`."},
		{name: "local build fails after the upload", local: true, want: committedUploadLead + steps("42", "versions attach-build") + "`."},
		{name: "local build rejected in processing", local: true, args: []string{"--wait"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPublishCommandSeams(t)
			t.Cleanup(SetJournalRootForTest(t.TempDir()))
			stubPublishIPAUpload(asc.BuildProcessingStateValid)
			waitForPublishBuildProcessingFn = func(d *shared.Deps, ctx context.Context, client *asc.Client, _, buildID string, interval time.Duration) (*asc.BuildResponse, error) {
				return client.WaitForBuildProcessingTo(ctx, d.IO.ErrOut, buildID, interval)
			}
			if tc.uploadErr != nil {
				uploadBuildAndWaitForIDFn = func(context.Context, *shared.Deps, *asc.Client, string, string, os.FileInfo, string, string, asc.Platform, time.Duration, time.Duration, bool) (*publishUploadResult, error) {
					return nil, tc.uploadErr
				}
			}
			args := []string{"--app", "app-123", "--version", "1.2.3", "--build-number", "42", "--output", "json"}
			if tc.local {
				stubPublishArchiveAndExport()
				args = append(args, "--workspace", "Demo.xcworkspace", "--scheme", "Demo", "--export-options", "ExportOptions.plist")
			} else {
				args = append(args, "--ipa", writePublishIPA(t, "iPhoneOS"))
			}
			next := publishRequest{http.MethodGet, "/v1/apps/app-123/appStoreVersions", http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`}
			if tc.want == "" {
				next = publishRequest{http.MethodGet, "/v1/builds/build-123", http.StatusOK, `{"data":{"type":"builds","id":"build-123","attributes":{"version":"42","processingState":"INVALID"}}}`}
			}
			scriptPublishRequests(t, next)

			stdout, _, err := runPublishCommand(t, newPublishAppStoreCommand, append(args, tc.args...))
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if tc.want == "" {
				if err == nil || ok {
					t.Fatalf("error = %v, want no command that continues with a rejected build", err)
				}
				return
			}
			if !ok {
				t.Fatalf("error has no next step: %v", err)
			}
			if strings.Contains(stdout, `"fix"`) {
				t.Fatalf("stdout = %s, want no command that App Store Connect refuses again", stdout)
			}
			if hinted.Hint != tc.want {
				t.Fatalf("hint = %q\nwant   %q", hinted.Hint, tc.want)
			}
			if errors.Is(tc.uploadErr, committed) && !strings.Contains(err.Error(), `build upload "upload-1"`) {
				t.Fatalf("error = %v, want it to name the upload", err)
			}
		})
	}
}
