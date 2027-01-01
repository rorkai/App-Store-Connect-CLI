package validate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/pricing"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// buildBundlesIncludeLimit is Apple's maximum for limit[buildBundles].
const buildBundlesIncludeLimit = 50

// ReadinessOptions defines inputs for App Store version readiness validation.
type ReadinessOptions struct {
	AppID     string
	Version   string
	VersionID string
	Platform  string
	Strict    bool
	Deep      bool
	CheckURLs bool
	Build     *validation.Build
	// IPA is the local binary evidence for iPad support. When nil, a missing
	// iPad screenshot set is reported as informational only.
	IPA *LocalIPA
	// SkipUnreadableSubscriptionGroups leaves a subscription group whose
	// subscriptions return 404 out of the checks and lists it on the report
	// instead of failing.
	SkipUnreadableSubscriptionGroups bool
}

// BuildReadinessReportWith fetches live App Store Connect data and returns a
// structured readiness report without printing output. The client, request
// timeout and clock come from d.
func BuildReadinessReportWith(ctx context.Context, d *shared.Deps, opts ReadinessOptions) (validation.Report, error) {
	client, err := d.Client()
	if err != nil {
		return validation.Report{}, err
	}
	ctx = withReadinessRequestGate(withReadinessRequestTimeout(ctx, d.Timeout))

	resolvedVersionID := strings.TrimSpace(opts.VersionID)
	var versionData versionReadinessData
	if resolvedVersionID == "" {
		resolvedVersionID, err = doReadinessRequest(ctx, func(requestCtx context.Context) (string, error) {
			return resolveVersionID(requestCtx, client, strings.TrimSpace(opts.AppID), strings.TrimSpace(opts.Version), strings.TrimSpace(opts.Platform))
		})
		if err != nil {
			return validation.Report{}, err
		}
	} else if !hasVerifiedVersionOwnership(ctx) {
		versionData, err = fetchVersionReadinessDataWithBinding(
			ctx,
			client,
			resolvedVersionID,
			opts.Build,
			strings.TrimSpace(opts.AppID),
			strings.TrimSpace(opts.Platform),
			true,
		)
		if err != nil {
			return validation.Report{}, err
		}
	}

	var appInfoData appInfoReadinessData
	var versionLocalizationsRaw []asc.Resource[asc.AppStoreVersionLocalizationAttributes]
	priceScheduleID := ""
	pricingFetchSkipReason := ""
	baseTerritory := ""
	basePriceMissing := false
	hasPaidAppPrice := false
	appPricingKnown := false
	availabilityID := ""
	appAvailableTerritories := []string(nil)
	availableTerritories := 0
	availabilityFetchSkipReason := ""
	pricingTerritories := []string(nil)
	pricingCoverageSkipReason := ""
	var screenshotSets []validation.ScreenshotSet
	var mediaDelivery mediaDeliveryData
	var subscriptions []validation.Subscription
	subscriptionFetchSkipReason := ""
	var unreadableSubscriptionGroups *[]validation.SubscriptionGroupRef
	if opts.SkipUnreadableSubscriptionGroups {
		unreadableSubscriptionGroups = &[]validation.SubscriptionGroupRef{}
	}
	var iaps []validation.IAP
	iapFetchSkipReason := ""
	platform := strings.TrimSpace(opts.Platform)
	if versionData.response != nil && platform == "" {
		platform = string(versionData.response.Data.Attributes.Platform)
	}
	platformKnownBeforeStage1 := platform != ""

	var customProductPageLocalizations []validation.CustomProductPageLocalization
	customProductPageKeywordsSkipReason := ""
	var firstVersion *bool

	runCPPCheck := func(taskCtx context.Context, resolvedPlatform string) error {
		// Apple supports custom product pages only on iOS and iPadOS, which
		// share the IOS version platform.
		if !strings.EqualFold(resolvedPlatform, string(asc.PlatformIOS)) {
			customProductPageKeywordsSkipReason = fmt.Sprintf("Custom product page keyword checks were skipped because custom product pages apply only to iOS and iPadOS, and this version's platform is %s", resolvedPlatform)
			return nil
		}
		fetched, fetchErr := fetchCustomProductPageKeywords(taskCtx, client, opts.AppID)
		if fetchErr != nil {
			// The keyword check is advisory, so any failure other than
			// cancellation reads as unverified instead of aborting validation.
			switch {
			case taskCtx.Err() != nil:
				return taskCtx.Err()
			case errors.Is(fetchErr, context.Canceled):
				return fetchErr
			case errors.Is(fetchErr, asc.ErrForbidden) || asc.IsUnauthorized(fetchErr):
				customProductPageKeywordsSkipReason = "Custom product page keyword checks were skipped because this App Store Connect account cannot read custom product pages"
			case asc.IsRetryable(fetchErr):
				customProductPageKeywordsSkipReason = "Custom product page keyword checks were skipped because the App Store Connect custom product page endpoints were temporarily unavailable or rate limited"
			default:
				customProductPageKeywordsSkipReason = fmt.Sprintf("Custom product page keyword checks were skipped because App Store Connect custom product page data could not be read: %v", fetchErr)
			}
			return nil
		}
		customProductPageLocalizations = fetched
		return nil
	}

	tasks := make([]readinessTask, 0, 10)
	if versionData.response == nil {
		tasks = append(tasks, func(taskCtx context.Context) error {
			var fetchErr error
			versionData, fetchErr = fetchVersionReadinessDataWithBinding(taskCtx, client, resolvedVersionID, opts.Build, "", "", false)
			if fetchErr != nil {
				return fetchErr
			}
			resolvedPlatform := platform
			if resolvedPlatform == "" {
				resolvedPlatform = string(versionData.response.Data.Attributes.Platform)
			}
			return populateBuildMetadata(taskCtx, client, versionData.build, resolvedPlatform)
		})
	} else {
		tasks = append(tasks, func(taskCtx context.Context) error {
			return populateBuildMetadata(taskCtx, client, versionData.build, platform)
		})
	}
	tasks = append(
		tasks,
		func(taskCtx context.Context) error {
			var fetchErr error
			appInfoData, fetchErr = fetchAppInfoReadinessData(taskCtx, client, strings.TrimSpace(opts.AppID))
			return fetchErr
		},
		func(taskCtx context.Context) error {
			locs, preloadedPlacements, fetchErr := fetchVersionLocalizationsWithMedia(taskCtx, client, resolvedVersionID)
			if fetchErr != nil {
				return fetchErr
			}
			versionLocalizationsRaw = locs
			return runReadinessTasks(
				taskCtx,
				func(mediaCtx context.Context) error {
					var err error
					screenshotSets, err = fetchScreenshotSetsFn(mediaCtx, client, locs)
					return err
				},
				func(mediaCtx context.Context) error {
					var err error
					mediaDelivery, err = fetchMediaDeliveryWithPlacements(mediaCtx, client, locs, preloadedPlacements)
					return err
				},
			)
		},
		func(taskCtx context.Context) error {
			priceScheduleResp, fetchErr := doReadinessRequest(taskCtx, func(requestCtx context.Context) (*asc.AppPriceScheduleResponse, error) {
				return client.GetAppPriceSchedule(requestCtx, opts.AppID)
			})
			if fetchErr != nil {
				if asc.IsNotFound(fetchErr) {
					return nil
				}
				if reason, ok := readinessPricingSkipReason(fetchErr); ok {
					pricingFetchSkipReason = reason
					return nil
				}
				return fmt.Errorf("failed to fetch app price schedule: %w", fetchErr)
			}
			priceScheduleID = priceScheduleResp.Data.ID
			basePrice, fetchErr := pricing.FetchAppBasePriceStatus(taskCtx, client, priceScheduleID, runReadinessRequest, d.Now, opts.Deep)
			switch {
			case fetchErr != nil:
				if errors.Is(fetchErr, context.Canceled) {
					return fetchErr
				}
				pricingFetchSkipReason = readinessBasePriceSkipReason(fetchErr)
			case !basePrice.Configured:
				// Apple returns a synthetic schedule for apps that never set a
				// price, so only the schedule's prices show it is missing.
				priceScheduleID = ""
				return nil
			default:
				baseTerritory = basePrice.BaseTerritory
				basePriceMissing = !basePrice.HasPrice
			}
			if opts.Deep {
				hasPaidAppPrice = basePrice.HasPaidCurrentPrice
				appPricingKnown = basePrice.CurrentPriceKnown
			}
			return nil
		},
		func(taskCtx context.Context) error {
			var fetchErr error
			availabilityID, appAvailableTerritories, availableTerritories, fetchErr = fetchAvailableTerritoryDetailsFn(taskCtx, client, opts.AppID)
			if fetchErr == nil {
				return nil
			}
			if reason, ok := readinessAvailabilitySkipReason(fetchErr); ok {
				availabilityFetchSkipReason = reason
				availabilityID = ""
				appAvailableTerritories = nil
				availableTerritories = 0
				return nil
			}
			return fetchErr
		},
		func(taskCtx context.Context) error {
			territories, fetchErr := fetchPricingTerritoriesFn(taskCtx, client)
			if fetchErr != nil {
				if reason, ok := pricingTerritoryCheckSkipReason(fetchErr); ok {
					pricingCoverageSkipReason = reason
					return nil
				}
				return fetchErr
			}
			pricingTerritories = territories
			return nil
		},
		func(taskCtx context.Context) error {
			if unreadableSubscriptionGroups != nil {
				taskCtx = withUnreadableSubscriptionGroups(taskCtx, unreadableSubscriptionGroups)
			}
			fetchedSubscriptions, fetchErr := fetchSubscriptionsFn(taskCtx, client, opts.AppID)
			if fetchErr != nil {
				switch {
				case errors.Is(fetchErr, asc.ErrForbidden) || asc.IsUnauthorized(fetchErr):
					subscriptionFetchSkipReason = "Subscription readiness checks were skipped because this App Store Connect account cannot read subscription resources"
				case asc.IsRetryable(fetchErr):
					subscriptionFetchSkipReason = "Subscription readiness checks were skipped because the App Store Connect subscription endpoints were temporarily unavailable or rate limited"
				default:
					return fmt.Errorf("failed to fetch subscriptions: %w", fetchErr)
				}
				return nil
			}
			subscriptions = fetchedSubscriptions
			return nil
		},
		func(taskCtx context.Context) error {
			fetchedIAPs, fetchErr := fetchIAPsFn(taskCtx, client, opts.AppID, opts.Deep)
			if fetchErr != nil {
				switch {
				case taskCtx.Err() != nil:
					return taskCtx.Err()
				case opts.Deep:
					iapFetchSkipReason = "The complete IAP catalog could not be verified through the public API"
				case errors.Is(fetchErr, asc.ErrForbidden) || asc.IsUnauthorized(fetchErr):
					iapFetchSkipReason = "IAP readiness checks were skipped because this App Store Connect account cannot read in-app purchase resources"
				case asc.IsRetryable(fetchErr):
					iapFetchSkipReason = "IAP readiness checks were skipped because the App Store Connect IAP endpoints were temporarily unavailable or rate limited"
				default:
					return fmt.Errorf("failed to fetch in-app purchases: %w", fetchErr)
				}
				return nil
			}
			iaps = fetchedIAPs
			return nil
		},
	)
	if platformKnownBeforeStage1 {
		tasks = append(
			tasks,
			func(taskCtx context.Context) error {
				firstVersion = readinessFirstVersion(taskCtx, client, opts.AppID, resolvedVersionID, platform)
				return nil
			},
			func(taskCtx context.Context) error {
				return runCPPCheck(taskCtx, platform)
			},
		)
	}
	if err := runReadinessTasks(ctx, tasks...); err != nil {
		return validation.Report{}, err
	}

	if platform == "" {
		platform = string(versionData.response.Data.Attributes.Platform)
	}
	var contentRightsDeclaration *string
	if appInfoData.app.Attributes.ContentRightsDeclaration != nil {
		value := strings.TrimSpace(string(*appInfoData.app.Attributes.ContentRightsDeclaration))
		contentRightsDeclaration = &value
	}
	attachedBuild := versionData.build

	tailTasks := make([]readinessTask, 0, 3)
	if appInfoData.response != nil && len(appInfoData.response.Data) > 1 {
		tailTasks = append(tailTasks, func(taskCtx context.Context) error {
			return resolveMultipleAppInfos(
				taskCtx,
				client,
				&appInfoData,
				opts.AppID,
				shared.ResolveAppStoreVersionState(versionData.response.Data.Attributes),
				false,
			)
		})
	}
	if !platformKnownBeforeStage1 {
		tailTasks = append(
			tailTasks,
			func(taskCtx context.Context) error {
				firstVersion = readinessFirstVersion(taskCtx, client, opts.AppID, resolvedVersionID, platform)
				return nil
			},
			func(taskCtx context.Context) error {
				return runCPPCheck(taskCtx, platform)
			},
		)
	}
	if len(tailTasks) > 0 {
		if err := runReadinessTasks(ctx, tailTasks...); err != nil {
			return validation.Report{}, err
		}
	}

	versionLocalizations := make([]validation.VersionLocalization, 0, len(versionLocalizationsRaw))
	for _, loc := range versionLocalizationsRaw {
		attrs := loc.Attributes
		versionLocalizations = append(versionLocalizations, validation.VersionLocalization{
			ID:              loc.ID,
			Locale:          attrs.Locale,
			Description:     attrs.Description,
			Keywords:        attrs.Keywords,
			WhatsNew:        attrs.WhatsNew,
			PromotionalText: attrs.PromotionalText,
			SupportURL:      attrs.SupportURL,
			MarketingURL:    attrs.MarketingURL,
		})
	}
	sort.SliceStable(versionLocalizations, func(i, j int) bool {
		if versionLocalizations[i].Locale != versionLocalizations[j].Locale {
			return versionLocalizations[i].Locale < versionLocalizations[j].Locale
		}
		return versionLocalizations[i].ID < versionLocalizations[j].ID
	})

	appInfoLocalizations := make([]validation.AppInfoLocalization, 0, len(appInfoData.localizations))
	for _, loc := range appInfoData.localizations {
		attrs := loc.Attributes
		appInfoLocalizations = append(appInfoLocalizations, validation.AppInfoLocalization{
			ID:                loc.ID,
			Locale:            attrs.Locale,
			Name:              attrs.Name,
			Subtitle:          attrs.Subtitle,
			PrivacyPolicyURL:  attrs.PrivacyPolicyURL,
			PrivacyChoicesURL: attrs.PrivacyChoicesURL,
			PrivacyPolicyText: attrs.PrivacyPolicyText,
		})
	}
	sort.SliceStable(appInfoLocalizations, func(i, j int) bool {
		if appInfoLocalizations[i].Locale != appInfoLocalizations[j].Locale {
			return appInfoLocalizations[i].Locale < appInfoLocalizations[j].Locale
		}
		return appInfoLocalizations[i].ID < appInfoLocalizations[j].ID
	})

	var supportsIPad, supportsIPhone *bool
	var binaryLocalizations *validation.BinaryLocalizations
	buildSDKName := ""
	if opts.IPA != nil {
		if err := checkLocalIPAMatchesVersion(
			opts.IPA,
			platform,
			appInfoData.app.Attributes.BundleID,
			versionData.response.Data.Attributes.VersionString,
			attachedBuild,
		); err != nil {
			return validation.Report{}, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--ipa")
		}
		value := opts.IPA.SupportsIPad()
		supportsIPad = &value
		iPhone := opts.IPA.SupportsIPhone()
		supportsIPhone = &iPhone
		buildSDKName = opts.IPA.SDKName
		binaryLocalizations = &validation.BinaryLocalizations{
			Folders:           opts.IPA.Localizations,
			DevelopmentRegion: opts.IPA.DevelopmentRegion,
		}
	}

	report := validation.Validate(validation.Input{
		AppID:                       opts.AppID,
		AppInfoID:                   appInfoData.appInfoID,
		VersionID:                   resolvedVersionID,
		VersionString:               versionData.response.Data.Attributes.VersionString,
		VersionState:                shared.ResolveAppStoreVersionState(versionData.response.Data.Attributes),
		FirstVersion:                firstVersion,
		Platform:                    platform,
		PrimaryLocale:               appInfoData.app.Attributes.PrimaryLocale,
		VersionLocalizations:        versionLocalizations,
		AppInfoLocalizations:        appInfoLocalizations,
		ReviewDetails:               versionData.reviewDetails,
		PrimaryCategoryID:           appInfoData.primaryCategoryID,
		ContentRightsDeclaration:    contentRightsDeclaration,
		Build:                       attachedBuild,
		BuildSDKName:                buildSDKName,
		OnDemandResources:           opts.IPA != nil && opts.IPA.OnDemandResources,
		PriceScheduleID:             priceScheduleID,
		PricingFetchSkipReason:      pricingFetchSkipReason,
		BaseTerritory:               baseTerritory,
		BasePriceMissing:            basePriceMissing,
		AvailabilityID:              availabilityID,
		AvailableTerritories:        availableTerritories,
		AppAvailableTerritories:     appAvailableTerritories,
		PricingTerritories:          pricingTerritories,
		PricingTerritoryCount:       len(pricingTerritories),
		AvailabilityFetchSkipReason: availabilityFetchSkipReason,
		PricingCoverageSkipReason:   pricingCoverageSkipReason,
		ScreenshotSets:              screenshotSets,
		PreviewSets:                 mediaDelivery.previewSets,
		MediaPlacements:             mediaDelivery.placements,
		MediaReadGaps:               mediaDelivery.gaps,
		SupportsIPad:                supportsIPad,
		SupportsIPhone:              supportsIPhone,
		BinaryLocalizations:         binaryLocalizations,
		Subscriptions:               subscriptions,
		SubscriptionFetchSkipReason: subscriptionFetchSkipReason,
		IAPs:                        iaps,
		IAPFetchSkipReason:          iapFetchSkipReason,
		AgeRatingDeclaration:        appInfoData.ageRatingDeclaration,
		ReleaseType:                 versionData.response.Data.Attributes.ReleaseType,
		EarliestReleaseDate:         versionData.response.Data.Attributes.EarliestReleaseDate,
		Copyright:                   versionData.response.Data.Attributes.Copyright,
		HasPaidAppPrice:             hasPaidAppPrice,
		AppPricingKnown:             appPricingKnown,

		CustomProductPageLocalizations:      customProductPageLocalizations,
		CustomProductPageKeywordsSkipReason: customProductPageKeywordsSkipReason,
	}, opts.Strict)
	if unreadableSubscriptionGroups != nil {
		report.UnreadableSubscriptionGroups = *unreadableSubscriptionGroups
	}
	if opts.Deep {
		check, finding := collectIAPAttachmentDeepCheck(ctx, client, report, iaps, iapFetchSkipReason)
		if ctx.Err() != nil {
			return validation.Report{}, ctx.Err()
		}
		findings := []validation.CheckResult{}
		if finding != nil {
			findings = append(findings, *finding)
		}
		report = validation.ApplyDeepValidation(report, validation.DeepReport{Checks: []validation.DeepCheck{check}}, findings)
	}
	if opts.CheckURLs {
		targets := validateURLTargets(versionLocalizations, appInfoLocalizations)
		if len(targets) > 0 {
			urlChecks, checkErr := checkValidateURLs(ctx, newValidateURLChecker(d.HTTPTransport()), targets)
			if checkErr != nil {
				return validation.Report{}, checkErr
			}
			report.Checks = append(report.Checks, urlChecks...)
			report.Summary = validation.SummarizeChecks(report.Checks, opts.Strict)
			report.Valid = report.Summary.Blocking == 0
			report.Remediation = validation.BuildRemediation(report.Checks, opts.Strict)
		}
	}

	return report, nil
}

