package xcodecloud

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunResourceListWarnsWhenPartial(t *testing.T) {
	for _, tc := range []struct {
		name, extraAction, next string
		warn                    bool
	}{
		{"more pages", "", `"next":"https://api.appstoreconnect.apple.com/v1/ciBuildActions/a/issues?cursor=more"`, true},
		{"another action", `,{"type":"ciBuildActions","id":"b"}`, "", true},
		{"exact limit", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/ciBuildRuns/run/actions", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"ciBuildActions","id":"a"}`+tc.extraAction+`]}`))
			reg.Register(asctest.GET("/v1/ciBuildActions/a/issues", "limit=1"), asctest.JSON(http.StatusOK, `{"data":[{"type":"ciIssues","id":"issue"}],"links":{`+tc.next+`}}`))
			client := newDoctorLogTestClient(t, reg)
			var out, diag bytes.Buffer
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			d.IO.Out, d.IO.ErrOut = &out, &diag
			cmd := newXcodeCloudIssuesCommand(d)
			if err := cmd.Parse([]string{"list", "--run-id", "run", "--limit", "1", "--output", "json"}); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Run(t.Context()); err != nil {
				t.Fatal(err)
			}
			var page struct {
				Data    []asc.CiIssueResource `json:"data"`
				Links   asc.Links             `json:"links"`
				Partial *bool                 `json:"partial"`
			}
			if err := json.Unmarshal(out.Bytes(), &page); err != nil || len(page.Data) != 1 || page.Data[0].ID != "issue" || page.Links.Next != "" {
				t.Fatalf("unexpected run output: %s", out.String())
			}
			if tc.warn && (page.Partial == nil || !*page.Partial) || !tc.warn && page.Partial != nil {
				t.Fatalf("unexpected partial marker: %s", out.String())
			}
			if strings.Contains(diag.String(), "--paginate") != tc.warn || strings.Contains(diag.String(), "--next") {
				t.Fatalf("unexpected pagination guidance %q", diag.String())
			}
		})
	}
}
