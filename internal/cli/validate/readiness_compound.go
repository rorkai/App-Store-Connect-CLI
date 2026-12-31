package validate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

type verifiedVersionOwnershipContextKey struct{}

func withVerifiedVersionOwnership(ctx context.Context) context.Context {
	return context.WithValue(ctx, verifiedVersionOwnershipContextKey{}, true)
}

func hasVerifiedVersionOwnership(ctx context.Context) bool {
	verified, _ := ctx.Value(verifiedVersionOwnershipContextKey{}).(bool)
	return verified
}

type versionReadinessData struct {
	response      *asc.AppStoreVersionResponse
	reviewDetails *validation.ReviewDetails
	build         *validation.Build
}

type appInfoReadinessData struct {
	appInfoID            string
	app                  asc.Resource[asc.AppAttributes]
	localizations        []asc.Resource[asc.AppInfoLocalizationAttributes]
	primaryCategoryID    string
	ageRatingDeclaration *validation.AgeRatingDeclaration
	response             *asc.AppInfosResponse
	included             includedResourceIndex
}

func fetchVersionReadinessDataWithBinding(
	ctx context.Context,
	client *asc.Client,
	versionID string,
	suppliedBuild *validation.Build,
	appID string,
	platform string,
	verifyOwnership bool,
) (versionReadinessData, error) {
	include := []string{"build", "appStoreReviewDetail"}
	if verifyOwnership {
		include = []string{"app", "build", "appStoreReviewDetail"}
	}
	response, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.AppStoreVersionResponse, error) {
		if verifyOwnership {
			requestCtx = asc.WithNoRedirectReads(requestCtx)
		}
		return client.GetAppStoreVersion(
			requestCtx,
			versionID,
			asc.WithAppStoreVersionInclude(include),
		)
	})
	if err != nil {
		if verifyOwnership {
			return versionReadinessData{}, fmt.Errorf("failed to verify app store version %q: %w", strings.TrimSpace(versionID), err)
		}
		return versionReadinessData{}, fmt.Errorf("failed to fetch app store version: %w", err)
	}
	if verifyOwnership {
		if _, err := shared.VerifyOwnedAppStoreVersionResponse(response, appID, versionID, platform); err != nil {
			return versionReadinessData{}, fmt.Errorf("failed to verify app store version %q: %w", strings.TrimSpace(versionID), err)
		}
	}

	result := versionReadinessData{response: response, build: copyBuild(suppliedBuild)}
	included := newIncludedResourceIndex(response.Included)

	reviewResource, reviewState := resolveCompoundToOne[asc.AppStoreReviewDetailAttributes](
		response.Data.Relationships,
		included,
		"appStoreReviewDetail",
		asc.ResourceTypeAppStoreReviewDetails,
	)
	if reviewState == compoundLinkageResolved {
		result.reviewDetails = mapReviewDetails(reviewResource)
	}

	buildState := compoundLinkageResolved
	if suppliedBuild == nil {
		buildResource, state := resolveCompoundToOne[asc.BuildAttributes](
			response.Data.Relationships,
			included,
			"build",
			asc.ResourceTypeBuilds,
		)
		buildState = state
		if state == compoundLinkageResolved {
			result.build = mapBuild(buildResource)
		}
	}

	tasks := make([]readinessTask, 0, 2)
	if reviewState == compoundLinkageFallback {
		tasks = append(tasks, func(taskCtx context.Context) error {
			reviewResponse, err := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.AppStoreReviewDetailResponse, error) {
				return client.GetAppStoreReviewDetailForVersion(requestCtx, versionID)
			})
			if err != nil {
				if asc.IsNotFound(err) {
					return nil
				}
				return fmt.Errorf("failed to fetch review details: %w", err)
			}
			result.reviewDetails = mapReviewDetails(reviewResponse.Data)
			return nil
		})
	}
	if suppliedBuild == nil && buildState == compoundLinkageFallback {
		tasks = append(tasks, func(taskCtx context.Context) error {
			buildResponse, err := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.BuildResponse, error) {
				return client.GetAppStoreVersionBuild(requestCtx, versionID)
			})
			if err != nil {
				if asc.IsNotFound(err) {
					return nil
				}
				return fmt.Errorf("failed to fetch attached build: %w", err)
			}
			if strings.TrimSpace(buildResponse.Data.ID) != "" {
				result.build = mapBuild(buildResponse.Data)
			}
			return nil
		})
	}

	if err := runReadinessTasks(ctx, tasks...); err != nil {
		return versionReadinessData{}, err
	}
	return result, nil
}

