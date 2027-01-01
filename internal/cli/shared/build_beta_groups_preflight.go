package shared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// External beta states are defined by the App Store Connect OpenAPI schema.
// Keep the values here local to the state evaluator so callers do not need to
// duplicate provider strings or infer readiness from a human-facing message.
const (
	externalBetaStateProcessing              = "PROCESSING"
	externalBetaStateProcessingException     = "PROCESSING_EXCEPTION"
	externalBetaStateMissingExportCompliance = "MISSING_EXPORT_COMPLIANCE"
	externalBetaStateReadyForBetaTesting     = "READY_FOR_BETA_TESTING"
	externalBetaStateReadyForTesting         = "READY_FOR_TESTING"
	externalBetaStateNotReadyForTesting      = "NOT_READY_FOR_TESTING"
	externalBetaStateInBetaTesting           = "IN_BETA_TESTING"
	externalBetaStateExpired                 = "EXPIRED"
	externalBetaStateReadyForBetaSubmission  = "READY_FOR_BETA_SUBMISSION"
	externalBetaStateInExportComplianceRev   = "IN_EXPORT_COMPLIANCE_REVIEW"
	externalBetaStateWaitingForBetaReview    = "WAITING_FOR_BETA_REVIEW"
	externalBetaStateInBetaReview            = "IN_BETA_REVIEW"
	externalBetaStateBetaRejected            = "BETA_REJECTED"
	externalBetaStateBetaApproved            = "BETA_APPROVED"
	externalBetaStateNotApplicable           = "NOT_APPLICABLE"
)

type buildBetaGroupPreflightClient interface {
	GetBuild(ctx context.Context, buildID string, opts ...asc.BuildOption) (*asc.BuildResponse, error)
	GetBuildBuildBetaDetail(ctx context.Context, buildID string) (*asc.BuildBetaDetailResponse, error)
	GetBuilds(ctx context.Context, appID string, opts ...asc.BuildsOption) (*asc.BuildsResponse, error)
}

// BuildBetaGroupPreflightOptions controls diagnostics for the assignment.
type BuildBetaGroupPreflightOptions struct {
	OperationName string
	// Submit also checks that App Store Connect would accept a beta app
	// review submission for the build once the groups are added.
	Submit bool
	// ExternalStatePollInterval shortens how often a settling external beta
	// state is read again.
	ExternalStatePollInterval time.Duration
}

const (
	externalStatePollInterval = 10 * time.Second
	externalStateWaitLimit    = 3 * time.Minute
)

type buildBetaDetailClient interface {
	GetBuildBuildBetaDetail(ctx context.Context, buildID string) (*asc.BuildBetaDetailResponse, error)
}

// externalStateSettling reports whether TestFlight has not caught up with a
// processed build yet: its external state is still PROCESSING, or still
// MISSING_EXPORT_COMPLIANCE although the build says that it needs no
// encryption declaration.
func externalStateSettling(state string, usesNonExemptEncryption *bool) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case externalBetaStateProcessing:
		return true
	case externalBetaStateMissingExportCompliance:
		return usesNonExemptEncryption != nil && !*usesNonExemptEncryption
	default:
		return false
	}
}

