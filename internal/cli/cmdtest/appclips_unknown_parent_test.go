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
		parent string
		args   []string
	}{
		{"apps", []string{"app-clips", "list", "--app", "123"}},
		{"appClips", []string{"app-clips", "default-experiences", "list", "--app-clip-id", "123"}},
		{"appClipDefaultExperiences", []string{"app-clips", "default-experiences", "localizations", "list", "--experience-id", "123"}},
		{"appClips", []string{"app-clips", "advanced-experiences", "list", "--app-clip-id", "123"}},
		{"appClips", []string{"app-clips", "advanced-experiences", "list", "--app-clip-id", "123", "--paginate"}},
		{"buildBundles", []string{"app-clips", "invocations", "list", "--build-bundle-id", "123"}},
		{"betaAppClipInvocations", []string{"app-clips", "invocations", "localizations", "list", "--invocation-id", "123"}},
		{"buildBundles", []string{"build-bundles", "app-clip", "invocations", "list", "--id", "123"}},
		{"buildBundles", []string{"build-bundles", "app-clip", "invocations", "list", "--id", "123", "--paginate"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			detail := fmt.Sprintf("There is no resource of type '%s' with id '123'", tc.parent)
			notFound := asctest.JSON(http.StatusNotFound, fmt.Sprintf(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":%q}]}`, detail))
			stdout, stderr, code := runWithDeps(t, stubClient(t, roundTripFunc(notFound)), append(tc.args, "--output", "json")...)
			if code != rootcmd.ExitNotFound || stdout != "" || !strings.Contains(stderr, detail) {
				t.Fatalf("exit code = %d, want %d; stdout = %q, stderr = %q", code, rootcmd.ExitNotFound, stdout, stderr)
			}
		})
	}
}