func fetchVersionLocalizationsWithMedia(
	ctx context.Context,
	client *asc.Client,
	versionID string,
) ([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], map[string][]validation.MediaPlacement, error) {
	firstPage, err := readWithOptionalIncludes(ctx, client.GetAppStoreVersionLocalizations, versionID,
		asc.Limit[asc.AppStoreVersionLocalizationsOption](mediaCollectionPageLimit),
		asc.WithAppStoreVersionLocalizationsInclude([]string{"appScreenshotSets", "appPreviewSets", "placements"}),
		asc.WithAppStoreVersionLocalizationsScreenshotSetsLimit(compoundLocalizationLimit),
		asc.WithAppStoreVersionLocalizationsPreviewSetsLimit(compoundLocalizationLimit),
		asc.WithAppStoreVersionLocalizationsPlacementsLimit(compoundLocalizationLimit),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch version localizations: %w", err)
	}

	localizations := make([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], 0, len(firstPage.Data))
	placements := make(map[string][]validation.MediaPlacement, len(firstPage.Data))
	if err := asc.PaginateEach(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetAppStoreVersionLocalizations(requestCtx, versionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
		})
	}, func(page asc.PaginatedResponse) error {
		typed, ok := page.(*asc.AppStoreVersionLocalizationsResponse)
		if !ok {
			return fmt.Errorf("unexpected version localizations response type %T", page)
		}
		included := newIncludedResourceIndex(typed.Included)
	localizationsLoop:
		for _, loc := range typed.Data {
			localizations = append(localizations, loc)
			resolved, resolvedOK := resolveCompoundToMany[appAssetLibraryPlacementAttributes](
				loc.Relationships,
				included,
				"placements",
				asc.ResourceTypeAppAssetLibraryPlacements,
			)
			if !resolvedOK {
				continue
			}
			filtered := make([]validation.MediaPlacement, 0, len(resolved))
			for _, placement := range resolved {
				if strings.TrimSpace(placement.Attributes.PlacementType) == "" {
					continue localizationsLoop
				}
				if !isVersionMediaPlacementType(placement.Attributes.PlacementType) {
					continue
				}
				if strings.TrimSpace(placement.Attributes.State) == "" {
					continue localizationsLoop
				}
				filtered = append(filtered, validation.MediaPlacement{
					ID:             placement.ID,
					Locale:         loc.Attributes.Locale,
					PlacementType:  placement.Attributes.PlacementType,
					PlacementGroup: placement.Attributes.PlacementGroup,
					State:          placement.Attributes.State,
					StateDetails:   stateDetailTexts(placement.Attributes.StateDetails),
				})
			}
			placements[loc.ID] = filtered
		}
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("failed to fetch version localizations: %w", err)
	}
	return localizations, placements, nil
}

func fetchAppInfoReadinessData(ctx context.Context, client *asc.Client, appID string) (appInfoReadinessData, error) {
	return fetchAppInfoData(ctx, client, appID, false)
}

