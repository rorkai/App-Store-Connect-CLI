package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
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

// TestGameCenterCreatesNoDetailStopBeforeTheWrite covers the creates that
// attach to the app's Game Center detail. Apple's refusal of a create without
// one does not say what is missing.
func TestGameCenterCreatesNoDetailStopBeforeTheWrite(t *testing.T) {
	named := []string{"--app", "123456789", "--reference-name", "Name", "--vendor-id", "com.example.id"}
	leaderboard := append([]string{"--formatter", "INTEGER", "--sort", "DESC", "--submission-type", "BEST_SCORE"}, named...)
	for _, test := range []struct {
		command string
		args    []string
	}{
		{"achievements create", append([]string{"--points", "10"}, named...)},
		{"achievements create --v2", append([]string{"--points", "10"}, named...)},
		{"achievements releases create", []string{"--app", "123456789", "--achievement-id", "ACH_1"}},
		{"activities create", append([]string{"--play-style", "ASYNCHRONOUS"}, named...)},
		{"activities releases create", []string{"--app", "123456789", "--version-id", "VER_1"}},
		{"challenges create", append([]string{"--leaderboard-id", "LB_1"}, named...)},
		{"challenges releases create", []string{"--app", "123456789", "--version-id", "VER_1"}},
		{"leaderboard-sets create", named},
		{"leaderboard-sets v2 create", named},
		{"leaderboard-sets releases create", []string{"--app", "123456789", "--set-id", "SET_1"}},
		{"leaderboards create", leaderboard},
		{"leaderboards releases create", []string{"--app", "123456789", "--leaderboard-id", "LB_1"}},
	} {
		t.Run(test.command, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/123456789/gameCenterDetail"), asctest.JSON(http.StatusOK, `{"data":null,"links":{}}`))

			args := append(append([]string{"game-center"}, strings.Fields(test.command)...), test.args...)
			_, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != cmd.ExitNotFound || !strings.Contains(stderr, "asc game-center details create --app 123456789") {
				t.Errorf("exit %d, stderr %q", code, stderr)
			}
		})
	}
}