// WaitForSettledExternalBuildState reads the external beta state of a build
// whose processing is VALID. TestFlight can lag behind that state and behind a
// new export-compliance answer, so while the external state is settling it is
// read again for up to three minutes, after a note on stderr. When the limit
// or ctx's deadline ends the wait, the last answer is returned without an error, for the caller to judge.
// usesNonExemptEncryption is the value the build reports, nil when it has none.
// pollInterval can only shorten the default interval, which zero uses.
func WaitForSettledExternalBuildState(ctx context.Context, stderr io.Writer, client buildBetaDetailClient, buildID string, usesNonExemptEncryption *bool, pollInterval time.Duration) (*asc.BuildBetaDetailResponse, error) {
	detail, err := client.GetBuildBuildBetaDetail(ctx, buildID)
	if err != nil || detail == nil || !externalStateSettling(detail.Data.Attributes.ExternalBuildState, usesNonExemptEncryption) {
		return detail, err
	}
	if pollInterval <= 0 || pollInterval > externalStatePollInterval {
		pollInterval = externalStatePollInterval
	}
	fmt.Fprintf(stderr, "TestFlight is still preparing build %s (externalBuildState %s); waiting up to %s...\n",
		SanitizeTerminal(buildID), SanitizeTerminal(detail.Data.Attributes.ExternalBuildState), externalStateWaitLimit)

	waitCtx, cancel := context.WithTimeout(ctx, externalStateWaitLimit)
	defer cancel()
	alreadyRead := true
	_, err = asc.PollUntilTolerant(waitCtx, pollInterval, func(pollCtx context.Context) (struct{}, bool, error) {
		if alreadyRead {
			alreadyRead = false
			return struct{}{}, false, nil
		}
		next, err := client.GetBuildBuildBetaDetail(pollCtx, buildID)
		if err != nil {
			return struct{}{}, false, err
		}
		if next == nil {
			return struct{}{}, false, errors.New("the beta detail response was empty")
		}
		detail = next
		return struct{}{}, !externalStateSettling(next.Data.Attributes.ExternalBuildState, usesNonExemptEncryption), nil
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: stderr})
	if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
		return detail, nil
	}
	return detail, err
}

// ExternalStateSettlingFix is the next step once waiting did not help.
func ExternalStateSettlingFix(buildID string) string {
	return fmt.Sprintf("Wait a few minutes, then run the same command again. Watch externalBuildState with: asc builds build-beta-detail view --build-id %q", buildID)
}

// NoteExternalTestersWait prints a note when a build's beta detail says that
// external testers cannot install the build yet, with what moves it on.
func NoteExternalTestersWait(stderr io.Writer, buildID string, detail asc.BuildBetaDetailAttributes) {
	buildID = SanitizeTerminal(strings.TrimSpace(buildID))
	switch state := strings.ToUpper(strings.TrimSpace(detail.ExternalBuildState)); state {
	case externalBetaStateReadyForBetaSubmission:
		fmt.Fprintf(stderr, "Note: external testers cannot install build %s yet, because it has not been submitted for beta app review (externalBuildState %s). Submit it with: asc testflight review submit --build-id %q --confirm\n", buildID, state, buildID)
	case externalBetaStateWaitingForBetaReview, externalBetaStateInBetaReview:
		fmt.Fprintf(stderr, "Note: external testers cannot install build %s until beta app review approves it (externalBuildState %s). Check it with: asc builds build-beta-detail view --build-id %q\n", buildID, state, buildID)
	case externalBetaStateBetaApproved:
		NoteApprovedBuildNotReleased(stderr, buildID, detail)
	}
}

// NoteApprovedBuildNotReleased prints a note when beta app review approved a
// build but, with auto-notify off, nothing releases it to external testers.
func NoteApprovedBuildNotReleased(stderr io.Writer, buildID string, detail asc.BuildBetaDetailAttributes) {
	state := strings.ToUpper(strings.TrimSpace(detail.ExternalBuildState))
	autoNotify, known := detail.AutoNotifyValue()
	if state != externalBetaStateBetaApproved || autoNotify || !known {
		return
	}
	buildID = SanitizeTerminal(strings.TrimSpace(buildID))
	fmt.Fprintf(stderr, "Note: beta app review approved build %s, but auto-notify is off, so external testers may not be able to install it yet (externalBuildState %s). Release it to them with: asc testflight notifications send --build-id %q\n", buildID, state, buildID)
}

type buildBetaGroupPrecondition struct {
	Summary string
	Fix     string
	// Hint says both for --error-format json, which prints neither.
	Hint JSONHint
}

