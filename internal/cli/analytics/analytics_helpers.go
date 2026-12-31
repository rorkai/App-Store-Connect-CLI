package analytics

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

const analyticsMaxLimit = 200

var (
	uuidPattern               = &lazyregexp.Regexp{Expr: `^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`}
	salesReportVersionPattern = &lazyregexp.Regexp{Expr: `^[0-9]+_[0-9]+$`}
)

func normalizeSalesReportType(value string) (asc.SalesReportType, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	switch normalized {
	case string(asc.SalesReportTypeSales):
		return asc.SalesReportTypeSales, nil
	case string(asc.SalesReportTypePreOrder):
		return asc.SalesReportTypePreOrder, nil
	case string(asc.SalesReportTypeNewsstand):
		return asc.SalesReportTypeNewsstand, nil
	case string(asc.SalesReportTypeSubscription):
		return asc.SalesReportTypeSubscription, nil
	case string(asc.SalesReportTypeSubscriptionEvent):
		return asc.SalesReportTypeSubscriptionEvent, nil
	case string(asc.SalesReportTypeSubscriber):
		return asc.SalesReportTypeSubscriber, nil
	case string(asc.SalesReportTypeSubscriptionOfferCodeRedemption):
		return asc.SalesReportTypeSubscriptionOfferCodeRedemption, nil
	case string(asc.SalesReportTypeInstalls):
		return asc.SalesReportTypeInstalls, nil
	case string(asc.SalesReportTypeFirstAnnual):
		return asc.SalesReportTypeFirstAnnual, nil
	case string(asc.SalesReportTypeWinBackEligibility):
		return asc.SalesReportTypeWinBackEligibility, nil
	default:
		return "", fmt.Errorf("--type must be SALES, PRE_ORDER, NEWSSTAND, SUBSCRIPTION, SUBSCRIPTION_EVENT, SUBSCRIBER, SUBSCRIPTION_OFFER_CODE_REDEMPTION, INSTALLS, FIRST_ANNUAL, or WIN_BACK_ELIGIBILITY")
	}
}

func normalizeSalesReportSubType(value string) (asc.SalesReportSubType, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	switch normalized {
	case string(asc.SalesReportSubTypeSummary):
		return asc.SalesReportSubTypeSummary, nil
	case string(asc.SalesReportSubTypeDetailed):
		return asc.SalesReportSubTypeDetailed, nil
	case string(asc.SalesReportSubTypeSummaryInstallType):
		return asc.SalesReportSubTypeSummaryInstallType, nil
	case string(asc.SalesReportSubTypeSummaryTerritory):
		return asc.SalesReportSubTypeSummaryTerritory, nil
	case string(asc.SalesReportSubTypeSummaryChannel):
		return asc.SalesReportSubTypeSummaryChannel, nil
	default:
		return "", fmt.Errorf("--subtype must be SUMMARY, DETAILED, SUMMARY_INSTALL_TYPE, SUMMARY_TERRITORY, or SUMMARY_CHANNEL")
	}
}

func normalizeSalesReportFrequency(value string) (asc.SalesReportFrequency, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	switch normalized {
	case string(asc.SalesReportFrequencyDaily):
		return asc.SalesReportFrequencyDaily, nil
	case string(asc.SalesReportFrequencyWeekly):
		return asc.SalesReportFrequencyWeekly, nil
	case string(asc.SalesReportFrequencyMonthly):
		return asc.SalesReportFrequencyMonthly, nil
	case string(asc.SalesReportFrequencyYearly):
		return asc.SalesReportFrequencyYearly, nil
	default:
		return "", fmt.Errorf("--frequency must be DAILY, WEEKLY, MONTHLY, or YEARLY")
	}
}

func normalizeSalesReportVersion(value string, reportType asc.SalesReportType, reportSubType asc.SalesReportSubType, frequency asc.SalesReportFrequency) (asc.SalesReportVersion, error) {
	allowed, err := allowedSalesReportVersions(reportType, reportSubType, frequency)
	if err != nil {
		return "", err
	}
	normalized := asc.SalesReportVersion(strings.TrimSpace(value))
	if normalized == "" {
		return defaultSalesReportVersion(reportType, reportSubType, frequency), nil
	}
	if slices.Contains(allowed, normalized) {
		return normalized, nil
	}
	if !salesReportVersionPattern.MatchString(string(normalized)) {
		err = fmt.Errorf("--version must use major_minor format; allowed for --type %s --subtype %s --frequency %s: %s", reportType, reportSubType, frequency, joinSalesReportVersions(allowed))
	} else {
		err = fmt.Errorf("--version %s is not supported for --type %s --subtype %s --frequency %s; allowed: %s", normalized, reportType, reportSubType, frequency, joinSalesReportVersions(allowed))
	}
	return "", salesReportVersionError{error: err, allowed: allowed}
}

