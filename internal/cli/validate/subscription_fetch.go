package validate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

type subscriptionImageStatus struct {
	HasImage   bool
	Verified   bool
	SkipReason string
	// Checksums holds each image's sourceFileChecksum, when Apple returns one.
	Checksums []string
}

type metadataCheckStatus struct {
	Verified   bool
	SkipReason string
}

var fetchSubscriptionsFn = fetchSubscriptions

type unreadableSubscriptionGroupsContextKey struct{}

// withUnreadableSubscriptionGroups makes fetchSubscriptions skip a group whose
// subscriptions return 404 and record it in groups instead of failing.
func withUnreadableSubscriptionGroups(ctx context.Context, groups *[]validation.SubscriptionGroupRef) context.Context {
	return context.WithValue(ctx, unreadableSubscriptionGroupsContextKey{}, groups)
}

func fetchSubscriptions(ctx context.Context, client *asc.Client, appID string) ([]validation.Subscription, error) {
	ctx = withReadinessRequestGate(ctx)
	unreadableGroups, _ := ctx.Value(unreadableSubscriptionGroupsContextKey{}).(*[]validation.SubscriptionGroupRef)
	groupsResp, err := readWithOptionalIncludes(ctx, client.GetSubscriptionGroups, appID,
		asc.Limit[asc.SubscriptionGroupsOption](200),
		asc.WithSubscriptionGroupsInclude([]string{"subscriptionGroupLocalizations"}),
		asc.WithSubscriptionGroupsLocalizationsLimit(compoundLocalizationLimit),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch subscription groups: %w", err)
	}

	type groupSubscriptions struct {
		id            string
		name          string
		localizations []validation.SubscriptionGroupLocalizationInfo
		locsResolved  bool
		subscriptions []resolvedSubscriptionResource
		unreadable    bool
	}
	groupResults := make([]groupSubscriptions, 0, len(groupsResp.Data))
	if err := asc.PaginateEach(ctx, groupsResp, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionGroups(requestCtx, appID, asc.NextURL[asc.SubscriptionGroupsOption](nextURL))
		})
	}, func(page asc.PaginatedResponse) error {
		typed, ok := page.(*asc.SubscriptionGroupsResponse)
		if !ok {
			return fmt.Errorf("unexpected subscription groups response type %T", page)
		}
		included := newIncludedResourceIndex(typed.Included)
		for _, group := range typed.Data {
			entry := groupSubscriptions{
				id:   strings.TrimSpace(group.ID),
				name: strings.TrimSpace(group.Attributes.ReferenceName),
			}
			if locs, resolved := resolveCompoundToMany[asc.SubscriptionGroupLocalizationAttributes](
				group.Relationships,
				included,
				"subscriptionGroupLocalizations",
				asc.ResourceTypeSubscriptionGroupLocalizations,
			); resolved && !slices.ContainsFunc(locs, func(loc asc.Resource[asc.SubscriptionGroupLocalizationAttributes]) bool {
				return strings.TrimSpace(loc.Attributes.Locale) == ""
			}) {
				entry.localizations = mapAndSortGroupLocalizations(locs)
				entry.locsResolved = true
			}
			groupResults = append(groupResults, entry)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("paginate subscription groups: %w", err)
	}

	groupTasks := make([]readinessTask, 0, len(groupResults))
	for index := range groupResults {
		groupID := groupResults[index].id
		if groupID == "" {
			continue
		}
		index := index
		groupTasks = append(groupTasks, func(taskCtx context.Context) error {
			subscriptions, fetchErr := fetchSubscriptionsForGroupWithCompound(taskCtx, client, groupID)
			if fetchErr != nil {
				if unreadableGroups != nil && asc.IsNotFound(fetchErr) {
					groupResults[index].unreadable = true
					return nil
				}
				return fetchErr
			}
			groupResults[index].subscriptions = subscriptions
			return nil
		})
	}
	if err := runReadinessTasks(ctx, groupTasks...); err != nil {
		return nil, err
	}
	for _, group := range groupResults {
		if group.unreadable {
			*unreadableGroups = append(*unreadableGroups, validation.SubscriptionGroupRef{ID: group.id, ReferenceName: group.name})
		}
	}

	type subscriptionRef struct {
		groupIndex int
		groupID    string
		groupName  string
		resource   resolvedSubscriptionResource
	}
	refs := make([]subscriptionRef, 0)
	for groupIndex, group := range groupResults {
		for _, subscription := range group.subscriptions {
			refs = append(refs, subscriptionRef{
				groupIndex: groupIndex,
				groupID:    group.id,
				groupName:  group.name,
				resource:   subscription,
			})
		}
	}

	enrichments := make([]subscriptionEnrichment, len(refs))
	groupMetadata := make([]subscriptionGroupMetadata, len(groupResults))
	groupMetadataScheduled := make([]bool, len(groupResults))
	metadataTasks := make([]readinessTask, 0, len(refs)*3)
	for index := range refs {
		index := index
		ref := refs[index]
		sub := ref.resource.resource
		pre := ref.resource.compound
		subscriptionID := strings.TrimSpace(sub.ID)
		if pre.imageResolved && pre.imageChecksumsComplete {
			enrichments[index].image = pre.image
		} else {
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				status, fetchErr := subscriptionHasImage(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription images for %s: %w", subscriptionID, fetchErr)
				}
				if pre.imageResolved && !status.HasImage {
					status = pre.image
				}
				enrichments[index].image = status
				return nil
			})
		}

		state := strings.ToUpper(strings.TrimSpace(sub.Attributes.State))
		if state == "REMOVED_FROM_SALE" || state == "DEVELOPER_REMOVED_FROM_SALE" {
			continue
		}
		if pre.pricesResolved {
			enrichments[index].priceStatus = pre.priceStatus
		} else {
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				territories, status, fetchErr := fetchSubscriptionPriceTerritories(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription prices for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].priceTerritories = territories
				enrichments[index].priceStatus = status
				return nil
			})
		}

		if state != "MISSING_METADATA" {
			continue
		}
		if !groupMetadataScheduled[ref.groupIndex] {
			groupMetadataScheduled[ref.groupIndex] = true
			groupIndex := ref.groupIndex
			if groupResults[groupIndex].locsResolved {
				groupMetadata[groupIndex] = subscriptionGroupMetadata{
					localizations: groupResults[groupIndex].localizations,
					status:        metadataCheckStatus{Verified: true},
				}
			} else {
				groupID := ref.groupID
				metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
					localizations, status, fetchErr := fetchGroupLocalizations(taskCtx, client, groupID)
					if fetchErr != nil {
						return fmt.Errorf("fetch subscription group localizations for group %s: %w", groupID, fetchErr)
					}
					groupMetadata[groupIndex] = subscriptionGroupMetadata{localizations: localizations, status: status}
					return nil
				})
			}
		}

		if pre.locsResolved {
			enrichments[index].localizations = pre.localizations
			enrichments[index].localizationStatus = pre.localizationStatus
		} else {
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				localizations, status, fetchErr := fetchSubscriptionLocalizations(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription localizations for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].localizations = localizations
				enrichments[index].localizationStatus = status
				return nil
			})
		}

		if pre.shotResolved {
			enrichments[index].reviewScreenshotID = pre.reviewScreenshotID
			enrichments[index].reviewScreenshotAssetDeliveryState = pre.reviewScreenshotAssetDeliveryState
			enrichments[index].reviewScreenshotAssetDeliveryErrors = pre.reviewScreenshotAssetDeliveryErrors
			enrichments[index].reviewScreenshotStatus = pre.reviewScreenshotStatus
		} else {
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				id, assetDeliveryState, assetDeliveryErrors, status, fetchErr := fetchSubscriptionReviewScreenshot(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription review screenshot for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].reviewScreenshotID = id
				enrichments[index].reviewScreenshotAssetDeliveryState = assetDeliveryState
				enrichments[index].reviewScreenshotAssetDeliveryErrors = assetDeliveryErrors
				enrichments[index].reviewScreenshotStatus = status
				return nil
			})
		}

		switch {
		case pre.availResolved:
			enrichments[index].availabilityStatus = pre.availabilityStatus
		case pre.availHeaderResolved:
			availID := pre.availabilityID
			availInNew := pre.availabilityInNewTerritories
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				territories, status, fetchErr := fetchSubscriptionAvailabilityTerritoriesByID(taskCtx, client, availID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription availability for %s: %w", subscriptionID, fetchErr)
				}
				if status.Verified {
					enrichments[index].availabilityID = availID
					enrichments[index].availabilityTerritories = territories
					enrichments[index].availabilityInNewTerritories = availInNew
				}
				enrichments[index].availabilityStatus = status
				return nil
			})
		default:
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				id, territories, availableInNew, status, fetchErr := fetchSubscriptionAvailabilityTerritories(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription availability for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].availabilityID = id
				enrichments[index].availabilityTerritories = territories
				enrichments[index].availabilityInNewTerritories = availableInNew
				enrichments[index].availabilityStatus = status
				return nil
			})
		}

		switch {
		case pre.plansResolved:
			enrichments[index].planAvailabilityStatus = pre.planAvailabilityStatus
		case pre.planHeadersResolved:
			planResources := pre.planResources
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				plans, status, fetchErr := fetchSubscriptionPlanAvailabilityTerritories(taskCtx, client, planResources)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription plan availabilities for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].planAvailabilities = plans
				enrichments[index].planAvailabilityStatus = status
				return nil
			})
		default:
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				plans, status, fetchErr := fetchSubscriptionPlanAvailabilities(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription plan availabilities for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].planAvailabilities = plans
				enrichments[index].planAvailabilityStatus = status
				return nil
			})
		}

		if pre.introResolved {
			enrichments[index].introductoryOfferCount = pre.introductoryOfferCount
			enrichments[index].introductoryOfferStatus = pre.introductoryOfferStatus
		} else {
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				count, status, fetchErr := fetchSubscriptionIntroductoryOfferCount(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription introductory offers for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].introductoryOfferCount = count
				enrichments[index].introductoryOfferStatus = status
				return nil
			})
		}

		if pre.promoResolved {
			enrichments[index].promotionalOfferCount = pre.promotionalOfferCount
			enrichments[index].promotionalOfferStatus = pre.promotionalOfferStatus
		} else {
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				count, status, fetchErr := fetchSubscriptionPromotionalOfferCount(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription promotional offers for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].promotionalOfferCount = count
				enrichments[index].promotionalOfferStatus = status
				return nil
			})
		}

		if pre.winBackResolved {
			enrichments[index].winBackOfferCount = pre.winBackOfferCount
			enrichments[index].winBackOfferStatus = pre.winBackOfferStatus
		} else {
			metadataTasks = append(metadataTasks, func(taskCtx context.Context) error {
				count, status, fetchErr := fetchSubscriptionWinBackOfferCount(taskCtx, client, subscriptionID)
				if fetchErr != nil {
					return fmt.Errorf("fetch subscription win-back offers for %s: %w", subscriptionID, fetchErr)
				}
				enrichments[index].winBackOfferCount = count
				enrichments[index].winBackOfferStatus = status
				return nil
			})
		}
	}
	if len(metadataTasks) > 0 {
		if err := runReadinessTasks(ctx, metadataTasks...); err != nil {
			return nil, err
		}
	}

	subscriptions := make([]validation.Subscription, 0, len(refs))
	for index, ref := range refs {
		attrs := ref.resource.resource.Attributes
		enrichment := enrichments[index]
		valSub := validation.Subscription{
			ID:                   ref.resource.resource.ID,
			Name:                 attrs.Name,
			ProductID:            attrs.ProductID,
			State:                attrs.State,
			GroupID:              ref.groupID,
			GroupName:            ref.groupName,
			HasImage:             enrichment.image.HasImage,
			ImageCheckSkipped:    !enrichment.image.Verified,
			ImageCheckSkipReason: enrichment.image.SkipReason,
			ImageChecksums:       enrichment.image.Checksums,
			SubscriptionPeriod:   attrs.SubscriptionPeriod,
		}

		state := strings.ToUpper(strings.TrimSpace(attrs.State))
		if state != "REMOVED_FROM_SALE" && state != "DEVELOPER_REMOVED_FROM_SALE" {
			valSub.PriceTerritories = enrichment.priceTerritories
			valSub.PriceCount = len(enrichment.priceTerritories)
			valSub.PriceCheckSkipped = !enrichment.priceStatus.Verified
			valSub.PriceCheckSkipReason = enrichment.priceStatus.SkipReason

			if state == "MISSING_METADATA" {
				group := groupMetadata[ref.groupIndex]
				valSub.GroupLocalizations = group.localizations
				valSub.GroupLocalizationCheckSkipped = !group.status.Verified
				valSub.GroupLocalizationCheckReason = group.status.SkipReason
				valSub.Localizations = enrichment.localizations
				valSub.LocalizationCheckSkipped = !enrichment.localizationStatus.Verified
				valSub.LocalizationCheckSkipReason = enrichment.localizationStatus.SkipReason
				valSub.ReviewScreenshotID = enrichment.reviewScreenshotID
				valSub.ReviewScreenshotAssetDeliveryState = enrichment.reviewScreenshotAssetDeliveryState
				valSub.ReviewScreenshotAssetDeliveryErrors = enrichment.reviewScreenshotAssetDeliveryErrors
				valSub.ReviewScreenshotCheckSkipped = !enrichment.reviewScreenshotStatus.Verified
				valSub.ReviewScreenshotCheckReason = enrichment.reviewScreenshotStatus.SkipReason
				valSub.AvailabilityID = enrichment.availabilityID
				valSub.AvailabilityTerritories = enrichment.availabilityTerritories
				valSub.AvailabilityInNewTerritories = enrichment.availabilityInNewTerritories
				valSub.AvailabilityCheckSkipped = !enrichment.availabilityStatus.Verified
				valSub.AvailabilityCheckSkipReason = enrichment.availabilityStatus.SkipReason
				valSub.PlanAvailabilities = enrichment.planAvailabilities
				valSub.PlanAvailabilityCheckSkipped = !enrichment.planAvailabilityStatus.Verified
				valSub.PlanAvailabilityCheckReason = enrichment.planAvailabilityStatus.SkipReason
				valSub.IntroductoryOfferCount = enrichment.introductoryOfferCount
				valSub.IntroductoryOfferCheckSkipped = !enrichment.introductoryOfferStatus.Verified
				valSub.IntroductoryOfferCheckReason = enrichment.introductoryOfferStatus.SkipReason
				valSub.PromotionalOfferCount = enrichment.promotionalOfferCount
				valSub.PromotionalOfferCheckSkipped = !enrichment.promotionalOfferStatus.Verified
				valSub.PromotionalOfferCheckReason = enrichment.promotionalOfferStatus.SkipReason
				valSub.WinBackOfferCount = enrichment.winBackOfferCount
				valSub.WinBackOfferCheckSkipped = !enrichment.winBackOfferStatus.Verified
				valSub.WinBackOfferCheckReason = enrichment.winBackOfferStatus.SkipReason
			}
		}
		subscriptions = append(subscriptions, valSub)
	}
	sort.SliceStable(subscriptions, func(i, j int) bool {
		if subscriptions[i].GroupID != subscriptions[j].GroupID {
			return subscriptions[i].GroupID < subscriptions[j].GroupID
		}
		if subscriptions[i].ProductID != subscriptions[j].ProductID {
			return subscriptions[i].ProductID < subscriptions[j].ProductID
		}
		return subscriptions[i].ID < subscriptions[j].ID
	})

	return subscriptions, nil
}