const (
	replacementBuildJSONHint      JSONHint = "Upload a replacement build with a higher build number: asc builds upload --app APP_ID --ipa PATH_TO_IPA, or for macOS asc builds upload --app APP_ID --pkg PATH_TO_PKG --version VERSION --build-number BUILD_NUMBER."
	unexpiredBuildJSONHint        JSONHint = "The build has expired. Pick one that has not: asc builds list --app APP_ID --not-expired --limit 5."
	internalOnlyJSONHint          JSONHint = "The build is not eligible for external testing. Use an internal beta group, or upload a build eligible for App Store distribution: asc builds upload --app APP_ID --ipa PATH_TO_IPA."
	complianceJSONHint            JSONHint = "TestFlight shows no export-compliance answer for the build. An answer that is already saved can take a few minutes to show: check usesNonExemptEncryption with asc builds info --build-id BUILD_ID --output json. Only if there is none, set it: if the app uses no non-exempt encryption, run asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=false; otherwise assign a declaration with asc encryption declarations assign-builds --id DECLARATION_ID --build-id BUILD_ID."
	buildStateJSONHint            JSONHint = "App Store Connect did not report a state that proves the build is ready. Re-check it with asc builds info --build-id BUILD_ID, then retry."
	externalStateSettlingJSONHint JSONHint = "TestFlight is still preparing the build. Wait a few minutes, then run the same command again. Watch externalBuildState with asc builds build-beta-detail view --build-id BUILD_ID."
	externalStateJSONHint         JSONHint = "The build is not ready for external testing yet. Check externalBuildState with asc builds build-beta-detail view --build-id BUILD_ID, then retry."
)

// PreflightBuildBetaGroupAssignment checks the provider state required for a
// relationship assignment. A normal assignment fails closed when the current
// state cannot prove that the relationship is acceptable; this keeps an
// unavailable or incomplete read from turning into an avoidable POST. The
// pure state checks are shared with the diagnostic wording used by callers.
// The "Error:" lines go to d's stderr. It returns the build's beta
// detail, or nil when the plan has no external group.
func (d *Deps) PreflightBuildBetaGroupAssignment(
	ctx context.Context,
	client buildBetaGroupPreflightClient,
	buildID string,
	plan BuildBetaGroupAssignmentPlan,
	opts BuildBetaGroupPreflightOptions,
) (*asc.BuildBetaDetailAttributes, error) {
	return preflightBuildBetaGroupAssignmentTo(ctx, d.IO.ErrOut, client, buildID, plan, opts)
}

