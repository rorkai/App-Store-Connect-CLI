package cmdtest

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestGameCenterLeaderboardLocalizationSuffixKeepsItsSpaces(t *testing.T) {
	const wantAttrs = `"formatterSuffix":" pts","formatterSuffixSingular":" pt"`
	tests := []struct {
		name    string
		command []string
		request asctest.Matcher
	}{
		{
			name:    "v1 create",
			command: []string{"localizations", "create", "--leaderboard-id", "LB_ID", "--locale", "en-US", "--name", "High Score"},
			request: asctest.POST("/v1/gameCenterLeaderboardLocalizations").JSONBody(`{"data":{"type":"gameCenterLeaderboardLocalizations","attributes":{"locale":"en-US","name":"High Score",` + wantAttrs + `},"relationships":{"gameCenterLeaderboard":{"data":{"type":"gameCenterLeaderboards","id":"LB_ID"}}}}}`),
		},
		{
			name:    "v1 update",
			command: []string{"localizations", "update", "--id", "LOC_ID"},
			request: asctest.PATCH("/v1/gameCenterLeaderboardLocalizations/LOC_ID").JSONBody(`{"data":{"type":"gameCenterLeaderboardLocalizations","id":"LOC_ID","attributes":{` + wantAttrs + `}}}`),
		},
		{
			name:    "v2 create",
			command: []string{"v2", "localizations", "create", "--version-id", "VER_ID", "--locale", "en-US", "--name", "High Score"},
			request: asctest.POST("/v2/gameCenterLeaderboardLocalizations").JSONBody(`{"data":{"type":"gameCenterLeaderboardLocalizations","attributes":{"locale":"en-US","name":"High Score",` + wantAttrs + `},"relationships":{"version":{"data":{"type":"gameCenterLeaderboardVersions","id":"VER_ID"}}}}}`),
		},
		{
			name:    "v2 update",
			command: []string{"v2", "localizations", "update", "--id", "LOC_ID"},
			request: asctest.PATCH("/v2/gameCenterLeaderboardLocalizations/LOC_ID").JSONBody(`{"data":{"type":"gameCenterLeaderboardLocalizations","id":"LOC_ID","attributes":{` + wantAttrs + `}}}`),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Register(test.request, asctest.JSON(http.StatusOK, `{"data":{"type":"gameCenterLeaderboardLocalizations","id":"LOC_ID","attributes":{}}}`))

			args := append([]string{"game-center", "leaderboards"}, test.command...)
			args = append(args, "--formatter-suffix", " pts", "--formatter-suffix-singular", " pt")
			if _, _, err := runRootWithDeps(t, stubClient(t, reg), args...); err != nil {
				t.Fatalf("run error: %v", err)
			}
		})
	}
}
