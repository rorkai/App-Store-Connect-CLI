package cmdtest

import (
	"io"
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

func TestGameCenterPlayerCountsSendExplicitZero(t *testing.T) {
	for _, test := range []struct {
		args  []string
		path  string
		field string
	}{
		{[]string{"activities", "update"}, "/v1/gameCenterActivities/ID", `"minimumPlayersCount":0`},
		{[]string{"matchmaking", "rule-sets", "update"}, "/v1/gameCenterMatchmakingRuleSets/ID", `"minPlayers":0`},
		{[]string{"matchmaking", "teams", "update"}, "/v1/gameCenterMatchmakingTeams/ID", `"minPlayers":0`},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			var body string
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPatch || req.URL.Path != test.path {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
				data, err := io.ReadAll(req.Body)
				body = string(data)
				return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"`+strings.Split(test.path, "/")[2]+`","id":"ID","attributes":{}}}`), err
			}))
			args := append([]string{"game-center"}, test.args...)
			if _, _, err := runRootWithDeps(t, client, append(args, "--id", "ID", "--min-players", "0", "--max-players", "4", "--output", "json")...); err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(body, test.field) {
				t.Fatalf("body = %s, want %s", body, test.field)
			}
		})
	}
}