func preflightBuildBetaGroupAssignmentTo(
	ctx context.Context,
	stderr io.Writer,
	client buildBetaGroupPreflightClient,
	buildID string,
	plan BuildBetaGroupAssignmentPlan,
	opts BuildBetaGroupPreflightOptions,
) (*asc.BuildBetaDetailAttributes, error) {
	buildID = strings.TrimSpace(buildID)
	if buildID == "" || len(plan.GroupsToAdd) == 0 {
		return nil, nil
	}

	build, err := client.GetBuild(ctx, buildID)
	if err != nil {
		return nil, reportBuildBetaGroupPreflightUnknown(stderr, opts.OperationName, buildID, "build state", err)
	}
	if build == nil {
		return nil, reportBuildBetaGroupPreflightUnknown(stderr, opts.OperationName, buildID, "build state", nil)
	}

	if precondition, ok := evaluateBuildBetaGroupBuildState(buildID, build.Data.Attributes, plan.IncludesExternalGroup()); ok {
		return nil, reportBuildBetaGroupPrecondition(stderr, opts.OperationName, precondition)
	}
	if !plan.IncludesExternalGroup() {
		if precondition, ok := missingInternalExportCompliance(ctx, client, buildID, build.Data.Attributes, plan); ok {
			return nil, reportBuildBetaGroupPrecondition(stderr, opts.OperationName, precondition)
		}
		return nil, nil
	}

	detail, err := WaitForSettledExternalBuildState(ctx, stderr, client, buildID, build.Data.Attributes.UsesNonExemptEncryption, opts.ExternalStatePollInterval)
	if asc.IsNotFound(err) {
		wrapped := fmt.Errorf("read external beta state for build %s: %w", buildID, err)
		if operation := strings.TrimSpace(opts.OperationName); operation != "" {
			wrapped = fmt.Errorf("%s: %w", operation, wrapped)
		}
		return nil, DiagnoseBuildBetaGroupNotFound(wrapped, BuildBetaGroupNotFoundOptions{
			BuildID:            buildID,
			ProcessingState:    build.Data.Attributes.ProcessingState,
			Groups:             plan.GroupsToAdd,
			NoTestFlightRecord: true,
		})
	}
	if err != nil {
		return nil, reportBuildBetaGroupPreflightUnknown(stderr, opts.OperationName, buildID, "external beta state", err)
	}
	if detail == nil {
		return nil, reportBuildBetaGroupPreflightUnknown(stderr, opts.OperationName, buildID, "external beta state", nil)
	}

	state := strings.ToUpper(strings.TrimSpace(detail.Data.Attributes.ExternalBuildState))
	if precondition, ok := evaluateBuildBetaGroupExternalState(buildID, build.Data.Attributes, state); ok {
		return nil, reportBuildBetaGroupPrecondition(stderr, opts.OperationName, precondition)
	}
	if !opts.Submit || state != externalBetaStateReadyForBetaSubmission {
		return &detail.Data.Attributes, nil
	}

	other, err := FindOtherBuildInBetaReview(ctx, client, buildID)
	if err != nil {
		return nil, reportBuildBetaGroupPreflightUnknown(stderr, opts.OperationName, buildID, "beta app review state of the other builds of its version", err)
	}
	if other != nil {
		return nil, reportBuildBetaGroupPrecondition(stderr, opts.OperationName, buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s cannot be submitted for beta app review: %s", buildID, OtherBuildInBetaReviewSummary(*other)),
			Fix: fmt.Sprintf(
				"Wait for that review to finish, then run again. Check it with: asc testflight review submissions list --build-id %q; or add the groups now with asc builds add-groups --build-id %q --group %q, and submit once that review finishes: asc testflight review submit --build-id %q --confirm. %s",
				strings.TrimSpace(other.ID),
				buildID,
				strings.Join(plan.GroupIDsToAdd(), ","),
				buildID,
				ExpireOtherBuildInBetaReviewAdvice(other.ID),
			),
			Hint: "Another build of the same version is already waiting for or in beta app review, so no groups were added. Wait for that review to finish, then run again, or add the groups now with asc builds add-groups --build-id BUILD_ID --group GROUP_ID and submit once the review finishes with asc testflight review submit --build-id BUILD_ID --confirm. " + expireOtherBuildInBetaReviewJSONHint,
		})
	}
	return &detail.Data.Attributes, nil
}

// missingInternalExportCompliance reports a build that App Store Connect refuses
// for internal groups because its export-compliance answer is missing. A group
// with access to all builds is left out, and so is every other state and a
// failed read, because App Store Connect decides those.
func missingInternalExportCompliance(ctx context.Context, client buildBetaDetailClient, buildID string, attributes asc.BuildAttributes, plan BuildBetaGroupAssignmentPlan) (buildBetaGroupPrecondition, bool) {
	if attributes.UsesNonExemptEncryption != nil || !slices.ContainsFunc(plan.GroupsToAdd, func(group ResolvedBetaGroup) bool { return !group.HasAccessToAllBuilds }) {
		return buildBetaGroupPrecondition{}, false
	}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	detail, err := client.GetBuildBuildBetaDetail(readCtx, buildID)
	if err != nil || detail == nil || !strings.EqualFold(strings.TrimSpace(detail.Data.Attributes.InternalBuildState), externalBetaStateMissingExportCompliance) {
		return buildBetaGroupPrecondition{}, false
	}
	return buildBetaGroupPrecondition{
		Summary: fmt.Sprintf("build %s is missing an export-compliance declaration (internalBuildState %s), so internal beta groups cannot be assigned", buildID, externalBetaStateMissingExportCompliance),
		Fix:     exportComplianceFix(buildID),
		Hint:    complianceJSONHint,
	}, true
}

