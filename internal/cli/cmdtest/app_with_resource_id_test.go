package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Catches --app refused next to an explicit ID, --app ignored there, a write
// before the check, and a check started by the default app.
func TestTypedAppNextToResourceIDIsChecked(t *testing.T) {
	type stub struct {
		matcher asctest.Matcher
		status  int
		body    string
	}
	const version = "11111111-2222-3333-4444-555555555555"
	buildOwner := stub{asctest.GET("/v1/builds/build-1/relationships/app"), http.StatusOK, `{"data":{"type":"apps","id":"100000001"}}`}
	build := stub{asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"), http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"7","processingState":"VALID","usesNonExemptEncryption":false}}}`}
	versionOwner := stub{asctest.GET("/v1/appStoreVersions/"+version, "include=app"), http.StatusOK, `{"data":{"type":"appStoreVersions","id":"` + version + `","attributes":{"versionString":"1.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`}
	for _, test := range []struct {
		name string
		args []string
		// owner answers the check, run the command after it.
		owner, run []stub
	}{
		{
			name:  "write by build",
			args:  []string{"builds", "expire", "--build-id", "build-1", "--confirm"},
			owner: []stub{buildOwner},
			run:   []stub{{asctest.PATCH("/v1/builds/build-1"), http.StatusOK, build.body}},
		},
		{
			name:  "build read",
			args:  []string{"builds", "wait", "--build-id", "build-1"},
			owner: []stub{buildOwner},
			run:   []stub{build},
		},
		{
			name:  "version",
			args:  []string{"versions", "view", "--version-id", version},
			owner: []stub{versionOwner},
			run:   []stub{{asctest.GET("/v1/appStoreVersions/" + version), http.StatusOK, versionOwner.body}},
		},
		{
			name:  "subscription group",
			args:  []string{"subscriptions", "list", "--group-id", "group-1"},
			owner: []stub{{asctest.GET("/v1/apps/100000001/subscriptionGroups", "limit=200"), http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1"}]}`}},
			run:   []stub{{asctest.GET("/v1/subscriptionGroups/group-1/subscriptions"), http.StatusOK, `{"data":[]}`}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := func(stubs []stub, extra ...string) (string, error) {
				reg := asctest.NewRegistry(t)
				for _, stub := range stubs {
					reg.Register(stub.matcher, asctest.JSON(stub.status, stub.body))
				}
				_, stderr, err := runRootWithDeps(t, stubClient(t, reg), append(append([]string{}, test.args...), extra...)...)
				return stderr, err
			}
			if stderr, err := run(append(append([]stub{}, test.owner...), test.run...), "--app", "100000001"); err != nil {
				t.Errorf("owning app: err=%v stderr=%q", err, stderr)
			}
			t.Setenv("ASC_APP_ID", "200000002")
			if stderr, err := run(test.run); err != nil {
				t.Errorf("default app: err=%v stderr=%q", err, stderr)
			}
			other := append([]stub{}, test.owner...)
			if test.name == "subscription group" {
				other = []stub{{asctest.GET("/v1/apps/200000002/subscriptionGroups", "limit=200"), http.StatusOK, `{"data":[]}`}}
			}
			if _, err := run(other, "--app", "200000002"); err == nil || !strings.Contains(err.Error(), "200000002") {
				t.Errorf("other app: err=%v, want a refusal", err)
			}
		})
	}
}
