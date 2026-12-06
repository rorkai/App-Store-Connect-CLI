package builds

import (
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func resolveBuildBetaGroupsFromList(inputGroups []string, groups *asc.BetaGroupsResponse, skipInternal bool) ([]resolvedBuildBetaGroup, error) {
	return shared.ResolveBetaGroupsFromList(inputGroups, groups, shared.ResolveBetaGroupsOptions{
		SkipInternal:            skipInternal,
		IncludeSkipInternalHint: true,
	})
}

func resolveBuildBetaGroupIDsFromList(inputGroups []string, groups *asc.BetaGroupsResponse, skipInternal bool) ([]string, error) {
	resolvedGroups, err := resolveBuildBetaGroupsFromList(inputGroups, groups, skipInternal)
	if err != nil {
		return nil, err
	}
	resolvedIDs := make([]string, 0, len(resolvedGroups))
	for _, group := range resolvedGroups {
		resolvedIDs = append(resolvedIDs, group.ID)
	}
	return resolvedIDs, nil
}

func TestResolveBuildBetaGroupIDsFromList_ByIDAndName(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{
				ID: "group-1",
				Attributes: asc.BetaGroupAttributes{
					Name: "Internal",
				},
			},
			{
				ID: "group-2",
				Attributes: asc.BetaGroupAttributes{
					Name: "External Testers",
				},
			},
		},
	}

	resolved, err := resolveBuildBetaGroupIDsFromList([]string{"group-1", "External Testers"}, groups, false)
	if err != nil {
		t.Fatalf("resolveBuildBetaGroupIDsFromList() error: %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("expected 2 resolved groups, got %d", len(resolved))
	}
	if resolved[0] != "group-1" || resolved[1] != "group-2" {
		t.Fatalf("unexpected resolved order/content: %v", resolved)
	}
}

func TestResolveBuildBetaGroupIDsFromList_Deduplicates(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{ID: "group-1", Attributes: asc.BetaGroupAttributes{Name: "Internal"}},
		},
	}

	resolved, err := resolveBuildBetaGroupIDsFromList([]string{"group-1", "Internal", "group-1"}, groups, false)
	if err != nil {
		t.Fatalf("resolveBuildBetaGroupIDsFromList() error: %v", err)
	}
	if len(resolved) != 1 || resolved[0] != "group-1" {
		t.Fatalf("expected deduplicated [group-1], got %v", resolved)
	}
}

func TestResolveBuildBetaGroupIDsFromList_AmbiguousName(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{ID: "group-1", Attributes: asc.BetaGroupAttributes{Name: "Beta", IsInternalGroup: true}},
			{ID: "group-2", Attributes: asc.BetaGroupAttributes{Name: "Beta", IsInternalGroup: false}},
		},
	}

	_, err := resolveBuildBetaGroupIDsFromList([]string{"Beta"}, groups, false)
	if err == nil {
		t.Fatal("expected ambiguous name error")
	}
	errMsg := err.Error()
	if !strings.Contains(errMsg, `2 beta groups match "Beta"; pass --group with one of:`) {
		t.Fatalf("expected ambiguous header, got %v", err)
	}
	if !strings.Contains(errMsg, "group-1  Beta  internal") {
		t.Fatalf("expected internal label for group-1, got %v", err)
	}
	if !strings.Contains(errMsg, "group-2  Beta  external") {
		t.Fatalf("expected external label for group-2, got %v", err)
	}
	if !strings.Contains(errMsg, "--skip-internal") {
		t.Fatalf("expected --skip-internal hint, got %v", err)
	}
}

func TestResolveBuildBetaGroupIDsFromList_AmbiguousNameSkipInternalPrefersExternal(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{ID: "group-1", Attributes: asc.BetaGroupAttributes{Name: "Beta", IsInternalGroup: true}},
			{ID: "group-2", Attributes: asc.BetaGroupAttributes{Name: "Beta", IsInternalGroup: false}},
		},
	}

	resolved, err := resolveBuildBetaGroupIDsFromList([]string{"Beta"}, groups, true)
	if err != nil {
		t.Fatalf("resolveBuildBetaGroupIDsFromList() error: %v", err)
	}
	if len(resolved) != 1 || resolved[0] != "group-2" {
		t.Fatalf("expected external group [group-2], got %v", resolved)
	}
}

