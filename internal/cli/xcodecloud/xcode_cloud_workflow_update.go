package xcodecloud

import (
	"encoding/json"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func validateWorkflowUpdate(d *shared.Deps, id string, payload json.RawMessage) error {
	var document map[string]any
	if err := json.Unmarshal(payload, &document); err != nil {
		return err
	}
	invalid := func(problem shared.JSONHint) error {
		return shared.WithJSONRecoveryHint(d.InvalidInputErrorf("xcode-cloud workflows update: --file: %s", problem), problem)
	}
	data, ok := document["data"].(map[string]any)
	if !ok {
		return invalid("data must be an object with type ciWorkflows and an id matching --id")
	}
	if data["type"] != "ciWorkflows" {
		return invalid("data.type must be ciWorkflows")
	}
	if data["id"] != id {
		return invalid("data.id must match --id")
	}

	// Reject response-only fields, but let Apple validate new fields and their values.
	attrs, ok := data["attributes"].(map[string]any)
	if _, present := data["attributes"]; present && !ok {
		return invalid("data.attributes must be an object")
	}
	if _, present := attrs["lastModifiedDate"]; present {
		return invalid("data.attributes.lastModifiedDate is read-only")
	}

	rels, ok := data["relationships"].(map[string]any)
	if _, present := data["relationships"]; present && !ok {
		return invalid("data.relationships must be an object")
	}
	for _, name := range []string{"product", "repository", "buildRuns"} {
		if _, present := rels[name]; present {
			return invalid("data.relationships." + shared.JSONHint(name) + " cannot be changed by a workflow update")
		}
	}
	return nil
}