// fetchAppInfoData reads the app info records and the app. A single app info is
// resolved right away; with several, the caller picks the version's app info
// with resolveMultipleAppInfos. With ageRatingOnly it loads only what is needed
// to resolve the age rating declaration and skips the app, localization and
// primary category reads.
func fetchAppInfoData(ctx context.Context, client *asc.Client, appID string, ageRatingOnly bool) (appInfoReadinessData, error) {
	options := []asc.AppInfoOption{asc.WithAppInfoInclude([]string{"ageRatingDeclaration"})}
	if !ageRatingOnly {
		options = []asc.AppInfoOption{
			asc.WithAppInfoInclude([]string{"app", "ageRatingDeclaration", "appInfoLocalizations", "primaryCategory"}),
			asc.WithAppInfoLocalizationsIncludeLimit(compoundLocalizationLimit),
		}
	}
	response, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.AppInfosResponse, error) {
		return client.GetAppInfos(requestCtx, appID, options...)
	})
	if err != nil {
		return appInfoReadinessData{}, fmt.Errorf("failed to fetch app info: %w", err)
	}
	if response == nil {
		return appInfoReadinessData{}, fmt.Errorf("failed to fetch app info: empty response")
	}
	if strings.TrimSpace(response.Links.Next) != "" {
		return appInfoReadinessData{}, fmt.Errorf("failed to select app info: %w", shared.MarkAmbiguousSelectionSample(shared.AmbiguousAppInfoError(appID, "", asc.AppInfoCandidates(response.Data))))
	}

	if len(response.Data) == 0 || (len(response.Data) == 1 && strings.TrimSpace(response.Data[0].ID) == "") {
		return appInfoReadinessData{}, fmt.Errorf("failed to select app info for app")
	}

	result := appInfoReadinessData{
		response: response,
		included: newIncludedResourceIndex(response.Included),
	}
	appResolved := false
	for _, appInfo := range response.Data {
		appResource, state := resolveCompoundToOne[asc.AppAttributes](appInfo.Relationships, result.included, "app", asc.ResourceTypeApps)
		if state == compoundLinkageResolved && strings.TrimSpace(appResource.ID) == strings.TrimSpace(appID) {
			result.app, appResolved = appResource, true
			break
		}
	}

	tasks := make([]readinessTask, 0, 2)
	if !ageRatingOnly && !appResolved {
		tasks = append(tasks, func(taskCtx context.Context) error {
			appResponse, err := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.AppResponse, error) {
				return client.GetApp(requestCtx, appID)
			})
			if err != nil {
				return fmt.Errorf("failed to fetch app: %w", err)
			}
			result.app = appResponse.Data
			return nil
		})
	}
	if len(response.Data) == 1 {
		tasks = append(tasks, func(taskCtx context.Context) error {
			return resolveAppInfoDetails(taskCtx, client, &result, response.Data[0].ID, ageRatingOnly)
		})
	}
	if err := runReadinessTasks(ctx, tasks...); err != nil {
		return appInfoReadinessData{}, err
	}
	return result, nil
}

// resolveAppInfoDetails fills result with the age rating declaration and,
// unless ageRatingOnly, the localizations and primary category of one app info.
func resolveAppInfoDetails(ctx context.Context, client *asc.Client, result *appInfoReadinessData, appInfoID string, ageRatingOnly bool) error {
	result.appInfoID = appInfoID
	ageRatingState := compoundLinkageFallback
	localizationsResolved := false
	primaryCategoryState := compoundLinkageFallback
	if selected, ok := selectAppInfoResource(result.response.Data, appInfoID); ok {
		ageRatingResource, state := resolveCompoundToOne[asc.AgeRatingDeclarationAttributes](
			selected.Relationships,
			result.included,
			"ageRatingDeclaration",
			asc.ResourceTypeAgeRatingDeclarations,
		)
		ageRatingState = state
		if state == compoundLinkageResolved {
			result.ageRatingDeclaration = mapAgeRatingDeclaration(appInfoID, ageRatingResource.Attributes)
		}

		result.localizations, localizationsResolved = resolveCompoundToMany[asc.AppInfoLocalizationAttributes](
			selected.Relationships,
			result.included,
			"appInfoLocalizations",
			asc.ResourceTypeAppInfoLocalizations,
		)

		categoryResource, state := resolveCompoundToOne[asc.AppCategoryAttributes](
			selected.Relationships,
			result.included,
			"primaryCategory",
			asc.ResourceTypeAppCategories,
		)
		primaryCategoryState = state
		if state == compoundLinkageResolved {
			result.primaryCategoryID = strings.TrimSpace(categoryResource.ID)
		}
	}

	tasks := make([]readinessTask, 0, 3)
	if !ageRatingOnly && !localizationsResolved {
		tasks = append(tasks, func(taskCtx context.Context) error {
			localizationsResponse, err := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.AppInfoLocalizationsResponse, error) {
				return client.GetAppInfoLocalizations(requestCtx, appInfoID, asc.Limit[asc.AppInfoLocalizationsOption](200))
			})
			if err != nil {
				return fmt.Errorf("failed to fetch app info localizations: %w", err)
			}
			if err := asc.PaginateEach(taskCtx, localizationsResponse, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
				scopedURL, err := asc.ScopedContinuationURL(nextURL, fmt.Sprintf("/v1/appInfos/%s/appInfoLocalizations", appInfoID))
				if err != nil {
					return nil, err
				}
				return doReadinessRequest(taskCtx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
					return client.GetAppInfoLocalizations(requestCtx, appInfoID, asc.NextURL[asc.AppInfoLocalizationsOption](scopedURL))
				})
			}, func(page asc.PaginatedResponse) error {
				typed, ok := page.(*asc.AppInfoLocalizationsResponse)
				if !ok {
					return fmt.Errorf("unexpected app info localizations response type %T", page)
				}
				result.localizations = append(result.localizations, typed.Data...)
				return nil
			}); err != nil {
				return fmt.Errorf("failed to fetch app info localizations: %w", err)
			}
			return nil
		})
	}
	if !ageRatingOnly && primaryCategoryState == compoundLinkageFallback {
		tasks = append(tasks, func(taskCtx context.Context) error {
			categoryResponse, err := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.AppInfoPrimaryCategoryLinkageResponse, error) {
				return client.GetAppInfoPrimaryCategoryRelationship(requestCtx, appInfoID)
			})
			if err != nil {
				if asc.IsNotFound(err) {
					return nil
				}
				return fmt.Errorf("failed to fetch app primary category: %w", err)
			}
			result.primaryCategoryID = strings.TrimSpace(categoryResponse.Data.ID)
			return nil
		})
	}
	if ageRatingState == compoundLinkageFallback {
		tasks = append(tasks, func(taskCtx context.Context) error {
			ageRatingResponse, err := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.AgeRatingDeclarationResponse, error) {
				return client.GetAgeRatingDeclarationForAppInfo(requestCtx, appInfoID)
			})
			if err != nil {
				if asc.IsNotFound(err) {
					return nil
				}
				return fmt.Errorf("failed to fetch age rating declaration: %w", err)
			}
			result.ageRatingDeclaration = mapAgeRatingDeclaration(appInfoID, ageRatingResponse.Data.Attributes)
			return nil
		})
	}

	return runReadinessTasks(ctx, tasks...)
}

