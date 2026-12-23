package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestGameCenterViewPrintsFalseValues(t *testing.T) {
	tests := []struct {
		command, path, attributes string
	}{
		{"achievements", "/v1/gameCenterAchievements/ID", `"archived":false`},
		{"activities", "/v1/gameCenterActivities/ID", `"supportsPartyCode":false,"archived":false`},
		{"app-versions", "/v1/gameCenterAppVersions/ID", `"enabled":false`},
		{"challenges", "/v1/gameCenterChallenges/ID", `"archived":false,"repeatable":false`},
		{"leaderboards", "/v1/gameCenterLeaderboards/ID", `"archived":false`},
	}
	for _, test := range tests {
		t.Run(test.command, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(test.path), asctest.JSON(http.StatusOK, `{"data":{"type":"t","id":"ID","attributes":{`+test.attributes+`}}}`))

			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "game-center", test.command, "view", "--id", "ID", "--output", "json")
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			for _, field := range strings.Split(test.attributes, ",") {
				if !strings.Contains(stdout, field) {
					t.Errorf("stdout = %s, want %s", stdout, field)
				}
			}
		})
	}
}
