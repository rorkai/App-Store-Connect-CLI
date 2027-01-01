package asc

// registerAllOutputRenderers populates the output registries with every
// renderable response type. It runs lazily on first registry lookup (see
// ensureOutputRegistryPopulated) instead of in a package init function, so
// commands that never render registry output (for example `asc --version`)
// do not pay the ~450-type registration cost at process start.
func registerAllOutputRenderers() {
	registerDirectTo(catalogResultTables)
	registerRows(creativeManifestPlanRows)
	registerRows(creativeManifestApplyRows)
	registerRows(storeKitAccountTokenRows)
	registerRows(storeKitConsumptionRows)
	registerRows(storeKitFinishRows)
	registerRows(storeKitSeatUnclaimRows)
	registerRows(storeKitSeatAssociateRows)
	registerRows(storeKitNotificationRows)
	registerRows(assetLibraryImageUploadRows)
	registerRows(assetLibraryVideoUploadRows)
	registerRows(assetLibraryLocalizationUploadRows)
	registerRows(assetLibraryMutationRows)
	registerRows(creativePlacementCreateResultRows)
	registerRows(deleteResultRows)
	registerRows(localizationDeleteResultRows)
	registerDirect(cloudKitRecordsUpsertTables)
	registerDirect(cloudKitRecordsDeleteTables)
	registerRows(cloudKitZoneDeleteRows)
	registerRows(cloudKitSubscriptionCreateRows)
	registerRows(cloudKitSubscriptionDeleteRows)
	registerRows(webhookEnsureResultRows)
	registerRows(creativePlacementReorderResultRows)
	registerRows(appScreenshotReorderResultRows)
	registerRows(creativePlacementSwapResultRows)
	registerRows(creativePlacementBulkDeleteResultRows)
	registerRows(notarizationStapleResultRows)
	registerRows(notarizationValidateResultRows)
	registerRows(notarizationPackageResultRows)
	registerRows(cloudKitSchemaExportRows)
	registerRows(cloudKitSchemaValidateRows)
	registerDirectTo(cloudKitSchemaImportTables)
	registerDirectTo(cloudKitSchemaResetTables)
	registerDirectTo(cloudKitSchemaDiffTables)
	registerDirect(func(v *DeveloperSystemStatusReport, render func([]string, [][]string)) error {
		h, r := developerSystemStatusSummaryRows(v)
		render(h, r)
		sh, sr := developerSystemStatusServiceRows(v)
		render(sh, sr)
		return nil
	})
	registerRows(rateLimitQuotaRows)
	registerRows(xcodeInstallResultRows)
	registerRows(xcodeDevicesResultRows)
	registerRows(xcodeSimulatorInstallResultRows)
	registerRows(xcodeSetVersionRows)
	registerRows(xcodeBumpVersionRows)
	registerDirect(webAgreementsStatusTables)
	registerRows(webAgreementsAcceptRows)
	registerRows(webBusinessAgreementAcceptRows)
	registerRows(webDSAStatusRows)
	registerRows(webAgreementDownloadRows)
	registerRows(webTransactionTaxDownloadRows)
	registerRows(webAppDeleteRows)
	registerRows(webAgeRatingEditRows)
	registerRows(webRemovedAppRestoreRows)
	registerRows(webAppBundleAppsRows)
	registerRows(webAppBundleReviewRows)
	registerRows(webAppDeclarationListRows)
	registerRows(webAppComplianceRequirementListRows)
	registerRows(webAppComplianceDeclarationResultRows)
	registerRows(webMedicalDeviceDeclarationStateRows)
	registerRows(webMedicalDeviceDeclarationResultRows)
	registerRows(webMedicalDeviceRegionResultRows)
	registerRows(webSubscriptionMonthlyCommitmentBootstrapRows)
	registerRows(webXcodeCloudNextBuildNumberRows)
	registerRows(webXcodeCloudWorkflowsListRows)
	registerRows(webXcodeCloudVersionAliasesRows)
	registerRows(webXcodeCloudVersionAliasRows)
	registerRows(webXcodeCloudVersionAliasDeleteRows)
	registerRows(webXcodeCloudEnvVarsBatchSetRows)
	registerRows(webSandboxDeleteResultRows)
	registerRows(webAppGroupDeleteRows)
	registerRows(webAppGroupUnassignRows)
	registerRows(webAppGroupSetRows)
	registerRows(webServiceIDMutationRows)
	registerRows(webICloudContainerCreateRows)
	registerRows(webSignInKeyReceiptRows)
	registerRows(webDeveloperKeyRevokeRows)
	registerDirectTo(webCapabilityRequestFormTables)
	registerRows(webCapabilityRequestResultRows)
	registerRows(webDeveloperTeamsRows)
	registerRows(webAppDistributionSetRows)
	registerRows(webAppDistributionUserMutationRows)
	registerRows(webAppTaxCategoryViewResultRows)
	registerRows(webAppTaxCategorySetResultRows)
	registerRows(webAppMotionResultRows)
	registerRows(webIAPTaxCategorySetResultRows)
	registerRows(webIAPTaxCategoryResetResultRows)
	registerRows(webReviewReplyResultRows)
	registerRows(webReviewDraftResultRows)
	registerRows(webReviewSandboxEntitlementResultRows)
	registerRows(webReviewSandboxEntitlementsApplyResultRows)
	registerRows(webWebsitePushIDMutationRows)
	registerRows(webAPIKeysListRows)
	registerRows(webAPIKeyRevokeRows)
	registerRows(webSessionExportRows)
	registerRows(webSessionImportRows)
	registerRows(webAPIKeyGetRows)
	registerRows(developerBundleIDCapabilityDisableResultRows)
	registerRows(webAPIKeyCreateIndividualRows)
	registerDirect(func(v *KeywordRankReport, render func([]string, [][]string)) error {
		h, r := keywordRankSummaryRows(v)
		render(h, r)
		kh, kr := keywordRankRows(v)
		render(kh, kr)
		return nil
	})
	registerDirect(keywordDiscoverTables)
	registerDirect(keywordScoreTables)
	registerRows(feedbackRows)
	registerRows(crashesRows)
	registerSingleResourceRowsAdapter(feedbackRows)
	registerSingleResourceRowsAdapter(crashesRows)
	registerRows(betaCrashLogRows)
	registerRowsWithSingleResourceAdapter(reviewsRows)
	registerRows(customerReviewSummarizationsRows)
	registerDirect(customerReviewDigestTables)
	registerRowsWithSingleResourceAdapter(appsRows)
	registerDirectTo(appsPublishedReportTables)
	registerRows(appRenameResultRows)
	registerRows(webAppCreateResultRows)
	registerRows(webAppCreateIfExistsResultRows)
	registerRows(appsWallRows)
	registerRowsWithSingleResourceAdapter(appClipsRows)
	registerRowsWithSingleToListAdapter[*AppCategoryResponse](appCategoriesRows)
	registerRowsWithSingleResourceAdapter(appInfosRows)
	registerRowsWithSingleResourceAdapter(appClipDefaultExperiencesRows)
	registerRowsWithSingleResourceAdapter(appClipDefaultExperienceLocalizationsRows)
	registerRows(appClipHeaderImageRows)
	registerRows(appClipAdvancedExperienceImageRows)
	registerRowsWithSingleResourceAdapter(appClipAdvancedExperiencesRows)
	registerRows(appSetupInfoResultRows)
	registerRowsWithSingleResourceAdapter(appTagsRows)
	registerRowsWithSingleResourceAdapter(marketplaceSearchDetailsRows)
	registerRowsWithSingleResourceAdapter(marketplaceWebhooksRows)
	registerRowsWithSingleResourceAdapter(webhooksRows)
	registerRowsWithSingleResourceAdapter(webhookDeliveriesRows)
	registerRowsWithSingleResourceAdapter(alternativeDistributionDomainsRows)
	registerRowsWithSingleResourceAdapter(alternativeDistributionKeysRows)
	registerRows(alternativeDistributionPackageRows)
	registerRowsWithSingleResourceAdapter(alternativeDistributionPackageVersionsRows)
	registerRowsWithSingleResourceAdapter(alternativeDistributionPackageVariantsRows)
	registerRowsWithSingleResourceAdapter(alternativeDistributionPackageDeltasRows)
	registerRowsWithSingleResourceAdapter(backgroundAssetsRows)
	registerRowsWithSingleResourceAdapter(backgroundAssetVersionsRows)
	registerRows(backgroundAssetExternalBetaSubmissionRows)
	registerIDStateRows(func(v *BackgroundAssetVersionAppStoreReleaseResponse) (string, string) {
		return v.Data.ID, v.Data.Attributes.State
	}, backgroundAssetVersionStateRows)
	registerIDStateRows(func(v *BackgroundAssetVersionExternalBetaReleaseResponse) (string, string) {
		return v.Data.ID, v.Data.Attributes.State
	}, backgroundAssetVersionStateRows)
	registerIDStateRows(func(v *BackgroundAssetVersionInternalBetaReleaseResponse) (string, string) {
		return v.Data.ID, v.Data.Attributes.State
	}, backgroundAssetVersionStateRows)
	registerRowsWithSingleResourceAdapter(backgroundAssetUploadFilesRows)
	registerRowsWithSingleResourceAdapter(nominationsRows)
	registerRows(linkagesRows)
	registerSingleLinkageRows(func(v *AppClipDefaultExperienceAppClipAppStoreReviewDetailLinkageResponse) ResourceData {
		return v.Data
	})
	registerSingleLinkageRows(func(v *AppClipDefaultExperienceReleaseWithAppStoreVersionLinkageResponse) ResourceData {
		return v.Data
	})
	registerSingleLinkageRows(func(v *AppClipDefaultExperienceLocalizationAppClipHeaderImageLinkageResponse) ResourceData {
		return v.Data
	})
	registerSingleLinkageRows(func(v *AppStoreVersionAgeRatingDeclarationLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppStoreVersionAppStoreReviewDetailLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppStoreVersionAppClipDefaultExperienceLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppStoreVersionAppStoreVersionSubmissionLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppStoreVersionRoutingAppCoverageLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppStoreVersionAlternativeDistributionPackageLinkageResponse) ResourceData {
		return v.Data
	})
	registerSingleLinkageRows(func(v *AppStoreVersionGameCenterAppVersionLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *BuildAppLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *BuildAppStoreVersionLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *BuildBuildBetaDetailLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *BuildPreReleaseVersionLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *PreReleaseVersionAppLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *SubscriptionVersionImageLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppInfoAgeRatingDeclarationLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppInfoPrimaryCategoryLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppInfoPrimarySubcategoryOneLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppInfoPrimarySubcategoryTwoLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppInfoSecondaryCategoryLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppInfoSecondarySubcategoryOneLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *AppInfoSecondarySubcategoryTwoLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *CertificatePassTypeIDLinkageResponse) ResourceData { return v.Data })
	registerSingleLinkageRows(func(v *ProfileBundleIDLinkageResponse) ResourceData { return v.Data })
	registerRows(bundleIDsRows)
	registerRows(bundleIDResponseRows)
	registerRowsWithSingleResourceAdapter(merchantIDsRows)
	registerRowsWithSingleResourceAdapter(passTypeIDsRows)
	registerRowsWithSingleResourceAdapter(certificatesRows)
	registerRows(profilesRows)
	registerRows(func(v *ProfileResponse) ([]string, [][]string) {
		single := ptrOrZero(v)
		return profilesRows(&ProfilesResponse{
			Data:     []Resource[ProfileAttributes]{single.Data},
			Links:    single.Links,
			Included: single.Included,
			Meta:     single.Meta,
		})
	})
	registerRowsWithSingleResourceAdapter(legacyInAppPurchasesRows)
	registerRowsWithSingleResourceAdapter(inAppPurchasesRows)
	registerRowsWithSingleResourceAdapter(inAppPurchaseVersionsRows)
	registerRowsWithSingleResourceAdapter(inAppPurchaseLocalizationsRows)
	registerRowsWithSingleResourceAdapter(inAppPurchaseImagesV2Rows)
	registerSingleLinkageRows(func(v *InAppPurchaseVersionImageLinkageResponse) ResourceData { return v.Data })
	registerRows(inAppPurchasePricePointsRows)
	registerRowsErr(inAppPurchasePricesRows)
	registerRowsErr(versionPlacementsRows)
	registerRowsErr(inAppPurchaseOfferCodePricesRows)
	registerRowsWithSingleResourceAdapter(inAppPurchaseOfferCodesRows)
	registerRowsWithSingleResourceAdapter(inAppPurchaseOfferCodeCustomCodesRows)
	registerRowsWithSingleResourceAdapter(inAppPurchaseOfferCodeOneTimeUseCodesRows)
	registerRows(inAppPurchaseAvailabilityRows)
	registerRows(inAppPurchaseContentRows)
	registerRows(inAppPurchasePriceScheduleRows)
	registerRows(inAppPurchaseReviewScreenshotRows)
	registerDirect(inAppPurchaseImportTables)
	registerDirect(localizationImportTables)
	registerRowsWithSingleResourceAdapter(appEventsRows)
	registerRowsWithSingleResourceAdapter(appEventLocalizationsRows)
	registerRowsWithSingleResourceAdapter(appEventScreenshotsRows)
	registerRowsWithSingleResourceAdapter(appEventVideoClipsRows)
	registerRowsWithSingleResourceAdapter(subscriptionGroupsRows)
	registerRowsWithSingleResourceAdapter(subscriptionGroupVersionsRows)
	registerRowsWithSingleResourceAdapter(subscriptionGroupLocalizationsV2Rows)
	registerRowsWithSingleResourceAdapter(subscriptionsRows)
	registerRowsWithSingleResourceAdapter(subscriptionVersionsRows)
	registerRowsWithSingleResourceAdapter(subscriptionLocalizationsV2Rows)
	registerRowsWithSingleResourceAdapter(subscriptionImagesV2Rows)
	registerRowsWithSingleResourceAdapter(promotedPurchasesRows)
	registerRowsErr(subscriptionPricesRows)
	registerRows(subscriptionPriceRows)
	registerRowsWithSingleResourceAdapter(subscriptionPricePointsRows)
	registerRowsWithSingleResourceAdapter(subscriptionIntroductoryOffersRows)
	registerRowsWithSingleResourceAdapter(subscriptionPromotionalOffersRows)
	registerRowsErr(subscriptionPromotionalOfferPricesRows)
	registerRows(subscriptionAppStoreReviewScreenshotRows)
	registerDirect(func(v *SubscriptionPricingDeriveResult, render func([]string, [][]string)) error {
		h, r := subscriptionPricingDeriveSummaryRows(v)
		render(h, r)
		if len(v.Rows) > 0 {
			rh, rr := subscriptionPricingDeriveRowRows(v)
			render(rh, rr)
		}
		return nil
	})
	registerDirect(func(v *SubscriptionPricingPPPResult, render func([]string, [][]string)) error {
		h, r := subscriptionPricingPPPSummaryRows(v)
		render(h, r)
		if len(v.Rows) > 0 {
			rh, rr := subscriptionPricingPPPRowRows(v)
			render(rh, rr)
		}
		return nil
	})
	registerDirect(func(v *PriceSchedulePPPResult, render func([]string, [][]string)) error {
		h, r := priceSchedulePPPSummaryRows(v)
		render(h, r)
		if len(v.Rows) > 0 {
			rh, rr := subscriptionPricingPPPRowRows(&SubscriptionPricingPPPResult{Rows: v.Rows})
			render(rh, rr)
		}
		return nil
	})
	registerRows(signingResignResultRows)
	registerRows(iosArtifactResultRows)
	registerRows(subscriptionAvailabilityRows)
	registerRowsErr(subscriptionPriceTiersRows)
	registerDirectTo(subscriptionPriceTierEqualizationTables)
	registerRows(subscriptionPriceChangePreviewRows)
	registerRowsWithSingleResourceAdapter(subscriptionPlanAvailabilitiesRows)
	registerDirect(func(v *SubscriptionPlanAvailabilitySetResult, render func([]string, [][]string)) error {
		h, r := subscriptionPlanAvailabilitySetSummaryRows(v)
		render(h, r)
		th, tr := subscriptionPlanAvailabilitySetTerritoryRows(v)
		if len(tr) > 0 {
			render(th, tr)
		}
		return nil
	})
	registerRows(subscriptionGracePeriodRows)
	registerRowsWithSingleResourceAdapter(territoriesRows)
	registerRowsErr(territoryAgeRatingsRows)
	registerRows(offerCodeValuesRows)
	registerRows(appPricePointsRows)
	registerRows(appPriceScheduleRows)
	registerRows(appPriceScheduleNotConfiguredRows)
	registerRows(availabilityNotConfiguredRows)
	registerRows(appPricesRows)
	registerRowsWithSingleResourceAdapter(buildsRows)
	registerRows(buildsCountRows)
	registerRows(buildBundlesRows)
	registerRows(buildBundleFileSizesRows)
	registerRowsWithSingleResourceAdapter(betaAppClipInvocationsRows)
	registerRowsWithSingleResourceAdapter(betaAppClipInvocationLocalizationsRows)
	registerRowsWithSingleToListAdapter[*SubscriptionOfferCodeOneTimeUseCodeResponse](offerCodesRows)
	registerRowsWithSingleToListAdapter[*SubscriptionOfferCodeCustomCodeResponse](offerCodeCustomCodesRows)
	registerRowsWithSingleResourceAdapter(subscriptionOfferCodesRows)
	registerRowsWithSingleResourceAdapter(winBackOffersRows)
	registerRows(winBackOfferCreatePreviewRows)
	registerRowsErr(winBackOfferPricesRows)
	registerRowsWithSingleResourceAdapter(retentionOffersRows)
	registerRowsErr(retentionOfferPricesRows)
	registerRows(subscriptionRetentionMessageOffersResultRows)
	registerRowsWithSingleResourceAdapter(appStoreVersionsRows)
	registerRows(appStoreVersionDeleteResultRows)
	registerRows(appStoreVersionsLatestRows)
	registerRows(appStoreVersionNextRows)
	registerRowsWithSingleToListAdapter[*PreReleaseVersionResponse](preReleaseVersionsRows)
	registerRows(buildIconsRows)
	registerRowsWithSingleResourceAdapter(buildUploadsRows)
	registerSingleToListRowsAdapter[*BuildUploadResponse](buildUploadsRows)
	registerRows(buildsNextBuildNumberRows)
	registerRows(dsymDownloadResultRows)
	registerDirect(artifactIPAInfoTables)
	registerRows(artifactPKGInfoRows)
	registerDirect(developerIDCheckTables)
	registerRows(buildWaitResultRows)
	registerRows(buildWaitPendingResultRows)
	registerRows(statusUntilResultRows)
	registerRows(statusAllAppsReportRows)
	registerRows(xcodeJUnitResultRows)
	registerRows(screenshotsExtractResultRows)
	registerRows(xcodeTestDestinationsRows)
	registerRowsWithSingleResourceAdapter(buildUploadFilesRows)
	registerSingleToListRowsAdapter[*BuildUploadFileResponse](buildUploadFilesRows)
	registerDirect(func(v *AppClipDomainStatusResult, render func([]string, [][]string)) error {
		h, r := appClipDomainStatusMainRows(v)
		render(h, r)
		if len(v.Domains) > 0 {
			dh, dr := appClipDomainStatusDomainRows(v)
			render(dh, dr)
		}
		return nil
	})
	registerRowsWithSingleResourceAdapter(retentionMessagesRows)
	registerRowsWithSingleResourceAdapter(retentionMessageVersionsRows)
	registerRowsWithSingleResourceAdapter(retentionMessageLocalizationsRows)
	registerSingleLinkageRows(func(v *RetentionMessageLinkageResponse) ResourceData {
		if v.Data == nil {
			return ResourceData{}
		}
		return *v.Data
	})
	registerRows(retentionMessageAssignResultRows)
	registerRows(retentionMessagePlacementCreateResultRows)
	registerDirect(renderSubscriptionIntroductoryOffersSummary)
	registerDirect(func(v *SubscriptionIntroductoryOfferCreateSummary, render func([]string, [][]string)) error {
		h, r := subscriptionIntroductoryOfferCreateSummaryRows(v)
		render(h, r)
		if len(v.Skips) > 0 {
			sh, sr := subscriptionIntroductoryOfferCreateSummarySkipRows(v)
			render(sh, sr)
		}
		if len(v.Failures) > 0 {
			fh, fr := subscriptionIntroductoryOfferCreateSummaryFailureRows(v)
			render(fh, fr)
		}
		return nil
	})
	registerDirect(func(v *SubscriptionIntroductoryOfferUpdateSummary, render func([]string, [][]string)) error {
		h, r := subscriptionIntroductoryOfferUpdateSummaryRows(v)
		render(h, r)
		if len(v.Skips) > 0 {
			sh, sr := subscriptionIntroductoryOfferBulkSkipRows(v.Skips)
			render(sh, sr)
		}
		if len(v.Failures) > 0 {
			fh, fr := subscriptionIntroductoryOfferBulkFailureRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerDirect(func(v *SubscriptionIntroductoryOfferDeleteSummary, render func([]string, [][]string)) error {
		h, r := subscriptionIntroductoryOfferDeleteSummaryRows(v)
		render(h, r)
		if len(v.Failures) > 0 {
			fh, fr := subscriptionIntroductoryOfferBulkFailureRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerRowsErr(offerCodePricesRows)
	registerDirect(renderSubscriptionOfferCodeCreatePlan)
	registerRows(appAvailabilityRows)
	registerRows(territoryAvailabilitiesRows)
	registerSingleResourceRowsAdapter(territoryAvailabilitiesRows)
	registerRows(endAppAvailabilityPreOrderRows)
	registerRows(availabilityPlatformsResultRows)
	registerRows(availabilityRemoveFromSaleResultRows)
	registerRowsWithSingleResourceAdapter(appStoreVersionLocalizationsRows)
	registerRowsWithSingleResourceAdapter(betaAppLocalizationsRows)
	registerRowsWithSingleResourceAdapter(betaBuildLocalizationsRows)
	registerRows(appInfoLocalizationsRows)
	registerSingleResourceRowsAdapter(appInfoLocalizationsRows)
	registerRowsWithSingleResourceAdapter(appScreenshotSetsRows)
	registerRowsWithSingleResourceAdapter(appScreenshotsRows)
	registerRows(appScreenshotSetListResultRows)
	registerRowsWithSingleResourceAdapter(appPreviewSetsRows)
	registerRowsWithSingleResourceAdapter(appPreviewsRows)
	registerRowsWithSingleResourceAdapter(betaGroupsRows)
	registerRows(buildBetaGroupMembershipRows)
	registerRowsWithSingleResourceAdapter(betaTestersRows)
	registerRows(betaTesterDevicesRows)
	registerRowsWithSingleResourceAdapter(usersRows)
	registerRowsWithSingleResourceAdapter(actorsRows)
	registerRowsWithSingleResourceAdapter(devicesRows)
	registerRows(deviceLocalUDIDRows)
	registerDirect(renderScreenshotFrameBatchResult)
	registerDirect(func(v *DeviceURLRegistrationResult, render func([]string, [][]string)) error {
		h, r := deviceURLRegistrationSummaryRows(v)
		render(h, r)
		if len(v.Devices) > 0 {
			h, r = deviceURLRegistrationRows(v.Devices)
			render(h, r)
		}
		if len(v.Failures) > 0 {
			h, r = deviceURLRegistrationRows(v.Failures)
			render(h, r)
		}
		return nil
	})
	registerDirect(func(v *DeviceBatchRegistrationSummary, render func([]string, [][]string)) error {
		h, r := deviceBatchRegistrationSummaryRows(v)
		render(h, r)
		if len(v.Results) > 0 {
			ih, ir := deviceBatchRegistrationItemRows(v.Results)
			render(ih, ir)
		}
		return nil
	})
	registerRowsWithSingleResourceAdapter(userInvitationsRows)
	registerRows(userInvitationRevokeResultRows)
	registerRowsWithSingleResourceAdapter(betaAppReviewDetailsRows)
	registerRowsWithSingleResourceAdapter(betaAppReviewSubmissionsRows)
	registerRowsWithSingleResourceAdapter(buildBetaDetailsRows)
	registerRowsWithSingleToListAdapter[*BetaLicenseAgreementResponse](betaLicenseAgreementsRows)
	registerRows(buildBetaNotificationRows)
	registerRows(ageRatingDeclarationRows)
	registerRows(ageRatingAuditResultRows)
	registerRows(accessibilityDeclarationsRows)
	registerRows(accessibilityDeclarationRows)
	registerRows(appStoreReviewDetailRows)
	registerRows(reviewDetailsResultRows)
	registerRows(appStoreReviewAttachmentsRows)
	registerRows(appStoreReviewAttachmentRows)
	registerRows(appStoreReviewAttachmentReplaceRows)
	registerRows(appClipAppStoreReviewDetailRows)
	registerRows(routingAppCoverageRows)
	registerRows(appEncryptionDeclarationsRows)
	registerRows(appEncryptionDeclarationRows)
	registerRows(appEncryptionDeclarationDocumentRows)
	registerRows(betaRecruitmentCriterionOptionsRows)
	registerRows(betaRecruitmentCriteriaRows)
	registerRows(betaRecruitmentCompatibleBuildCheckRows)
	registerRows(betaGroupPublicLinkUsagesRows)
	registerRows(betaGroupTesterUsagesRows)
	registerRowsErr(betaBuildUsagesRows)
	registerRowsWithSingleResourceAdapter(sandboxTestersRows)
	registerRowsWithSingleResourceAdapter(bundleIDCapabilitiesRows)
	registerRows(localizationDownloadResultRows)
	registerRows(localizationUploadResultRows)
	registerRows(appInfoSetBatchResultRows)
	registerDirect(func(v *BuildUploadResult, render func([]string, [][]string)) error {
		h, r := buildUploadResultRows(v)
		render(h, r)
		if len(v.Operations) > 0 {
			oh, or := buildUploadOperationsRows(v.Operations)
			render(oh, or)
		}
		return nil
	})
	registerDirect(func(v *BuildExpireAllResult, render func([]string, [][]string)) error {
		h, r := buildExpireAllResultRows(v)
		render(h, r)
		if len(v.Failures) > 0 {
			fh, fr := buildExpireAllFailureRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerRows(appScreenshotListResultRows)
	registerRows(screenshotPlanValidationRows)
	registerDirect(matrixResultTables)
	registerRows(matrixCellResultRows)
	registerRows(matrixReviewResultRows)
	registerDirect(matrixReviewManifestTables)
	registerRows(screenshotSizesRows)
	registerDirect(screenshotCoverageTables)
	registerDirect(func(v *ScreenshotValidateListingResult, render func([]string, [][]string)) error {
		return ScreenshotValidateListingSections(v, func(_ string, headers []string, rows [][]string) { render(headers, rows) })
	})
	registerRows(appPreviewListResultRows)
	registerDirect(func(v *AppScreenshotUploadResult, render func([]string, [][]string)) error {
		h, r := appScreenshotUploadResultMainRows(v)
		render(h, r)
		if len(v.Results) > 0 {
			ih, ir := assetUploadResultItemRows(v.Results)
			render(ih, ir)
		}
		if len(v.Failures) > 0 {
			fh, fr := assetUploadFailureItemRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerDirect(func(v *AppScreenshotFanoutUploadResult, render func([]string, [][]string)) error {
		h, r := appScreenshotFanoutUploadResultMainRows(v)
		render(h, r)
		if len(v.Localizations) > 0 {
			lh, lr := appScreenshotFanoutUploadLocalizationRows(v)
			render(lh, lr)
			ih, ir := appScreenshotFanoutUploadResultItemRows(v)
			render(ih, ir)
			fh, fr := appScreenshotFanoutUploadFailureRows(v)
			if len(fr) > 0 {
				render(fh, fr)
			}
		}
		return nil
	})
	registerDirect(func(v *AppPreviewUploadResult, render func([]string, [][]string)) error {
		h, r := appPreviewUploadResultMainRows(v)
		render(h, r)
		if len(v.Results) > 0 {
			ih, ir := assetUploadResultItemRows(v.Results)
			render(ih, ir)
		}
		if len(v.Failures) > 0 {
			fh, fr := assetUploadFailureItemRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerDirect(appPreviewFanoutUploadResultTables)
	registerDirect(func(v *CustomProductPageScreenshotUploadResult, render func([]string, [][]string)) error {
		h, r := customProductPageScreenshotUploadResultMainRows(v)
		render(h, r)
		if len(v.Results) > 0 {
			ih, ir := assetUploadResultItemRows(v.Results)
			render(ih, ir)
		}
		return nil
	})
	registerDirect(func(v *ExperimentTreatmentLocalizationScreenshotUploadResult, render func([]string, [][]string)) error {
		h, r := experimentTreatmentLocalizationScreenshotUploadResultMainRows(v)
		render(h, r)
		if len(v.Results) > 0 {
			ih, ir := assetUploadResultItemRows(v.Results)
			render(ih, ir)
		}
		return nil
	})
	registerDirect(func(v *CustomProductPagePreviewUploadResult, render func([]string, [][]string)) error {
		h, r := customProductPagePreviewUploadResultMainRows(v)
		render(h, r)
		if len(v.Results) > 0 {
			ih, ir := assetUploadResultItemRows(v.Results)
			render(ih, ir)
		}
		if len(v.Failures) > 0 {
			fh, fr := assetUploadFailureItemRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerDirect(func(v *ExperimentTreatmentLocalizationPreviewUploadResult, render func([]string, [][]string)) error {
		h, r := experimentTreatmentLocalizationPreviewUploadResultMainRows(v)
		render(h, r)
		if len(v.Results) > 0 {
			ih, ir := assetUploadResultItemRows(v.Results)
			render(ih, ir)
		}
		if len(v.Failures) > 0 {
			fh, fr := assetUploadFailureItemRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerRows(appClipAdvancedExperienceImageUploadResultRows)
	registerRows(appClipHeaderImageUploadResultRows)
	registerRows(assetDeleteResultRows)
	registerRows(screenshotDeleteResultRows)
	registerRows(screenshotsDeleteResultRows)
	registerRows(appClipAdvancedExperienceRemoveResultRows)
	registerRows(testNotesSaveResultRows)
	registerRows(testNotesCopyResultRows)
	registerDirect(func(v *TestFlightPublishResult, render func([]string, [][]string)) error {
		h, r := testFlightPublishResultRows(v)
		render(h, r)
		if v.Archive != nil {
			ah, ar := publishArchiveStageRows(v.Archive)
			render(ah, ar)
		}
		if v.Export != nil {
			eh, er := publishExportStageRows(v.Export)
			render(eh, er)
		}
		return nil
	})
	registerDirect(func(v *AppStorePublishResult, render func([]string, [][]string)) error {
		h, r := appStorePublishResultRows(v)
		render(h, r)
		if v.Archive != nil {
			ah, ar := publishArchiveStageRows(v.Archive)
			render(ah, ar)
		}
		if v.Export != nil {
			eh, er := publishExportStageRows(v.Export)
			render(eh, er)
		}
		if len(v.Plan) > 0 {
			ph, pr := publishPlanRows(v.Plan)
			render(ph, pr)
		}
		if len(v.Steps) > 0 {
			sh, sr := publishStepRows(v.Steps)
			render(sh, sr)
		}
		return nil
	})
	registerRows(salesReportResultRows)
	registerRows(salesReportRangeResultRows)
	registerRows(financeReportResultRows)
	registerRows(financeRegionsRows)
	registerRows(analyticsReportRequestResultRows)
	registerRows(analyticsReportRequestReuseResultRows)
	registerRows(analyticsReportRequestDeleteResultRows)
	registerRowsWithSingleToListAdapter[*AnalyticsReportRequestResponse](analyticsReportRequestsRows)
	registerRows(analyticsReportDownloadResultRows)
	registerRows(analyticsReportInstanceDownloadResultRows)
	registerRows(analyticsReportResolvedDownloadResultRows)
	registerRows(analyticsReportGetResultRows)
	registerRowsWithSingleToListAdapter[*AnalyticsReportResponse](analyticsReportsRows)
	registerRowsWithSingleToListAdapter[*AnalyticsReportInstanceResponse](analyticsReportInstancesRows)
	registerRowsWithSingleToListAdapter[*AnalyticsReportSegmentResponse](analyticsReportSegmentsRows)
	registerRows(appStoreVersionSubmissionRows)
	registerRows(appStoreVersionSubmissionCreateRows)
	registerRows(appStoreVersionSubmissionStatusRows)
	registerRows(appStoreVersionSubmissionCancelRows)
	registerRows(appStoreVersionDetailRows)
	registerRows(appStoreVersionAttachBuildRows)
	registerRowsWithSingleToListAdapter[*ReviewSubmissionResponse](reviewSubmissionsRows)
	registerRowsWithSingleToListAdapter[*ReviewSubmissionItemResponse](reviewSubmissionItemsRows)
	registerRows(appStoreVersionReleaseRequestRows)
	registerRows(appStoreVersionRatingResetCreateRows)
	registerRows(appStoreVersionRatingResetDeleteRows)
	registerRows(appStoreVersionPromotionCreateRows)
	registerRows(appStoreVersionPhasedReleaseRows)
	registerRows(appStoreVersionPhasedReleaseDeleteResultRows)
	registerRows(phasedReleaseGuardResultRows)
	registerRows(buildBetaGroupsUpdateRows)
	registerRows(buildIndividualTestersUpdateRows)
	registerRows(appEventSubmissionResultRows)
	registerRowsWithSingleResourceAdapter(gameCenterAchievementsRows)
	registerRowsWithSingleResourceAdapter(gameCenterAchievementVersionsRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardsRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardVersionsRows)
	registerRowsWithSingleResourceAdapter(gameCenterScoreModerationsRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardSetsRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardSetVersionsRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardLocalizationsRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardReleasesRows)
	registerRows(gameCenterLeaderboardEntrySubmissionRows)
	registerRows(gameCenterPlayerAchievementSubmissionRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardSetReleasesRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardSetLocalizationsRows)
	registerRowsWithSingleResourceAdapter(gameCenterLeaderboardSetMemberLocalizationsRows)
	registerRows(gameCenterLeaderboardSetMembersUpdateResultRows)
	registerRowsWithSingleResourceAdapter(gameCenterAchievementReleasesRows)
	registerRowsWithSingleResourceAdapter(gameCenterAchievementLocalizationsRows)
	registerRows(gameCenterLeaderboardImageUploadResultRows)
	registerRows(gameCenterAchievementImageUploadResultRows)
	registerRows(gameCenterLeaderboardSetImageUploadResultRows)
	registerRows(gameCenterAchievementImageRows)
	registerRows(gameCenterLeaderboardImageRows)
	registerRows(gameCenterLeaderboardSetImageRows)
	registerRowsWithSingleResourceAdapter(gameCenterChallengesRows)
	registerRowsWithSingleResourceAdapter(gameCenterChallengeVersionsRows)
	registerRowsWithSingleResourceAdapter(gameCenterChallengeLocalizationsRows)
	registerRowsWithSingleResourceAdapter(gameCenterChallengeImagesRows)
	registerRows(func(resp *GameCenterChallengeVersionDefaultImageResponse) ([]string, [][]string) {
		list := &GameCenterChallengeImagesResponse{}
		if resp != nil && resp.Data != nil {
			list.Data = []Resource[GameCenterChallengeImageAttributes]{*resp.Data}
		}
		return gameCenterChallengeImagesRows(list)
	})
	registerRows(gameCenterChallengeImageUploadResultRows)
	registerRowsWithSingleResourceAdapter(gameCenterChallengeReleasesRows)
	registerRowsWithSingleResourceAdapter(gameCenterActivitiesRows)
	registerRowsWithSingleResourceAdapter(gameCenterActivityVersionsRows)
	registerRowsWithSingleResourceAdapter(gameCenterActivityLocalizationsRows)
	registerRowsWithSingleResourceAdapter(gameCenterActivityImagesRows)
	registerRows(func(resp *GameCenterActivityVersionDefaultImageResponse) ([]string, [][]string) {
		list := &GameCenterActivityImagesResponse{}
		if resp != nil && resp.Data != nil {
			list.Data = []Resource[GameCenterActivityImageAttributes]{*resp.Data}
		}
		return gameCenterActivityImagesRows(list)
	})
	registerRows(gameCenterActivityImageUploadResultRows)
	registerRowsWithSingleResourceAdapter(gameCenterActivityReleasesRows)
	registerRowsWithSingleResourceAdapter(gameCenterGroupsRows)
	registerRowsWithSingleResourceAdapter(gameCenterAppVersionsRows)
	registerRows(gameCenterEnabledVersionsRows)
	registerRowsWithSingleResourceAdapter(gameCenterDetailsRows)
	registerRowsWithSingleResourceAdapter(gameCenterDetailPlayersRows)
	registerRowsWithSingleResourceAdapter(gameCenterMatchmakingQueuesRows)
	registerRowsWithSingleResourceAdapter(gameCenterMatchmakingRuleSetsRows)
	registerRowsWithSingleResourceAdapter(gameCenterMatchmakingRulesRows)
	registerRowsWithSingleResourceAdapter(gameCenterMatchmakingTeamsRows)
	registerRows(gameCenterMetricsRows)
	registerRows(gameCenterMatchmakingRuleSetTestRows)
	registerRows(betaTesterDeleteResultRows)
	registerRows(betaTesterGroupsUpdateResultRows)
	registerRows(betaGroupTestersUpdateResultRows)
	registerRows(betaTesterAppsUpdateResultRows)
	registerRows(betaTesterBuildsUpdateResultRows)
	registerRows(appBetaTestersUpdateResultRows)
	registerRows(betaTesterInvitationResultRows)
	registerRows(betaTestersExportSummaryRows)
	registerDirect(func(v *BetaTestersImportSummary, render func([]string, [][]string)) error {
		h, r := betaTestersImportSummaryRows(v)
		render(h, r)
		if len(v.Groups) > 0 {
			gh, gr := betaTestersImportGroupRows(v.Groups)
			render(gh, gr)
		}
		if len(v.Failures) > 0 {
			fh, fr := betaTestersImportFailureRows(v.Failures)
			render(fh, fr)
		}
		return nil
	})
	registerDirect(betaTesterUsagesPageTables)
	registerRows(testFlightSyncSummaryRows)
	registerRows(appPromotedPurchasesLinkResultRows)
	registerRows(sandboxTesterClearHistoryResultRows)
	registerRows(webhookPingRows)
	registerRows(certificateRevokeResultRows)
	registerRows(certificateExportResultRows)
	registerRows(endUserLicenseAgreementRows)
	registerRows(profileDownloadResultRows)
	registerRows(profilesDownloadAllResultRows)
	registerRows(signingFetchResultRows)
	registerDirect(signingFetchBatchResultRender)
	registerDirect(capabilityReconcilePlanTables)
	registerDirectTo(signingSyncTables)
	registerRows(signingSyncNukeRows)
	registerRows(signingSyncImportRows)
	registerDirect(signingCheckTables)
	registerRows(signingKeychainInstallRows)
	registerRows(signingKeychainActionRows)
	registerRows(signingKeychainListRows)
	registerRows(xcodeTestResultRows)
	registerRows(xcodeSigningPlanOutputRows)
	registerRows(xcodeSigningApplyOutputRows)
	registerRows(xcodeCloudRunResultRows)
	registerRows(xcodeCloudStatusResultRows)
	registerDirect(xcodeCloudDoctorResultTables)
	registerRows(xcodeToolchainDoctorResultRows)
	registerRowsWithSingleToListAdapter[*CiProductResponse](ciProductsRows)
	registerRowsWithSingleToListAdapter[*CiWorkflowResponse](ciWorkflowsRows)
	registerRowsWithSingleToListAdapter[*ScmProviderResponse](scmProvidersRows)
	registerRows(scmRepositoriesRows)
	registerRowsWithSingleToListAdapter[*ScmGitReferenceResponse](scmGitReferencesRows)
	registerRowsWithSingleToListAdapter[*ScmPullRequestResponse](scmPullRequestsRows)
	registerRowsWithSingleToListAdapter[*CiBuildRunResponse](ciBuildRunsRows)
	registerRowsWithSingleToListAdapter[*CiBuildActionResponse](ciBuildActionsRows)
	registerRowsWithSingleToListAdapter[*CiMacOsVersionResponse](ciMacOsVersionsRows)
	registerRowsWithSingleToListAdapter[*CiXcodeVersionResponse](ciXcodeVersionsRows)
	registerRowsWithSingleToListAdapter[*CiArtifactResponse](ciArtifactsRows)
	registerRowsWithSingleToListAdapter[*CiTestResultResponse](ciTestResultsRows)
	registerRowsWithSingleToListAdapter[*CiIssueResponse](ciIssuesRows)
	registerRows(ciArtifactDownloadResultRows)
	registerRows(customerReviewResponseRows)
	registerRows(appEncryptionDeclarationBuildsUpdateResultRows)
	registerRowsWithSingleResourceAdapter(androidToIosAppMappingDetailsRows)
	registerRows(customPageScreenshotPlanRows)
	registerRowsWithSingleResourceAdapter(appCustomProductPagesRows)
	registerRowsWithSingleResourceAdapter(appCustomProductPageVersionsRows)
	registerRowsWithSingleResourceAdapter(appCustomProductPageLocalizationsRows)
	registerRows(appKeywordsRows)
	registerRowsWithSingleResourceAdapter(appStoreVersionExperimentsRows)
	registerRowsWithSingleResourceAdapter(appStoreVersionExperimentsV2Rows)
	registerRowsWithSingleResourceAdapter(appStoreVersionExperimentTreatmentsRows)
	registerRowsWithSingleResourceAdapter(appStoreVersionExperimentTreatmentLocalizationsRows)
	registerRowsErr(perfPowerMetricsRows)
	registerRowsErr(performanceOverviewRows)
	registerRows(diagnosticSignaturesRows)
	registerRowsErr(diagnosticLogsRows)
	registerRows(performanceDownloadResultRows)
	registerRows(notarySubmissionStatusRows)
	registerRows(notarySubmissionsListRows)
	registerRows(notarySubmissionLogsRows)
	registerRows(notarizationLogDownloadResultRows)
}