// FetchAgeRatingDeclaration reads the app's age rating declaration the way
// `asc validate` does, choosing the app info that matches the version when the
// app has more than one. It returns nil when no declaration exists. A positive
// requestTimeout gives each request that budget instead of the default timeout.
func FetchAgeRatingDeclaration(ctx context.Context, client *asc.Client, appID, versionID string, requestTimeout time.Duration) (*validation.AgeRatingDeclaration, error) {
	if requestTimeout > 0 {
		ctx = withReadinessRequestTimeout(ctx, func(ctx context.Context) (context.Context, context.CancelFunc) {
			return shared.ContextWithTimeoutDuration(shared.ContextWithoutTimeout(ctx), requestTimeout)
		})
	}
	data, err := fetchAppInfoData(ctx, client, appID, true)
	if err != nil {
		return nil, err
	}
	if len(data.response.Data) > 1 {
		version, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.AppStoreVersionResponse, error) {
			return client.GetAppStoreVersion(requestCtx, versionID)
		})
		if err != nil {
			return nil, fmt.Errorf("failed to fetch app store version: %w", err)
		}
		if err := resolveMultipleAppInfos(ctx, client, &data, appID, shared.ResolveAppStoreVersionState(version.Data.Attributes), true); err != nil {
			return nil, err
		}
	}
	return data.ageRatingDeclaration, nil
}

// resolveMultipleAppInfos resolves the details of the app info that belongs to
// a version in versionState when the app has more than one app info.
func resolveMultipleAppInfos(ctx context.Context, client *asc.Client, result *appInfoReadinessData, appID, versionState string, ageRatingOnly bool) error {
	if result == nil || result.response == nil || len(result.response.Data) <= 1 {
		return nil
	}

	candidates := asc.AppInfoCandidates(result.response.Data)
	appInfoID, _, ok := asc.AutoResolveAppInfoIDByVersionState(candidates, versionState)
	if !ok {
		return fmt.Errorf("failed to fetch age rating declaration: %w", &shared.AmbiguousSelectionError{
			Kind:        "app info",
			Description: fmt.Sprintf("app %q", strings.TrimSpace(appID)),
			Candidates:  shared.AppInfoAmbiguousCandidates(candidates),
			Hint:        fmt.Sprintf("Inspect them with `asc apps info list --app %q`, then read the declaration with `asc age-rating view --app-info-id <ID>`.", strings.TrimSpace(appID)),
		})
	}

	return resolveAppInfoDetails(ctx, client, result, appInfoID, ageRatingOnly)
}

func selectAppInfoResource(resources []asc.Resource[asc.AppInfoAttributes], appInfoID string) (asc.Resource[asc.AppInfoAttributes], bool) {
	var selected asc.Resource[asc.AppInfoAttributes]
	matches := 0
	for _, resource := range resources {
		if strings.TrimSpace(resource.ID) != strings.TrimSpace(appInfoID) {
			continue
		}
		selected = resource
		matches++
	}
	return selected, matches == 1
}
