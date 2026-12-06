package publish

import (
	"context"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func resolvePublishBetaGroups(ctx context.Context, client *asc.Client, appID, groups string) ([]shared.ResolvedBetaGroup, error) {
	return shared.ResolveBetaGroups(ctx, client, appID, groups, shared.ResolveBetaGroupsOptions{})
}

func resolvedPublishBetaGroupIDs(groups []shared.ResolvedBetaGroup) []string {
	ids := make([]string, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	return ids
}
