package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	customProductPageVersionReplaced = "REPLACED_WITH_NEW_VERSION"
	// includedSearchKeywordsLimit is the API maximum for limit[searchKeywords].
	includedSearchKeywordsLimit = 50
)

// fetchCustomProductPageKeywords lists the search keywords of every
// localization on the app's current custom product page versions.
func fetchCustomProductPageKeywords(ctx context.Context, client *asc.Client, appID string) ([]validation.CustomProductPageLocalization, error) {
	appID = strings.TrimSpace(appID)
	firstPage, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.AppCustomProductPagesResponse, error) {
		return client.GetAppCustomProductPages(
			requestCtx,
			appID,
			asc.Limit[asc.AppCustomProductPagesOption](200),
			asc.WithAppCustomProductPagesInclude([]string{"appCustomProductPageVersions"}),
			asc.WithAppCustomProductPagesVersionsLimit(compoundLocalizationLimit),
		)
	})
	if err != nil {
		return nil, err
	}

	type cppEntry struct {
		page     asc.Resource[asc.AppCustomProductPageAttributes]
		versions []asc.Resource[asc.AppCustomProductPageVersionAttributes]
		resolved bool
	}
	entries := make([]cppEntry, 0, len(firstPage.Data))
	if err := asc.PaginateEach(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetAppCustomProductPages(requestCtx, appID, asc.NextURL[asc.AppCustomProductPagesOption](nextURL))
		})
	}, func(page asc.PaginatedResponse) error {
		typed, ok := page.(*asc.AppCustomProductPagesResponse)
		if !ok {
			return fmt.Errorf("unexpected custom product pages response type: %T", page)
		}
		included := newIncludedResourceIndex(typed.Included)
		for _, item := range typed.Data {
			versions, resolved := resolveCompoundToMany[asc.AppCustomProductPageVersionAttributes](
				item.Relationships,
				included,
				"appCustomProductPageVersions",
				asc.ResourceTypeAppCustomProductPageVersions,
			)
			entries = append(entries, cppEntry{
				page:     item,
				versions: versions,
				resolved: resolved,
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}

	versionTasks := make([]readinessTask, 0)
	for index := range entries {
		if entries[index].resolved {
			continue
		}
		index := index
		pageID := entries[index].page.ID
		versionTasks = append(versionTasks, func(taskCtx context.Context) error {
			versions, fetchErr := fetchAllReadinessPages(taskCtx, func(requestCtx context.Context, nextURL string) (*asc.AppCustomProductPageVersionsResponse, error) {
				return client.GetAppCustomProductPageVersions(requestCtx, pageID, asc.Limit[asc.AppCustomProductPageVersionsOption](200), asc.NextURL[asc.AppCustomProductPageVersionsOption](nextURL))
			})
			if fetchErr != nil {
				return fetchErr
			}
			entries[index].versions = versions
			return nil
		})
	}
	if len(versionTasks) > 0 {
		if err := runReadinessTasks(ctx, versionTasks...); err != nil {
			return nil, err
		}
	}

	type versionTarget struct {
		pageName  string
		versionID string
	}
	var targets []versionTarget
	for _, entry := range entries {
		for _, version := range entry.versions {
			if strings.EqualFold(strings.TrimSpace(version.Attributes.State), customProductPageVersionReplaced) {
				continue
			}
			targets = append(targets, versionTarget{
				pageName:  entry.page.Attributes.Name,
				versionID: version.ID,
			})
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}

	var mu sync.Mutex
	var localizations []validation.CustomProductPageLocalization
	locTasks := make([]readinessTask, 0, len(targets))
	for _, target := range targets {
		target := target
		locTasks = append(locTasks, func(taskCtx context.Context) error {
			locs, fetchErr := fetchAllReadinessPages(taskCtx, func(requestCtx context.Context, nextURL string) (*asc.AppCustomProductPageLocalizationsResponse, error) {
				return client.GetAppCustomProductPageLocalizations(
					requestCtx,
					target.versionID,
					asc.Limit[asc.AppCustomProductPageLocalizationsOption](200),
					asc.WithAppCustomProductPageLocalizationsSearchKeywords(includedSearchKeywordsLimit),
					asc.NextURL[asc.AppCustomProductPageLocalizationsOption](nextURL),
				)
			})
			if fetchErr != nil {
				return fetchErr
			}
			for _, loc := range locs {
				keywords, kwErr := includedSearchKeywords(loc.Relationships)
				if kwErr != nil {
					return fmt.Errorf("custom product page localization %q: %w", loc.ID, kwErr)
				}
				entry := validation.CustomProductPageLocalization{
					PageName:       target.pageName,
					LocalizationID: loc.ID,
					Locale:         loc.Attributes.Locale,
					SearchKeywords: keywords,
				}
				mu.Lock()
				localizations = append(localizations, entry)
				mu.Unlock()
			}
			return nil
		})
	}
	if err := runReadinessTasks(ctx, locTasks...); err != nil {
		return nil, err
	}

	sort.Slice(localizations, func(i, j int) bool {
		if localizations[i].PageName != localizations[j].PageName {
			return localizations[i].PageName < localizations[j].PageName
		}
		if localizations[i].Locale != localizations[j].Locale {
			return localizations[i].Locale < localizations[j].Locale
		}
		return localizations[i].LocalizationID < localizations[j].LocalizationID
	})
	return localizations, nil
}

// includedSearchKeywords reads the keywords included in a localization's
// searchKeywords relationship. Apple caps each locale's keywords at 100 bytes
// of comma-separated terms longer than two characters, so a page cannot hold
// more keywords than limit[searchKeywords] returns; an incomplete list is
// reported as an error instead of fetched again.
func includedSearchKeywords(relationships json.RawMessage) ([]string, error) {
	var parsed struct {
		SearchKeywords *struct {
			Data []asc.RelationshipData `json:"data"`
			Meta struct {
				Paging struct {
					Total *int `json:"total"`
				} `json:"paging"`
			} `json:"meta"`
		} `json:"searchKeywords"`
	}
	if len(relationships) == 0 || json.Unmarshal(relationships, &parsed) != nil || parsed.SearchKeywords == nil {
		return nil, fmt.Errorf("search keywords were not included in the response")
	}
	related := parsed.SearchKeywords
	if total := related.Meta.Paging.Total; total != nil && *total > len(related.Data) {
		return nil, fmt.Errorf("the response reports %d search keywords but includes %d", *total, len(related.Data))
	}
	keywords := make([]string, 0, len(related.Data))
	for _, keyword := range related.Data {
		keywords = append(keywords, keyword.ID)
	}
	return keywords, nil
}

// fetchAllReadinessPages fetches every page of a list endpoint through the
// readiness request gate. fetch receives an empty nextURL for the first page.
func fetchAllReadinessPages[T any](ctx context.Context, fetch func(context.Context, string) (*asc.Response[T], error)) ([]asc.Resource[T], error) {
	firstPage, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.Response[T], error) {
		return fetch(requestCtx, "")
	})
	if err != nil {
		return nil, err
	}
	paginated, err := asc.PaginateAll(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return fetch(requestCtx, nextURL)
		})
	})
	if err != nil {
		return nil, err
	}
	resp, ok := paginated.(*asc.Response[T])
	if !ok {
		return nil, fmt.Errorf("unexpected pagination response type: %T", paginated)
	}
	return resp.Data, nil
}