// exportComplianceFix names the commands that answer export compliance.
func exportComplianceFix(buildID string) string {
	return fmt.Sprintf(
		"Declare encryption use: asc builds update --build-id %q --uses-non-exempt-encryption=false; or assign an existing declaration: asc encryption declarations assign-builds --id \"DECLARATION_ID\" --build-id %q",
		buildID,
		buildID,
	)
}

type buildTrainReviewClient interface {
	GetBuild(ctx context.Context, buildID string, opts ...asc.BuildOption) (*asc.BuildResponse, error)
	GetBuilds(ctx context.Context, appID string, opts ...asc.BuildsOption) (*asc.BuildsResponse, error)
}

type buildTrainRelationships struct {
	App               *asc.Relationship `json:"app,omitempty"`
	PreReleaseVersion *asc.Relationship `json:"preReleaseVersion,omitempty"`
}

// FindOtherBuildInBetaReview returns another unexpired build of buildID's
// version (its pre-release version, or train) whose beta app review submission
// is waiting for or in review, or nil when there is none. App Store Connect refuses a
// submission while another build of the same train is in beta review
// (ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW).
func FindOtherBuildInBetaReview(ctx context.Context, client buildTrainReviewClient, buildID string) (*asc.Resource[asc.BuildAttributes], error) {
	buildID = strings.TrimSpace(buildID)
	build, err := client.GetBuild(ctx, buildID, asc.WithBuildInclude([]string{"app", "preReleaseVersion"}))
	if err != nil {
		return nil, err
	}
	if build == nil {
		return nil, errors.New("the build response was empty")
	}
	var relationships buildTrainRelationships
	if len(build.Data.Relationships) > 0 {
		if err := json.Unmarshal(build.Data.Relationships, &relationships); err != nil {
			return nil, fmt.Errorf("parse build %q relationships: %w", buildID, err)
		}
	}
	appID, versionID := "", ""
	if relationships.App != nil {
		appID = strings.TrimSpace(relationships.App.Data.ID)
	}
	if relationships.PreReleaseVersion != nil {
		versionID = strings.TrimSpace(relationships.PreReleaseVersion.Data.ID)
	}
	if appID == "" || versionID == "" {
		return nil, fmt.Errorf("the build response for %q named no app or version", buildID)
	}

	builds, err := client.GetBuilds(ctx, appID,
		asc.WithBuildsPreReleaseVersion(versionID),
		asc.WithBuildsBetaReviewStates([]string{"WAITING_FOR_REVIEW", "IN_REVIEW"}),
		asc.WithBuildsExpired(false),
		asc.Limit[asc.BuildsOption](2),
	)
	if err != nil {
		return nil, err
	}
	if builds == nil || builds.Data == nil {
		return nil, errors.New("the builds response was empty")
	}
	for i := range builds.Data {
		if strings.TrimSpace(builds.Data[i].ID) != buildID {
			return &builds.Data[i], nil
		}
	}
	return nil, nil
}

// OtherBuildInBetaReviewSummary names a build FindOtherBuildInBetaReview found.
func OtherBuildInBetaReviewSummary(other asc.Resource[asc.BuildAttributes]) string {
	label := "build " + strings.TrimSpace(other.ID)
	if number := strings.TrimSpace(other.Attributes.Version); number != "" {
		label += " (build number " + number + ")"
	}
	return label + " of the same version is already waiting for or in beta app review, and App Store Connect accepts no other submission for that version while that review is open"
}

