package xcodecloud

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func validateWorkflowUpdate(d *shared.Deps, id string, payload json.RawMessage) error {
	var document map[string]any
	if err := json.Unmarshal(payload, &document); err != nil {
		return err
	}
	invalid := func(problem string) error {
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

	// Check known fields only. Apple can add new ones between CLI releases.
	attrs, ok := data["attributes"].(map[string]any)
	if _, present := data["attributes"]; present && !ok {
		return invalid("data.attributes must be an object")
	}
	for _, name := range slices.Sorted(maps.Keys(attrs)) {
		if problem := workflowAttributeProblem(name, attrs[name]); problem != "" {
			return invalid(problem)
		}
	}

	rels, ok := data["relationships"].(map[string]any)
	if _, present := data["relationships"]; present && !ok {
		return invalid("data.relationships must be an object")
	}
	for _, name := range []string{"product", "repository", "buildRuns"} {
		if _, present := rels[name]; present {
			return invalid("data.relationships." + name + " cannot be changed by a workflow update")
		}
	}
	if problem := workflowRelationshipProblem(rels, "xcodeVersion", "ciXcodeVersions"); problem != "" {
		return invalid(problem)
	}
	if problem := workflowRelationshipProblem(rels, "macOsVersion", "ciMacOsVersions"); problem != "" {
		return invalid(problem)
	}
	return nil
}

func workflowAttributeProblem(name string, value any) string {
	if name == "lastModifiedDate" {
		return "data.attributes.lastModifiedDate is read-only"
	}
	if value == nil {
		return ""
	}
	field := "data.attributes." + name
	switch name {
	case "name", "description", "containerFilePath":
		if _, ok := value.(string); !ok {
			return field + " must be a string or null"
		}
	case "clean", "isEnabled", "isLockedForEditing":
		if _, ok := value.(bool); !ok {
			return field + " must be a boolean or null"
		}
	case "actions":
		actions, ok := value.([]any)
		if !ok {
			return field + " must be an array of objects or null"
		}
		for i, action := range actions {
			if _, ok := action.(map[string]any); !ok {
				return fmt.Sprintf("%s[%d] must be an object", field, i)
			}
		}
	case "branchStartCondition", "tagStartCondition", "pullRequestStartCondition", "scheduledStartCondition",
		"manualBranchStartCondition", "manualTagStartCondition", "manualPullRequestStartCondition":
		if _, ok := value.(map[string]any); !ok {
			return field + " must be an object or null"
		}
	}
	return ""
}

func workflowRelationshipProblem(rels map[string]any, name, resourceType string) string {
	value, present := rels[name]
	if !present {
		return ""
	}
	field := "data.relationships." + name
	relationship, ok := value.(map[string]any)
	if !ok {
		return field + " must be an object"
	}
	raw, present := relationship["data"]
	if !present {
		return ""
	}
	data, ok := raw.(map[string]any)
	if !ok {
		return field + ".data must be an object"
	}
	if data["type"] != resourceType {
		return field + ".data.type must be " + resourceType
	}
	if id, _ := data["id"].(string); strings.TrimSpace(id) == "" {
		return field + ".data.id must be a non-empty string"
	}
	return ""
}
