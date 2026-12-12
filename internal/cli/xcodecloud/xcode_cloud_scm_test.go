package xcodecloud

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRepositoryReadsKeepArrayAndLinks(t *testing.T) {
	const resource = `{
		"type":"scmRepositories","id":"repo-1","attributes":{"repositoryName":"Example"},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/scmRepositories/repo-1"},
		"relationships":{
			"gitReferences":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/scmRepositories/repo-1/gitReferences"}},
			"pullRequests":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/scmRepositories/repo-1/pullRequests"}}
		}
	}`
	for _, tc := range []struct {
		path string
		args []string
	}{
		{"/v1/ciWorkflows/wf-1/repository", []string{"workflows", "repository", "--id", "wf-1"}},
		{"/v1/scmRepositories/repo-1", []string{"scm", "repositories", "view", "--id", "repo-1"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			body := `{"data":` + resource + `,"links":{"self":"https://api.appstoreconnect.apple.com` + tc.path + `"}}`
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(tc.path), asctest.JSON(http.StatusOK, body))
			client := newDoctorLogTestClient(t, reg)
			var out bytes.Buffer
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			d.IO.Out = &out
			cmd := NewXcodeCloudCommand(d)
			if err := cmd.ParseAndRun(t.Context(), append(tc.args, "--output", "json")); err != nil {
				t.Fatal(err)
			}

			var got, want map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(body), &want); err != nil {
				t.Fatal(err)
			}
			want["data"] = []any{want["data"]}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("expected repository envelope with array data, got %s", out.String())
			}
		})
	}
}