func defaultSalesReportVersion(reportType asc.SalesReportType, reportSubType asc.SalesReportSubType, frequency asc.SalesReportFrequency) asc.SalesReportVersion {
	if reportType == asc.SalesReportTypeSubscription {
		// Apple currently serves 1_4 in production even though the endpoint table
		// still lists 1_3. Preserve the live-verified default from PR #1842.
		return asc.SalesReportVersion1_4
	}
	versions, err := allowedSalesReportVersions(reportType, reportSubType, frequency)
	if err == nil && len(versions) > 0 {
		return versions[0]
	}
	return ""
}

func validateSalesReportTuple(reportType asc.SalesReportType, reportSubType asc.SalesReportSubType, frequency asc.SalesReportFrequency) error {
	_, err := allowedSalesReportVersions(reportType, reportSubType, frequency)
	return err
}

type salesReportCombination struct {
	reportType  asc.SalesReportType
	subType     asc.SalesReportSubType
	frequencies []asc.SalesReportFrequency
	versions    []asc.SalesReportVersion
}

// salesReportCombinations mirrors Apple's "Download sales and trends reports" table.
var salesReportCombinations = func() []salesReportCombination {
	daily := []asc.SalesReportFrequency{asc.SalesReportFrequencyDaily}
	monthly := []asc.SalesReportFrequency{asc.SalesReportFrequencyMonthly}
	yearly := []asc.SalesReportFrequency{asc.SalesReportFrequencyYearly}
	all := []asc.SalesReportFrequency{asc.SalesReportFrequencyDaily, asc.SalesReportFrequencyWeekly, asc.SalesReportFrequencyMonthly, asc.SalesReportFrequencyYearly}
	v1_0 := []asc.SalesReportVersion{asc.SalesReportVersion1_0}
	installsYearly := []asc.SalesReportVersion{asc.SalesReportVersion1_0, asc.SalesReportVersion1_1}
	return []salesReportCombination{
		{asc.SalesReportTypeFirstAnnual, asc.SalesReportSubTypeDetailed, daily, v1_0},
		{asc.SalesReportTypeFirstAnnual, asc.SalesReportSubTypeSummary, yearly, v1_0},
		{asc.SalesReportTypeInstalls, asc.SalesReportSubTypeSummaryChannel, yearly, installsYearly},
		{asc.SalesReportTypeInstalls, asc.SalesReportSubTypeSummaryInstallType, yearly, installsYearly},
		{asc.SalesReportTypeInstalls, asc.SalesReportSubTypeSummary, monthly, []asc.SalesReportVersion{asc.SalesReportVersion1_2}},
		{asc.SalesReportTypeInstalls, asc.SalesReportSubTypeSummaryTerritory, yearly, installsYearly},
		{asc.SalesReportTypeInstalls, asc.SalesReportSubTypeDetailed, monthly, []asc.SalesReportVersion{asc.SalesReportVersion1_2}},
		{asc.SalesReportTypeInstalls, asc.SalesReportSubTypeDetailed, yearly, installsYearly},
		{asc.SalesReportTypeNewsstand, asc.SalesReportSubTypeDetailed, []asc.SalesReportFrequency{asc.SalesReportFrequencyDaily, asc.SalesReportFrequencyWeekly}, v1_0},
		{asc.SalesReportTypePreOrder, asc.SalesReportSubTypeSummary, all, v1_0},
		{asc.SalesReportTypeSales, asc.SalesReportSubTypeSummary, all, v1_0},
		{asc.SalesReportTypeSubscriber, asc.SalesReportSubTypeDetailed, daily, []asc.SalesReportVersion{asc.SalesReportVersion1_3}},
		{asc.SalesReportTypeSubscription, asc.SalesReportSubTypeSummary, daily, []asc.SalesReportVersion{asc.SalesReportVersion1_3, asc.SalesReportVersion1_4}},
		{asc.SalesReportTypeSubscriptionEvent, asc.SalesReportSubTypeSummary, daily, []asc.SalesReportVersion{asc.SalesReportVersion1_3}},
		{asc.SalesReportTypeSubscriptionOfferCodeRedemption, asc.SalesReportSubTypeSummary, daily, v1_0},
		{asc.SalesReportTypeWinBackEligibility, asc.SalesReportSubTypeSummary, daily, v1_0},
	}
}()

