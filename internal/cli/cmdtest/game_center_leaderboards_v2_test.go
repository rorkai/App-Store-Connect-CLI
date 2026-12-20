package cmdtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestGameCenterLeaderboardsV2ValidationErrors(t *testing.T) {
	runGameCenterUsageCasesWithDeps(t, []gameCenterUsageCase{
		{[]string{"game-center", "leaderboards", "v2", "list"}, "--app is required (or set ASC_APP_ID)"},
		{[]string{"game-center", "leaderboards", "v2", "versions", "list"}, "--leaderboard-id is required"},
		{[]string{"game-center", "leaderboards", "v2", "localizations", "create", "--locale", "en-US", "--name", "Test"}, "--version-id is required"},
		{[]string{"game-center", "leaderboards", "v2", "localizations", "create", "--version-id", "VER_ID", "--name", "Test"}, "--locale is required"},
		{[]string{"game-center", "leaderboards", "v2", "localizations", "create", "--version-id", "VER_ID", "--locale", "en-US"}, "--name is required"},
		{[]string{"game-center", "leaderboards", "v2", "images", "view"}, "--id or --localization-id is required"},
		{[]string{"game-center", "leaderboards", "v2", "images", "delete", "--confirm"}, "--id is required"},
		{[]string{"game-center", "leaderboards", "v2", "images", "delete", "--id", "IMAGE_ID"}, "--confirm is required"},
	})
}

func TestGameCenterV2ListsNoDetailReturnEmptyList(t *testing.T) {
	for _, resource := range []string{"leaderboards", "achievements", "leaderboard-sets"} {
		t.Run(resource, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/APP_ID/gameCenterDetail"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"gameCenterDetails","id":"","attributes":{}},"links":{}}`))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "game-center", resource, "v2", "list", "--app", "APP_ID")
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(stderr, "Warning: no Game Center detail exists for this app") {
				t.Fatalf("expected warning in stderr, got %q", stderr)
			}
			var resp struct {
				Data []any `json:"data"`
			}
			if err := json.Unmarshal([]byte(stdout), &resp); err != nil || resp.Data == nil || len(resp.Data) != 0 {
				t.Fatalf("expected an empty data list, got %q (err %v)", stdout, err)
			}
		})
	}
}
