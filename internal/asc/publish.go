package asc

// PublishMode identifies how a publish command sourced its build.
type PublishMode string

const (
	PublishModeExistingBuild PublishMode = "existing_build"
	PublishModeIPAUpload     PublishMode = "ipa_upload"
	PublishModePKGUpload     PublishMode = "pkg_upload"
	PublishModeLocalBuild    PublishMode = "local_build"
)

// PublishArchiveStageResult captures local archive stage details for nested
// publish command output.
type PublishArchiveStageResult struct {
	ArchivePath     string                `json:"archivePath"`
	BundleID        string                `json:"bundleId,omitempty"`
	Version         string                `json:"version,omitempty"`
	BuildNumber     string                `json:"buildNumber,omitempty"`
	Scheme          string                `json:"scheme,omitempty"`
	Configuration   string                `json:"configuration,omitempty"`
	DisplayName     string                `json:"displayName,omitempty"`
	ProjectCheckout *XcodeProjectCheckout `json:"projectCheckout,omitempty"`
}

// PublishExportStageResult captures local export stage details for nested
// publish command output.
type PublishExportStageResult struct {
	ArchivePath       string `json:"archivePath"`
	IPAPath           string `json:"ipaPath,omitempty"`
	PKGPath           string `json:"pkgPath,omitempty"`
	BundleID          string `json:"bundleId,omitempty"`
	Version           string `json:"version,omitempty"`
	BuildNumber       string `json:"buildNumber,omitempty"`
	DisplayName       string `json:"displayName,omitempty"`
	ExportOptionsPath string `json:"exportOptionsPath,omitempty"`
	DirectUpload      bool   `json:"directUpload"`
}

// PublishPlanStep captures a high-level dry-run step for publish flows.
type PublishPlanStep struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

// TestFlightPublishStageResult duplicates the publish summary inside
// local-build mode so agents can inspect stage-specific output.
type TestFlightPublishStageResult struct {
	BuildID                string                            `json:"buildId"`
	BuildVersion           string                            `json:"buildVersion,omitempty"`
	BuildNumber            string                            `json:"buildNumber,omitempty"`
	GroupIDs               []string                          `json:"groupIds,omitempty"`
	Uploaded               bool                              `json:"uploaded"`
	UploadOnly             bool                              `json:"uploadOnly,omitempty"`
	ProcessingState        string                            `json:"processingState,omitempty"`
	Notified               *bool                             `json:"notified,omitempty"`
	NotificationAction     BuildBetaGroupsNotificationAction `json:"notificationAction,omitempty"`
	BetaReviewSubmitted    *bool                             `json:"betaReviewSubmitted,omitempty"`
	BetaReviewSubmissionID string                            `json:"betaReviewSubmissionId,omitempty"`
}

// AppStorePublishStageResult duplicates the publish summary inside local-build
// mode so agents can inspect stage-specific output.
type AppStorePublishStageResult struct {
	BuildVersion string `json:"buildVersion,omitempty"`
	BuildNumber  string `json:"buildNumber,omitempty"`
	BuildID      string `json:"buildId"`
	VersionID    string `json:"versionId"`
	SubmissionID string `json:"submissionId,omitempty"`
	Uploaded     bool   `json:"uploaded"`
	Attached     bool   `json:"attached"`
	Submitted    bool   `json:"submitted"`
}

// Result types for the publish workflow.
type TestFlightPublishResult struct {
	Status                 string                            `json:"status,omitempty"`
	FailureStage           string                            `json:"failureStage,omitempty"`
	FailureCode            string                            `json:"failureCode,omitempty"`
	HTTPStatus             int                               `json:"httpStatus,omitempty"`
	Failure                string                            `json:"failure,omitempty"`
	CompletedStages        []string                          `json:"completedStages,omitempty"`
	Recovery               *TestNotesRecovery                `json:"recovery,omitempty"`
	NotificationRecovery   *TestFlightNotificationRecovery   `json:"notificationRecovery,omitempty"`
	Mode                   PublishMode                       `json:"mode,omitempty"`
	BuildID                string                            `json:"buildId"`
	BuildVersion           string                            `json:"buildVersion,omitempty"`
	BuildNumber            string                            `json:"buildNumber,omitempty"`
	GroupIDs               []string                          `json:"groupIds,omitempty"`
	AlreadyCoveredGroupIDs []string                          `json:"alreadyCoveredGroupIds,omitempty"`
	Uploaded               bool                              `json:"uploaded"`
	UploadOnly             bool                              `json:"uploadOnly,omitempty"`
	ProcessingState        string                            `json:"processingState,omitempty"`
	Notified               *bool                             `json:"notified,omitempty"`
	NotificationAction     BuildBetaGroupsNotificationAction `json:"notificationAction,omitempty"`
	BetaReviewSubmitted    *bool                             `json:"betaReviewSubmitted,omitempty"`
	BetaReviewSubmissionID string                            `json:"betaReviewSubmissionId,omitempty"`
	BetaReviewState        string                            `json:"betaReviewState,omitempty"`
	ExternalBuildState     string                            `json:"externalBuildState,omitempty"`
	Archive                *PublishArchiveStageResult        `json:"archive,omitempty"`
	Export                 *PublishExportStageResult         `json:"export,omitempty"`
	Publish                *TestFlightPublishStageResult     `json:"publish,omitempty"`
	// UploadWarnings lists the warnings App Store Connect attached to the
	// build upload. They do not stop the build.
	UploadWarnings []StateDetail `json:"uploadWarnings,omitempty"`
	// These list the languages of --from-dir whose What to Test notes were
	// saved, were not saved, and were sent without a confirming answer.
	SavedTestNotesLocales       []string `json:"savedTestNotesLocales,omitempty"`
	FailedTestNotesLocales      []string `json:"failedTestNotesLocales,omitempty"`
	UnconfirmedTestNotesLocales []string `json:"unconfirmedTestNotesLocales,omitempty"`
}