func allowedSalesReportVersions(reportType asc.SalesReportType, reportSubType asc.SalesReportSubType, frequency asc.SalesReportFrequency) ([]asc.SalesReportVersion, error) {
	for _, combination := range salesReportCombinations {
		if combination.reportType == reportType && combination.subType == reportSubType && slices.Contains(combination.frequencies, frequency) {
			return combination.versions, nil
		}
	}
	return nil, fmt.Errorf("unsupported sales report combination: --type %s --subtype %s --frequency %s", reportType, reportSubType, frequency)
}

// unsupportedSalesReportFlag names the flag to change for an unsupported combination.
func unsupportedSalesReportFlag(reportType asc.SalesReportType, reportSubType asc.SalesReportSubType) string {
	for _, combination := range salesReportCombinations {
		if combination.reportType == reportType && combination.subType == reportSubType {
			return "--frequency"
		}
	}
	return "--subtype"
}

// salesReportTypeCombinations lists each supported subtype and its frequencies for a report type.
func salesReportTypeCombinations(reportType asc.SalesReportType) string {
	var subTypes []asc.SalesReportSubType
	frequencies := map[asc.SalesReportSubType][]string{}
	for _, combination := range salesReportCombinations {
		if combination.reportType != reportType {
			continue
		}
		if _, seen := frequencies[combination.subType]; !seen {
			subTypes = append(subTypes, combination.subType)
		}
		for _, frequency := range combination.frequencies {
			frequencies[combination.subType] = append(frequencies[combination.subType], string(frequency))
		}
	}
	parts := make([]string, 0, len(subTypes))
	for _, subType := range subTypes {
		parts = append(parts, fmt.Sprintf("%s (%s)", subType, strings.Join(frequencies[subType], ", ")))
	}
	return strings.Join(parts, ", ")
}

func salesReportCombinationsHelp() string {
	var lines []string
	var seen []asc.SalesReportType
	for _, combination := range salesReportCombinations {
		if slices.Contains(seen, combination.reportType) {
			continue
		}
		seen = append(seen, combination.reportType)
		lines = append(lines, fmt.Sprintf("  %s: %s", combination.reportType, salesReportTypeCombinations(combination.reportType)))
	}
	return "Supported combinations (--type: --subtype (--frequency)):\n" + strings.Join(lines, "\n")
}

func joinSalesReportVersions(versions []asc.SalesReportVersion) string {
	values := make([]string, 0, len(versions))
	for _, version := range versions {
		values = append(values, string(version))
	}
	return strings.Join(values, ", ")
}

func normalizeAnalyticsAccessType(value string) (asc.AnalyticsAccessType, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	switch normalized {
	case string(asc.AnalyticsAccessTypeOngoing):
		return asc.AnalyticsAccessTypeOngoing, nil
	case string(asc.AnalyticsAccessTypeOneTimeSnapshot):
		return asc.AnalyticsAccessTypeOneTimeSnapshot, nil
	default:
		return "", fmt.Errorf("--access-type must be ONGOING or ONE_TIME_SNAPSHOT")
	}
}

func validateAnalyticsRequestID(value string) error {
	if strings.TrimSpace(value) == "" {
		return &shared.MissingFlagError{Flag: "--request-id"}
	}
	if !uuidPattern.MatchString(strings.TrimSpace(value)) {
		return fmt.Errorf("--request-id must be a valid UUID")
	}
	return nil
}

func analyticsDownloadDefaultOutput(requestID, instanceID, segmentID string) string {
	prefix := fmt.Sprintf("analytics_report_%s_", strings.TrimSpace(requestID))
	instance := sanitizeAnalyticsFilenameComponent(instanceID)
	suffix := ".csv.gz"
	if segmentID = strings.TrimSpace(segmentID); segmentID != "" {
		digest := sha256.Sum256([]byte(segmentID))
		suffix = fmt.Sprintf("_segment_%x%s", digest[:16], suffix)
		const maxFilenameBytes = 255
		instance = instance[:min(len(instance), maxFilenameBytes-len(prefix)-len(suffix))]
	}
	return prefix + instance + suffix
}

func sanitizeAnalyticsFilenameComponent(value string) string {
	trimmed := strings.TrimSpace(value)
	var sanitized strings.Builder
	sanitized.Grow(len(trimmed))
	for _, r := range trimmed {
		isASCIIAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		switch {
		case isASCIIAlpha || isDigit || r == '.' || r == '-' || r == '_':
			sanitized.WriteRune(r)
		default:
			sanitized.WriteByte('_')
		}
	}

	result := strings.Trim(sanitized.String(), "._-")
	if result == "" {
		return "instance"
	}
	return result
}

type reportDateFormat struct {
	frequency asc.SalesReportFrequency
	format    string
	note      string
}

