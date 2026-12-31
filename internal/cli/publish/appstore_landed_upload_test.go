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

	"github.com/peterbourgon/ff/v3/ffcli"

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
	phasedStep := func(prefix string) string {
		return " Before the last step, read the phased release with `" + prefix + " versions phased-release view --version-id VERSION_ID`, with the version ID the first command returns. If there is none, create it with `" + prefix + " versions phased-release create --version-id VERSION_ID`."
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
		profile   string
		want      string
	}{
		{name: "refused duplicate", uploadErr: refused, want: landedUploadLead + steps("42", "versions attach-build") + "`."},
		{name: "refused duplicate with metadata and submit", uploadErr: refused, args: []string{"--metadata-dir", metadataDir, "--submit", "--confirm"}, want: landedUploadLead + steps("42", "review submit") + " --confirm`." + metadataStep},
		{name: "local build committed with another build number", local: true, uploadErr: committed, want: committedUploadLead + steps("43", "versions attach-build") + "`."},
		{name: "local build fails after the upload", local: true, want: committedUploadLead + steps("42", "versions attach-build") + "`."},
		{name: "local build with release settings", local: true, args: []string{"--release-type", "MANUAL", "--phased-release"}, want: committedUploadLead + strings.Replace(steps("42", "versions attach-build"), "--if-exists skip", "--if-exists update --release-type MANUAL", 1) + "`." + phasedStep("asc")},
		{name: "local build with a phased release and a profile", local: true, args: []string{"--phased-release"}, profile: "Team", want: committedUploadLead + strings.ReplaceAll(steps("42", "versions attach-build"), "`asc ", "`asc --profile Team ") + "`." + phasedStep("asc --profile Team")},
		{name: "local build rejected in processing", local: true, args: []string{"--wait"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPublishCommandSeams(t)
			if tc.profile != "" {
				previous := shared.SelectedProfile()
				shared.SetSelectedProfile(tc.profile)
				t.Cleanup(func() { shared.SetSelectedProfile(previous) })
			}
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

func TestPublishLocalBuildContinuesWithTheUploadedBuildWhenToldToRunAgain(t *testing.T) {
	version := `{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"PREPARE_FOR_SUBMISSION"}}`
	ageRating := `"datingAndRelationships":false,"sharedLocation":false,"advertising":false,"gambling":false,"healthOrWellnessTopics":false,"lootBox":false,"messagingAndChat":false,"parentalControls":false,"ageAssurance":false,"socialMedia":false,"socialMediaAgeRestricted":false,"unrestrictedWebAccess":false,"userGeneratedContent":false,"alcoholTobaccoOrDrugUseOrReferences":"NONE","contests":"NONE","gamblingSimulated":"NONE","gunsOrOtherWeapons":"NONE","medicalOrTreatmentInformation":"NONE","profanityOrCrudeHumor":"NONE","sexualContentGraphicAndNudity":"NONE","sexualContentOrNudity":"NONE","horrorOrFearThemes":"NONE","matureOrSuggestiveThemes":"NONE","violenceCartoonOrFantasy":"NONE","violenceRealistic":"NONE","violenceRealisticProlongedGraphicOrSadistic":"NONE"`
	draft := `{"type":"reviewSubmissions","id":"review-1","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-123"}}}}`
	for _, tc := range []struct {
		name       string
		newCommand func(*shared.Deps) *ffcli.Command
		args       []string
		responses  map[string]string
		wantErr    string
		wantHint   []string
	}{
		{
			name:       "appstore",
			newCommand: newPublishAppStoreCommand,
			args:       []string{"--submit", "--confirm"},
			responses: map[string]string{
				"GET /v1/apps/app-123/appStoreVersions":                           `{"data":[` + version + `]}`,
				"GET /v1/apps/app-123/appInfos":                                   `{"data":[{"type":"appInfos","id":"info-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"},"relationships":{"ageRatingDeclaration":{"data":{"type":"ageRatingDeclarations","id":"age-1"}}}}],"included":[{"type":"ageRatingDeclarations","id":"age-1","attributes":{` + ageRating + `}}]}`,
				"GET /v1/appStoreVersions/version-1":                              `{"data":` + version + `}`,
				"GET /v1/appStoreVersions/version-1/build":                        `{"data":{"type":"builds","id":"build-123"}}`,
				"GET /v1/appStoreVersions/version-1/appStoreVersionLocalizations": `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US","description":"Demo","keywords":"demo","supportUrl":"https://example.com","whatsNew":"Fixes"}}]}`,
				"GET /v1/apps/app-123/reviewSubmissions":                          `{"data":[` + draft + `],"links":{"self":"/v1/apps/app-123/reviewSubmissions"}}`,
				"GET /v1/reviewSubmissions/review-1":                              `{"data":` + draft + `}`,
				"GET /v1/reviewSubmissions/review-1/items":                        `{"data":[{"type":"reviewSubmissionItems","id":"item-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/reviewSubmissions/review-1/items"}}`,
			},
			wantErr: "is not in valid state",
			wantHint: []string{
				"App Store Connect still reports version version-1 as PREPARE_FOR_SUBMISSION",
				"uploads a second one",
				"`asc review submit --app app-123 --version 1.2.3 --build-number 42 --platform IOS --wait --confirm`",
			},
		},
		{
			name:       "testflight",
			newCommand: newPublishTestFlightCommand,
			args:       []string{"--group", "External"},
			responses: map[string]string{
				"GET /v1/apps/app-123/betaGroups": publishListExternalBetaGroups.body,
			},
			wantErr: "Not Found",
			wantHint: []string{
				"before retrying",
				"uploads a second one",
				"`asc publish testflight --app app-123 --build-number 42 --version 1.2.3 --platform IOS --group External --wait`",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubPublishCommandSeams(t)
			stubPublishIPAUpload(asc.BuildProcessingStateValid)
			stubPublishArchiveAndExport()
			waitForPublishBuildProcessingFn = func(*shared.Deps, context.Context, *asc.Client, string, string, time.Duration) (*asc.BuildResponse, error) {
				return publishUploadOnlyResult("1.2.3", "42", asc.BuildProcessingStateValid).Build, nil
			}
			swapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/review-1" {
					return publishCommandJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"The request cannot be fulfilled because of the state of another resource.","detail":"appStoreVersions with id 'version-1' is not in valid state."}]}`)
				}
				if body, ok := tc.responses[req.Method+" "+req.URL.Path]; ok {
					return publishCommandJSONResponse(http.StatusOK, body)
				}
				return publishCommandJSONResponse(http.StatusNotFound, publishNotFoundBody)
			}))

			args := append([]string{"--app", "app-123", "--version", "1.2.3", "--build-number", "42", "--workspace", "Demo.xcworkspace", "--scheme", "Demo", "--export-options", "ExportOptions.plist", "--wait"}, tc.args...)
			_, stderr, err := runPublishCommandOnFakeClock(t, tc.newCommand, args)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q\nstderr=%s", err, tc.wantErr, stderr)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok {
				t.Fatalf("error has no next step: %v", err)
			}
			for _, want := range tc.wantHint {
				if !strings.Contains(hinted.Hint, want) {
					t.Fatalf("hint = %q, want %q", hinted.Hint, want)
				}
			}
		})
	}
}
