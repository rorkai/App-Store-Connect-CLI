package xcodecloud

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func triggerConflictRecovery(err error, workflowID string, source *asc.CiBuildRunCreateRelationships) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.HTTPStatusCode() != http.StatusConflict {
		return err
	}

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
	workflow, workflowOK := shared.ShellQuote(workflowID)
	value, sourceOK := shared.ShellQuote(id)
	if workflowOK && sourceOK {
		text = fmt.Sprintf(advice, workflow, lookup, value)
	}
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: text}, hint)
}