// salesReportDateFormats lists the --date formats normalizeReportDate accepts per frequency.
var salesReportDateFormats = []reportDateFormat{
	{asc.SalesReportFrequencyDaily, "YYYY-MM-DD", ""},
	{asc.SalesReportFrequencyWeekly, "YYYY-MM-DD", " (a Monday or Sunday)"},
	{asc.SalesReportFrequencyMonthly, "YYYY-MM or YYYY-MM-DD", ""},
	{asc.SalesReportFrequencyYearly, "YYYY or YYYY-MM-DD", ""},
}

// compareReportDateFormats lists the range boundary formats normalizeCompareRangeBoundary accepts per frequency.
var compareReportDateFormats = []reportDateFormat{
	{asc.SalesReportFrequencyDaily, "YYYY-MM-DD", ""},
	{asc.SalesReportFrequencyWeekly, "YYYY-MM-DD", " (a Monday or Sunday)"},
	{asc.SalesReportFrequencyMonthly, "YYYY-MM", ""},
	{asc.SalesReportFrequencyYearly, "YYYY", ""},
}

// reportDateError is an invalid report date flag with the recovery hint for its frequency.
type reportDateError struct {
	flag    string
	message string
	hint    string
}

func (e *reportDateError) Error() string { return e.message }

func reportDateFormatError(formats []reportDateFormat, flag string, frequency asc.SalesReportFrequency) error {
	for _, entry := range formats {
		if entry.frequency == frequency {
			return &reportDateError{
				flag:    flag,
				message: fmt.Sprintf("%s must be in %s format for %s reports", flag, entry.format, strings.ToLower(string(frequency))),
				hint:    fmt.Sprintf("Pass %s as %s%s for --frequency %s.", flag, entry.format, entry.note, frequency),
			}
		}
	}
	list := make([]string, 0, len(formats))
	for _, entry := range formats {
		list = append(list, fmt.Sprintf("%s for %s%s", entry.format, entry.frequency, entry.note))
	}
	joined := strings.Join(list, ", ")
	return &reportDateError{
		flag:    flag,
		message: flag + " must match --frequency: " + joined,
		hint:    "Pass " + flag + " formatted for --frequency: " + joined + ".",
	}
}

// normalizeWeeklyReportDate returns the Sunday that ends the Monday-to-Sunday
// week of a Monday or Sunday value, and names that week's dates otherwise.
func normalizeWeeklyReportDate(formats []reportDateFormat, flag, value string) (time.Time, error) {
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}, reportDateFormatError(formats, flag, asc.SalesReportFrequencyWeekly)
	}
	switch parsed.Weekday() {
	case time.Monday:
		return parsed.AddDate(0, 0, 6), nil
	case time.Sunday:
		return parsed, nil
	default:
		date := parsed.Format("2006-01-02")
		monday := parsed.AddDate(0, 0, int(time.Monday-parsed.Weekday())).Format("2006-01-02")
		sunday := parsed.AddDate(0, 0, int(7-parsed.Weekday())).Format("2006-01-02")
		return time.Time{}, &reportDateError{
			flag:    flag,
			message: fmt.Sprintf("%s %s is a %s; weekly reports use the week's Monday %s or its Sunday %s", flag, date, parsed.Weekday(), monday, sunday),
			hint:    fmt.Sprintf("Pass %s %s or %s for the Monday-to-Sunday week containing %s.", flag, monday, sunday, date),
		}
	}
}

func normalizeReportDate(value string, frequency asc.SalesReportFrequency) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if frequency == asc.SalesReportFrequencyDaily {
			return "", nil
		}
		return "", fmt.Errorf("--date is %w for %s reports", inputerror.ErrRequired, frequency)
	}
	switch frequency {
	case asc.SalesReportFrequencyMonthly:
		parsed, err := time.Parse("2006-01", trimmed)
		if err == nil {
			return parsed.Format("2006-01"), nil
		}
		parsed, err = time.Parse("2006-01-02", trimmed)
		if err != nil {
			return "", reportDateFormatError(salesReportDateFormats, "--date", frequency)
		}
		return parsed.Format("2006-01"), nil
	case asc.SalesReportFrequencyYearly:
		parsed, err := time.Parse("2006", trimmed)
		if err == nil {
			return parsed.Format("2006"), nil
		}
		parsed, err = time.Parse("2006-01-02", trimmed)
		if err != nil {
			return "", reportDateFormatError(salesReportDateFormats, "--date", frequency)
		}
		return parsed.Format("2006"), nil
	case asc.SalesReportFrequencyWeekly:
		weekEnd, err := normalizeWeeklyReportDate(salesReportDateFormats, "--date", trimmed)
		if err != nil {
			return "", err
		}
		return weekEnd.Format("2006-01-02"), nil
	default:
		parsed, err := time.Parse("2006-01-02", trimmed)
		if err != nil {
			return "", reportDateFormatError(salesReportDateFormats, "--date", frequency)
		}
		return parsed.Format("2006-01-02"), nil
	}
}