// ExpireOtherBuildInBetaReviewAdvice offers to expire a build in beta app
// review that nobody needs any more. Apple does not document that this unblocks
// the next submission, and the text has to say so because expiring is permanent.
func ExpireOtherBuildInBetaReviewAdvice(otherBuildID string) string {
	return strings.Replace(string(expireOtherBuildInBetaReviewJSONHint), "OTHER_BUILD_ID", fmt.Sprintf("%q", strings.TrimSpace(otherBuildID)), 1)
}

func evaluateBuildBetaGroupBuildState(buildID string, attributes asc.BuildAttributes, includesExternal bool) (buildBetaGroupPrecondition, bool) {
	state := strings.ToUpper(strings.TrimSpace(attributes.ProcessingState))
	switch state {
	case asc.BuildProcessingStateProcessing:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is still processing (processingState %s) and cannot be assigned to beta groups yet", buildID, state),
			Fix:     fmt.Sprintf("Wait for processing to finish, then retry: asc builds wait --build-id %q", buildID),
			Hint:    "The build is still processing. Wait with asc builds wait --build-id BUILD_ID, then retry.",
		}, true
	case asc.BuildProcessingStateFailed:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s failed processing (processingState %s) and can never be assigned to beta groups", buildID, state),
			Fix:     replacementBuildGuidance(),
			Hint:    "The build failed processing. " + replacementBuildJSONHint,
		}, true
	case asc.BuildProcessingStateInvalid:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is invalid (processingState %s) and cannot be assigned to beta groups", buildID, state),
			Fix:     replacementBuildGuidance(),
			Hint:    "The build is invalid. " + replacementBuildJSONHint,
		}, true
	case asc.BuildProcessingStateValid:
		// Continue with the expiry and external-only checks below.
	case "":
		return unknownBuildStatePrecondition(buildID, "processingState is empty")
	default:
		return unknownBuildStatePrecondition(buildID, fmt.Sprintf("processingState %q is not a recognized App Store Connect state", state))
	}

	expired, known := attributes.ExpiredValue()
	if !known {
		return unknownBuildStatePrecondition(buildID, "expired was not reported by App Store Connect")
	}
	if expired {
		summary := fmt.Sprintf("build %s has expired and cannot be assigned to beta groups", buildID)
		if expiration := strings.TrimSpace(attributes.ExpirationDate); expiration != "" {
			summary = fmt.Sprintf("build %s has expired (expirationDate %s) and cannot be assigned to beta groups", buildID, expiration)
		}
		return buildBetaGroupPrecondition{
			Summary: summary,
			Fix:     `Pick a build that has not expired: asc builds list --app "APP_ID" --limit 5`,
			Hint:    unexpiredBuildJSONHint,
		}, true
	}

	if !includesExternal {
		return buildBetaGroupPrecondition{}, false
	}

	audience := strings.ToUpper(strings.TrimSpace(string(attributes.BuildAudienceType)))
	switch audience {
	case string(asc.BuildAudienceTypeAppStoreEligible):
		return buildBetaGroupPrecondition{}, false
	case string(asc.BuildAudienceTypeInternalOnly):
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is marked buildAudienceType %s and cannot be assigned to external beta groups", buildID, audience),
			Fix:     `Use an internal beta group, or upload a build eligible for App Store distribution: asc builds upload --app "APP_ID" --ipa "PATH_TO_IPA"`,
			Hint:    internalOnlyJSONHint,
		}, true
	case "":
		return unknownBuildStatePrecondition(buildID, "buildAudienceType was not reported for an external assignment")
	default:
		return unknownBuildStatePrecondition(buildID, fmt.Sprintf("buildAudienceType %q is not a recognized App Store Connect value", audience))
	}
}

