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

func TestXcodeCloudRunAdvisoryStartConditions(t *testing.T) {
	for _, tc := range []struct {
		name, attributes, kind string
		deactivated, mismatch  bool
	}{
		{"deactivated and unmatched", `,"isEnabled":false,"manualBranchStartCondition":{"source":{"patterns":[{"pattern":"release","isPrefix":false}]}}`, "BRANCH", true, true},
		{"missing status", "", "BRANCH", false, false},
		{"prefix match", `,"isEnabled":true,"manualBranchStartCondition":{"source":{"patterns":[{"pattern":"ma","isPrefix":true}]}}`, "BRANCH", false, false},
		{"tag mismatch", `,"isEnabled":null,"manualTagStartCondition":{"source":{"patterns":[{"pattern":"v","isPrefix":true}]}}`, "TAG", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/ciProducts", "filter[app]=123456789", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"ciProducts","id":"prod-1"}]}`))
			reg.Register(asctest.GET("/v1/ciProducts/prod-1/workflows", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"ciWorkflows","id":"wf-1","attributes":{"name":"CI"`+tc.attributes+`}}]}`))
			reg.Register(asctest.GET("/v1/ciWorkflows/wf-1/repository"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"scmRepositories","id":"repo-1"}}`))
			reg.Register(asctest.GET("/v1/scmRepositories/repo-1/gitReferences", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"scmGitReferences","id":"ref-1","attributes":{"name":"main","kind":"`+tc.kind+`"}}]}`))
			reg.Register(asctest.POST("/v1/ciBuildRuns").JSONBody(`{"data":{"type":"ciBuildRuns","relationships":{"workflow":{"data":{"type":"ciWorkflows","id":"wf-1"}},"sourceBranchOrTag":{"data":{"type":"scmGitReferences","id":"ref-1"}}}}}`),
				asctest.JSON(http.StatusCreated, `{"data":{"type":"ciBuildRuns","id":"run-1"}}`))
			client := newDoctorLogTestClient(t, reg)
			var out, stderr bytes.Buffer
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			d.IO.Out, d.IO.ErrOut = &out, &stderr
			cmd := newXcodeCloudRunCommand(d)
			if err := cmd.Parse([]string{"--app", "123456789", "--workflow", "CI", "--branch", "main", "--output", "json"}); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Run(context.Background()); err != nil || !strings.Contains(out.String(), `"buildRunId":"run-1"`) {
				t.Fatalf("run failed: %v, output %q", err, out.String())
			}
			if strings.Contains(stderr.String(), "workflow is deactivated") != tc.deactivated ||
				strings.Contains(stderr.String(), "does not match") != tc.mismatch {
				t.Fatalf("unexpected trigger advice %q", stderr.String())
			}
		})
	}
}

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
			d.IO.ErrOut = &bytes.Buffer{}
			cmd := newXcodeCloudRunCommand(d)
			args := []string{"--workflow-id", "wf-1", "--git-reference-id", "ref-1"}
			id, lookup := "wf-1", "build-runs list --workflow-id"
			if tc.wait {
				args = append(args, "--wait", "--poll-interval", "1ms")
				t.Setenv("ASC_MAX_RETRIES", "0")
				for range asc.DefaultMaxConsecutivePollFailures + 1 {
					reg.Register(asctest.GET("/v1/ciBuildRuns/run-1"), asctest.JSON(http.StatusInternalServerError, ""))
				}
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

func TestXcodeCloudRunConflictRecovery(t *testing.T) {
	for _, tc := range []struct {
		flag, id, lookup, code, pointer, parameter string
	}{
		{"--git-reference-id", "ref-1", "scm git-references view --id", "ENTITY_ERROR.ATTRIBUTE.INVALID", "/data/attributes/clean", "--clean"},
		{"--git-reference-id", "ref-1", "scm git-references view --id", "STATE_ERROR", "/data/relationships/workflow/data/id", "--workflow-id"},
		{"--git-reference-id", "ref-1", "scm git-references view --id", "STATE_ERROR", "/data/relationships/workflow/data/id/extra", "--git-reference-id"},
		{"--pull-request-id", "pr-1", "scm pull-requests view --id", "STATE_ERROR", "", "--pull-request-id"},
		{"--source-run-id", "run-1", "status --run-id", "STATE_ERROR", "/data/relationships/workflow", "--source-run-id"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			args := []string{tc.flag, tc.id, "--clean"}
			if tc.flag == "--source-run-id" {
				reg.Register(asctest.GET("/v1/ciBuildRuns/run-1", "fields[ciBuildRuns]=workflow", "include=workflow"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"ciBuildRuns","id":"run-1","relationships":{"workflow":{"data":{"type":"ciWorkflows","id":"wf-1"}}}}}`))
			} else {
				args = append(args, "--workflow-id", "wf-1")
			}
			reg.Register(asctest.POST("/v1/ciBuildRuns"), asctest.JSON(http.StatusConflict,
				`{"errors":[{"status":"409","code":"`+tc.code+`","title":"Conflict","detail":"Rejected example source","source":{"pointer":"`+tc.pointer+`"}}]}`))
			client := newDoctorLogTestClient(t, reg)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			cmd := newXcodeCloudRunCommand(d)
			if err := cmd.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if !errors.Is(err, asc.ErrConflict) || !strings.Contains(err.Error(), "Rejected example source") {
				t.Fatalf("lost conflict detail: %v", err)
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok || diagnostic.Code != shared.DiagnosticResourceConflict || diagnostic.Parameter != tc.parameter {
				t.Fatalf("conflict diagnostic = %+v, want resource conflict on %s", diagnostic, tc.parameter)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok || !strings.Contains(hinted.Hint, "workflows view --id wf-1") || !strings.Contains(hinted.Hint, tc.lookup+" "+tc.id) {
				t.Fatalf("missing workflow or source lookup: %+v", hinted)
			}
			hint := shared.JSONRecoveryHint(err)
			if !strings.Contains(hint, tc.lookup) || !strings.Contains(hint, "workflows view --id WORKFLOW_ID") ||
				strings.Contains(hint, tc.id) || strings.Contains(hint, "wf-1") || strings.Contains(hint, "Rejected example source") {
				t.Fatalf("JSON hint = %q", hint)
			}
		})
	}
}