func populateBuildMetadata(ctx context.Context, client *asc.Client, build *validation.Build, platform string) error {
	if build == nil || client == nil || strings.TrimSpace(build.ID) == "" {
		return nil
	}
	needBundles := validation.UploadRequirementApplies(platform) && len(build.Bundles) == 0
	needEncryption := build.UsesNonExemptEncryption != nil &&
		*build.UsesNonExemptEncryption &&
		strings.TrimSpace(build.AppEncryptionDeclarationID) == "" &&
		strings.TrimSpace(build.AppEncryptionDeclarationState) == ""
	if !needBundles && !needEncryption {
		return nil
	}
	if !needBundles {
		return populateBuildEncryptionDeclaration(ctx, client, build)
	}

	include := []string{"buildBundles"}
	if needEncryption {
		include = append(include, "appEncryptionDeclaration")
	}
	response, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.BuildResponse, error) {
		return client.GetBuild(
			requestCtx,
			strings.TrimSpace(build.ID),
			asc.WithBuildInclude(include),
			asc.WithBuildBundlesIncludeLimit(buildBundlesIncludeLimit),
		)
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, context.Canceled) {
			return err
		}
		if needEncryption {
			if retry, ok := errors.AsType[*asc.RetryableError](err); ok && retry.HTTPStatusCode() == http.StatusTooManyRequests {
				return fmt.Errorf("failed to fetch build metadata: %w", err)
			}
			if encErr := populateBuildEncryptionDeclaration(ctx, client, build); encErr != nil {
				return encErr
			}
			return populateBuildBundles(ctx, client, build)
		}
		reason, ok := metadataCheckSkipReason(err, "build bundles")
		if !ok {
			reason = fmt.Sprintf("Validation skipped build bundles because their App Store Connect data could not be read: %v", err)
		}
		build.BundlesUnreadReason = reason
		return nil
	}

	bundles, err := asc.ExtractBuildBundles(response.Included)
	if err != nil {
		reason := fmt.Sprintf("Validation skipped build bundles because their App Store Connect data could not be read: %v", err)
		build.BundlesUnreadReason = reason
	} else {
		for _, bundle := range bundles {
			item := validation.BuildBundle{}
			if bundle.Attributes.BundleType != nil {
				item.Type = string(*bundle.Attributes.BundleType)
			}
			if bundle.Attributes.SDKBuild != nil {
				item.SDKBuild = *bundle.Attributes.SDKBuild
			}
			build.Bundles = append(build.Bundles, item)
		}
	}

	if !needEncryption {
		return nil
	}
	included := newIncludedResourceIndex(response.Included)
	decl, state := resolveCompoundToOne[asc.AppEncryptionDeclarationAttributes](
		response.Data.Relationships,
		included,
		"appEncryptionDeclaration",
		asc.ResourceTypeAppEncryptionDeclarations,
	)
	switch state {
	case compoundLinkageEmpty:
		return nil
	case compoundLinkageResolved:
		declarationState := strings.TrimSpace(string(decl.Attributes.AppEncryptionDeclarationState))
		if declarationState == "" {
			return populateBuildEncryptionDeclaration(ctx, client, build)
		}
		build.AppEncryptionDeclarationID = strings.TrimSpace(decl.ID)
		build.AppEncryptionDeclarationState = declarationState
		return nil
	default:
		return populateBuildEncryptionDeclaration(ctx, client, build)
	}
}

