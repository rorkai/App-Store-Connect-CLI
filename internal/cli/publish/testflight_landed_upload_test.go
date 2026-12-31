package publish

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

func TestPublishTestFlightNamesCommandsThatContinueWithUploadedBuild(t *testing.T) {
	const (
		waitCommand     = `asc builds wait --app app-1 --build-number 42 --version 1.2.3 --platform IOS`
		continueCommand = `asc publish testflight --app app-1 --build-number 42 --version 1.2.3 --platform IOS --group External --notify --wait`
		infoCommand     = `asc builds info --app app-1 --build-number 42 --version 1.2.3 --platform IOS --include buildBetaDetail --output json`
		updateCommand   = `asc builds update --app app-1 --build-number 42 --version 1.2.3 --platform IOS --uses-non-exempt-encryption false`
		forbidden       = `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`
		processing      = `"attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS","state":{"state":"PROCESSING"}}`
	)
	ipaPath := writePublishIPA(t, "iPhoneOS")
	ipaInfo, err := os.Stat(ipaPath)
	if err != nil {
		t.Fatal(err)
	}
	notesDir := filepath.Join(t.TempDir(), "notes\u202e")
	if err := os.Mkdir(notesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "en-US.txt"), []byte("Try it"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := publishRequest{http.MethodGet, "/v1/apps/app-1", http.StatusOK, `{"data":{"type":"apps","id":"app-1","attributes":{"bundleId":"com.example.app"}}}`}
	refused := publishRequest{http.MethodPost, "/v1/buildUploads", http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"The provided entity includes an attribute with a value that has already been used"}]}`}
	landed := publishRequest{http.MethodGet, "/v1/apps/app-1/buildUploads", http.StatusOK, `{"data":[{"type":"buildUploads","id":"upload-1",` + processing + `}],"links":{}}`}
	committed := []publishRequest{
		app,
		{http.MethodPost, "/v1/buildUploads", http.StatusCreated, `{"data":{"type":"buildUploads","id":"upload-1"}}`},
		{http.MethodPost, "/v1/buildUploadFiles", http.StatusCreated, fmt.Sprintf(`{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":%d,"offset":0}]}}}`, ipaInfo.Size())},
		{http.MethodPut, "/part-1", http.StatusOK, ""},
		{http.MethodPatch, "/v1/buildUploadFiles/file-1", http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`},
		{http.MethodGet, "/v1/buildUploads/upload-1", http.StatusForbidden, forbidden},
	}

	for _, tc := range []struct {
		name     string
		local    bool
		args     []string
		requests []publishRequest
		wantHint []string
	}{
		{
			name: "refused duplicate with a build",
			requests: []publishRequest{
				app, refused, landed,
				{http.MethodGet, "/v1/buildUploads/upload-1", http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1",` + processing + `,"relationships":{"build":{"data":{"type":"builds","id":"build-42"}}}}}`},
			},
			wantHint: []string{continueCommand},
		},
		{
			name: "refused duplicate without a build yet",
			requests: []publishRequest{
				app, refused, landed,
				{http.MethodGet, "/v1/buildUploads/upload-1", http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1",` + processing + `}}`},
			},
			wantHint: []string{waitCommand, continueCommand},
		},
		{
			name: "upload only with an export compliance answer",
			args: []string{"--upload-only", "--uses-non-exempt-encryption", "false"},
			requests: []publishRequest{
				app, refused, landed,
				{http.MethodGet, "/v1/buildUploads/upload-1", http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1",` + processing + `}}`},
			},
			wantHint: []string{waitCommand, infoCommand + "`. Only if usesNonExemptEncryption has no value and externalBuildState is no longer PROCESSING, answer with `" + updateCommand},
		},
		{
			name: "refused duplicate with a notes folder that cannot be quoted",
			args: []string{"--from-dir", notesDir},
			requests: []publishRequest{
				app, refused, landed,
				{http.MethodGet, "/v1/buildUploads/upload-1", http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1",` + processing + `}}`},
			},
			wantHint: []string{waitCommand, testFlightContinueTemplate + " --from-dir NOTES_DIR"},
		},
		{name: "local build committed", local: true, requests: committed, wantHint: []string{waitCommand, continueCommand}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPublishCommandSeams(t)
			resolvePublishAppIDWithLookupFn = func(_ context.Context, _ *asc.Client, appID string) (string, error) {
				return appID, nil
			}
			validatePublishIPAPathFn = shared.ValidateIPAPath
			args := []string{"--app", "app-1"}
			requests := tc.requests
			if !slices.Contains(tc.args, "--upload-only") {
				args = append(args, "--group", "External", "--notify")
				requests = append([]publishRequest{{http.MethodGet, "/v1/apps/app-1/betaGroups", http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`}}, requests...)
			}
			args = append(args, tc.args...)
			if tc.local {
				resolvePublishNextBuildNumberFn = func(context.Context, *shared.Deps, *asc.Client, shared.NextBuildNumberOptions) (*asc.BuildsNextBuildNumberResult, error) {
					return &asc.BuildsNextBuildNumberResult{NextBuildNumber: "42"}, nil
				}
				stubPublishArchiveAndExport()
				export := runPublishExportFn
				runPublishExportFn = func(ctx context.Context, opts localxcode.ExportOptions) (*localxcode.ExportResult, error) {
					result, err := export(ctx, opts)
					result.IPAPath = ipaPath
					return result, err
				}
				args = append(args, "--workspace", "Demo.xcworkspace", "--scheme", "Demo", "--version", "1.2.3", "--export-options", "ExportOptions.plist")
			} else {
				args = append(args, "--ipa", ipaPath)
			}
			scriptPublishRequests(t, requests...)

			_, _, err := runPublishCommand(t, newPublishTestFlightCommand, args)
			if err == nil || !strings.Contains(err.Error(), `build upload "upload-1"`) {
				t.Fatalf("error = %v, want it to name build upload upload-1", err)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok {
				t.Fatalf("error has no next step: %v", err)
			}
			for _, command := range tc.wantHint {
				if !strings.Contains(hinted.Hint, "`"+command+"`") {
					t.Fatalf("hint = %q, want %q", hinted.Hint, command)
				}
			}
			if slices.Contains(tc.args, "--from-dir") && !strings.Contains(string(shared.CarriedJSONHint(err)), testFlightContinueTemplate+" --from-dir NOTES_DIR") {
				t.Fatalf("JSON hint = %q, want it to keep --from-dir", shared.CarriedJSONHint(err))
			}
			if len(tc.wantHint) == 1 && strings.Contains(hinted.Hint, "builds wait") {
				t.Fatalf("hint = %q, want no wait for a build that exists", hinted.Hint)
			}
		})
	}
}