func evaluateBuildBetaGroupExternalState(buildID string, attributes asc.BuildAttributes, rawState string) (buildBetaGroupPrecondition, bool) {
	state := strings.ToUpper(strings.TrimSpace(rawState))
	switch state {
	case externalBetaStateProcessing:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is still processing for external testing (externalBuildState %s), so external beta groups cannot be assigned yet", buildID, state),
			Fix:     ExternalStateSettlingFix(buildID),
			Hint:    externalStateSettlingJSONHint,
		}, true
	case externalBetaStateProcessingException:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s hit a processing exception for external testing (externalBuildState %s), so external beta groups cannot be assigned", buildID, state),
			Fix:     replacementBuildGuidance(),
			Hint:    "The build hit a processing exception. " + replacementBuildJSONHint,
		}, true
	case externalBetaStateMissingExportCompliance:
		if externalStateSettling(state, attributes.UsesNonExemptEncryption) {
			return buildBetaGroupPrecondition{
				Summary: fmt.Sprintf("build %s already has its export-compliance answer, but TestFlight has not taken it over yet (externalBuildState %s), so external beta groups cannot be assigned yet", buildID, state),
				Fix:     ExternalStateSettlingFix(buildID),
				Hint:    externalStateSettlingJSONHint,
			}, true
		}
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is missing an export-compliance declaration (externalBuildState %s), so external beta groups cannot be assigned", buildID, state),
			Fix:     exportComplianceFix(buildID),
			Hint:    complianceJSONHint,
		}, true
	case externalBetaStateInExportComplianceRev:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is in export-compliance review (externalBuildState %s), so external beta groups cannot be assigned yet", buildID, state),
			Fix:     fmt.Sprintf("Re-check the state and retry once review finishes: asc builds build-beta-detail view --build-id %q", buildID),
			Hint:    "The build is in export-compliance review. Check externalBuildState with asc builds build-beta-detail view --build-id BUILD_ID and retry once the review finishes.",
		}, true
	case externalBetaStateExpired:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s has expired for external testing (externalBuildState %s), so external beta groups cannot be assigned", buildID, state),
			Fix:     `Pick a build that has not expired: asc builds list --app "APP_ID" --limit 5`,
			Hint:    unexpiredBuildJSONHint,
		}, true
	case externalBetaStateReadyForBetaSubmission:
		// Apple accepts the documented two-step workflow: stage the external
		// group first, then submit the build for review separately.
	case externalBetaStateBetaRejected:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s did not pass beta app review (externalBuildState %s), so external beta groups cannot be assigned", buildID, state),
			Fix:     RejectedBetaBuildNextStep + `: asc testflight review submit --build-id "NEW_BUILD_ID" --confirm`,
			Hint:    rejectedBetaBuildJSONHint,
		}, true
	case externalBetaStateNotApplicable:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is not eligible for external testing (externalBuildState %s), so external beta groups cannot be assigned", buildID, state),
			Fix:     `Use an internal beta group, or upload a build eligible for App Store distribution: asc builds upload --app "APP_ID" --ipa "PATH_TO_IPA"`,
			Hint:    internalOnlyJSONHint,
		}, true
	case externalBetaStateNotReadyForTesting:
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s is not ready for external testing (externalBuildState %s), so external beta groups cannot be assigned yet", buildID, state),
			Fix:     fmt.Sprintf("Re-check the current build state, then retry: asc builds build-beta-detail view --build-id %q", buildID),
			Hint:    externalStateJSONHint,
		}, true
	case externalBetaStateWaitingForBetaReview, externalBetaStateInBetaReview,
		externalBetaStateReadyForBetaTesting, externalBetaStateReadyForTesting, externalBetaStateInBetaTesting, externalBetaStateBetaApproved:
		// Continue to the export-compliance evidence check below. A group added
		// during beta app review gets the build once it is approved. READY_FOR_TESTING
		// is retained for compatibility with responses observed before Apple
		// renamed the state in the current OpenAPI schema.
	case "":
		return unknownExternalStatePrecondition(buildID, "externalBuildState was not reported by App Store Connect")
	default:
		return unknownExternalStatePrecondition(buildID, fmt.Sprintf("externalBuildState %q is not a recognized App Store Connect state", state))
	}

	if attributes.UsesNonExemptEncryption == nil {
		return buildBetaGroupPrecondition{
			Summary: fmt.Sprintf("build %s has no export-compliance declaration (usesNonExemptEncryption was not reported), so external beta groups cannot be assigned", buildID),
			Fix:     exportComplianceFix(buildID),
			Hint:    complianceJSONHint,
		}, true
	}

	return buildBetaGroupPrecondition{}, false
}