type subscriptionGroupMetadata struct {
	localizations []validation.SubscriptionGroupLocalizationInfo
	status        metadataCheckStatus
}

type subscriptionEnrichment struct {
	image                               subscriptionImageStatus
	priceTerritories                    []string
	priceStatus                         metadataCheckStatus
	localizations                       []validation.SubscriptionLocalizationInfo
	localizationStatus                  metadataCheckStatus
	reviewScreenshotID                  string
	reviewScreenshotAssetDeliveryState  string
	reviewScreenshotAssetDeliveryErrors []string
	reviewScreenshotStatus              metadataCheckStatus
	availabilityID                      string
	availabilityTerritories             []string
	availabilityInNewTerritories        *bool
	availabilityStatus                  metadataCheckStatus
	planAvailabilities                  []validation.SubscriptionPlanAvailabilityInfo
	planAvailabilityStatus              metadataCheckStatus
	introductoryOfferCount              int
	introductoryOfferStatus             metadataCheckStatus
	promotionalOfferCount               int
	promotionalOfferStatus              metadataCheckStatus
	winBackOfferCount                   int
	winBackOfferStatus                  metadataCheckStatus
}

type subscriptionCompoundData struct {
	imageResolved                       bool
	imageChecksumsComplete              bool
	image                               subscriptionImageStatus
	pricesResolved                      bool
	priceStatus                         metadataCheckStatus
	locsResolved                        bool
	localizations                       []validation.SubscriptionLocalizationInfo
	localizationStatus                  metadataCheckStatus
	shotResolved                        bool
	reviewScreenshotID                  string
	reviewScreenshotAssetDeliveryState  string
	reviewScreenshotAssetDeliveryErrors []string
	reviewScreenshotStatus              metadataCheckStatus
	availResolved                       bool
	availHeaderResolved                 bool
	availabilityID                      string
	availabilityInNewTerritories        *bool
	availabilityStatus                  metadataCheckStatus
	plansResolved                       bool
	planHeadersResolved                 bool
	planResources                       []asc.Resource[asc.SubscriptionPlanAvailabilityAttributes]
	planAvailabilityStatus              metadataCheckStatus
	introResolved                       bool
	introductoryOfferCount              int
	introductoryOfferStatus             metadataCheckStatus
	promoResolved                       bool
	promotionalOfferCount               int
	promotionalOfferStatus              metadataCheckStatus
	winBackResolved                     bool
	winBackOfferCount                   int
	winBackOfferStatus                  metadataCheckStatus
}

