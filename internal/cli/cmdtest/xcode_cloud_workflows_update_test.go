package cmdtest

import (
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestXcodeCloudWorkflowUpdatePreservesSparsePatch(t *testing.T) {
	for _, fields := range []string{
		`"attributes":{"futureOptions":["example"],"isEnabled":false,"tagStartCondition":null,"actions":[{"actionType":"FUTURE","extra":true}]}`,
		`"relationships":{"futureTargets":{"data":[{"type":"futureTargets","id":"target-1"}]},"macOsVersion":{"data":{"type":"ciMacOsVersions","id":"mac-1"}}}`,
	} {
		body := `{"data":{"type":"ciWorkflows","id":"wf-1",` + fields + `}}`
		path := writeWorkflowJSON(t, t.TempDir(), body)
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.PATCH("/v1/ciWorkflows/wf-1").JSONBody(body),
			asctest.JSON(http.StatusOK, `{"data":{"type":"ciWorkflows","id":"wf-1"}}`))
		_, stderr, err := runRootWithDeps(t, stubClient(t, reg), "xcode-cloud", "workflows", "update", "--id", "wf-1", "--file", path)
		if err != nil || stderr != "" {
			t.Fatalf("update %s: %v, stderr %q", fields, err, stderr)
		}
	}
}
