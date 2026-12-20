package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestGameCenterListsNoDetailReturnEmptyList(t *testing.T) {
	commands := [][]string{
		{"activities", "list"},
		{"activities", "releases", "list"},
		{"challenges", "list"},
		{"challenges", "releases", "list"},
		{"leaderboard-sets", "list"},
		{"app-versions", "list"},
		{"groups", "list"},
	}
	for _, command := range commands {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/APP_ID/gameCenterDetail"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"gameCenterDetails","id":"","attributes":{}},"links":{}}`))

			args := append(append([]string{"game-center"}, command...), "--app", "APP_ID")
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(stderr, "Warning: no Game Center detail exists for this app") {
				t.Fatalf("expected warning in stderr, got %q", stderr)
			}
			if stdout != "{\"data\":[],\"links\":{}}\n" {
				t.Fatalf("expected an empty list, got %q", stdout)
			}
			if requests := reg.Requests(); len(requests) != 1 {
				t.Fatalf("expected only the detail lookup, got %d requests", len(requests))
			}
		})
	}
}