type resolvedSubscriptionResource struct {
	resource asc.Resource[asc.SubscriptionAttributes]
	compound subscriptionCompoundData
}

func fetchSubscriptionsForGroupWithCompound(ctx context.Context, client *asc.Client, groupID string) ([]resolvedSubscriptionResource, error) {
	response, err := readWithOptionalIncludes(ctx, client.GetSubscriptions, groupID,
		asc.Limit[asc.SubscriptionsOption](200),
		asc.WithSubscriptionsInclude([]string{
			"images",
			"prices",
			"subscriptionLocalizations",
			"appStoreReviewScreenshot",
			"subscriptionAvailability",
			"planAvailabilities",
			"introductoryOffers",
			"promotionalOffers",
			"winBackOffers",
		}),
		asc.WithSubscriptionsIncludedLimits(asc.SubscriptionIncludedLimits{
			Images:             compoundLocalizationLimit,
			Prices:             compoundLocalizationLimit,
			Localizations:      compoundLocalizationLimit,
			PlanAvailabilities: compoundLocalizationLimit,
			IntroductoryOffers: 1,
			PromotionalOffers:  1,
			WinBackOffers:      1,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch subscriptions for group %s: %w", groupID, err)
	}

	resolved := make([]resolvedSubscriptionResource, 0, len(response.Data))
	if err := asc.PaginateEach(ctx, response, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetSubscriptions(requestCtx, groupID, asc.NextURL[asc.SubscriptionsOption](nextURL))
		})
	}, func(page asc.PaginatedResponse) error {
		typed, ok := page.(*asc.SubscriptionsResponse)
		if !ok {
			return fmt.Errorf("unexpected subscriptions response type %T", page)
		}
		included := newIncludedResourceIndex(typed.Included)
		for _, sub := range typed.Data {
			resolved = append(resolved, resolvedSubscriptionResource{
				resource: sub,
				compound: extractSubscriptionCompoundData(sub, included),
			})
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("paginate subscriptions: %w", err)
	}
	return resolved, nil
}

func extractSubscriptionCompoundData(sub asc.Resource[asc.SubscriptionAttributes], included includedResourceIndex) subscriptionCompoundData {
	var data subscriptionCompoundData
	if count, ok := resolveCompoundToManyPresence(sub.Relationships, "images", asc.ResourceTypeSubscriptionImages); ok {
		data.imageResolved = true
		data.image = subscriptionImageStatus{HasImage: count > 0, Verified: true}
		if images, ok := resolveCompoundToMany[asc.SubscriptionImageAttributes](sub.Relationships, included, "images", asc.ResourceTypeSubscriptionImages); ok {
			data.imageChecksumsComplete = true
			data.image.Checksums = subscriptionImageChecksums(images)
		}
	}

	state := strings.ToUpper(strings.TrimSpace(sub.Attributes.State))
	if state == "REMOVED_FROM_SALE" || state == "DEVELOPER_REMOVED_FROM_SALE" {
		return data
	}

	if ids, ok := compoundToManyIDs(sub.Relationships, "prices", asc.ResourceTypeSubscriptionPrices); ok && len(ids) == 0 {
		data.pricesResolved = true
		data.priceStatus = metadataCheckStatus{Verified: true}
	}

	if state != "MISSING_METADATA" {
		return data
	}

	if locs, ok := resolveCompoundToMany[asc.SubscriptionLocalizationAttributes](
		sub.Relationships,
		included,
		"subscriptionLocalizations",
		asc.ResourceTypeSubscriptionLocalizations,
	); ok && !slices.ContainsFunc(locs, func(loc asc.Resource[asc.SubscriptionLocalizationAttributes]) bool {
		return strings.TrimSpace(loc.Attributes.Locale) == ""
	}) {
		data.locsResolved = true
		data.localizations = mapAndSortSubscriptionLocalizations(locs)
		data.localizationStatus = metadataCheckStatus{Verified: true}
	}

	shot, shotState := resolveCompoundToOne[asc.SubscriptionAppStoreReviewScreenshotAttributes](
		sub.Relationships,
		included,
		"appStoreReviewScreenshot",
		asc.ResourceTypeSubscriptionAppStoreReviewScreenshots,
	)
	switch shotState {
	case compoundLinkageEmpty:
		data.shotResolved = true
		data.reviewScreenshotStatus = metadataCheckStatus{Verified: true}
	case compoundLinkageResolved:
		data.reviewScreenshotID, data.reviewScreenshotAssetDeliveryState, data.reviewScreenshotAssetDeliveryErrors, data.reviewScreenshotStatus = evaluateSubscriptionReviewScreenshot(shot.ID, shot.Attributes)
		data.shotResolved = data.reviewScreenshotAssetDeliveryState != ""
	}

	avail, availState := resolveCompoundToOne[asc.SubscriptionAvailabilityAttributes](
		sub.Relationships,
		included,
		"subscriptionAvailability",
		asc.ResourceTypeSubscriptionAvailabilities,
	)
	switch availState {
	case compoundLinkageEmpty:
		data.availResolved = true
		data.availabilityStatus = metadataCheckStatus{Verified: true}
	case compoundLinkageResolved:
		if strings.TrimSpace(avail.ID) == "" {
			data.availResolved = true
			data.availabilityStatus = metadataCheckStatus{Verified: true}
		} else {
			data.availHeaderResolved = true
			data.availabilityID = strings.TrimSpace(avail.ID)
			availInNew := avail.Attributes.AvailableInNewTerritories
			data.availabilityInNewTerritories = &availInNew
		}
	}

	if plans, ok := resolveCompoundToMany[asc.SubscriptionPlanAvailabilityAttributes](
		sub.Relationships,
		included,
		"planAvailabilities",
		asc.ResourceTypeSubscriptionPlanAvailabilities,
	); ok && !slices.ContainsFunc(plans, func(plan asc.Resource[asc.SubscriptionPlanAvailabilityAttributes]) bool {
		return strings.TrimSpace(string(plan.Attributes.PlanType)) == ""
	}) {
		if len(plans) == 0 {
			data.plansResolved = true
			data.planAvailabilityStatus = metadataCheckStatus{Verified: true}
		} else {
			data.planHeadersResolved = true
			data.planResources = plans
		}
	}

	if count, ok := resolveCompoundToManyPresence(sub.Relationships, "introductoryOffers", asc.ResourceTypeSubscriptionIntroductoryOffers); ok {
		data.introResolved = true
		data.introductoryOfferCount = count
		data.introductoryOfferStatus = metadataCheckStatus{Verified: true}
	}
	if count, ok := resolveCompoundToManyPresence(sub.Relationships, "promotionalOffers", asc.ResourceTypeSubscriptionPromotionalOffers); ok {
		data.promoResolved = true
		data.promotionalOfferCount = count
		data.promotionalOfferStatus = metadataCheckStatus{Verified: true}
	}
	if count, ok := resolveCompoundToManyPresence(sub.Relationships, "winBackOffers", asc.ResourceTypeWinBackOffers); ok {
		data.winBackResolved = true
		data.winBackOfferCount = count
		data.winBackOfferStatus = metadataCheckStatus{Verified: true}
	}

	return data
}

func fetchGroupLocalizations(ctx context.Context, client *asc.Client, groupID string) ([]validation.SubscriptionGroupLocalizationInfo, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionGroupLocalizationsResponse, error) {
		return client.GetSubscriptionGroupLocalizations(requestCtx, strings.TrimSpace(groupID), asc.Limit[asc.SubscriptionGroupLocalizationsOption](200)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription group localizations"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{}, err
	}

	paginated, err := asc.PaginateAll(ctx, resp, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionGroupLocalizations(requestCtx, strings.TrimSpace(groupID), asc.NextURL[asc.SubscriptionGroupLocalizationsOption](nextURL)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
		})
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription group localizations"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{}, err
	}

	typed, ok := paginated.(*asc.SubscriptionGroupLocalizationsResponse)
	if !ok {
		return nil, metadataCheckStatus{}, fmt.Errorf("unexpected subscription group localizations response type %T", paginated)
	}

	return mapAndSortGroupLocalizations(typed.Data), metadataCheckStatus{Verified: true}, nil
}

