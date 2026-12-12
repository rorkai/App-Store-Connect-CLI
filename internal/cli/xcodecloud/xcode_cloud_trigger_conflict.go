package xcodecloud

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func triggerConflictRecovery(err error, data asc.CiBuildRunCreateData, namedWorkflow, namedRef bool) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.HTTPStatusCode() != http.StatusConflict {
		return err
	}

	source := data.Relationships
	var lookup, id, placeholder string
	switch {
	case source.BuildRun != nil:
		lookup, id, placeholder = "status --run-id", source.BuildRun.Data.ID, "SOURCE_RUN_ID"
	case source.PullRequest != nil:
		lookup, id, placeholder = "scm pull-requests view --id", source.PullRequest.Data.ID, "PR_ID"
	case source.SourceBranchOrTag != nil:
		lookup, id, placeholder = "scm git-references view --id", source.SourceBranchOrTag.Data.ID, "REF_ID"
	default:
		return err
	}

	const advice = "Apple rejected the trigger. Check the workflow and source before trying again.\n  asc xcode-cloud workflows view --id %s\n  asc xcode-cloud %s %s"
	hint := fmt.Sprintf(advice, "WORKFLOW_ID", lookup, placeholder)
	text := hint
	workflow, workflowOK := shared.ShellQuote(source.Workflow.Data.ID)
	value, sourceOK := shared.ShellQuote(id)
	if workflowOK && sourceOK {
		text = fmt.Sprintf(advice, workflow, lookup, value)
	}
	parameter := triggerConflictParameter(apiErr, data, namedWorkflow, namedRef)
	err = shared.WithDiagnostic(err, shared.DiagnosticResourceConflict, parameter)
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: text}, hint)
}

// Keep the parameter paired with the first API error code. Without a known
// field, the selector describes the trigger mode, not the cause of rejection.
func triggerConflictParameter(apiErr *asc.APIError, data asc.CiBuildRunCreateData, namedWorkflow, namedRef bool) string {
	if len(apiErr.Entries) > 0 {
		switch apiErr.Entries[0].Pointer {
		case "/data/attributes/clean":
			if data.Attributes != nil && data.Attributes.Clean != nil {
				return "--clean"
			}
		case "/data/relationships/workflow", "/data/relationships/workflow/data",
			"/data/relationships/workflow/data/id", "/data/relationships/workflow/data/type":
			if data.Relationships.BuildRun != nil {
				return "--source-run-id"
			}
			if namedWorkflow {
				return "--workflow"
			}
			return "--workflow-id"
		}
	}
	switch {
	case data.Relationships.BuildRun != nil:
		return "--source-run-id"
	case data.Relationships.PullRequest != nil:
		return "--pull-request-id"
	case namedRef:
		return "--branch"
	default:
		return "--git-reference-id"
	}
}