// ReviewSubmissionReceiptItem names one item a review submission sends to App
// Review: its resource type and ID, the review submission item that holds it
// when known, and whether the command line named it. Items a reused draft
// already held, such as staged subscription versions, have Named false.
type ReviewSubmissionReceiptItem struct {
	Type                   string `json:"type"`
	ID                     string `json:"id"`
	ReviewSubmissionItemID string `json:"reviewSubmissionItemId,omitempty"`
	Named                  bool   `json:"named"`
}

// AppStorePublishResult captures the App Store publish workflow output.
type AppStorePublishResult struct {
	Mode         PublishMode `json:"mode,omitempty"`
	DryRun       bool        `json:"dryRun,omitempty"`
	BuildVersion string      `json:"buildVersion,omitempty"`
	BuildNumber  string      `json:"buildNumber,omitempty"`
	BuildID      string      `json:"buildId"`
	VersionID    string      `json:"versionId"`
	SubmissionID string      `json:"submissionId,omitempty"`
	Uploaded     bool        `json:"uploaded"`
	Attached     bool        `json:"attached"`
	Submitted    bool        `json:"submitted"`
	// ReleaseSettings is set when the run was asked for release settings.
	ReleaseSettings *AppStoreVersionReleaseSettings `json:"releaseSettings,omitempty"`
	// ReviewItems lists every item the review submission sent to App Review.
	ReviewItems []ReviewSubmissionReceiptItem `json:"reviewItems,omitempty"`
	Plan        []PublishPlanStep             `json:"plan,omitempty"`
	Archive     *PublishArchiveStageResult    `json:"archive,omitempty"`
	Export      *PublishExportStageResult     `json:"export,omitempty"`
	Publish     *AppStorePublishStageResult   `json:"publish,omitempty"`
	// Journal is the journal file a resumable run records its steps in.
	Journal string                       `json:"journal,omitempty"`
	Steps   []AppStorePublishStepReceipt `json:"steps,omitempty"`
	// Next is the command that follows this one, such as waiting for App
	// Review after a submission.
	Next string `json:"next,omitempty"`
	// UploadWarnings lists the warnings App Store Connect attached to the
	// build upload. They do not stop the build.
	UploadWarnings []StateDetail `json:"uploadWarnings,omitempty"`
}

// AppStoreVersionReleaseSettings reports the release settings a command was
// asked to give a version. Changes names the ones it changed, or would change
// in a dry run: releaseType, earliestReleaseDate, phasedRelease.
type AppStoreVersionReleaseSettings struct {
	ReleaseType         string                               `json:"releaseType,omitempty"`
	EarliestReleaseDate string                               `json:"earliestReleaseDate,omitempty"`
	PhasedRelease       *AppStoreVersionPhasedReleaseReceipt `json:"phasedRelease,omitempty"`
	Changes             []string                             `json:"changes"`
}

// AppStoreVersionPhasedReleaseReceipt names the phased release of a version.
type AppStoreVersionPhasedReleaseReceipt struct {
	ID    string             `json:"id"`
	State PhasedReleaseState `json:"state,omitempty"`
}

// AppStorePublishStepReceipt reports one step of a resumable publish run.
// Status is done, skipped-verified (an earlier run or App Store Connect
// already had it done), redone (an earlier run did it but it no longer held,
// see Reason), or failed (Fix is the command that resumes the run).
type AppStorePublishStepReceipt struct {
	Step         string `json:"step"`
	Status       string `json:"status"`
	Reason       string `json:"reason,omitempty"`
	BuildID      string `json:"buildId,omitempty"`
	VersionID    string `json:"versionId,omitempty"`
	SubmissionID string `json:"submissionId,omitempty"`
	Fix          string `json:"fix,omitempty"`
}

// Build processing states to poll for.
const (
	BuildProcessingStateProcessing = "PROCESSING"
	BuildProcessingStateFailed     = "FAILED"
	BuildProcessingStateValid      = "VALID"
	BuildProcessingStateInvalid    = "INVALID"
)