func mapAndSortGroupLocalizations(resources []asc.Resource[asc.SubscriptionGroupLocalizationAttributes]) []validation.SubscriptionGroupLocalizationInfo {
	locs := make([]validation.SubscriptionGroupLocalizationInfo, 0, len(resources))
	for _, loc := range resources {
		locs = append(locs, validation.SubscriptionGroupLocalizationInfo{
			Locale: strings.TrimSpace(loc.Attributes.Locale),
			Name:   strings.TrimSpace(loc.Attributes.Name),
		})
	}
	sort.SliceStable(locs, func(i, j int) bool {
		if locs[i].Locale != locs[j].Locale {
			return locs[i].Locale < locs[j].Locale
		}
		return locs[i].Name < locs[j].Name
	})
	return locs
}

// fetchSubscriptionLocalizations fetches localization info for a subscription.
func fetchSubscriptionLocalizations(ctx context.Context, client *asc.Client, subscriptionID string) ([]validation.SubscriptionLocalizationInfo, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionLocalizationsResponse, error) {
		return client.GetSubscriptionLocalizations(requestCtx, strings.TrimSpace(subscriptionID), asc.Limit[asc.SubscriptionLocalizationsOption](200)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription localizations"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{}, err
	}

	paginated, err := asc.PaginateAll(ctx, resp, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionLocalizations(requestCtx, strings.TrimSpace(subscriptionID), asc.NextURL[asc.SubscriptionLocalizationsOption](nextURL)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
		})
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription localizations"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{}, err
	}

	typed, ok := paginated.(*asc.SubscriptionLocalizationsResponse)
	if !ok {
		return nil, metadataCheckStatus{}, fmt.Errorf("unexpected subscription localizations response type %T", paginated)
	}

	return mapAndSortSubscriptionLocalizations(typed.Data), metadataCheckStatus{Verified: true}, nil
}