func replacementBuildGuidance() string {
	return "Upload a replacement iOS build: asc builds upload --app \"APP_ID\" --ipa \"PATH_TO_IPA\"; or upload a replacement macOS build: asc builds upload --app \"APP_ID\" --pkg \"PATH_TO_PKG\" --version \"VERSION\" --build-number \"BUILD_NUMBER\""
}

func unknownBuildStatePrecondition(buildID, reason string) (buildBetaGroupPrecondition, bool) {
	return buildBetaGroupPrecondition{
		Summary: fmt.Sprintf("builds add-groups: cannot prove build %s is ready for beta-group assignment: %s", buildID, reason),
		Fix:     fmt.Sprintf("Re-check the current build state, then retry: asc builds info --build-id %q", buildID),
		Hint:    buildStateJSONHint,
	}, true
}

func unknownExternalStatePrecondition(buildID, reason string) (buildBetaGroupPrecondition, bool) {
	return buildBetaGroupPrecondition{
		Summary: fmt.Sprintf("builds add-groups: cannot prove build %s is ready for external beta-group assignment: %s", buildID, reason),
		Fix:     fmt.Sprintf("Re-check the current build state, then retry: asc builds build-beta-detail view --build-id %q", buildID),
		Hint:    externalStateJSONHint,
	}, true
}

func reportBuildBetaGroupPrecondition(stderr io.Writer, operationName string, precondition buildBetaGroupPrecondition) error {
	message := precondition.Summary
	if operation := strings.TrimSpace(operationName); operation != "" && !strings.HasPrefix(message, operation+":") {
		message = fmt.Sprintf("%s: %s", operation, message)
	}

	fmt.Fprintf(stderr, "Error: %s\n", SanitizeTerminal(message))
	if fix := strings.TrimSpace(precondition.Fix); fix != "" {
		fmt.Fprintln(stderr, SanitizeTerminal(fix))
	}

	return WithJSONRecoveryHint(WithDiagnostic(
		NewStderrReportedError(NewValidationError(errors.New(message))),
		DiagnosticStateNotReady,
		"",
	), precondition.Hint)
}

func reportBuildBetaGroupPreflightUnknown(stderr io.Writer, operationName, buildID, subject string, cause error) error {
	reason := "the response was empty"
	if cause != nil {
		reason = SanitizeTerminal(cause.Error())
	}
	precondition := buildBetaGroupPrecondition{
		Summary: fmt.Sprintf("cannot verify %s for build %s before adding beta groups: %s", subject, buildID, reason),
		Fix:     fmt.Sprintf("Re-check the current build state, then retry: asc builds info --build-id %q", buildID),
	}
	message := precondition.Summary
	if operation := strings.TrimSpace(operationName); operation != "" {
		message = fmt.Sprintf("%s: %s", operation, message)
	}
	fmt.Fprintf(stderr, "Error: %s\n", SanitizeTerminal(message))
	fmt.Fprintln(stderr, SanitizeTerminal(precondition.Fix))

	// A provider/read failure is not evidence that the build is unsuitable.
	// Keep the rendered diagnostic concise while preserving the original cause
	// so HTTP-derived exit codes and telemetry still describe that failure.
	if cause != nil {
		return WithDiagnostic(
			NewStderrReportedError(NewErrorWithCause(errors.New(message), cause)),
			DiagnosticRequestFailed,
			"",
		)
	}
	return WithJSONRecoveryHint(WithDiagnostic(NewStderrReportedError(NewValidationError(errors.New(message))), DiagnosticStateNotReady, ""), buildStateJSONHint)
}