func populateBuildEncryptionDeclaration(ctx context.Context, client *asc.Client, build *validation.Build) error {
	if build == nil || client == nil {
		return nil
	}
	if build.UsesNonExemptEncryption == nil || !*build.UsesNonExemptEncryption {
		return nil
	}
	if strings.TrimSpace(build.AppEncryptionDeclarationID) != "" || strings.TrimSpace(build.AppEncryptionDeclarationState) != "" {
		return nil
	}

	declarationResp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.AppEncryptionDeclarationResponse, error) {
		return client.GetBuildAppEncryptionDeclaration(requestCtx, strings.TrimSpace(build.ID))
	})
	if err != nil {
		if asc.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to fetch build encryption declaration: %w", err)
	}

	build.AppEncryptionDeclarationID = strings.TrimSpace(declarationResp.Data.ID)
	build.AppEncryptionDeclarationState = strings.TrimSpace(string(declarationResp.Data.Attributes.AppEncryptionDeclarationState))
	return nil
}

// populateBuildBundles reads the bundles behind the upload requirement check.
// The result is evidence only, so a failed read is recorded on the build
// instead of aborting the report.
func populateBuildBundles(ctx context.Context, client *asc.Client, build *validation.Build) error {
	if build == nil || client == nil || len(build.Bundles) > 0 || strings.TrimSpace(build.ID) == "" {
		return nil
	}
	probe := *build
	probe.UsesNonExemptEncryption = nil
	if err := populateBuildMetadata(ctx, client, &probe, string(asc.PlatformIOS)); err != nil {
		return err
	}
	build.Bundles = probe.Bundles
	build.BundlesUnreadReason = probe.BundlesUnreadReason
	return nil
}