func mapAndSortSubscriptionLocalizations(resources []asc.Resource[asc.SubscriptionLocalizationAttributes]) []validation.SubscriptionLocalizationInfo {
	locs := make([]validation.SubscriptionLocalizationInfo, 0, len(resources))
	for _, loc := range resources {
		locs = append(locs, validation.SubscriptionLocalizationInfo{
			Locale:      strings.TrimSpace(loc.Attributes.Locale),
			Name:        strings.TrimSpace(loc.Attributes.Name),
			Description: strings.TrimSpace(loc.Attributes.Description),
		})
	}
	sort.SliceStable(locs, func(i, j int) bool {
		if locs[i].Locale != locs[j].Locale {
			return locs[i].Locale < locs[j].Locale
		}
		if locs[i].Name != locs[j].Name {
			return locs[i].Name < locs[j].Name
		}
		return locs[i].Description < locs[j].Description
	})
	return locs
}

// fetchSubscriptionPriceTerritories returns the unique territories with prices
// configured for a subscription. It paginates all price resources so scheduled
// price changes for the same territory don't inflate coverage.
func fetchSubscriptionPriceTerritories(ctx context.Context, client *asc.Client, subscriptionID string) ([]string, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionPricesResponse, error) {
		return client.GetSubscriptionPrices(
			requestCtx,
			strings.TrimSpace(subscriptionID),
			asc.WithSubscriptionPricesInclude([]string{"territory"}),
			asc.WithSubscriptionPricesPlanType(asc.SubscriptionPlanTypeUpfront),
			asc.Limit[asc.SubscriptionPricesOption](200),
		)
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription prices"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{SkipReason: "Validation skipped subscription prices because the App Store Connect endpoint returned an unexpected error"}, nil
	}

	paginated, err := asc.PaginateAll(ctx, resp, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionPrices(requestCtx, strings.TrimSpace(subscriptionID), asc.NextURL[asc.SubscriptionPricesOption](nextURL))
		})
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription prices"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{SkipReason: "Validation skipped subscription prices because the App Store Connect endpoint returned an unexpected error"}, nil
	}

	typed, ok := paginated.(*asc.SubscriptionPricesResponse)
	if !ok {
		return nil, metadataCheckStatus{}, fmt.Errorf("unexpected subscription prices response type %T", paginated)
	}

	territories := make(map[string]struct{}, len(typed.Data))
	for _, price := range typed.Data {
		territoryID, err := subscriptionPriceTerritoryID(price.Relationships)
		if err != nil {
			return nil, metadataCheckStatus{SkipReason: "Validation could not determine unique subscription pricing territories because the API response relationships could not be decoded"}, nil
		}
		territoryID = strings.TrimSpace(territoryID)
		if territoryID == "" {
			return nil, metadataCheckStatus{SkipReason: "Validation could not determine unique subscription pricing territories because the API response omitted territory relationships"}, nil
		}
		territories[territoryID] = struct{}{}
	}

	territoryIDs := make([]string, 0, len(territories))
	for territoryID := range territories {
		territoryIDs = append(territoryIDs, territoryID)
	}
	slices.Sort(territoryIDs)

	return territoryIDs, metadataCheckStatus{Verified: true}, nil
}

