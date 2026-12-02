package asc

import (
	"strconv"
	"strings"
)

// StatusAllAppsReport is the account-wide result of asc status --all-apps.
type StatusAllAppsReport struct {
	AppCount     int            `json:"appCount"`
	Platform     string         `json:"platform,omitempty"`
	ReviewsSince string         `json:"reviewsSince,omitempty"`
	Apps         []StatusAppRow `json:"apps"`
}

// StatusAppRow summarizes one app on one platform. Errors lists the facets
// that could not be read; the other facets of the row remain valid.
type StatusAppRow struct {
	ID               string                     `json:"id"`
	Name             string                     `json:"name"`
	BundleID         string                     `json:"bundleId"`
	Platform         string                     `json:"platform,omitempty"`
	NextVersion      *StatusAppVersion          `json:"nextVersion,omitempty"`
	LiveVersion      *StatusAppVersion          `json:"liveVersion,omitempty"`
	LatestBuild      *StatusAppBuild            `json:"latestBuild,omitempty"`
	ReviewSubmission *StatusAppReviewSubmission `json:"reviewSubmission,omitempty"`
	LowStarReviews   *StatusAppLowStarReviews   `json:"lowStarReviews,omitempty"`
	Errors           []StatusAppFacetError      `json:"errors,omitempty"`
}

// StatusAppVersion is an App Store version and its state.
type StatusAppVersion struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	State    string `json:"state"`
	Platform string `json:"platform,omitempty"`
}

// StatusAppBuild is the most recently uploaded build of an app.
type StatusAppBuild struct {
	ID              string `json:"id"`
	Version         string `json:"version,omitempty"`
	BuildNumber     string `json:"buildNumber"`
	ProcessingState string `json:"processingState,omitempty"`
	Platform        string `json:"platform,omitempty"`
	UploadedDate    string `json:"uploadedDate,omitempty"`
}

// StatusAppReviewSubmission is an App Store review submission that has not completed.
type StatusAppReviewSubmission struct {
	ID            string `json:"id"`
	State         string `json:"state"`
	Platform      string `json:"platform,omitempty"`
	SubmittedDate string `json:"submittedDate,omitempty"`
}

// StatusAppLowStarReviews counts 1- and 2-star reviews created after the
// requested cursor. Capped means more matching reviews exist than were read.
type StatusAppLowStarReviews struct {
	Count  int  `json:"count"`
	Capped bool `json:"capped,omitempty"`
}

// StatusAppFacetError reports a facet of an app row that could not be read.
type StatusAppFacetError struct {
	Facet string `json:"facet"`
	Error string `json:"error"`
}

func statusAllAppsReportRows(report *StatusAllAppsReport) ([]string, [][]string) {
	headers := []string{"App", "App ID", "Platform", "Next Version", "Live Version", "Latest Build", "Review Submission"}
	if report.ReviewsSince != "" {
		headers = append(headers, "1-2 Star Reviews")
	}
	headers = append(headers, "Errors")

	rows := make([][]string, 0, len(report.Apps))
	for _, app := range report.Apps {
		row := []string{
			app.Name,
			app.ID,
			app.Platform,
			statusAppVersionCell(app.NextVersion),
			statusAppVersionCell(app.LiveVersion),
			statusAppBuildCell(app.LatestBuild),
			statusAppReviewSubmissionCell(app.ReviewSubmission),
		}
		if report.ReviewsSince != "" {
			row = append(row, statusAppLowStarReviewsCell(app.LowStarReviews))
		}
		errors := make([]string, 0, len(app.Errors))
		for _, facetError := range app.Errors {
			errors = append(errors, facetError.Facet+": "+facetError.Error)
		}
		rows = append(rows, append(row, strings.Join(errors, "; ")))
	}
	return headers, rows
}

func statusAppVersionCell(version *StatusAppVersion) string {
	if version == nil {
		return ""
	}
	return version.Version + " " + version.State
}

func statusAppBuildCell(build *StatusAppBuild) string {
	if build == nil {
		return ""
	}
	label := build.BuildNumber
	if build.Version != "" {
		label = build.Version + " (" + build.BuildNumber + ")"
	}
	return label + " " + build.ProcessingState
}

func statusAppReviewSubmissionCell(submission *StatusAppReviewSubmission) string {
	if submission == nil {
		return ""
	}
	return submission.State
}

func statusAppLowStarReviewsCell(reviews *StatusAppLowStarReviews) string {
	if reviews == nil {
		return ""
	}
	count := strconv.Itoa(reviews.Count)
	if reviews.Capped {
		count += "+"
	}
	return count
}
