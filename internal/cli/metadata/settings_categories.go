package metadata

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type categoryRelationshipReader func(ctx context.Context, client *asc.Client, appInfoID string) (string, error)

var categoryRelationshipReaders = map[string]categoryRelationshipReader{
	"primaryCategory": func(ctx context.Context, client *asc.Client, appInfoID string) (string, error) {
		resp, err := client.GetAppInfoPrimaryCategoryRelationship(ctx, appInfoID)
		if err != nil {
			return "", err
		}
		return resp.Data.ID, nil
	},
	"primarySubcategoryOne": func(ctx context.Context, client *asc.Client, appInfoID string) (string, error) {
		resp, err := client.GetAppInfoPrimarySubcategoryOneRelationship(ctx, appInfoID)
		if err != nil {
			return "", err
		}
		return resp.Data.ID, nil
	},
	"primarySubcategoryTwo": func(ctx context.Context, client *asc.Client, appInfoID string) (string, error) {
		resp, err := client.GetAppInfoPrimarySubcategoryTwoRelationship(ctx, appInfoID)
		if err != nil {
			return "", err
		}
		return resp.Data.ID, nil
	},
	"secondaryCategory": func(ctx context.Context, client *asc.Client, appInfoID string) (string, error) {
		resp, err := client.GetAppInfoSecondaryCategoryRelationship(ctx, appInfoID)
		if err != nil {
			return "", err
		}
		return resp.Data.ID, nil
	},
	"secondarySubcategoryOne": func(ctx context.Context, client *asc.Client, appInfoID string) (string, error) {
		resp, err := client.GetAppInfoSecondarySubcategoryOneRelationship(ctx, appInfoID)
		if err != nil {
			return "", err
		}
		return resp.Data.ID, nil
	},
	"secondarySubcategoryTwo": func(ctx context.Context, client *asc.Client, appInfoID string) (string, error) {
		resp, err := client.GetAppInfoSecondarySubcategoryTwoRelationship(ctx, appInfoID)
		if err != nil {
			return "", err
		}
		return resp.Data.ID, nil
	},
}

var categoryFields = []metadataSettingField{
	{name: "primaryCategory"},
	{name: "primarySubcategoryOne"},
	{name: "primarySubcategoryTwo"},
	{name: "secondaryCategory"},
	{name: "secondarySubcategoryOne"},
	{name: "secondarySubcategoryTwo"},
}

var categoriesSettingScope = metadataSettingScope{
	name:         "categories",
	fileName:     "categories.json",
	fields:       categoryFields,
	needsAppInfo: true,
	fetch:        fetchAppInfoCategories,
	update:       updateAppInfoCategories,
}

func fetchAppInfoCategories(ctx context.Context, d *shared.Deps, client *asc.Client, target metadataSettingTarget) (map[string]string, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	values := map[string]string{}
	needsParentCheck := false
	for _, field := range categoryFields {
		read := categoryRelationshipReaders[field.name]
		id, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (string, error) {
			id, err := read(requestCtx, client, target.appInfoID)
			if asc.IsNotFound(err) {
				needsParentCheck = true
				return "", nil
			}
			return id, err
		})
		if err != nil {
			return nil, err
		}
		if id = strings.TrimSpace(id); id != "" {
			values[field.name] = id
		}
	}
	if needsParentCheck {
		_, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (*asc.AppInfoResponse, error) {
			return client.GetAppInfo(requestCtx, target.appInfoID)
		})
		if err != nil {
			return nil, err
		}
	}
	return values, nil
}

func updateAppInfoCategories(ctx context.Context, _ *shared.Deps, client *asc.Client, target metadataSettingTarget, changed map[string]string) (string, error) {
	_, err := client.UpdateAppInfoCategories(
		ctx,
		target.appInfoID,
		changed["primaryCategory"],
		changed["secondaryCategory"],
		changed["primarySubcategoryOne"],
		changed["primarySubcategoryTwo"],
		changed["secondarySubcategoryOne"],
		changed["secondarySubcategoryTwo"],
	)
	if err != nil && isCategoryRelationshipRejection(err) {
		primary, changedPrimary := changed["primaryCategory"]
		if !changedPrimary {
			primary, _ = categoryRelationshipReaders["primaryCategory"](asc.WithNoRedirectReads(ctx), client, target.appInfoID)
		}
		hinted := shared.WithSubcategoryParentHint(ctx, client, err,
			shared.CategorySlot{Value: strings.TrimSpace(primary), Input: "primaryCategory", SubcategoryInput: "primarySubcategoryOne"},
			shared.CategorySlot{Value: changed["secondaryCategory"], Input: "secondaryCategory", SubcategoryInput: "secondarySubcategoryOne"},
		)
		if _, ok := errors.AsType[*shared.HintedError](hinted); !ok {
			hinted = shared.WithRecoveryHints(err, string(categoryRejectedHint), categoryRejectedHint)
		}
		err = hinted
	}
	return "update", err
}

const categoryRejectedHint shared.JSONHint = "App Store Connect rejected a category ID in categories.json. Use an ID from asc categories list for primaryCategory and secondaryCategory, and an ID from asc categories subcategories --category-id CATEGORY_ID for that category's subcategory fields."

func isCategoryRelationshipRejection(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	return ok && apiErr.HTTPStatusCode() == http.StatusConflict && slices.Contains(apiErr.AllCodes, "ENTITY_ERROR.RELATIONSHIP.INVALID")
}
