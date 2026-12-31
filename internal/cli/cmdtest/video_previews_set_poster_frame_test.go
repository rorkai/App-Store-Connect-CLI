package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestVideoPreviewsSetPosterFrameUsageErrors(t *testing.T) {
	runUsageExitCases(t, []usageExitCase{
		{
			name:    "missing id",
			args:    []string{"video-previews", "set-poster-frame", "--time-code", "00:00:01:00"},
			wantErr: "--id is required",
			deps:    true,
		},
		{
			name:    "missing time code",
			args:    []string{"video-previews", "set-poster-frame", "--id", "PREVIEW_123"},
			wantErr: "--time-code is required",
			deps:    true,
		},
		{
			name:    "invalid time code",
			args:    []string{"video-previews", "set-poster-frame", "--id", "PREVIEW_123", "--time-code", "00:00:05.000"},
			wantErr: "HH:MM:SS:FF",
			deps:    true,
		},
		{
			name:    "rejects positional args",
			args:    []string{"video-previews", "set-poster-frame", "--id", "PREVIEW_123", "--time-code", "00:00:01:00", "extra-arg"},
			wantErr: `unexpected argument "extra-arg"`,
			deps:    true,
		},
	})
}

func TestVideoPreviewsSetPosterFrameWaitsForTheVideo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		preview := func(state string) asctest.Responder {
			return asctest.JSON(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"previewFrameTimeCode":"00:00:05:00","videoDeliveryState":{"state":"`+state+`"}}},"links":{"self":"x"}}`)
		}
		reg := asctest.NewRegistry(t)
		for _, state := range []string{"PROCESSING", "COMPLETE", "COMPLETE"} {
			reg.Register(asctest.GET("/v1/appPreviews/preview-1"), preview(state))
		}
		reg.Register(asctest.PATCH("/v1/appPreviews/preview-1"), preview("COMPLETE"))
		_, stderr, err := runRootWithDeps(t, stubClient(t, reg), "video-previews", "set-poster-frame", "--id", "preview-1", "--time-code", "00:00:05:00", "--wait")
		if err != nil {
			t.Fatalf("set-poster-frame --wait error = %v; stderr = %q", err, stderr)
		}
		requests := reg.Requests()
		if len(requests) != 4 || requests[2].Method != http.MethodPatch {
			t.Fatalf("made %d requests, want the change only after the second read", len(requests))
		}
	})
}

func TestVideoPreviewsSetPosterFrameConflictNamesTheBlockingState(t *testing.T) {
	const versionSet = `"appStoreVersionLocalization":{"data":{"type":"appStoreVersionLocalizations","id":"loc-116"}},`
	const pageSet = `"appCustomProductPageLocalization":{"data":{"type":"appCustomProductPageLocalizations","id":"page-loc-1"}},`
	tests := []struct {
		name, videoState, refused, set, want, wantJSON string
		owner                                          func(*asctest.Registry)
	}{
		{
			name:       "video still processing",
			videoState: `{"state":"PROCESSING"}`,
			want:       "Hint: Apple is still processing the video of preview preview-1 (videoDeliveryState PROCESSING) and accepts a poster frame only afterwards. Rerun the same command with --wait, or check it with `asc api GET /v1/appPreviews/preview-1` and retry once it is COMPLETE.\n",
			wantJSON:   "asc api GET /v1/appPreviews/PREVIEW_ID",
		},
		{
			name:       "upload under way",
			videoState: `{"state":"AWAITING_UPLOAD"}`,
			want:       "Hint: Apple accepts a poster frame only after the preview's video finishes processing.",
			wantJSON:   "retry once it is COMPLETE",
		},
		{
			name:       "video failed",
			videoState: `{"state":"FAILED"}`,
			want:       "Hint: The video of preview preview-1 failed processing, so waiting does not help. Delete it with `asc video-previews delete --id preview-1 --confirm` and upload the video again.\n",
			wantJSON:   "asc video-previews delete --id PREVIEW_ID --confirm",
		},
		{
			name:       "video errors without a state",
			videoState: `{"errors":[{"code":"BAD_VIDEO"}]}`,
			want:       "Hint: The video of preview preview-1 failed processing, so waiting does not help.",
			wantJSON:   "asc video-previews delete --id PREVIEW_ID --confirm",
		},
		{
			name:     "time code refused as well",
			refused:  `,{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Invalid time code.","source":{"pointer":"/data/attributes/previewFrameTimeCode"}}`,
			want:     "Hint: App Store Connect refused this poster frame time code",
			wantJSON: "App Store Connect refused this poster frame time code",
		},
		{
			name:       "version live, another editable",
			videoState: `{"state":"COMPLETE"}`,
			set:        versionSet,
			owner:      registerLiveVersionLocalization,
			want:       "Hint: Preview preview-1 belongs to version 1.16 (IOS, id ver-116), which is READY_FOR_DISTRIBUTION, and App Store Connect changes previews only on an editable version. Version 1.17 (PREPARE_FOR_SUBMISSION) is editable: find its preview with `asc video-previews list --version-localization loc-117` and set the poster frame there.\n",
			wantJSON:   "but another version is",
		},
		{
			name:       "version in review",
			videoState: `{"state":"COMPLETE"}`,
			set:        versionSet,
			owner:      registerInFlightVersionLocalization,
			want:       "App Store Connect refuses a new IOS version until version 1.16 is released or leaves review.",
			wantJSON:   "creates no new version on its platform until",
		},
		{
			name:       "version live, no other",
			videoState: `{"state":"COMPLETE"}`,
			set:        versionSet,
			owner:      registerOnlyLiveVersionLocalization,
			want:       "No IOS version is editable: create the next one with `asc versions create --app 100 --version NEXT_VERSION --platform IOS`.\n",
			wantJSON:   "asc versions create --app APP_ID",
		},
		{
			name:       "custom product page preview",
			videoState: `{"state":"COMPLETE"}`,
			set:        pageSet,
			want:       "Hint: The video of preview preview-1 is COMPLETE, so waiting does not help. App Store Connect changes a preview only while the version, custom product page version or experiment it belongs to is editable.\n",
			wantJSON:   "custom product page version or experiment",
		},
	}
	for _, test := range tests {
		for mode, want := range map[string]string{"text": test.want, "json": test.wantJSON} {
			t.Run(test.name+"/"+mode, func(t *testing.T) {
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
				reg := asctest.NewRegistry(t)
				reg.Register(asctest.PATCH("/v1/appPreviews/preview-1"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}`+test.refused+`]}`))
				if test.videoState != "" {
					reg.Register(asctest.GET("/v1/appPreviews/preview-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"videoDeliveryState":`+test.videoState+`}},"links":{"self":"x"}}`))
				}
				if test.set != "" {
					reg.Register(asctest.GET("/v1/appPreviews/preview-1", "include=appPreviewSet"), asctest.JSON(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","relationships":{"appPreviewSet":{"data":{"type":"appPreviewSets","id":"set-1"}}}},"links":{"self":"x"}}`))
					reg.Register(asctest.GET("/v1/appPreviewSets/set-1", "include=appStoreVersionLocalization"), asctest.JSON(http.StatusOK, `{"data":{"type":"appPreviewSets","id":"set-1","relationships":{`+test.set+`"appPreviews":{"data":[{"type":"appPreviews","id":"preview-1"}]}}},"links":{"self":"x"}}`))
				}
				if test.owner != nil {
					test.owner(reg)
				}

				_, stderr, code := runWithDeps(t, stubClient(t, reg), "--error-format", mode, "video-previews", "set-poster-frame", "--id", "preview-1", "--time-code", "00:00:05:00")

				if code != cmd.ExitConflict {
					t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
				}
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			})
		}
	}
}