func subscriptionPriceTerritoryID(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}

	var relationships asc.SubscriptionPriceRelationships
	if err := json.Unmarshal(raw, &relationships); err != nil {
		return "", fmt.Errorf("decode subscription price relationships: %w", err)
	}
	if relationships.Territory == nil {
		return "", nil
	}
	return strings.TrimSpace(relationships.Territory.Data.ID), nil
}

func fetchSubscriptionReviewScreenshot(ctx context.Context, client *asc.Client, subscriptionID string) (string, string, []string, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionAppStoreReviewScreenshotResponse, error) {
		return client.GetSubscriptionAppStoreReviewScreenshotForSubscription(
			requestCtx,
			strings.TrimSpace(subscriptionID),
			asc.WithSubscriptionAppStoreReviewScreenshotFields([]string{"assetDeliveryState"}),
		)
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return "", "", nil, metadataCheckStatus{}, err
		}
		if asc.IsNotFound(err) {
			return "", "", nil, metadataCheckStatus{Verified: true}, nil
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription App Review screenshot"); ok {
			return "", "", nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return "", "", nil, metadataCheckStatus{}, err
	}
	if resp == nil || strings.TrimSpace(resp.Data.ID) == "" {
		return "", "", nil, metadataCheckStatus{Verified: true}, nil
	}

	id, state, details, status := evaluateSubscriptionReviewScreenshot(resp.Data.ID, resp.Data.Attributes)
	return id, state, details, status, nil
}

func evaluateSubscriptionReviewScreenshot(rawID string, attrs asc.SubscriptionAppStoreReviewScreenshotAttributes) (string, string, []string, metadataCheckStatus) {
	id := strings.TrimSpace(rawID)
	if id == "" {
		return "", "", nil, metadataCheckStatus{Verified: true}
	}
	state := ""
	details := make([]string, 0)
	if attrs.AssetDeliveryState != nil && attrs.AssetDeliveryState.State != nil {
		state = strings.ToUpper(strings.TrimSpace(*attrs.AssetDeliveryState.State))
		for _, detail := range attrs.AssetDeliveryState.Errors {
			code := strings.TrimSpace(detail.Code)
			message := strings.TrimSpace(detail.Message)
			switch {
			case code != "" && message != "":
				details = append(details, code+": "+message)
			case code != "":
				details = append(details, code)
			case message != "":
				details = append(details, message)
			}
		}
	}
	switch state {
	case "COMPLETE", "FAILED":
		return id, state, details, metadataCheckStatus{Verified: true}
	case "":
		return id, state, details, metadataCheckStatus{SkipReason: "Validation could not verify the subscription App Review screenshot because Apple did not return its asset delivery state"}
	default:
		return id, state, details, metadataCheckStatus{SkipReason: fmt.Sprintf("Validation could not verify the subscription App Review screenshot because its asset delivery state is %s, not COMPLETE", state)}
	}
}

func fetchSubscriptionAvailabilityTerritories(ctx context.Context, client *asc.Client, subscriptionID string) (string, []string, *bool, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionAvailabilityResponse, error) {
		return client.GetSubscriptionAvailabilityForSubscription(requestCtx, strings.TrimSpace(subscriptionID))
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return "", nil, nil, metadataCheckStatus{}, err
		}
		if asc.IsNotFound(err) {
			return "", nil, nil, metadataCheckStatus{Verified: true}, nil
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription availability"); ok {
			return "", nil, nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return "", nil, nil, metadataCheckStatus{}, err
	}

	availabilityID := strings.TrimSpace(resp.Data.ID)
	if availabilityID == "" {
		return "", nil, nil, metadataCheckStatus{Verified: true}, nil
	}
	availableInNew := resp.Data.Attributes.AvailableInNewTerritories
	territories, status, err := fetchSubscriptionAvailabilityTerritoriesByID(ctx, client, availabilityID)
	if err != nil || !status.Verified {
		return "", nil, nil, status, err
	}
	return availabilityID, territories, &availableInNew, status, nil
}