func TestResolveBuildBetaGroupIDsFromList_AmbiguousNameSkipInternalStillAmbiguous(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{ID: "group-1", Attributes: asc.BetaGroupAttributes{Name: "Beta", IsInternalGroup: true}},
			{ID: "group-2", Attributes: asc.BetaGroupAttributes{Name: "Beta", IsInternalGroup: false}},
			{ID: "group-3", Attributes: asc.BetaGroupAttributes{Name: "Beta", IsInternalGroup: false}},
		},
	}

	_, err := resolveBuildBetaGroupIDsFromList([]string{"Beta"}, groups, true)
	if err == nil {
		t.Fatal("expected ambiguous name error")
	}
	errMsg := err.Error()
	if !strings.Contains(errMsg, `3 beta groups match "Beta"; pass --group with one of:`) {
		t.Fatalf("expected ambiguous header, got %v", err)
	}
	if strings.Contains(errMsg, "--skip-internal") {
		t.Fatalf("did not expect --skip-internal hint once already applied, got %v", err)
	}
	if !strings.Contains(errMsg, "pass --group with one of:") {
		t.Fatalf("expected disambiguation hint, got %v", err)
	}
}

func TestResolveBuildBetaGroupIDsFromList_NotFound(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{ID: "group-1", Attributes: asc.BetaGroupAttributes{Name: "Internal"}},
		},
	}

	_, err := resolveBuildBetaGroupIDsFromList([]string{"Does Not Exist"}, groups, false)
	if err == nil {
		t.Fatal("expected not found error")
	}
	if !strings.Contains(err.Error(), `beta group "Does Not Exist" not found`) {
		t.Fatalf("expected not found error, got %v", err)
	}
}

func TestResolveBuildBetaGroupIDsFromList_MixedInputDeduplicates(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{ID: "group-1", Attributes: asc.BetaGroupAttributes{Name: "Internal"}},
			{ID: "group-2", Attributes: asc.BetaGroupAttributes{Name: "External"}},
		},
	}

	resolved, err := resolveBuildBetaGroupIDsFromList([]string{"group-1", "Internal", "group-2", "External", "group-1"}, groups, false)
	if err != nil {
		t.Fatalf("resolveBuildBetaGroupIDsFromList() error: %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("expected 2 deduplicated groups, got %d (%v)", len(resolved), resolved)
	}
	if resolved[0] != "group-1" || resolved[1] != "group-2" {
		t.Fatalf("unexpected resolved order/content: %v", resolved)
	}
}

func TestResolveBuildBetaGroupsFromListIncludesInternalMetadata(t *testing.T) {
	groups := &asc.BetaGroupsResponse{
		Data: []asc.Resource[asc.BetaGroupAttributes]{
			{
				ID: "group-internal",
				Attributes: asc.BetaGroupAttributes{
					Name:            "Internal Crew",
					IsInternalGroup: true,
				},
			},
			{
				ID: "group-external",
				Attributes: asc.BetaGroupAttributes{
					Name:            "External QA",
					IsInternalGroup: false,
				},
			},
		},
	}

	resolved, err := resolveBuildBetaGroupsFromList([]string{"group-internal", "External QA"}, groups, false)
	if err != nil {
		t.Fatalf("resolveBuildBetaGroupsFromList() error: %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("expected 2 resolved groups, got %d", len(resolved))
	}

	if resolved[0].ID != "group-internal" || !resolved[0].IsInternalGroup {
		t.Fatalf("expected internal group metadata for first entry, got %+v", resolved[0])
	}
	if resolved[1].ID != "group-external" || resolved[1].IsInternalGroup {
		t.Fatalf("expected external group metadata for second entry, got %+v", resolved[1])
	}
}
