package shared

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// BuildBetaGroupNotFoundOptions provides already-resolved build and group context
// for explaining HTTP 404 responses on beta-group assignments without extra API reads.
type BuildBetaGroupNotFoundOptions struct {
	AppID              string
	BuildID            string
	ProcessingState    string
	Groups             []ResolvedBetaGroup
	CanSuggestWaitFlag bool
	RetriedPropagation bool
	// NoTestFlightRecord is set when App Store Connect confirmed that the
	// build has no buildBetaDetail, so the build-not-found 404 is not
	// relationship propagation.
	NoTestFlightRecord bool
}

// IsBuildBetaGroupBuildNotFoundError reports whether err is an App Store Connect
// HTTP 404 stating that buildID does not exist on the betaGroups relationship endpoint.
func IsBuildBetaGroupBuildNotFoundError(err error, buildID string) bool {
	var partialErr *asc.BuildBetaGroupsPartialError
	if errors.As(err, &partialErr) {
		return false
	}

	var apiErr *asc.APIError
	if !errors.As(err, &apiErr) || apiErr == nil || apiErr.StatusCode != http.StatusNotFound {
		return false
	}

	detail := strings.ToLower(strings.TrimSpace(apiErr.Title + " " + apiErr.Detail))
	trimmedBuildID := strings.ToLower(strings.TrimSpace(buildID))
	return trimmedBuildID != "" &&
		strings.Contains(detail, "resource of type") &&
		strings.Contains(detail, "builds") &&
		containsExactBuildIDToken(detail, trimmedBuildID)
}

// BuildHasNoTestFlightRecord reports whether App Store Connect answers that
// the build has no buildBetaDetail. A failed read is unknown and reports false.
func BuildHasNoTestFlightRecord(ctx context.Context, client *asc.Client, buildID string) bool {
	diagnosticCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	detail, err := client.GetBuildBuildBetaDetail(diagnosticCtx, buildID)
	if err != nil {
		return asc.IsNotFound(err)
	}
	return detail != nil && strings.TrimSpace(detail.Data.ID) == ""
}

func containsExactBuildIDToken(detail, buildID string) bool {
	pattern := `(?i)(^|[^a-z0-9_-])` + regexp.QuoteMeta(buildID) + `($|[^a-z0-9_-])`
	return regexp.MustCompile(pattern).MatchString(detail)
}

