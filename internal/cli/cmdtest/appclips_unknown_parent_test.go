package cmdtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// A mistyped parent ID must not look like a parent without App Clip content.
func TestAppClipListsReportAnUnknownParent(t *testing.T) {
	for _, tc := range []struct {
		parent     string
		args       []string
		firstError string
	}{
		{parent: "apps", args: []string{"app-clips", "list", "--app", "123"}},
		{parent: "appClips", args: []string{"app-clips", "default-experiences", "list", "--app-clip-id", "123"}},
		{parent: "appClipDefaultExperiences", args: []string{"app-clips", "default-experiences", "localizations", "list", "--experience-id", "123"}},
		{parent: "appClips", args: []string{"app-clips", "advanced-experiences", "list", "--app-clip-id", "123"}},
		{parent: "appClips", args: []string{"app-clips", "advanced-experiences", "list", "--app-clip-id", "123", "--paginate"}},
		{parent: "buildBundles", args: []string{"app-clips", "invocations", "list", "--build-bundle-id", "123"}},
		{parent: "buildBundles", args: []string{"app-clips", "domain-status", "cache", "--build-bundle-id", "123"}},
		{parent: "buildBundles", args: []string{"app-clips", "domain-status", "debug", "--build-bundle-id", "123"}},
		{parent: "betaAppClipInvocations", args: []string{"app-clips", "invocations", "localizations", "list", "--invocation-id", "123"}},
		{parent: "buildBundles", args: []string{"build-bundles", "app-clip", "cache-status", "view", "--id", "123"}},
		{parent: "buildBundles", args: []string{"build-bundles", "app-clip", "debug-status", "view", "--id", "123"}},
		{parent: "buildBundles", args: []string{"build-bundles", "app-clip", "invocations", "list", "--id", "123"}},
		{parent: "buildBundles", args: []string{"build-bundles", "app-clip", "invocations", "list", "--id", "123", "--paginate"}},
		{parent: "buildBundles", args: []string{"build-bundles", "app-clip", "invocations", "list", "--id", "123", "--limit", "5"}, firstError: `{"status":"404","code":"NOT_FOUND","title":"Not found","detail":"The request failed."},`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			detail := fmt.Sprintf("There is no resource of type '%s' with id '123'", tc.parent)
			notFound := asctest.JSON(http.StatusNotFound, fmt.Sprintf(`{"errors":[%s{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":%q}]}`, tc.firstError, detail))
			stdout, stderr, code := runWithDeps(t, stubClient(t, roundTripFunc(notFound)), append(tc.args, "--output", "json")...)
			if code != rootcmd.ExitNotFound || stdout != "" || !strings.Contains(stderr, detail) {
				t.Fatalf("exit code = %d, want %d; stdout = %q, stderr = %q", code, rootcmd.ExitNotFound, stdout, stderr)
			}
		})
	}
}

// An explicit null is no domain status, not an available one.
func TestAppClipDomainStatusWithoutDataIsUnavailable(t *testing.T) {
	client := stubClient(t, roundTripFunc(asctest.JSON(http.StatusOK, `{"data":null}`)))
	stdout, _, err := runRootWithDeps(t, client, "app-clips", "domain-status", "cache", "--build-bundle-id", "123", "--output", "json")
	if err != nil || !strings.Contains(stdout, `"available":false`) {
		t.Fatalf("stdout = %q, error = %v; want an unavailable status", stdout, err)
	}
}
