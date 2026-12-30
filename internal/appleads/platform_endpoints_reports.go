package appleads

import (
	"fmt"
	"strings"
	"time"
)

// Starter payloads mirror the worked request examples in Apple's Platform API
// documentation so command help offers a valid body without external docs.
const (
	appsReportMembers = `  "timeRange": {"start": "2025-01-01", "end": "2025-01-31", "timeZone": "ORTZ", "granularity": "DAILY"},
  "fields": ["impressions", "taps", "localSpend"],
  "groupBy": ["countryOrRegion"],
  "pagination": {"offset": 0, "pageSize": 20}`
	appsReportStarterPayload = `{
` + appsReportMembers + `
}`
	scopedAppsReportStarterPayload = `{
  "filters": [{"field": "campaignId", "operator": "EQUALS", "value": ["CAMPAIGN_ID"]}],
` + appsReportMembers + `
}`
	brandsReportStarterPayload = `{
  "timeRange": {"start": "2025-01-01", "end": "2025-01-10", "timeZone": "ORTZ", "granularity": "DAILY"},
  "fields": ["campaignId", "impressions", "taps", "localSpend"],
  "groupBy": ["deviceClass"],
  "options": {"includeRows": ["GRAND_TOTAL"]},
  "pagination": {"offset": 0, "pageSize": 20}
}`
	impressionShareStarterPayload = `{
  "filters": [
    {"field": "promotedObjectId", "operator": "IN", "value": ["123456789"]}
  ],
  "options": {"impressionShareReportType": "FIRST_SLOT"},
  "timeRange": {"start": "%s", "end": "%s", "timeZone": "UTC", "granularity": "DAILY"},
  "pagination": {"offset": 0, "pageSize": 20}
}`
	searchTermPopularityStarterPayload = `{
  "timeRange": {"start": "%s", "end": "%s", "timeZone": "UTC", "granularity": "WEEKLY_SUN_SAT"},
  "filters": [
    {"field": "countryOrRegion", "operator": "EQUALS", "value": "US"}
  ],
  "sorting": [{"field": "rankInGenre", "sortOrder": "ASC"}],
  "pagination": {"offset": 0, "pageSize": 20}
}`
	lowVolumeSearchTermsStarterPayload = `{
  "fields": ["taps", "ttr", "tapInstalls", "tapInstallRate", "cpt", "tapInstallCPI"],
  "filters": [
    {"field": "promotedObjectId", "operator": "IN", "value": ["123456789"]}
  ],
  "timeRange": {"start": "%s", "end": "%s", "timeZone": "UTC", "granularity": "WEEKLY_SUN_SAT"},
  "pagination": {"offset": 0, "pageSize": 20}
}`
	changeHistoryStarterPayload = `{
  "filters": [
    {"field": "eventTime", "operator": "BETWEEN", "value": ["%s", "%s"]},
    {"field": "entityType", "operator": "IN", "value": ["Campaign", "AdGroup"]}
  ],
  "pagination": {"offset": 0, "pageSize": 20}
}`
	suggestionSearchPayload = `{
  "filters": [
    {"field": "queryType", "operator": "EQUALS", "value": ["SEARCH"]},
    {"field": "%s", "operator": "LIKE", "value": ["music"]}
  ]
}`
	recommendationQueryStarterPayload = `{
  "filters": [
    {"field": "promotedObjectId", "operator": "EQUALS", "value": ["123456"]},
    {"field": "promotedObjectType", "operator": "EQUALS", "value": ["APPSTORE_APP"]}
  ],
  "pagination": {"offset": 0, "pageSize": 20}
}`
	targetCpaSuggestionStarterPayload = `{
  "filters": [
    {"field": "promotedObjectId", "operator": "EQUALS", "value": ["123456"]},
    {"field": "promotedObjectType", "operator": "EQUALS", "value": ["APPSTORE_APP"]}
  ]
}`
	dailyBudgetApplyStarterPayload = `[
  {
    "id": "RECOMMENDATION_ID",
    "appliedDailyBudget": {"amount": "500.00", "currency": "USD"},
    "promotedObjectId": "123456",
    "promotedObjectType": "APPSTORE_APP"
  }
]`
	dailyBudgetDismissStarterPayload = `[
  {
    "id": "RECOMMENDATION_ID",
    "promotedObjectId": "123456",
    "promotedObjectType": "APPSTORE_APP"
  }
]`
	targetCpaApplyStarterPayload = `[
  {
    "id": "RECOMMENDATION_ID",
    "appliedTargetCPA": {"amount": "5.00", "currency": "USD"},
    "promotedObjectId": "123456",
    "promotedObjectType": "APPSTORE_APP"
  }
]`
	targetCpaDismissStarterPayload = `[
  {
    "id": "RECOMMENDATION_ID",
    "promotedObjectId": "123456",
    "promotedObjectType": "APPSTORE_APP"
  }
]`
)