func fetchSubscriptionAvailabilityTerritoriesByID(ctx context.Context, client *asc.Client, availabilityID string) ([]string, metadataCheckStatus, error) {
	allTerritories := make([]string, 0)
	nextURL := ""
	var guard asc.NextPageGuard
	for page := 1; ; page++ {
		territoryResp, requestErr := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.TerritoriesResponse, error) {
			if strings.TrimSpace(nextURL) != "" {
				return client.GetSubscriptionAvailabilityAvailableTerritories(requestCtx, availabilityID, asc.NextURL[asc.SubscriptionAvailabilityTerritoriesOption](nextURL))
			}
			return client.GetSubscriptionAvailabilityAvailableTerritories(requestCtx, availabilityID, asc.Limit[asc.SubscriptionAvailabilityTerritoriesOption](200))
		})
		if requestErr != nil {
			if errors.Is(requestErr, context.Canceled) {
				return nil, metadataCheckStatus{}, requestErr
			}
			if reason, ok := metadataCheckSkipReason(requestErr, "subscription availability territories"); ok {
				return nil, metadataCheckStatus{SkipReason: reason}, nil
			}
			return nil, metadataCheckStatus{}, requestErr
		}

		for _, territory := range territoryResp.Data {
			allTerritories = append(allTerritories, strings.ToUpper(strings.TrimSpace(territory.ID)))
		}

		nextURL = strings.TrimSpace(territoryResp.Links.Next)
		if nextURL == "" {
			break
		}
		if err := guard.Check(page+1, nextURL); err != nil {
			return nil, metadataCheckStatus{}, err
		}
	}

	return validation.SortedUniqueNonEmptyStrings(allTerritories), metadataCheckStatus{Verified: true}, nil
}

func fetchSubscriptionPlanAvailabilities(ctx context.Context, client *asc.Client, subscriptionID string) ([]validation.SubscriptionPlanAvailabilityInfo, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionPlanAvailabilitiesResponse, error) {
		return client.GetSubscriptionPlanAvailabilitiesForSubscription(requestCtx, strings.TrimSpace(subscriptionID), asc.Limit[asc.SubscriptionPlanAvailabilitiesOption](200))
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription plan availabilities"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{}, err
	}
	paginated, err := asc.PaginateAll(ctx, resp, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionPlanAvailabilitiesForSubscription(requestCtx, strings.TrimSpace(subscriptionID), asc.NextURL[asc.SubscriptionPlanAvailabilitiesOption](nextURL))
		})
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription plan availabilities"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{}, err
	}
	typed, ok := paginated.(*asc.SubscriptionPlanAvailabilitiesResponse)
	if !ok {
		return nil, metadataCheckStatus{}, fmt.Errorf("unexpected subscription plan availabilities response type %T", paginated)
	}
	return fetchSubscriptionPlanAvailabilityTerritories(ctx, client, typed.Data)
}

func fetchSubscriptionPlanAvailabilityTerritories(ctx context.Context, client *asc.Client, planResources []asc.Resource[asc.SubscriptionPlanAvailabilityAttributes]) ([]validation.SubscriptionPlanAvailabilityInfo, metadataCheckStatus, error) {
	plans := make([]validation.SubscriptionPlanAvailabilityInfo, len(planResources))
	planErrs := make([]error, len(planResources))
	tasks := make([]readinessTask, 0, len(planResources))
	for index, plan := range planResources {
		index := index
		plan := plan
		planID := strings.TrimSpace(plan.ID)
		tasks = append(tasks, func(taskCtx context.Context) error {
			territoryResp, fetchErr := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.LinkagesResponse, error) {
				return client.GetSubscriptionPlanAvailabilityAvailableTerritoriesRelationships(requestCtx, planID, asc.Limit[asc.LinkagesOption](200))
			})
			if fetchErr != nil {
				if errors.Is(fetchErr, context.Canceled) {
					return fetchErr
				}
				planErrs[index] = fetchErr
				return nil
			}
			all, fetchErr := asc.PaginateAll(taskCtx, territoryResp, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return doReadinessRequest(taskCtx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
					return client.GetSubscriptionPlanAvailabilityAvailableTerritoriesRelationships(requestCtx, planID, asc.NextURL[asc.LinkagesOption](nextURL))
				})
			})
			if fetchErr != nil {
				if errors.Is(fetchErr, context.Canceled) {
					return fetchErr
				}
				planErrs[index] = fetchErr
				return nil
			}
			links, ok := all.(*asc.LinkagesResponse)
			if !ok {
				planErrs[index] = fmt.Errorf("unexpected subscription plan territory response type %T", all)
				return nil
			}
			territories := make([]string, 0, len(links.Data))
			for _, territory := range links.Data {
				territories = append(territories, strings.ToUpper(strings.TrimSpace(territory.ID)))
			}
			plans[index] = validation.SubscriptionPlanAvailabilityInfo{
				ID:                        planID,
				PlanType:                  string(plan.Attributes.PlanType),
				AvailableInNewTerritories: plan.Attributes.AvailableInNewTerritories,
				Territories:               validation.SortedUniqueNonEmptyStrings(territories),
			}
			return nil
		})
	}
	if len(tasks) > 0 {
		if err := runReadinessTasks(ctx, tasks...); err != nil {
			return nil, metadataCheckStatus{}, err
		}
	}
	for _, planErr := range planErrs {
		if planErr == nil {
			continue
		}
		if reason, ok := metadataCheckSkipReason(planErr, "subscription plan availability territories"); ok {
			return nil, metadataCheckStatus{SkipReason: reason}, nil
		}
		return nil, metadataCheckStatus{}, planErr
	}
	sort.SliceStable(plans, func(i, j int) bool {
		if plans[i].PlanType != plans[j].PlanType {
			return plans[i].PlanType < plans[j].PlanType
		}
		return plans[i].ID < plans[j].ID
	})
	return plans, metadataCheckStatus{Verified: true}, nil
}

