package metadata

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// fetchMetadataLocalizations overlaps independent collection reads while keeping
// each collection's pagination serial. App-info errors retain precedence; when
// that read fails, cancel and join the version read before returning.
func fetchMetadataLocalizations(ctx context.Context, d *shared.Deps, client *asc.Client, appInfoID, versionID string, needAppInfo, needVersion bool) ([]asc.Resource[asc.AppInfoLocalizationAttributes], []asc.Resource[asc.AppStoreVersionLocalizationAttributes], error) {
	if !needAppInfo {
		if !needVersion {
			return nil, nil, nil
		}
		version, err := fetchVersionLocalizations(ctx, d, client, versionID)
		return nil, version, err
	}
	if !needVersion {
		appInfo, err := fetchAppInfoLocalizations(ctx, d, client, appInfoID)
		return appInfo, nil, err
	}

	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type versionResult struct {
		items []asc.Resource[asc.AppStoreVersionLocalizationAttributes]
		err   error
	}
	versionDone := make(chan versionResult, 1)
	go func() {
		items, err := fetchVersionLocalizations(readCtx, d, client, versionID)
		versionDone <- versionResult{items: items, err: err}
	}()
	appInfo, appInfoErr := fetchAppInfoLocalizations(readCtx, d, client, appInfoID)
	if appInfoErr != nil {
		cancel()
	}
	version := <-versionDone
	if appInfoErr != nil {
		return nil, nil, appInfoErr
	}
	if version.err != nil {
		return nil, nil, version.err
	}
	return appInfo, version.items, nil
}

// metadataListWarningMu keeps the overlapping collection reads from writing
// their warnings to stderr at the same time.
var metadataListWarningMu sync.Mutex

// completeMetadataLocalizations returns every localization of a collection
// whose list holds fewer items than App Store Connect counted. The collection's
// relationship, a separate read with its own count, decides: IDs the list left
// out are read one by one, and a relationship that names only the listed IDs
// means the list's count was wrong. Anything else stays an error, because a
// language missing from pulled files would be deleted by a later push
// --allow-deletes.
func completeMetadataLocalizations[T any](
	ctx context.Context,
	d *shared.Deps,
	scope string,
	items []asc.Resource[T],
	expectedTotal int,
	readLinks func(context.Context) (*asc.LinkagesResponse, error),
	readItem func(context.Context, string) (*asc.SingleResponse[T], error),
	localeOf func(T) string,
) ([]asc.Resource[T], error) {
	listed := make(map[string]struct{}, len(items))
	for _, item := range items {
		listed[item.ID] = struct{}{}
	}
	if len(listed) >= expectedTotal {
		return items, nil
	}
	incomplete := shared.WithDiagnostic(shared.WithRecoveryHints(
		fmt.Errorf("incomplete %s localizations: received %d of %d", scope, len(listed), expectedTotal),
		metadataIncompleteListHint, metadataIncompleteListHint,
	), shared.DiagnosticRequestFailed, "")
	refuse := func() ([]asc.Resource[T], error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, incomplete
	}

	links, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, readLinks)
	if err != nil || links == nil || strings.TrimSpace(links.Links.Next) != "" {
		return refuse()
	}
	linked := make(map[string]struct{}, len(links.Data))
	var missing []string
	for _, link := range links.Data {
		if _, seen := linked[link.ID]; seen {
			continue
		}
		linked[link.ID] = struct{}{}
		if _, ok := listed[link.ID]; !ok {
			missing = append(missing, link.ID)
		}
	}
	total, counted := asc.ParsePagingTotalOK(links.Meta)
	if len(linked) == 0 || !counted || total != len(linked) || len(linked) != len(listed)+len(missing) {
		return refuse()
	}

	for _, id := range missing {
		resp, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (*asc.SingleResponse[T], error) {
			return readItem(requestCtx, id)
		})
		if err != nil || resp == nil || resp.Data.ID != id || strings.TrimSpace(localeOf(resp.Data.Attributes)) == "" {
			return refuse()
		}
		items = append(items, resp.Data)
	}
	if len(linked) < expectedTotal {
		metadataListWarningMu.Lock()
		defer metadataListWarningMu.Unlock()
		fmt.Fprintf(d.IO.ErrOut, "Warning: App Store Connect counted %d %s localizations but holds %d; continuing with those. Check that no language is missing before a push with --allow-deletes.\n", expectedTotal, scope, len(linked))
	}
	return items, nil
}