func normalizeAnalyticsProcessingDateFilter(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("--processing-date must be in YYYY-MM-DD format")
	}
	parsed, err := time.Parse("2006-01-02", trimmed)
	if err != nil {
		return "", fmt.Errorf("--processing-date must be in YYYY-MM-DD format")
	}
	return parsed.Format("2006-01-02"), nil
}

func normalizeAnalyticsGranularities(value string) ([]string, error) {
	parts := strings.Split(value, ",")
	seen := make(map[string]struct{}, len(parts))
	granularities := make([]string, 0, len(parts))
	for _, part := range parts {
		granularity := strings.ToUpper(strings.TrimSpace(part))
		if granularity == "" {
			return nil, fmt.Errorf("--granularity must be a comma-separated list of: DAILY, WEEKLY, MONTHLY")
		}
		switch granularity {
		case "DAILY", "WEEKLY", "MONTHLY":
		default:
			return nil, fmt.Errorf("--granularity must be a comma-separated list of: DAILY, WEEKLY, MONTHLY")
		}
		if _, exists := seen[granularity]; exists {
			continue
		}
		seen[granularity] = struct{}{}
		granularities = append(granularities, granularity)
	}
	return granularities, nil
}

func fetchAnalyticsReports(ctx context.Context, d *shared.Deps, client *asc.Client, requestID string, limit int, next string, paginate bool) ([]asc.Resource[asc.AnalyticsReportAttributes], asc.Links, error) {
	var reports []asc.Resource[asc.AnalyticsReportAttributes]
	links, err := visitAnalyticsReports(ctx, d, client, requestID, limit, next, paginate, func(report asc.Resource[asc.AnalyticsReportAttributes]) (bool, error) {
		reports = append(reports, report)
		return false, nil
	})
	if err != nil {
		return nil, asc.Links{}, err
	}
	return reports, links, nil
}

func findAnalyticsReportInstance(ctx context.Context, d *shared.Deps, client *asc.Client, requestID, instanceID string, limit int, next string, paginate bool, opts ...asc.AnalyticsReportInstancesOption) (asc.Resource[asc.AnalyticsReportAttributes], []asc.Resource[asc.AnalyticsReportInstanceAttributes], asc.Links, error) {
	var report asc.Resource[asc.AnalyticsReportAttributes]
	var instances []asc.Resource[asc.AnalyticsReportInstanceAttributes]
	links, err := visitAnalyticsReports(ctx, d, client, requestID, limit, next, paginate, func(candidate asc.Resource[asc.AnalyticsReportAttributes]) (bool, error) {
		matches, err := fetchAnalyticsReportInstancesMatchingID(ctx, d, client, candidate.ID, instanceID, opts...)
		if err != nil {
			return false, fmt.Errorf("failed to fetch instances: %w", err)
		}
		if len(matches) == 0 {
			return false, nil
		}
		report, instances = candidate, matches
		return true, nil
	})
	// A completed paginated search has no more matching results to fetch.
	if paginate && len(instances) > 0 {
		links.Next = ""
	}
	return report, instances, links, err
}

func visitAnalyticsReports(ctx context.Context, d *shared.Deps, client *asc.Client, requestID string, limit int, next string, paginate bool, visit func(asc.Resource[asc.AnalyticsReportAttributes]) (bool, error)) (asc.Links, error) {
	var links asc.Links
	var nextGuard asc.NextPageGuard

	if limit <= 0 {
		limit = analyticsMaxLimit
	}
	nextURL := strings.TrimSpace(next)
	firstPage := true
	for {
		var resp *asc.AnalyticsReportsResponse
		var err error
		if nextURL != "" {
			if nextGuard.Repeats(nextURL) {
				return asc.Links{}, fmt.Errorf("failed to fetch reports: detected repeated pagination URL")
			}
			resp, err = getAnalyticsReportsPage(ctx, d, client, requestID, asc.NextURL[asc.AnalyticsReportsOption](nextURL))
		} else {
			resp, err = getAnalyticsReportsPage(ctx, d, client, requestID, asc.Limit[asc.AnalyticsReportsOption](limit))
		}
		if err != nil {
			return asc.Links{}, fmt.Errorf("failed to fetch reports: %w", err)
		}
		if firstPage && nextURL != "" {
			links = resp.Links
		} else if links.Self == "" {
			links.Self = resp.Links.Self
		}
		links.Next = resp.Links.Next
		for _, report := range resp.Data {
			done, err := visit(report)
			if err != nil {
				return asc.Links{}, err
			}
			if done {
				return links, nil
			}
		}
		firstPage = false
		if !paginate || resp.Links.Next == "" {
			return links, nil
		}
		nextURL = resp.Links.Next
	}
}