func readinessPricingSkipReason(err error) (string, bool) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Review app pricing in App Store Connect; readiness could not verify it automatically because the Pricing and Availability endpoints timed out", true
	case errors.Is(err, asc.ErrForbidden) || asc.IsUnauthorized(err):
		return "Review app pricing in App Store Connect; readiness could not verify it automatically because this account cannot read Pricing and Availability", true
	case asc.IsRetryable(err):
		return "Review app pricing in App Store Connect; readiness could not verify it automatically because the Pricing and Availability endpoints were temporarily unavailable or rate limited", true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return "Review app pricing in App Store Connect; readiness could not verify it automatically because the Pricing and Availability endpoints could not be reached", true
	}
	return "", false
}

// readinessBasePriceSkipReason explains why the base territory price could not
// be verified. Any failure reads as unverified rather than missing so an
// unrelated API problem never reports a false missing price.
func readinessBasePriceSkipReason(err error) string {
	if reason, ok := readinessPricingSkipReason(err); ok {
		return reason
	}
	return "Review app pricing in App Store Connect; readiness could not verify the base territory price automatically because the price schedule response could not be interpreted"
}

func readinessAvailabilitySkipReason(err error) (string, bool) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Review app availability in App Store Connect; readiness could not verify it automatically because the Pricing and Availability endpoints timed out", true
	case errors.Is(err, asc.ErrForbidden) || asc.IsUnauthorized(err):
		return "Review app availability in App Store Connect; readiness could not verify it automatically because this account cannot read Pricing and Availability", true
	case asc.IsRetryable(err):
		return "Review app availability in App Store Connect; readiness could not verify it automatically because the Pricing and Availability endpoints were temporarily unavailable or rate limited", true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return "Review app availability in App Store Connect; readiness could not verify it automatically because the Pricing and Availability endpoints could not be reached", true
	}
	return "", false
}

// readinessFirstVersion reports whether versionID is the app's only App Store
// version on platform, which App Store Connect treats as its first version
// (no What's New). It returns nil when the answer is unknown: no platform, a
// failed read, or more versions than one page holds.
func readinessFirstVersion(ctx context.Context, client *asc.Client, appID, versionID, platform string) *bool {
	appID, versionID, platform = strings.TrimSpace(appID), strings.TrimSpace(versionID), strings.TrimSpace(platform)
	if appID == "" || versionID == "" || platform == "" {
		return nil
	}
	resp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.AppStoreVersionsResponse, error) {
		return client.GetAppStoreVersions(requestCtx, appID,
			asc.WithAppStoreVersionsPlatforms([]string{platform}),
			asc.Limit[asc.AppStoreVersionsOption](2),
		)
	})
	if err != nil || resp == nil {
		return nil
	}
	first := strings.TrimSpace(resp.Links.Next) == ""
	seen := false
	for _, item := range resp.Data {
		if item.ID == versionID {
			seen = true
			continue
		}
		first = false
	}
	if !seen && first {
		// The listing does not hold the version being checked; don't guess.
		return nil
	}
	return &first
}