// DiagnoseBuildBetaGroupNotFound enriches a wrapped beta-group assignment 404
// error with actionable text and JSON recovery hints using already-verified
// build and beta-group context.
func DiagnoseBuildBetaGroupNotFound(wrappedErr error, opts BuildBetaGroupNotFoundOptions) error {
	if wrappedErr == nil {
		return nil
	}

	var partialErr *asc.BuildBetaGroupsPartialError
	if errors.As(wrappedErr, &partialErr) {
		return wrappedErr
	}

	var apiErr *asc.APIError
	if !errors.As(wrappedErr, &apiErr) || apiErr == nil || apiErr.StatusCode != http.StatusNotFound {
		return wrappedErr
	}

	buildID := strings.TrimSpace(opts.BuildID)
	appID := strings.TrimSpace(opts.AppID)
	state := strings.ToUpper(strings.TrimSpace(opts.ProcessingState))
	groupSummary := formatResolvedBetaGroupsSummary(opts.Groups)

	detail := strings.ToLower(strings.TrimSpace(apiErr.Title + " " + apiErr.Detail))
	isBuildMissing := IsBuildBetaGroupBuildNotFoundError(wrappedErr, buildID) ||
		(strings.Contains(detail, "resource of type") && strings.Contains(detail, "builds"))
	isGroupMissing := (strings.Contains(detail, "resource of type") && strings.Contains(detail, "betagroups")) ||
		matchesAnyGroupID(detail, opts.Groups)

	groupsListCmd := "asc testflight groups list --app APP_ID"
	if appID != "" {
		groupsListCmd = fmt.Sprintf("asc testflight groups list --app %q", appID)
	}

	var hint, jsonHint string
	code, parameter := DiagnosticResourceNotFound, ""
	switch {
	case isBuildMissing || opts.NoTestFlightRecord:
		stateClause := ""
		if state != "" {
			stateClause = fmt.Sprintf(" (processingState=%s)", SanitizeTerminal(state))
		}
		targetClause := ""
		if groupSummary != "" {
			targetClause = fmt.Sprintf(" and target beta groups (%s)", groupSummary)
		}
		if opts.NoTestFlightRecord {
			groupsClause := ""
			if groupSummary != "" {
				groupsClause = fmt.Sprintf(" (%s)", groupSummary)
			}
			hint = fmt.Sprintf(
				"Build %s%s exists in App Store Connect but has no TestFlight record (buildBetaDetail), so App Store Connect rejects adding it to beta groups%s. Retrying fails the same way until the build appears in TestFlight; check it with `asc builds build-beta-detail view --build-id %q`.",
				SanitizeTerminal(buildID), stateClause, groupsClause, buildID,
			)
			jsonHint = "The build has no TestFlight record (buildBetaDetail), so App Store Connect rejects beta-group assignment. Retrying fails the same way until the build appears in TestFlight; check it with asc builds build-beta-detail view --build-id BUILD_ID."
			code = DiagnosticStateNotReady
		} else {
			next := "Verify TestFlight access before retrying. Do not repeat an unchanged assignment."
			if opts.RetriedPropagation {
				next = "The retry window ended. Verify TestFlight access before trying again."
			} else if opts.CanSuggestWaitFlag {
				next = "Verify TestFlight access before retrying. For a new upload, --wait allows time for propagation."
			}
			hint = fmt.Sprintf(
				"App Store Connect resolved build %s%s%s but returned HTTP 404 during assignment. Check `asc builds info --build-id %q --include buildBetaDetail,betaGroups`. %s",
				SanitizeTerminal(buildID), stateClause, targetClause, buildID, next,
			)
			jsonHint = "TestFlight group assignment returned HTTP 404 for a readable build. Check asc builds info --build-id BUILD_ID --include buildBetaDetail,betaGroups. " + next
		}
	case isGroupMissing:
		if groupSummary != "" {
			hint = fmt.Sprintf(
				"App Store Connect reported a missing beta group when assigning (%s) to build %s. Verify group IDs and internal/external types with `%s`.",
				groupSummary, SanitizeTerminal(buildID), groupsListCmd,
			)
		} else {
			hint = fmt.Sprintf(
				"App Store Connect reported a missing beta group for build %s. Verify group IDs with `%s`.",
				SanitizeTerminal(buildID), groupsListCmd,
			)
		}
		jsonHint = "Verify target beta group IDs and types with asc testflight groups list --app APP_ID."
		parameter = "--group"
	default:
		hint = fmt.Sprintf(
			"Verify build %s with `asc builds info --build-id %q` and target beta groups with `%s` before retrying.",
			SanitizeTerminal(buildID), buildID, groupsListCmd,
		)
		jsonHint = "Verify the build ID with asc builds info --build-id BUILD_ID and beta groups with asc testflight groups list --app APP_ID."
	}

	return WithDiagnostic(WithJSONRecoveryHint(&HintedError{Err: wrappedErr, Hint: hint}, jsonHint), code, parameter)
}

func matchesAnyGroupID(detail string, groups []ResolvedBetaGroup) bool {
	for _, group := range groups {
		id := strings.ToLower(strings.TrimSpace(group.ID))
		if id != "" && containsExactBuildIDToken(detail, id) {
			return true
		}
	}
	return false
}

func formatResolvedBetaGroupsSummary(groups []ResolvedBetaGroup) string {
	if len(groups) == 0 {
		return ""
	}
	parts := make([]string, 0, len(groups))
	for _, group := range groups {
		visibility := "external"
		if group.IsInternalGroup {
			visibility = "internal"
		}
		parts = append(parts, fmt.Sprintf("%q (%s, %s)", SanitizeTerminal(group.NameForDisplay()), SanitizeTerminal(group.ID), visibility))
	}
	return strings.Join(parts, ", ")
}