func fetchAnalyticsReportInstances(ctx context.Context, d *shared.Deps, client *asc.Client, reportID string, opts ...asc.AnalyticsReportInstancesOption) ([]asc.Resource[asc.AnalyticsReportInstanceAttributes], error) {
	return fetchAnalyticsReportInstancesMatchingID(ctx, d, client, reportID, "", opts...)
}

// fetchAnalyticsReportInstancesMatchingID stops at an exact match when instanceID is set.
func fetchAnalyticsReportInstancesMatchingID(ctx context.Context, d *shared.Deps, client *asc.Client, reportID, instanceID string, opts ...asc.AnalyticsReportInstancesOption) ([]asc.Resource[asc.AnalyticsReportInstanceAttributes], error) {
	var (
		all       []asc.Resource[asc.AnalyticsReportInstanceAttributes]
		next      string
		nextGuard asc.NextPageGuard
	)
	for {
		var resp *asc.AnalyticsReportInstancesResponse
		var err error
		if next != "" {
			if nextGuard.Repeats(next) {
				return nil, fmt.Errorf("analytics view: detected repeated instance pagination URL")
			}
			resp, err = getAnalyticsReportInstancesPage(ctx, d, client, reportID, asc.NextURL[asc.AnalyticsReportInstancesOption](next))
		} else {
			firstPageOpts := make([]asc.AnalyticsReportInstancesOption, 0, len(opts)+1)
			firstPageOpts = append(firstPageOpts, asc.Limit[asc.AnalyticsReportInstancesOption](analyticsMaxLimit))
			firstPageOpts = append(firstPageOpts, opts...)
			resp, err = getAnalyticsReportInstancesPage(ctx, d, client, reportID, firstPageOpts...)
		}
		if err != nil {
			return nil, err
		}
		if instanceID == "" {
			all = append(all, resp.Data...)
		} else {
			for _, instance := range resp.Data {
				if instance.ID == instanceID {
					return []asc.Resource[asc.AnalyticsReportInstanceAttributes]{instance}, nil
				}
			}
		}
		if resp.Links.Next == "" {
			break
		}
		next = resp.Links.Next
	}
	return all, nil
}

func normalizeCompareDateRange(from, fromEnd string, freq asc.SalesReportFrequency, fromFlag, fromEndFlag string) (string, string, error) {
	from = strings.TrimSpace(from)
	fromEnd = strings.TrimSpace(fromEnd)
	if fromEnd == "" {
		fromEnd = from
	}

	start, startTime, err := normalizeCompareRangeBoundary(from, freq, fromFlag)
	if err != nil {
		return "", "", err
	}
	end, endTime, err := normalizeCompareRangeBoundary(fromEnd, freq, fromEndFlag)
	if err != nil {
		return "", "", err
	}
	if endTime.Before(startTime) {
		return "", "", fmt.Errorf("%s must not be before %s", fromEndFlag, fromFlag)
	}
	return start, end, nil
}

func normalizeCompareRangeBoundary(value string, freq asc.SalesReportFrequency, flagName string) (string, time.Time, error) {
	trimmed := strings.TrimSpace(value)
	switch freq {
	case asc.SalesReportFrequencyYearly:
		parsed, err := time.Parse("2006", trimmed)
		if err != nil {
			return "", time.Time{}, reportDateFormatError(compareReportDateFormats, flagName, freq)
		}
		return parsed.Format("2006"), parsed, nil

	case asc.SalesReportFrequencyMonthly:
		parsed, err := time.Parse("2006-01", trimmed)
		if err != nil {
			return "", time.Time{}, reportDateFormatError(compareReportDateFormats, flagName, freq)
		}
		return parsed.Format("2006-01"), parsed, nil

	case asc.SalesReportFrequencyWeekly:
		weekEnd, err := normalizeWeeklyReportDate(compareReportDateFormats, flagName, trimmed)
		if err != nil {
			return "", time.Time{}, err
		}
		return weekEnd.Format("2006-01-02"), weekEnd, nil

	default:
		parsed, err := time.Parse("2006-01-02", trimmed)
		if err != nil {
			return "", time.Time{}, reportDateFormatError(compareReportDateFormats, flagName, freq)
		}
		return parsed.Format("2006-01-02"), parsed, nil
	}
}