// AppReportGroupBy returns the groupBy dimensions Apple documents for an app
// report, or nil for any other endpoint.
func AppReportGroupBy(specName string) []string {
	switch specName {
	case "platform-get-app-campaign-reports", "platform-get-app-ad-group-reports":
		return []string{"deviceClass", "ageRange", "gender", "countryCode", "adminArea", "locality", "countryOrRegion"}
	case "platform-get-app-ad-reports":
		return []string{"countryOrRegion"}
	case "platform-get-app-keyword-reports", "platform-get-app-search-term-reports":
		return []string{"deviceClass", "countryOrRegion"}
	}
	return nil
}

func appReportTimeRangeHint(specName string) string {
	hint := "timeZone is ORTZ or UTC. granularity is HOURLY (at most 7 days), DAILY (at most 90 days), WEEKLY (at least 14 days), or MONTHLY (at least 90 days or three calendar months); omit it for a single day."
	switch specName {
	case "platform-get-app-ad-reports":
		return strings.Replace(hint, "HOURLY (at most 7 days), ", "", 1)
	case "platform-get-app-search-term-reports":
		hint = strings.Replace(hint, "HOURLY (at most 7 days), ", "", 1)
		return strings.Replace(hint, "ORTZ or UTC", "ORTZ", 1) + " Sorting by id or creationTime is not supported."
	}
	return hint
}

// Apple keeps insights and change history for a limited time, so their starter
// payloads use recent dates.
var starterNow = time.Now

// latestReportedWeek returns the newest Sunday-to-Saturday week with search term
// popularity data, which Apple generates on the following Monday at 07:00 UTC.
func latestReportedWeek() (start, end string) {
	const publishedAfterSaturdayStarts = 55 * time.Hour
	latest := starterNow().UTC().Add(-publishedAfterSaturdayStarts)
	saturday := latest.AddDate(0, 0, -((int(latest.Weekday()) + 1) % 7))
	return saturday.AddDate(0, 0, -6).Format(time.DateOnly), saturday.Format(time.DateOnly)
}