func fetchSubscriptionIntroductoryOfferCount(ctx context.Context, client *asc.Client, subscriptionID string) (int, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionIntroductoryOffersResponse, error) {
		return client.GetSubscriptionIntroductoryOffers(requestCtx, strings.TrimSpace(subscriptionID), asc.Limit[asc.SubscriptionIntroductoryOffersOption](1))
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return 0, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription introductory offers"); ok {
			return 0, metadataCheckStatus{SkipReason: reason}, nil
		}
		return 0, metadataCheckStatus{}, err
	}
	return len(resp.Data), metadataCheckStatus{Verified: true}, nil
}

func fetchSubscriptionPromotionalOfferCount(ctx context.Context, client *asc.Client, subscriptionID string) (int, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionPromotionalOffersResponse, error) {
		return client.GetSubscriptionPromotionalOffers(requestCtx, strings.TrimSpace(subscriptionID), asc.Limit[asc.SubscriptionPromotionalOffersOption](1))
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return 0, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription promotional offers"); ok {
			return 0, metadataCheckStatus{SkipReason: reason}, nil
		}
		return 0, metadataCheckStatus{}, err
	}
	return len(resp.Data), metadataCheckStatus{Verified: true}, nil
}

func fetchSubscriptionWinBackOfferCount(ctx context.Context, client *asc.Client, subscriptionID string) (int, metadataCheckStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.WinBackOffersResponse, error) {
		return client.GetSubscriptionWinBackOffers(requestCtx, strings.TrimSpace(subscriptionID), asc.Limit[asc.WinBackOffersOption](1))
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return 0, metadataCheckStatus{}, err
		}
		if reason, ok := metadataCheckSkipReason(err, "subscription win-back offers"); ok {
			return 0, metadataCheckStatus{SkipReason: reason}, nil
		}
		return 0, metadataCheckStatus{}, err
	}
	return len(resp.Data), metadataCheckStatus{Verified: true}, nil
}

func subscriptionHasImage(ctx context.Context, client *asc.Client, subscriptionID string) (subscriptionImageStatus, error) {
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.SubscriptionImagesResponse, error) {
		return client.GetSubscriptionImages(requestCtx, strings.TrimSpace(subscriptionID), asc.Limit[asc.SubscriptionImagesOption](200)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
	})
	if err != nil {
		if asc.IsNotFound(err) {
			return subscriptionImageStatus{Verified: true}, nil
		}
		return subscriptionImageSkipStatus(err)
	}
	images, err := asc.PaginateAll(ctx, resp, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionImages(requestCtx, strings.TrimSpace(subscriptionID), asc.NextURL[asc.SubscriptionImagesOption](nextURL)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
		})
	})
	typed, _ := images.(*asc.SubscriptionImagesResponse)
	if err != nil {
		status, skipErr := subscriptionImageSkipStatus(err)
		if skipErr != nil {
			return status, skipErr
		}
		if typed != nil && len(typed.Data) > 0 {
			return subscriptionImageStatus{HasImage: true, Verified: true}, nil
		}
		return status, nil
	}

	status := subscriptionImageStatus{Verified: true}
	if typed != nil {
		status.HasImage = len(typed.Data) > 0
		status.Checksums = subscriptionImageChecksums(typed.Data)
	}
	return status, nil
}

func subscriptionImageSkipStatus(err error) (subscriptionImageStatus, error) {
	if errors.Is(err, context.Canceled) {
		return subscriptionImageStatus{}, err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return subscriptionImageStatus{
			Verified:   false,
			SkipReason: "Image verification was skipped because the App Store Connect image endpoint timed out",
		}, nil
	}
	if errors.Is(err, asc.ErrForbidden) || asc.IsUnauthorized(err) {
		return subscriptionImageStatus{
			Verified:   false,
			SkipReason: "Image verification was skipped because this App Store Connect account cannot read subscription image assets",
		}, nil
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return subscriptionImageStatus{
			Verified:   false,
			SkipReason: "Image verification was skipped because the App Store Connect image endpoint could not be reached",
		}, nil
	}
	if asc.IsRetryable(err) {
		return subscriptionImageStatus{
			Verified:   false,
			SkipReason: "Image verification was skipped because the App Store Connect image endpoint was temporarily unavailable or rate limited",
		}, nil
	}
	if asc.IsNotFound(err) {
		return subscriptionImageStatus{
			Verified:   false,
			SkipReason: "Image verification was skipped because App Store Connect could not return the complete image list",
		}, nil
	}
	return subscriptionImageStatus{}, err
}

func subscriptionImageChecksums(images []asc.Resource[asc.SubscriptionImageAttributes]) []string {
	var checksums []string
	for _, image := range images {
		if checksum := strings.TrimSpace(image.Attributes.SourceFileChecksum); checksum != "" {
			checksums = append(checksums, checksum)
		}
	}
	return checksums
}

func metadataCheckSkipReason(err error, resourceLabel string) (string, bool) {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("Validation skipped %s because the App Store Connect endpoint timed out", resourceLabel), true
	}
	if errors.Is(err, asc.ErrForbidden) || asc.IsUnauthorized(err) {
		return fmt.Sprintf("Validation skipped %s because this App Store Connect account cannot read them", resourceLabel), true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return fmt.Sprintf("Validation skipped %s because the App Store Connect endpoint could not be reached", resourceLabel), true
	}
	if asc.IsRetryable(err) {
		return fmt.Sprintf("Validation skipped %s because the App Store Connect endpoint was temporarily unavailable or rate limited", resourceLabel), true
	}
	if asc.IsNotFound(err) {
		return fmt.Sprintf("Validation skipped %s because the App Store Connect endpoint returned not found", resourceLabel), true
	}
	return "", false
}
