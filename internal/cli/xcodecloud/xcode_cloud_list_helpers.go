package xcodecloud

import (
	"context"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func runXcodeCloudPaginatedList(
	ctx context.Context,
	d *shared.Deps,
	limit int,
	next string,
	paginate bool,
	output string,
	pretty bool,
	errorPrefix string,
	fetchPage func(context.Context, *asc.Client, int, string) (asc.PaginatedResponse, error),
	fetchNextPage func(context.Context, *asc.Client, string) (asc.PaginatedResponse, error),
) error {
	nextURL := strings.TrimSpace(next)

	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("%s: %w", errorPrefix, err)
	}

	requestCtx, cancel := contextWithXcodeCloudTimeout(d, ctx, 0)
	defer cancel()

	if paginate {
		resp, err := d.PaginateWithSpinner(
			requestCtx,
			func(ctx context.Context) (asc.PaginatedResponse, error) {
				return fetchPage(ctx, client, 200, nextURL)
			},
			func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return fetchNextPage(ctx, client, nextURL)
			},
		)
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}
		return d.PrintOutput(resp, output, pretty)
	}

	resp, err := fetchPage(requestCtx, client, limit, nextURL)
	if err != nil {
		return fmt.Errorf("%s: %w", errorPrefix, err)
	}

	return d.PrintOutput(resp, output, pretty)
}
