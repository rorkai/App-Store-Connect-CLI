package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestEmptyRelatedResourceIsNotPrintedAsAResource covers a to-one read whose
// target does not exist: Apple answers 200 with a null data member.
func TestEmptyRelatedResourceIsNotPrintedAsAResource(t *testing.T) {
	const body = `{"data":null,"links":{"self":"https://api.appstoreconnect.apple.com/v1/gameCenterAchievementLocalizations/LOC1/gameCenterAchievementImage"}}`

	run := func(format string) string {
		t.Helper()
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET("/v1/gameCenterAchievementLocalizations/LOC1/gameCenterAchievementImage"), asctest.JSON(http.StatusOK, body))
		stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "game-center", "achievements", "localizations", "image", "view", "--id", "LOC1", "--output", format)
		if code != cmd.ExitSuccess || stderr != "" {
			t.Fatalf("--output %s: exit %d, stderr %q", format, code, stderr)
		}
		return strings.TrimSpace(stdout)
	}

	if got := run("json"); got != body {
		t.Errorf("JSON = %s, want Apple's envelope %s", got, body)
	}
	if got := run("markdown"); strings.Count(got, "\n") != 1 {
		t.Errorf("markdown = %q, want only the header and separator lines", got)
	}
}
