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
	const (
		selector = ` --app app-123 --version 1.2.3 --build-number 42 --platform IOS`
		attach   = "`asc versions attach-build" + selector + "`"
		submit   = "`asc review submit" + selector + " --confirm`"
	)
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
	stage := "`asc release stage --app app-123 --version 1.2.3 --build-id build-9 --platform IOS --metadata-dir " + quotedDir + " --confirm`"
	refused := &landedUploadError{landed: &shared.LandedBuildUpload{UploadID: "upload-1", State: "COMPLETE", BuildID: "build-9"}, version: "1.2.3", buildNumber: "42", platform: asc.PlatformIOS, err: asc.ErrConflict}
	committed := &committedUploadError{uploadID: "upload-1", version: "1.2.3", buildNumber: "42", err: context.DeadlineExceeded}

	for _, tc := range []struct {
		name      string
		local     bool
		uploadErr error
		args      []string
		want      string
	}{
		{name: "refused duplicate", uploadErr: refused, want: landedUploadLead + "Continue with " + attach + "."},
		{name: "refused duplicate with metadata and submit", uploadErr: refused, args: []string{"--metadata-dir", metadataDir, "--submit", "--confirm"}, want: landedUploadLead + "Continue with " + stage + ", then " + submit + "."},
		{name: "local build committed", local: true, uploadErr: committed, want: committedUploadLead + "Continue with `asc builds wait" + selector + "`, then " + attach + "."},
		{name: "local build fails after the upload", local: true, want: committedUploadLead + "Continue with " + attach + "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPublishCommandSeams(t)
			stubPublishIPAUpload(asc.BuildProcessingStateValid)
			if tc.uploadErr != nil {
				uploadBuildAndWaitForIDFn = func(context.Context, *shared.Deps, *asc.Client, string, string, os.FileInfo, string, string, asc.Platform, time.Duration, time.Duration, bool) (*publishUploadResult, error) {
					return nil, tc.uploadErr
				}
			}
			args := []string{"--app", "app-123", "--version", "1.2.3", "--build-number", "42"}
			if tc.local {
				stubPublishArchiveAndExport()
				args = append(args, "--workspace", "Demo.xcworkspace", "--scheme", "Demo", "--export-options", "ExportOptions.plist")
			} else {
				args = append(args, "--ipa", writePublishIPA(t, "iPhoneOS"))
			}
			scriptPublishRequests(t, publishRequest{http.MethodGet, "/v1/apps/app-123/appStoreVersions", http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`})

			_, _, err := runPublishCommand(t, newPublishAppStoreCommand, append(args, tc.args...))
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok {
				t.Fatalf("error has no next step: %v", err)
			}
			if hinted.Hint != tc.want {
				t.Fatalf("hint = %q\nwant   %q", hinted.Hint, tc.want)
			}
			if strings.HasPrefix(tc.name, "local build committed") && !strings.Contains(err.Error(), `build upload "upload-1"`) {
				t.Fatalf("error = %v, want it to name the upload", err)
			}
		})
	}
}
