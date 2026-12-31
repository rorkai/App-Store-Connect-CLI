package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestBuildsGroupFilterResolvesNamesAndIDs(t *testing.T) {
	const groups = `{"data":[
		{"type":"betaGroups","id":"group-1","attributes":{"name":"External Testers"}},
		{"type":"betaGroups","id":"group-2","attributes":{"name":"Staff","isInternalGroup":true}}
	],"links":{"next":""}}`
	for _, test := range []struct {
		name, group, wantOut, wantErr string
		args, wantQuery               []string
	}{
		{name: "list by name with another filter", args: []string{"builds", "list", "--exclude-expired"}, group: "external testers", wantQuery: []string{"filter[betaGroups]=group-1", "filter[expired]=false", "include=preReleaseVersion"}, wantOut: `"id":"build-1"`},
		{name: "count by name and ID", args: []string{"builds", "count"}, group: "External Testers,group-2", wantQuery: []string{"filter[betaGroups]=group-1,group-2", "limit=1"}, wantOut: `"total":3`},
		{name: "list unknown group", args: []string{"builds", "list"}, group: "Nobody", wantErr: `beta group "Nobody" not found in app 123456789`},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/apps/123456789/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, groups))
			if test.wantErr == "" {
				reg.Register(asctest.GET("/v1/builds", append(test.wantQuery, "filter[app]=123456789")...),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-1"}],"meta":{"paging":{"total":3,"limit":1}}}`))
			}

			stdout, _, err := runCommand(t, append(test.args, "--app", "123456789", "--group", test.group))
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) || stdout != "" {
					t.Fatalf("err = %v, stdout = %q, want error %q", err, stdout, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(stdout, test.wantOut) {
				t.Fatalf("stdout = %q, want %q", stdout, test.wantOut)
			}
		})
	}
}
