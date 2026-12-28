package cmdtest

import (
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestGameCenterGroupsListReadsTheAppsGroup covers the only read Apple answers
// for an app: filter[gameCenterDetails] on /v1/gameCenterGroups returns a 404
// for details that exist.
func TestGameCenterGroupsListReadsTheAppsGroup(t *testing.T) {
	const links = `"links":{"self":"https://api.appstoreconnect.apple.com/v1/gameCenterDetails/DETAIL_1/gameCenterGroup"}`
	const group = `{"type":"gameCenterGroups","id":"GROUP_1","attributes":{"referenceName":"Shared"}}`
	for _, test := range []struct{ name, data, want string }{
		{"app in a group", group, "[" + group + "]"},
		{"app without a group", "null", "[]"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/123456789/gameCenterDetail"), asctest.JSON(http.StatusOK, `{"data":{"type":"gameCenterDetails","id":"DETAIL_1"}}`))
			reg.Register(asctest.GET("/v1/gameCenterDetails/DETAIL_1/gameCenterGroup"), asctest.JSON(http.StatusOK, `{"data":`+test.data+`,`+links+`}`))

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "game-center", "groups", "list", "--app", "123456789", "--paginate", "--output", "json")
			if code != cmd.ExitSuccess {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			assertAnalyticsViewJSONEqual(t, stdout, `{"data":`+test.want+`,`+links+`}`)
		})
	}
}
