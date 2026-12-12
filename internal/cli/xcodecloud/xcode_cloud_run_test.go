package xcodecloud

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestXcodeCloudRerunRequiresMatchingSource(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply asctest.Responder
	}{
		{"redirect", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"/v1/ciBuildRuns/other"}}, Body: http.NoBody}, nil
		}},
		{"different run", asctest.JSON(http.StatusOK, `{"data":{"type":"ciBuildRuns","id":"other","relationships":{"workflow":{"data":{"type":"ciWorkflows","id":"wf-1"}}}}}`)},
		{"wrong workflow type", asctest.JSON(http.StatusOK, `{"data":{"type":"ciBuildRuns","id":"source","relationships":{"workflow":{"data":{"type":"ciProducts","id":"product-1"}}}}}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/ciBuildRuns/source", "fields[ciBuildRuns]=workflow", "include=workflow"), tc.reply)
			client := newDoctorLogTestClient(t, reg)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			cmd := newXcodeCloudRunCommand(d)
			if err := cmd.Parse([]string{"--source-run-id", "source"}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if err == nil || len(reg.Requests()) != 1 {
				t.Fatalf("expected refusal after one source lookup, got %d requests and error %v", len(reg.Requests()), err)
			}
		})
	}
}

func TestXcodeCloudRunRecoversWithoutRetriggering(t *testing.T) {
	t.Setenv("ASC_APP_ID", "configured-app")
	for _, tc := range []struct {
		name   string
		status int
		body   string
		wait   bool
	}{
		{"server error", http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"Unexpected error"}]}`, false},
		{"redirect", http.StatusTemporaryRedirect, "", false},
		{"missing run ID", http.StatusCreated, `{"data":{"type":"ciBuildRuns"}}`, false},
		{"poll error", http.StatusCreated, `{"data":{"type":"ciBuildRuns","id":"run-1"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			trigger := asctest.JSON(tc.status, tc.body)
			if tc.status == http.StatusTemporaryRedirect {
				trigger = func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"/v1/ciBuildRuns"}}, Body: http.NoBody}, nil
				}
			}
			reg.Register(asctest.POST("/v1/ciBuildRuns"), trigger)
			client := newDoctorLogTestClient(t, reg)
			var out bytes.Buffer
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			d.IO.Out = &out
			cmd := newXcodeCloudRunCommand(d)
			args := []string{"--workflow-id", "wf-1", "--git-reference-id", "ref-1"}
			id, lookup := "wf-1", "build-runs list --workflow-id"
			if tc.wait {
				args = append(args, "--wait")
				t.Setenv("ASC_MAX_RETRIES", "0")
				reg.Register(asctest.GET("/v1/ciBuildRuns/run-1"), asctest.JSON(http.StatusInternalServerError, ""))
				id, lookup = "run-1", "status --run-id"
			}
			if err := cmd.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if out.Len() != 0 {
				t.Fatalf("unexpected success output %q", out.String())
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok || !strings.Contains(hinted.Hint, id) || !strings.Contains(hinted.Hint, lookup) {
				t.Fatalf("expected lookup for %s, got %v", id, err)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, lookup) || strings.Contains(hint, id) {
				t.Fatalf("JSON hint = %q", hint)
			}
		})
	}
}
