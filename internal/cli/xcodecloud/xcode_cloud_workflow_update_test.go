package xcodecloud

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestWorkflowUpdateRejectsInvalidPayloadBeforeAuth(t *testing.T) {
	const workflow = `{"type":"ciWorkflows","id":"wf-1",`
	for _, tc := range []struct{ data, want string }{
		{`[]`, "data must be an object"},
		{`{"type":"ciProducts","id":"wf-1"}`, "data.type must be ciWorkflows"},
		{`{"type":"ciWorkflows","id":"other"}`, "data.id must match --id"},
		{workflow + `"attributes":null}`, "data.attributes must be an object"},
		{workflow + `"attributes":{"lastModifiedDate":null}}`, "data.attributes.lastModifiedDate"},
		{workflow + `"attributes":{"isEnabled":"false"}}`, "data.attributes.isEnabled must be a boolean"},
		{workflow + `"attributes":{"branchStartCondition":[]}}`, "data.attributes.branchStartCondition must be an object"},
		{workflow + `"attributes":{"actions":[null]}}`, "data.attributes.actions[0] must be an object"},
		{workflow + `"relationships":{"product":{}}}`, "data.relationships.product"},
		{workflow + `"relationships":{"xcodeVersion":{"data":{"id":"version","type":"ciMacOsVersions"}}}}`, "data.relationships.xcodeVersion.data.type must be ciXcodeVersions"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			d := shared.DefaultDeps()
			d.IO = &shared.IO{In: strings.NewReader(`{"data":` + tc.data + `}`), Out: &stdout, ErrOut: &stderr}
			d.Client = func() (*asc.Client, error) {
				t.Fatal("invalid update reached authentication")
				return nil, nil
			}
			cmd := newXcodeCloudWorkflowsUpdateCommand(d)
			if err := cmd.Parse([]string{"--id", "wf-1", "--file", "-"}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(t.Context())
			if !shared.IsReportedUsageError(err) || !strings.Contains(stderr.String(), tc.want) || stdout.Len() != 0 {
				t.Fatalf("got %v, stderr %q, stdout %q", err, stderr.String(), stdout.String())
			}
		})
	}
}
