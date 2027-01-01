package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestBundleIdentifierSelectsTheBundleID covers the commands that sent
// com.example.app to Apple as a resource ID, which Apple answers with 404. An
// exact identifier resolves to the resource ID, and one that two bundle IDs
// share stops before the command's own request.
func TestBundleIdentifierSelectsTheBundleID(t *testing.T) {
	const (
		notFound  = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'bundleIds' with id 'com.example.app'"}]}`
		extension = `{"type":"bundleIds","id":"EXT1234567","attributes":{"identifier":"com.example.app.widget","platform":"IOS"}}`
		iosBundle = `{"type":"bundleIds","id":"IOS1234567","attributes":{"identifier":"com.example.app","platform":"IOS"}}`
		macBundle = `{"type":"bundleIds","id":"MAC1234567","attributes":{"identifier":"com.example.app","platform":"MAC_OS"}}`
		profile   = `{"type":"profiles","id":"PROFILE1","attributes":{"name":"Example"}}`
	)
	tests := []struct {
		name       string
		args       []string
		flag       string
		request    asctest.Matcher
		response   asctest.Responder
		wantStdout string
	}{
		{
			name: "view", args: []string{"bundle-ids", "view"}, flag: "--id",
			request: asctest.GET("/v1/bundleIds/IOS1234567"), response: asctest.JSON(http.StatusOK, `{"data":`+iosBundle+`}`), wantStdout: `"id":"IOS1234567"`,
		},
		{
			name: "update", args: []string{"bundle-ids", "update", "--name", "New"}, flag: "--id",
			request: asctest.PATCH("/v1/bundleIds/IOS1234567"), response: asctest.JSON(http.StatusOK, `{"data":`+iosBundle+`}`), wantStdout: `"id":"IOS1234567"`,
		},
		{
			name: "delete", args: []string{"bundle-ids", "delete", "--confirm"}, flag: "--id",
			request: asctest.DELETE("/v1/bundleIds/IOS1234567"), response: asctest.JSON(http.StatusNoContent, ""), wantStdout: `"id":"IOS1234567"`,
		},
		{
			name: "profiles list", args: []string{"bundle-ids", "profiles", "list"}, flag: "--id",
			request: asctest.GET("/v1/bundleIds/IOS1234567/profiles"), response: asctest.JSON(http.StatusOK, `{"data":[`+profile+`],"links":{}}`), wantStdout: `"id":"PROFILE1"`,
		},
		{
			name: "profiles create", args: []string{"profiles", "create", "--name", "Example", "--profile-type", "IOS_APP_STORE", "--certificate", "CERT1"}, flag: "--bundle",
			request:  asctest.POST("/v1/profiles").JSONBody(`{"data":{"type":"profiles","attributes":{"name":"Example","profileType":"IOS_APP_STORE"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"IOS1234567"}},"certificates":{"data":[{"type":"certificates","id":"CERT1"}]}}}}`),
			response: asctest.JSON(http.StatusCreated, `{"data":`+profile+`}`), wantStdout: `"id":"PROFILE1"`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			args := append(test.args, test.flag, "com.example.app", "--output", "json")
			lookup := func(matches string) *asctest.Registry {
				reg := asctest.NewRegistry(t)
				reg.Register(asctest.GET("/v1/bundleIds/com.example.app"), asctest.JSON(http.StatusNotFound, notFound))
				reg.Register(asctest.GET("/v1/bundleIds", "filter[identifier]=com.example.app", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+matches+`],"links":{}}`))
				return reg
			}

			reg := lookup(extension + "," + iosBundle)
			reg.Register(test.request, test.response)
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != cmd.ExitSuccess || !strings.Contains(stdout, test.wantStdout) {
				t.Fatalf("exit %d stdout %q stderr %q, want stdout containing %q", code, stdout, stderr, test.wantStdout)
			}

			stdout, stderr, code = runWithDeps(t, stubClient(t, lookup(iosBundle+","+macBundle)), args...)
			if want := `2 bundle IDs match "com.example.app"; pass ` + test.flag + ` with one of:`; code != cmd.ExitError || stdout != "" || !strings.Contains(stderr, want) {
				t.Fatalf("exit %d stdout %q stderr %q, want stderr containing %q", code, stdout, stderr, want)
			}
		})
	}
}
