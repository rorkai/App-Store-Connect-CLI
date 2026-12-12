package xcodecloud

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/schema"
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

	endpoint, found, err := schema.MatchOperation(http.MethodPatch, "/v1/ciWorkflows/{id}")
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("workflow update schema is unavailable")
	}
	unknown := func(group, name string) error {
		const hint = "Run asc schema ciWorkflows.update to see writable fields."
		err := d.InvalidInputErrorf("xcode-cloud workflows update: --file: %q is not in CiWorkflowUpdateRequest. %s", group+"."+name, hint)
		return shared.WithJSONRecoveryHint(err, "Check "+group+" in --file. "+hint)
	}
	attrs, ok := data["attributes"].(map[string]any)
	if _, present := data["attributes"]; present && !ok {
		return invalid("data.attributes must be an object")
	}
	for _, name := range slices.Sorted(maps.Keys(attrs)) {
		kind, known := endpoint.RequestAttributes[name]
		if !known {
			return unknown("data.attributes", name)
		}
		if problem := workflowAttributeProblem("data.attributes."+name, kind, attrs[name]); problem != "" {
			return invalid(problem)
		}
	}

	rels, ok := data["relationships"].(map[string]any)
	if _, present := data["relationships"]; present && !ok {
		return invalid("data.relationships must be an object")
	}
	for _, name := range slices.Sorted(maps.Keys(rels)) {
		rel, known := endpoint.RequestRelationships[name]
		if !known {
			return unknown("data.relationships", name)
		}
		if problem := workflowRelationshipProblem("data.relationships."+name, rel.ResourceType, rels[name]); problem != "" {
			return invalid(problem)
		}
	}
	return nil
}

func workflowAttributeProblem(field string, kind, value any) string {
	if value == nil {
		return ""
	}
	schemaType, _ := kind.(string)
	switch schemaType {
	case "string":
		if _, ok := value.(string); !ok {
			return field + " must be a string or null"
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return field + " must be a boolean or null"
		}
	case "array":
		actions, ok := value.([]any)
		if !ok {
			return field + " must be an array of objects or null"
		}
		for i, action := range actions {
			if _, ok := action.(map[string]any); !ok {
				return fmt.Sprintf("%s[%d] must be an object", field, i)
			}
		}
	default:
		if _, ok := value.(map[string]any); !ok && strings.HasSuffix(schemaType, "StartCondition") {
			return field + " must be an object or null"
		}
	}
	return ""
}

func workflowRelationshipProblem(field, resourceType string, value any) string {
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