func generateReportDates(start, end string, freq asc.SalesReportFrequency) ([]string, error) {
	switch freq {
	case asc.SalesReportFrequencyYearly:
		s, err := time.Parse("2006", start)
		if err != nil {
			return nil, fmt.Errorf("invalid start year %q", start)
		}
		e, err := time.Parse("2006", end)
		if err != nil {
			return nil, fmt.Errorf("invalid end year %q", end)
		}
		var dates []string
		for cur := s; !cur.After(e); cur = cur.AddDate(1, 0, 0) {
			reportDate, normErr := normalizeReportDate(cur.Format("2006"), asc.SalesReportFrequencyYearly)
			if normErr != nil {
				return nil, normErr
			}
			dates = append(dates, reportDate)
		}
		return dates, nil

	case asc.SalesReportFrequencyMonthly:
		s, err := time.Parse("2006-01", start)
		if err != nil {
			return nil, fmt.Errorf("invalid start month %q", start)
		}
		e, err := time.Parse("2006-01", end)
		if err != nil {
			return nil, fmt.Errorf("invalid end month %q", end)
		}
		var dates []string
		for cur := s; !cur.After(e); cur = cur.AddDate(0, 1, 0) {
			reportDate, normErr := normalizeReportDate(cur.Format("2006-01"), asc.SalesReportFrequencyMonthly)
			if normErr != nil {
				return nil, normErr
			}
			dates = append(dates, reportDate)
		}
		return dates, nil

	case asc.SalesReportFrequencyWeekly:
		s, err := time.Parse("2006-01-02", start)
		if err != nil {
			return nil, fmt.Errorf("invalid start date %q", start)
		}
		e, err := time.Parse("2006-01-02", end)
		if err != nil {
			return nil, fmt.Errorf("invalid end date %q", end)
		}
		var dates []string
		for cur := s; !cur.After(e); cur = cur.AddDate(0, 0, 7) {
			reportDate, normErr := normalizeReportDate(cur.Format("2006-01-02"), asc.SalesReportFrequencyWeekly)
			if normErr != nil {
				return nil, normErr
			}
			dates = append(dates, reportDate)
		}
		return dates, nil

	default:
		s, err := time.Parse("2006-01-02", start)
		if err != nil {
			return nil, fmt.Errorf("invalid start date %q", start)
		}
		e, err := time.Parse("2006-01-02", end)
		if err != nil {
			return nil, fmt.Errorf("invalid end date %q", end)
		}
		var dates []string
		for cur := s; !cur.After(e); cur = cur.AddDate(0, 0, 1) {
			dates = append(dates, cur.Format("2006-01-02"))
		}
		return dates, nil
	}
}

func fetchAnalyticsReportSegments(ctx context.Context, d *shared.Deps, client *asc.Client, instanceID string) ([]asc.Resource[asc.AnalyticsReportSegmentAttributes], error) {
	return fetchAnalyticsReportSegmentsUntilMatch(ctx, d, client, instanceID, "")
}

// fetchAnalyticsReportSegmentsUntilMatch keeps the visited pages for ambiguity and
// not-ready handling, but stops paging once the requested segment has been seen.
func fetchAnalyticsReportSegmentsUntilMatch(ctx context.Context, d *shared.Deps, client *asc.Client, instanceID, segmentID string) ([]asc.Resource[asc.AnalyticsReportSegmentAttributes], error) {
	var (
		all       []asc.Resource[asc.AnalyticsReportSegmentAttributes]
		next      string
		nextGuard asc.NextPageGuard
	)
	for {
		var resp *asc.AnalyticsReportSegmentsResponse
		var err error
		if next != "" {
			if nextGuard.Repeats(next) {
				return nil, fmt.Errorf("analytics view: detected repeated segment pagination URL")
			}
			resp, err = getAnalyticsReportSegmentsPage(ctx, d, client, instanceID, asc.NextURL[asc.AnalyticsReportSegmentsOption](next))
		} else {
			resp, err = getAnalyticsReportSegmentsPage(ctx, d, client, instanceID, asc.Limit[asc.AnalyticsReportSegmentsOption](analyticsMaxLimit))
		}
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		if segmentID != "" && slices.ContainsFunc(resp.Data, func(segment asc.Resource[asc.AnalyticsReportSegmentAttributes]) bool {
			return segment.ID == segmentID
		}) {
			break
		}
		if resp.Links.Next == "" {
			break
		}
		next = resp.Links.Next
	}
	return all, nil
}

func getAnalyticsReportsPage(ctx context.Context, d *shared.Deps, client *asc.Client, requestID string, opts ...asc.AnalyticsReportsOption) (*asc.AnalyticsReportsResponse, error) {
	return shared.WaitOutRateLimit(ctx, func() (*asc.AnalyticsReportsResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return client.GetAnalyticsReports(requestCtx, requestID, opts...)
	})
}

