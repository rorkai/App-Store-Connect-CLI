package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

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

func TestVideoPreviewsSetPosterFrameConflictNamesTheBlockingState(t *testing.T) {
	tests := []struct {
		name, videoState string
		setRelationships string
		owner            func(*asctest.Registry)
		want             string
	}{
		{
			name:             "video still processing",
			videoState:       "PROCESSING",
			setRelationships: `{"appStoreVersionLocalization":{"data":{"type":"appStoreVersionLocalizations","id":"loc-116"}}}`,
			want:             "Hint: Apple is still processing the video of preview preview-1 (videoDeliveryState PROCESSING) and accepts a poster frame only afterwards. Check it with `asc video-previews list --version-localization loc-116` and retry once it is COMPLETE.\n",
		},
		{
			name:             "video failed",
			videoState:       "FAILED",
			setRelationships: `{}`,
			want:             "Hint: The video of preview preview-1 is FAILED, so waiting does not help. Delete it with `asc video-previews delete --id preview-1 --confirm` and upload the video again.\n",
		},
		{
			name:             "version live",
			videoState:       "COMPLETE",
			setRelationships: `{"appStoreVersionLocalization":{"data":{"type":"appStoreVersionLocalizations","id":"loc-116"}}}`,
			owner:            registerLiveVersionLocalization,
			want:             "Hint: Preview preview-1 belongs to version 1.16 (IOS, id ver-116), which is READY_FOR_DISTRIBUTION, and App Store Connect changes previews only on an editable version. Version 1.17 (PREPARE_FOR_SUBMISSION) is editable: find its preview with `asc video-previews list --version-localization loc-117` and set the poster frame there.\n",
		},
		{
			name:             "custom product page preview",
			videoState:       "COMPLETE",
			setRelationships: `{"appCustomProductPageLocalization":{"data":{"type":"appCustomProductPageLocalizations","id":"page-loc-1"}}}`,
			want:             "Hint: The video of preview preview-1 is COMPLETE, so waiting does not help. App Store Connect changes a preview only while the version, custom product page version or experiment it belongs to is editable.\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.PATCH("/v1/appPreviews/preview-1"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}]}`))
			reg.Register(asctest.GET("/v1/appPreviews/preview-1"), asctest.JSON(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"videoDeliveryState":{"state":%q}}}}`, test.videoState)))
			reg.Register(asctest.GET("/v1/appPreviews/preview-1", "include=appPreviewSet"), asctest.JSON(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","relationships":{"appPreviewSet":{"data":{"type":"appPreviewSets","id":"set-1"}}}}}`))
			reg.Register(asctest.GET("/v1/appPreviewSets/set-1", "include=appStoreVersionLocalization"), asctest.JSON(http.StatusOK, `{"data":{"type":"appPreviewSets","id":"set-1","relationships":`+test.setRelationships+`}}`))
			if test.owner != nil {
				test.owner(reg)
			}

			_, stderr, code := runWithDeps(t, stubClient(t, reg), "video-previews", "set-poster-frame", "--id", "preview-1", "--time-code", "00:00:05:00")

			if code != cmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
			}
			if !strings.Contains(stderr, "Apple conflict detail.\n"+test.want) {
				t.Fatalf("stderr = %q, want hint %q", stderr, test.want)
			}
		})
	}
}