// platformReportsOptimizationEndpointSpecs returns the Platform API v1
// reporting, insights, recommendations, suggestions, and change-history
// surface. Reporting request pagination remains in the JSON body, so these
// commands deliberately preserve Apple's raw response envelopes instead of
// exposing the query-string --paginate behavior used by GET collection endpoints.
func platformReportsOptimizationEndpointSpecs() []EndpointSpec {
	platform := func(name, path string, commandPath []string, bodyKind BodyKind, bodyType, responseType string) EndpointSpec {
		return EndpointSpec{
			Name:         name,
			Method:       "POST",
			Path:         path,
			Version:      APIVersionPlatformV1,
			Context:      ContextAdAccount,
			CommandPath:  append([]string(nil), commandPath...),
			BodyKind:     bodyKind,
			BodyType:     bodyType,
			ResponseType: responseType,
			RetrySafe:    strings.HasSuffix(path, "/query"),
		}
	}
	riskConfirm := func(spec EndpointSpec) EndpointSpec {
		spec.RiskConfirm = true
		return spec
	}

	specs := []EndpointSpec{
		platform("platform-get-app-ad-group-reports", "v1/reports/apps/adgroups/query", []string{"reports", "apps", "ad-groups"}, BodyObject, "AppsReportingRequest", "AppsAdGroupReportResponse"),
		platform("platform-get-app-ad-reports", "v1/reports/apps/ads/query", []string{"reports", "apps", "ads"}, BodyObject, "AppsReportingRequest", "AppsAdReportResponse"),
		platform("platform-get-app-campaign-reports", "v1/reports/apps/campaigns/query", []string{"reports", "apps", "campaigns"}, BodyObject, "AppsReportingRequest", "AppsCampaignReportResponse"),
		platform("platform-get-app-keyword-reports", "v1/reports/apps/keywords/query", []string{"reports", "apps", "keywords"}, BodyObject, "AppsReportingRequest", "AppsKeywordReportResponse"),
		platform("platform-get-app-search-term-reports", "v1/reports/apps/searchterms/query", []string{"reports", "apps", "search-terms"}, BodyObject, "AppsReportingRequest", "AppsSearchTermReportResponse"),

		platform("platform-get-brand-ad-group-reports", "v1/reports/business-brands/adgroups/query", []string{"reports", "brands", "ad-groups"}, BodyObject, "BrandsReportingRequest", "BrandsAdGroupReportResponse"),
		platform("platform-get-brand-ad-reports", "v1/reports/business-brands/ads/query", []string{"reports", "brands", "ads"}, BodyObject, "BrandsReportingRequest", "BrandsAdReportResponse"),
		platform("platform-get-brand-campaign-reports", "v1/reports/business-brands/campaigns/query", []string{"reports", "brands", "campaigns"}, BodyObject, "BrandsReportingRequest", "BrandsCampaignReportResponse"),
		platform("platform-get-brand-keyword-reports", "v1/reports/business-brands/keywords/query", []string{"reports", "brands", "keywords"}, BodyObject, "BrandsReportingRequest", "BrandsKeywordReportResponse"),
		platform("platform-get-brand-search-term-reports", "v1/reports/business-brands/searchterms/query", []string{"reports", "brands", "search-terms"}, BodyObject, "BrandsReportingRequest", "BrandsSearchTermReportResponse"),

		platform("platform-query-app-impression-share-data", "v1/insights/apps/impression-share/query", []string{"insights", "impression-share", "find"}, BodyObject, "ImpressionShareQueryRequest", "ImpressionShareQueryResponse"),
		platform("platform-query-app-search-term-popularity-data", "v1/insights/apps/search-term-popularity/query", []string{"insights", "search-term-popularity", "find"}, BodyObject, "SearchTermPopularityQueryRequest", "SearchTermPopularityQueryResponse"),
		platform("platform-query-app-low-volume-search-term-data", "v1/insights/apps/searchterm-low-volume/query", []string{"insights", "low-volume-search-terms", "find"}, BodyObject, "LowVolumeSearchTermQueryRequest", "LowVolumeSearchTermQueryResponse"),

		riskConfirm(platform("platform-apply-daily-budget-recommendations", "v1/recommendations/daily-budgets/apply", []string{"recommendations", "daily-budgets", "apply"}, BodyArray, "[ApplyDailyCapRecommendation]", "RecommendationApplyDailyBudgetResponse")),
		riskConfirm(platform("platform-dismiss-daily-budget-recommendations", "v1/recommendations/daily-budgets/dismiss", []string{"recommendations", "daily-budgets", "dismiss"}, BodyArray, "[ApplyDailyCapRecommendation]", "RecommendationDismissDailyBudgetResponse")),
		platform("platform-query-daily-budget-recommendations", "v1/recommendations/daily-budgets/query", []string{"recommendations", "daily-budgets", "find"}, BodyObject, "RecommendationQueryRequest", "RecommendationQueryDailyBudgetResponse"),
		riskConfirm(platform("platform-apply-target-cpa-recommendations", "v1/recommendations/target-cpas/apply", []string{"recommendations", "target-cpas", "apply"}, BodyArray, "[ApplyTargetCpaRecommendation]", "RecommendationApplyTargetCpaResponse")),
		riskConfirm(platform("platform-dismiss-target-cpa-recommendations", "v1/recommendations/target-cpas/dismiss", []string{"recommendations", "target-cpas", "dismiss"}, BodyArray, "[ApplyTargetCpaRecommendation]", "RecommendationDismissTargetCpaResponse")),
		platform("platform-query-target-cpa-recommendations", "v1/recommendations/target-cpas/query", []string{"recommendations", "target-cpas", "find"}, BodyObject, "RecommendationQueryRequest", "RecommendationQueryTargetCpaResponse"),

		platform("platform-query-category-suggestions", "v1/suggestions/categories/query", []string{"suggestions", "categories", "find"}, BodyObject, "RecommendationQueryRequest", "RecommendationQueryCategorySuggestionResponse"),
		platform("platform-query-keyword-suggestions", "v1/suggestions/keywords/query", []string{"suggestions", "keywords", "find"}, BodyObject, "RecommendationQueryRequest", "RecommendationQueryKeywordSuggestionResponse"),
		platform("platform-query-phrase-suggestions", "v1/suggestions/phrases/query", []string{"suggestions", "phrases", "find"}, BodyObject, "RecommendationQueryRequest", "RecommendationQueryPhraseSuggestionResponse"),
		platform("platform-query-target-cpa-suggestion", "v1/suggestions/target-cpas/query", []string{"suggestions", "target-cpas", "find"}, BodyObject, "RecommendationQueryRequest", "RecommendationQueryTargetCpaSuggestionResponse"),

		platform("platform-query-change-history", "v1/change-history/query", []string{"change-history", "find"}, BodyObject, "AuditQuery", "AuditSummaryResponse"),
	}

	weekStart, weekEnd := latestReportedWeek()
	for index := range specs {
		spec := &specs[index]
		switch {
		case strings.HasPrefix(spec.Path, "v1/reports/"):
			spec.BodyFileExample = "report.json"
			spec.BodyHint = "Use nested timeRange {start,end,timeZone,granularity}; pagination is {offset,pageSize}, with pageSize max 5000. Put campaign and ad-group selectors in filters. EMPTY_METRICS cannot be combined with groupBy; brand reports support only GRAND_TOTAL."
			if spec.Name == "platform-get-app-search-term-reports" {
				spec.BodyHint = strings.Replace(spec.BodyHint, "EMPTY_METRICS cannot be combined with groupBy; brand reports support only GRAND_TOTAL.", "options.includeRows takes only GRAND_TOTAL.", 1)
			}
			if groups := AppReportGroupBy(spec.Name); groups != nil {
				spec.BodyHint += " groupBy takes " + strings.Join(groups, ", ") + ". " + appReportTimeRangeHint(spec.Name)
			}
			if strings.HasPrefix(spec.Path, "v1/reports/business-brands/") {
				spec.BodyExample = brandsReportStarterPayload
			} else if spec.Name == "platform-get-app-campaign-reports" {
				spec.BodyExample = appsReportStarterPayload
			} else {
				spec.BodyHint += " Replace CAMPAIGN_ID with a campaign ID from asc ads campaigns find."
				spec.BodyExample = scopedAppsReportStarterPayload
			}
		case spec.Name == "platform-query-app-impression-share-data":
			spec.BodyFileExample = "query.json"
			spec.BodyHint = "Required: a complete timeRange. Use UTC and DAILY (maximum 30 days) or WEEKLY_SUN_SAT (maximum 4 weeks, starting Sunday). promotedObjectId is optional and accepts only IN with an array of app IDs. impressionShareReportType is FIRST_SLOT or ALL_SLOTS; pageSize max 10000; at most 2 sort fields."
			spec.BodyExample = fmt.Sprintf(impressionShareStarterPayload, weekStart, weekEnd)
		case spec.Name == "platform-query-app-search-term-popularity-data":
			spec.BodyFileExample = "query.json"
			spec.BodyHint = "Required: timeRange. Use UTC and WEEKLY_SUN_SAT (the last 65 weeks) or MONTHLY (the last 15 months); pageSize max 5000; at most 2 sort fields. This endpoint uses sorting[].sortOrder with ASC or DESC."
			spec.BodyExample = fmt.Sprintf(searchTermPopularityStarterPayload, weekStart, weekEnd)
		case spec.Name == "platform-query-app-low-volume-search-term-data":
			spec.BodyFileExample = "query.json"
			spec.BodyHint = "Required: a promotedObjectId filter (EQUALS or IN) and a timeRange with start, end, and granularity WEEKLY_SUN_SAT in UTC. The range covers at most 28 days and starts at most 65 weeks ago; it returns the weeks whose Sunday falls inside it. Rows sort by impressions, highest first, unless sorting is set; pageSize max 5000; at most 2 sort fields."
			spec.BodyExample = fmt.Sprintf(lowVolumeSearchTermsStarterPayload, weekStart, weekEnd)
		case spec.Name == "platform-query-change-history":
			spec.BodyFileExample = "query.json"
			spec.BodyHint = "filters must include eventTime and entityType. eventTime takes BETWEEN with two dates, or GREATER_THAN or LESS_THAN with one, and reaches back at most 183 days. entityType takes EQUALS or IN with Campaign, AdGroup, Keyword, NegativeKeyword, Ad, Creative, LocationGroup, AdAccount, or Org. All other filters take only EQUALS or IN."
			spec.BodyExample = fmt.Sprintf(changeHistoryStarterPayload, weekStart, weekEnd)
		case strings.HasPrefix(spec.Path, "v1/suggestions/categories/") || strings.HasPrefix(spec.Path, "v1/suggestions/phrases/"):
			spec.BodyFileExample = "query.json"
			field := "category"
			if spec.Name == "platform-query-phrase-suggestions" {
				field = "phrase"
			}
			spec.BodyHint = fmt.Sprintf("Filters in --file need queryType EQUALS SUGGESTION with promotedObjectId and promotedObjectType, or queryType EQUALS SEARCH with a %s filter using IN or LIKE. Apple documents no other filters for this query, so it takes no country. Every filter value is an array. Sorting by popularity is not supported.", field)
			spec.BodyExample = fmt.Sprintf(suggestionSearchPayload, field)
		case spec.Name == "platform-query-target-cpa-suggestion":
			spec.BodyFileExample = "query.json"
			spec.BodyHint = "filters must include promotedObjectId and promotedObjectType APPSTORE_APP, with operator EQUALS. An optional countriesOrRegions filter uses operator IN. Every filter value is an array. The request takes only filters, without sorting or pagination."
			spec.BodyExample = targetCpaSuggestionStarterPayload
		case strings.HasPrefix(spec.Path, "v1/suggestions/") || (strings.HasPrefix(spec.Path, "v1/recommendations/") && strings.HasSuffix(spec.Path, "/query")):
			spec.BodyFileExample = "query.json"
			spec.BodyHint = "filters must include promotedObjectId and promotedObjectType, with operator EQUALS. Every filter value is an array. Pagination defaults to offset 0 and pageSize 20, with pageSize max 1000."
			if spec.Name == "platform-query-daily-budget-recommendations" {
				spec.BodyHint = strings.Replace(spec.BodyHint, "with operator EQUALS", "with operator EQUALS (promotedObjectId also takes IN)", 1)
			}
			if spec.Name == "platform-query-keyword-suggestions" {
				spec.BodyHint += " Optional filters are terms and countriesOrRegions, both with operator IN. Sorting by popularity is not supported."
			}
			spec.BodyExample = recommendationQueryStarterPayload
		case spec.RequiresConfirm || spec.RiskConfirm:
			spec.BodyFileExample = "recommendations.json"
			spec.BodyHint = "Pass a non-empty array built from a recommendation query response. Apply and dismiss operations require --confirm."
			switch spec.Path {
			case "v1/recommendations/daily-budgets/apply":
				spec.BodyExample = dailyBudgetApplyStarterPayload
			case "v1/recommendations/daily-budgets/dismiss":
				spec.BodyExample = dailyBudgetDismissStarterPayload
			case "v1/recommendations/target-cpas/apply":
				spec.BodyExample = targetCpaApplyStarterPayload
			case "v1/recommendations/target-cpas/dismiss":
				spec.BodyExample = targetCpaDismissStarterPayload
			}
		case spec.BodyKind != BodyNone:
			spec.BodyFileExample = "query.json"
		}
	}

	specs = append(specs, EndpointSpec{
		Name:         "platform-get-change-history-detail",
		Method:       "GET",
		Path:         "v1/change-history/{detailId}",
		Version:      APIVersionPlatformV1,
		Context:      ContextAdAccount,
		CommandPath:  []string{"change-history", "view"},
		ResponseType: "ChangeDetailsResponse",
		PathParams: []ParamSpec{
			{Name: "detailId", Flag: "detail-id", Type: ParamString, Required: true},
		},
		QueryParams: []ParamSpec{
			{Name: "limit", Flag: "limit", Type: ParamInt, Default: 100, Description: "Maximum field changes per page"},
			{Name: "offset", Flag: "offset", Type: ParamInt, Description: "Zero-based field-change offset"},
		},
		SupportsPaginate: true,
	})
	return specs
}