func getAnalyticsReportInstancesPage(ctx context.Context, d *shared.Deps, client *asc.Client, reportID string, opts ...asc.AnalyticsReportInstancesOption) (*asc.AnalyticsReportInstancesResponse, error) {
	return shared.WaitOutRateLimit(ctx, func() (*asc.AnalyticsReportInstancesResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return client.GetAnalyticsReportInstances(requestCtx, reportID, opts...)
	})
}

func getAnalyticsReportSegmentsPage(ctx context.Context, d *shared.Deps, client *asc.Client, instanceID string, opts ...asc.AnalyticsReportSegmentsOption) (*asc.AnalyticsReportSegmentsResponse, error) {
	return shared.WaitOutRateLimit(ctx, func() (*asc.AnalyticsReportSegmentsResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return client.GetAnalyticsReportSegments(requestCtx, instanceID, opts...)
	})
}

func downloadAnalyticsReportToFile(ctx context.Context, d *shared.Deps, client *asc.Client, segment asc.AnalyticsReportSegmentAttributes, outputPath string) (int64, error) {
	return streamAnalyticsReport(ctx, d, client, strings.TrimSpace(segment.URL), func(reader io.Reader) (int64, error) {
		return d.WriteReportToFile(outputPath, newAnalyticsSegmentReader(reader, segment))
	})
}

func streamAnalyticsReport(ctx context.Context, d *shared.Deps, client *asc.Client, downloadURL string, write func(io.Reader) (int64, error)) (int64, error) {
	requestCtx, cancel := d.DownloadTimeout(ctx)
	defer cancel()

	written, err := asc.RetryDownload(requestCtx, downloadURL, func() (int64, error) {
		download, err := client.DownloadAnalyticsReport(requestCtx, downloadURL)
		if err != nil {
			return 0, fmt.Errorf("failed to download report: %w", err)
		}
		defer download.Body.Close()

		size, err := write(download.Body)
		if _, ok := errors.AsType[malformedAnalyticsDownload](err); ok {
			return 0, err
		}
		if err != nil {
			return 0, fmt.Errorf("failed to write report: %w", err)
		}
		return size, nil
	}, asc.ResolveRetryOptions())
	if _, ok := errors.AsType[*asc.UntrustedAnalyticsHostError](err); ok {
		return written, analyticsUpstreamFailure(err, "asc only downloads analytics reports from Apple's hosts, and App Store Connect returned a link on another host. Update asc; if this persists, report the host at https://github.com/rorkai/App-Store-Connect-CLI/issues.")
	}
	var status interface{ HTTPStatusCode() int }
	if errors.As(err, &status) {
		switch status.HTTPStatusCode() {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			return written, shared.WithRecoveryHints(analyticsLinkRefusedError{err}, analyticsLinkRefusedHint, analyticsLinkRefusedHint)
		}
	}
	return written, shared.WithDownloadTimeoutHint(ctx, requestCtx, err)
}

const analyticsLinkRefusedHint = "App Store Connect's report storage refused the segment download link, which can happen when the signed link expired during a long download; rerun the command to get fresh links."

// analyticsLinkRefusedError marks a segment download the report storage
// refused. Its signed link carries no App Store Connect credentials, so a 401
// or 403 does not mean the API key failed.
type analyticsLinkRefusedError struct{ error }

func (e analyticsLinkRefusedError) Unwrap() error { return e.error }

func (analyticsLinkRefusedError) SignedLinkRefused() bool { return true }

// analyticsSegmentIntegrityError reports a segment whose bytes do not match
// the size or checksum App Store Connect listed for it.
func analyticsSegmentIntegrityError(err error) error {
	return analyticsUpstreamFailure(err, "The segment download was incomplete or corrupted, so nothing was saved. Rerun the command to download it again.")
}

// analyticsUpstreamFailure types a download that App Store Connect's report
// data or link made unusable as a failed request rather than a CLI bug.
func analyticsUpstreamFailure(err error, hint shared.JSONHint) error {
	err = &shared.HintedError{Err: malformedAnalyticsDownload{err}, Hint: string(hint)}
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, hint), shared.DiagnosticRequestFailed, "")
}

type malformedAnalyticsDownload struct{ error }

func (e malformedAnalyticsDownload) Unwrap() error { return e.error }

func (malformedAnalyticsDownload) MalformedUpstreamResponse() bool { return true }

// analyticsNotFoundError classifies a report resource that does not exist for
// the requested lookup as not found while keeping the rendered message.
func analyticsNotFoundError(err error, parameter string) error {
	return shared.WithDiagnostic(shared.NewErrorWithCause(err, asc.ErrNotFound), shared.DiagnosticResourceNotFound, parameter)
}

// analyticsNotReadyError classifies report data that Apple has not produced
// yet as an expected state rather than a CLI failure.
func analyticsNotReadyError(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
}
