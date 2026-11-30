package telemetry

import (
	"encoding/json"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type Event struct {
	EventID          string           `json:"event_id"`
	SchemaVersion    uint8            `json:"schema_version"`
	ASCVersion       string           `json:"asc_version"`
	OS               string           `json:"os"`
	Arch             string           `json:"arch"`
	CommandPath      string           `json:"command_path"`
	CommandFamily    string           `json:"command_family"`
	DurationMS       uint32           `json:"duration_ms"`
	DurationBucket   string           `json:"duration_bucket"`
	ExitCode         int              `json:"exit_code"`
	Success          bool             `json:"success"`
	RuntimeContext   RuntimeContext   `json:"runtime_context"`
	InvocationSource InvocationSource `json:"invocation_source"`
	InstallID        *string          `json:"install_id"`
	SessionID        string           `json:"session_id"`
	InvocationShape  InvocationShape  `json:"invocation_shape"`
	ErrorKind        *ErrorKind       `json:"error_kind"`
	FailureStage     *FailureStage    `json:"failure_stage"`
	FailureParameter *string          `json:"failure_parameter"`
	DiagnosticCode   *string          `json:"diagnostic_code,omitempty"`
	OutcomeKind      OutcomeKind      `json:"outcome_kind,omitempty"`
	HTTPStatus       *int             `json:"http_status,omitempty"`
	// AttemptedChild is an allowlisted verb or "other", never the raw token.
	AttemptedChild *string `json:"attempted_child,omitempty"`
	// APIMethod, APIPathTemplate and APIQueryParams are set from schema v6 on,
	// for `asc api` only: the HTTP method, the request path reduced to an
	// embedded schema template or "other", and the schema names of the query
	// parameters sent. Never an identifier or a value.
	APIMethod       *string   `json:"api_method,omitempty"`
	APIPathTemplate *string   `json:"api_path_template,omitempty"`
	APIQueryParams  *[]string `json:"api_query_params,omitempty"`
	// UploadPhase and UploadSizeBucket are schema v7 fields asc does not
	// compute yet; schema v8 sends them as null.
	UploadPhase      *string `json:"upload_phase,omitempty"`
	UploadSizeBucket *string `json:"upload_size_bucket,omitempty"`
	// FirstRun is set from schema v8 on: true only on the first event of a
	// new local installation, so new installs can be counted without an ID.
	FirstRun *bool `json:"first_run,omitempty"`
	// FirstTodayOnVersion, FirstOnVersion and FirstTodayForOutcome are set from
	// schema v9 on, for local runtimes only: true on the first event of the UTC
	// day on this version, the first event ever on this version after an
	// upgrade, and the first event of the UTC day with this command path and
	// outcome. They let active installs be counted without an identifier.
	FirstTodayOnVersion  *bool `json:"first_today_on_version,omitempty"`
	FirstOnVersion       *bool `json:"first_on_version,omitempty"`
	FirstTodayForOutcome *bool `json:"first_today_for_outcome,omitempty"`
}

type OutcomeKind string

const (
	OutcomeSuccess          OutcomeKind = "success"
	OutcomeExpectedNegative OutcomeKind = "expected_negative"
	OutcomeUsageError       OutcomeKind = "usage_error"
	OutcomeAuthError        OutcomeKind = "auth_error"
	OutcomeNotFound         OutcomeKind = "not_found"
	OutcomeConflict         OutcomeKind = "conflict"
	OutcomeAPIClientError   OutcomeKind = "api_client_error"
	OutcomeAPIServerError   OutcomeKind = "api_server_error"
	OutcomeTransportError   OutcomeKind = "transport_error"
	OutcomeCancelled        OutcomeKind = "cancelled"
	OutcomeInternalError    OutcomeKind = "internal_error"
)

type InvocationShape string

const (
	InvocationShapeLeaf           InvocationShape = "leaf"
	InvocationShapeBareGroup      InvocationShape = "bare_group"
	InvocationShapeGroupWithFlags InvocationShape = "group_with_flags"
	InvocationShapeUnknownChild   InvocationShape = "unknown_child"
)

const (
	schemaVersionV5 uint8 = 5
	schemaVersionV6 uint8 = 6
	schemaVersionV8 uint8 = 8
	schemaVersionV9 uint8 = 9
)

// attemptedChildAllowlist is the only set of unknown-subcommand tokens that
// may appear on the wire. Anything else, including IDs, paths, and flags, is
// recorded as "other".
var attemptedChildAllowlist = map[string]struct{}{
	"list": {}, "get": {}, "view": {}, "show": {}, "create": {}, "add": {},
	"update": {}, "edit": {}, "set": {}, "delete": {}, "remove": {}, "rm": {},
	"download": {}, "upload": {}, "push": {}, "pull": {}, "sync": {}, "fetch": {},
	"status": {}, "info": {}, "run": {}, "start": {}, "stop": {}, "install": {},
	"help": {},
}

type ErrorKind string

const (
	ErrorKindUnknownFlag     ErrorKind = "unknown_flag"
	ErrorKindMissingRequired ErrorKind = "missing_required"
	ErrorKindInvalidValue    ErrorKind = "invalid_value"
	ErrorKindBareGroup       ErrorKind = "bare_group"
	ErrorKindAPIConflict     ErrorKind = "api_conflict"
	ErrorKindAPI5xx          ErrorKind = "api_5xx"
	ErrorKindOther           ErrorKind = "other"
)

type FailureStage string

const (
	FailureStageParse      FailureStage = "parse"
	FailureStageValidation FailureStage = "validation"
	FailureStageRequest    FailureStage = "request"
	FailureStageExecution  FailureStage = "execution"
)

type EventContext struct {
	InvocationShape  InvocationShape
	ErrorKind        ErrorKind
	FailureStage     FailureStage
	FailureParameter string
	// DiagnosticCode is populated from structured CLI errors and is sanitized
	// against the shared low-cardinality taxonomy before it reaches the wire.
	DiagnosticCode   string
	OutcomeKind      OutcomeKind
	HTTPStatus       int
	PublicStorefront bool
	// AttemptedChild is the raw unknown subcommand token. BuildEventWithContext
	// classifies it; the wire value is never this raw token.
	AttemptedChild string
	// APIMethod, APIPath and APIQueryNames are what `asc api` parsed.
	// BuildEventWithContext reduces them to schema templates and names; they
	// are never sent as given. APIQueryNames is nil when not known.
	APIMethod     string
	APIPath       string
	APIQueryNames []string
}

// processSessionID groups events from one CLI process without linking separate
// invocations of the executable.
var processSessionID = uuid.NewString()

func BuildEventWithContext(
	commandName, version string,
	duration time.Duration,
	exitCode int,
	eventContext EventContext,
) (Event, bool) {
	commandPath := sanitizeCommandName(commandName)
	if commandPath == "" {
		return Event{}, false
	}
	if shouldSkipCommand(commandPath) {
		return Event{}, false
	}

	runtimeContext := DetectRuntimeContext()
	invocationSource := DetectInvocationSource()
	var installID *string
	if shouldAttachInstallID(runtimeContext) {
		if id, ok := optedInInstallID(); ok {
			installID = &id
		}
	}

	eventContext = normalizeEventContext(eventContext, exitCode)
	family := commandFamily(commandPath)
	apiMethod, apiPathTemplate, apiQueryParams := apiOperationFields(family, eventContext)

	return Event{
		EventID:              uuid.NewString(),
		SchemaVersion:        schemaVersionV9,
		ASCVersion:           strings.TrimSpace(version),
		OS:                   runtime.GOOS,
		Arch:                 runtime.GOARCH,
		CommandPath:          commandPath,
		CommandFamily:        family,
		DurationMS:           durationMillis(duration),
		DurationBucket:       durationBucket(duration),
		ExitCode:             exitCode,
		Success:              exitCode == 0,
		RuntimeContext:       runtimeContext,
		InvocationSource:     invocationSource,
		InstallID:            installID,
		SessionID:            processSessionID,
		InvocationShape:      eventContext.InvocationShape,
		ErrorKind:            optionalErrorKind(eventContext.ErrorKind),
		FailureStage:         optionalFailureStage(eventContext.FailureStage),
		FailureParameter:     optionalFailureParameter(eventContext.FailureParameter, exitCode),
		DiagnosticCode:       optionalDiagnosticCode(eventContext.DiagnosticCode, exitCode),
		OutcomeKind:          eventContext.OutcomeKind,
		HTTPStatus:           optionalHTTPStatus(eventContext.HTTPStatus),
		AttemptedChild:       attemptedChildForShape(eventContext.InvocationShape, eventContext.AttemptedChild),
		APIMethod:            apiMethod,
		APIPathTemplate:      apiPathTemplate,
		APIQueryParams:       apiQueryParams,
		FirstRun:             new(bool),
		FirstTodayOnVersion:  new(bool),
		FirstOnVersion:       new(bool),
		FirstTodayForOutcome: new(bool),
	}, true
}

// ClassifyAttemptedChild maps an unknown subcommand token to an allowlisted
// verb or "other". It never returns the raw token.
func ClassifyAttemptedChild(token string) string {
	token = strings.ToLower(strings.TrimSpace(token))
	if token == "" || strings.HasPrefix(token, "-") || strings.ContainsAny(token, "/\\.= ") {
		return "other"
	}
	for _, r := range token {
		if r < 'a' || r > 'z' {
			return "other"
		}
	}
	if _, ok := attemptedChildAllowlist[token]; !ok {
		return "other"
	}
	return token
}

func attemptedChildForShape(shape InvocationShape, token string) *string {
	if shape != InvocationShapeUnknownChild {
		return nil
	}
	classified := ClassifyAttemptedChild(token)
	return &classified
}

func normalizeEventContext(eventContext EventContext, exitCode int) EventContext {
	switch eventContext.InvocationShape {
	case InvocationShapeLeaf, InvocationShapeBareGroup, InvocationShapeGroupWithFlags, InvocationShapeUnknownChild:
	default:
		eventContext.InvocationShape = InvocationShapeLeaf
	}

	eventContext.HTTPStatus = sanitizeHTTPStatus(eventContext.HTTPStatus)

	if exitCode == 0 {
		eventContext.ErrorKind = ""
		eventContext.FailureStage = ""
		eventContext.FailureParameter = ""
		eventContext.DiagnosticCode = ""
		eventContext.OutcomeKind = OutcomeSuccess
		eventContext.HTTPStatus = 0
		return eventContext
	}
	if eventContext.ErrorKind == "" {
		eventContext.ErrorKind = ErrorKindOther
	}
	switch eventContext.ErrorKind {
	case ErrorKindUnknownFlag:
		eventContext.FailureStage = FailureStageParse
	case ErrorKindMissingRequired, ErrorKindInvalidValue, ErrorKindBareGroup:
		eventContext.FailureStage = FailureStageValidation
	case ErrorKindAPIConflict, ErrorKindAPI5xx:
		eventContext.FailureStage = FailureStageRequest
	case ErrorKindOther:
		switch eventContext.FailureStage {
		case FailureStageParse, FailureStageValidation, FailureStageRequest, FailureStageExecution:
		default:
			eventContext.FailureStage = FailureStageExecution
		}
	default:
		eventContext.ErrorKind = ErrorKindOther
		eventContext.FailureStage = FailureStageExecution
	}
	eventContext.OutcomeKind = normalizeOutcomeKind(eventContext, exitCode)
	return eventContext
}

func normalizeOutcomeKind(eventContext EventContext, exitCode int) OutcomeKind {
	status := eventContext.HTTPStatus
	switch {
	case eventContext.PublicStorefront && (status == 401 || status == 403):
		return OutcomeAPIClientError
	case status == 401 || status == 403:
		return OutcomeAuthError
	case status == 404:
		return OutcomeNotFound
	case status == 409:
		return OutcomeConflict
	case status >= 400 && status < 500:
		return OutcomeAPIClientError
	case status >= 500:
		return OutcomeAPIServerError
	}
	switch eventContext.ErrorKind {
	case ErrorKindAPIConflict:
		return OutcomeConflict
	case ErrorKindAPI5xx:
		return OutcomeAPIServerError
	}

	switch eventContext.OutcomeKind {
	case OutcomeExpectedNegative:
		if eventContext.FailureStage == FailureStageValidation {
			return OutcomeExpectedNegative
		}
	case OutcomeUsageError:
		if exitCode == 2 && (eventContext.FailureStage == FailureStageParse || eventContext.FailureStage == FailureStageValidation) {
			return OutcomeUsageError
		}
	case OutcomeAuthError, OutcomeNotFound, OutcomeConflict, OutcomeAPIClientError, OutcomeAPIServerError, OutcomeCancelled, OutcomeInternalError:
		return eventContext.OutcomeKind
	case OutcomeTransportError:
		if eventContext.FailureStage == FailureStageRequest {
			return OutcomeTransportError
		}
	}

	if exitCode == 2 && (eventContext.FailureStage == FailureStageParse || eventContext.FailureStage == FailureStageValidation) {
		return OutcomeUsageError
	}
	if eventContext.FailureStage == FailureStageRequest {
		return OutcomeTransportError
	}
	return OutcomeInternalError
}

func optionalErrorKind(kind ErrorKind) *ErrorKind {
	if kind == "" {
		return nil
	}
	return &kind
}

func optionalFailureStage(stage FailureStage) *FailureStage {
	if stage == "" {
		return nil
	}
	return &stage
}

func optionalFailureParameter(parameter string, exitCode int) *string {
	if exitCode == 0 {
		return nil
	}
	parameter = sanitizeFailureParameter(parameter)
	if parameter == "" {
		return nil
	}
	return &parameter
}

func optionalHTTPStatus(status int) *int {
	status = sanitizeHTTPStatus(status)
	if status == 0 {
		return nil
	}
	return &status
}

func optionalDiagnosticCode(code string, exitCode int) *string {
	if exitCode == 0 {
		return nil
	}
	code = strings.TrimSpace(code)
	if !shared.IsKnownDiagnosticCode(shared.DiagnosticCode(code)) {
		return nil
	}
	return &code
}

func sanitizeHTTPStatus(status int) int {
	if status < 400 || status > 599 {
		return 0
	}
	return status
}

// MarshalJSON keeps queued records of older schemas wire-compatible while
// ensuring each schema's nullable fields are present even when null.
func (event Event) MarshalJSON() ([]byte, error) {
	type eventAlias Event
	switch event.SchemaVersion {
	case 4:
		return json.Marshal(struct {
			eventAlias
			HTTPStatus      *int      `json:"http_status"`
			DiagnosticCode  *string   `json:"diagnostic_code"`
			AttemptedChild  *string   `json:"-"`
			APIMethod       *string   `json:"-"`
			APIPathTemplate *string   `json:"-"`
			APIQueryParams  *[]string `json:"-"`
		}{
			eventAlias:     eventAlias(event),
			HTTPStatus:     event.HTTPStatus,
			DiagnosticCode: event.DiagnosticCode,
		})
	case schemaVersionV5:
		return json.Marshal(struct {
			eventAlias
			HTTPStatus      *int      `json:"http_status"`
			DiagnosticCode  *string   `json:"diagnostic_code"`
			AttemptedChild  *string   `json:"attempted_child"`
			APIMethod       *string   `json:"-"`
			APIPathTemplate *string   `json:"-"`
			APIQueryParams  *[]string `json:"-"`
		}{
			eventAlias:     eventAlias(event),
			HTTPStatus:     event.HTTPStatus,
			DiagnosticCode: event.DiagnosticCode,
			AttemptedChild: event.AttemptedChild,
		})
	case schemaVersionV6:
		return json.Marshal(struct {
			eventAlias
			HTTPStatus      *int      `json:"http_status"`
			DiagnosticCode  *string   `json:"diagnostic_code"`
			AttemptedChild  *string   `json:"attempted_child"`
			APIMethod       *string   `json:"api_method"`
			APIPathTemplate *string   `json:"api_path_template"`
			APIQueryParams  *[]string `json:"api_query_params"`
		}{
			eventAlias:      eventAlias(event),
			HTTPStatus:      event.HTTPStatus,
			DiagnosticCode:  event.DiagnosticCode,
			AttemptedChild:  event.AttemptedChild,
			APIMethod:       event.APIMethod,
			APIPathTemplate: event.APIPathTemplate,
			APIQueryParams:  event.APIQueryParams,
		})
	case schemaVersionV8:
		firstRun := event.FirstRun != nil && *event.FirstRun
		return json.Marshal(struct {
			eventAlias
			HTTPStatus           *int      `json:"http_status"`
			DiagnosticCode       *string   `json:"diagnostic_code"`
			AttemptedChild       *string   `json:"attempted_child"`
			APIMethod            *string   `json:"api_method"`
			APIPathTemplate      *string   `json:"api_path_template"`
			APIQueryParams       *[]string `json:"api_query_params"`
			UploadPhase          *string   `json:"upload_phase"`
			UploadSizeBucket     *string   `json:"upload_size_bucket"`
			FirstRun             bool      `json:"first_run"`
			FirstTodayOnVersion  *bool     `json:"-"`
			FirstOnVersion       *bool     `json:"-"`
			FirstTodayForOutcome *bool     `json:"-"`
		}{
			eventAlias:       eventAlias(event),
			HTTPStatus:       event.HTTPStatus,
			DiagnosticCode:   event.DiagnosticCode,
			AttemptedChild:   event.AttemptedChild,
			APIMethod:        event.APIMethod,
			APIPathTemplate:  event.APIPathTemplate,
			APIQueryParams:   event.APIQueryParams,
			UploadPhase:      event.UploadPhase,
			UploadSizeBucket: event.UploadSizeBucket,
			FirstRun:         firstRun,
		})
	case schemaVersionV9:
		return json.Marshal(struct {
			eventAlias
			HTTPStatus           *int      `json:"http_status"`
			DiagnosticCode       *string   `json:"diagnostic_code"`
			AttemptedChild       *string   `json:"attempted_child"`
			APIMethod            *string   `json:"api_method"`
			APIPathTemplate      *string   `json:"api_path_template"`
			APIQueryParams       *[]string `json:"api_query_params"`
			UploadPhase          *string   `json:"upload_phase"`
			UploadSizeBucket     *string   `json:"upload_size_bucket"`
			FirstRun             bool      `json:"first_run"`
			FirstTodayOnVersion  bool      `json:"first_today_on_version"`
			FirstOnVersion       bool      `json:"first_on_version"`
			FirstTodayForOutcome bool      `json:"first_today_for_outcome"`
		}{
			eventAlias:           eventAlias(event),
			HTTPStatus:           event.HTTPStatus,
			DiagnosticCode:       event.DiagnosticCode,
			AttemptedChild:       event.AttemptedChild,
			APIMethod:            event.APIMethod,
			APIPathTemplate:      event.APIPathTemplate,
			APIQueryParams:       event.APIQueryParams,
			UploadPhase:          event.UploadPhase,
			UploadSizeBucket:     event.UploadSizeBucket,
			FirstRun:             isTrue(event.FirstRun),
			FirstTodayOnVersion:  isTrue(event.FirstTodayOnVersion),
			FirstOnVersion:       isTrue(event.FirstOnVersion),
			FirstTodayForOutcome: isTrue(event.FirstTodayForOutcome),
		})
	default:
		return json.Marshal(eventAlias(event))
	}
}

func isTrue(value *bool) bool {
	return value != nil && *value
}

func sanitizeFailureParameter(parameter string) string {
	parameter = strings.TrimSpace(parameter)
	if parameter == "" {
		return ""
	}
	name := strings.SplitN(parameter, "=", 2)[0]
	name = strings.TrimLeft(name, "-")
	if name == "" || len(name) > 64 {
		return ""
	}
	if name[0] < 'a' || name[0] > 'z' || isUUIDLike(name) {
		return ""
	}
	if !isKnownFailureParameter(name) {
		return ""
	}
	for i, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			continue
		}
		if r == '-' && i > 0 {
			continue
		}
		return ""
	}
	return "--" + name
}

func isKnownFailureParameter(name string) bool {
	_, ok := knownFailureParameters[name]
	return ok
}

// Keep this list deliberately small: failure_parameter is a telemetry
// dimension, so only public flags and compatibility aliases that help diagnose
// common agent failures belong here.
var knownFailureParameters = map[string]struct{}{
	"recipient-apple-id": {},

	"access-all-builds":                 {},
	"access-type":                       {},
	"achievement-id":                    {},
	"activated":                         {},
	"active":                            {},
	"activity-id":                       {},
	"after-earned-description":          {},
	"agreement-text":                    {},
	"all":                               {},
	"all-apps":                          {},
	"all-platforms":                     {},
	"android-package-name":              {},
	"app":                               {},
	"app-clip-id":                       {},
	"app-description":                   {},
	"app-id":                            {},
	"app-store-version-id":              {},
	"apple-id":                          {},
	"archive-path":                      {},
	"archived":                          {},
	"asset-pack-identifier":             {},
	"asset-type":                        {},
	"availability-id":                   {},
	"available":                         {},
	"available-in-new-territories":      {},
	"available-on-french-store":         {},
	"background-asset-id":               {},
	"base-price":                        {},
	"base-territory":                    {},
	"batch-id":                          {},
	"bg-color":                          {},
	"before-earned-description":         {},
	"brand":                             {},
	"bucket":                            {},
	"build":                             {},
	"build-bundle-id":                   {},
	"build-id":                          {},
	"bundle":                            {},
	"bundle-dir":                        {},
	"bundle-id":                         {},
	"capability":                        {},
	"catalog-url":                       {},
	"category-id":                       {},
	"certificate":                       {},
	"certificate-type":                  {},
	"challenge-id":                      {},
	"client-id":                         {},
	"clip-id":                           {},
	"code":                              {},
	"confirm":                           {},
	"config":                            {},
	"contains-proprietary-cryptography": {},
	"contains-third-party-cryptography": {},
	"copy-metadata-from":                {},
	"copyright":                         {},
	"country":                           {},
	"csr":                               {},
	"csr-out":                           {},
	"cursor":                            {},
	"custom-app-name":                   {},
	"custom-code":                       {},
	"custom-code-id":                    {},
	"custom-page-id":                    {},
	"custom-page-version-id":            {},
	"customer-eligibilities":            {},
	"date":                              {},
	"declaration":                       {},
	"deep-link":                         {},
	"default-language":                  {},
	"delivery-id":                       {},
	"delta-id":                          {},
	"demo-account-password":             {},
	"description":                       {},
	"detail-fields":                     {},
	"developer-dir":                     {},
	"device":                            {},
	"device-family":                     {},
	"device-type":                       {},
	"devices-file":                      {},
	"domain":                            {},
	"domain-id":                         {},
	"dir":                               {},
	"dry-run":                           {},
	"duration":                          {},
	"end-date":                          {},
	"entitlements":                      {},
	"eligibility-last-subscribed-min":   {},
	"eligibility-paid-months":           {},
	"email":                             {},
	"enabled":                           {},
	"endpoint":                          {},
	"event-id":                          {},
	"events":                            {},
	"experience-id":                     {},
	"experiment-id":                     {},
	"export-xcodebuild-flag":            {},
	"expression":                        {},
	"fallback-url":                      {},
	"fastlane-dir":                      {},
	"file":                              {},
	"fields":                            {},
	"fingerprints":                      {},
	"first-name":                        {},
	"formatter":                         {},
	"framed-dir":                        {},
	"frequency":                         {},
	"game-center-group-id":              {},
	"granularity":                       {},
	"group":                             {},
	"group-id":                          {},
	"header-image-id":                   {},
	"host":                              {},
	"iap-version-fields":                {},
	"iap-id":                            {},
	"id":                                {},
	"identity-password-file":            {},
	"identifier":                        {},
	"ids":                               {},
	"image-id":                          {},
	"include":                           {},
	"input":                             {},
	"instance-id":                       {},
	"invocation-id":                     {},
	"ios-app-on-mac":                    {},
	"ipa":                               {},
	"ipa-path":                          {},
	"is-powered-by":                     {},
	"issuer-id":                         {},
	"item-id":                           {},
	"item-fields":                       {},
	"item-type":                         {},
	"key-id":                            {},
	"key-out":                           {},
	"key-type":                          {},
	"keywords":                          {},
	"language":                          {},
	"last-name":                         {},
	"leaderboard-id":                    {},
	"leaderboard-ids":                   {},
	"leaderboard-set-id":                {},
	"limit":                             {},
	"link":                              {},
	"local":                             {},
	"locale":                            {},
	"localization-id":                   {},
	"mapping-id":                        {},
	"max-mutations":                     {},
	"merchant-id":                       {},
	"message":                           {},
	"min-players":                       {},
	"minimum-validity-days":             {},
	"multiplier":                        {},
	"name":                              {},
	"next":                              {},
	"number-of-periods":                 {},
	"offer-code":                        {},
	"offer-code-id":                     {},
	"offer-eligibility":                 {},
	"offer-id":                          {},
	"offer-mode":                        {},
	"older-than":                        {},
	"one-time-code-id":                  {},
	"org":                               {},
	"os-version-filter":                 {},
	"output":                            {},
	"output-dir":                        {},
	"output-file":                       {},
	"output-path":                       {},
	"p12-out":                           {},
	"package-id":                        {},
	"paginate":                          {},
	"password-file":                     {},
	"pass-type-id":                      {},
	"patch-file":                        {},
	"path":                              {},
	"pattern":                           {},
	"percentage":                        {},
	"period-count":                      {},
	"plan":                              {},
	"platform":                          {},
	"pkg":                               {},
	"prefix":                            {},
	"price":                             {},
	"price-id":                          {},
	"price-point":                       {},
	"price-point-id":                    {},
	"prices":                            {},
	"priority":                          {},
	"private-key":                       {},
	"processing-date":                   {},
	"product-id":                        {},
	"product-ids":                       {},
	"product-type":                      {},
	"project":                           {},
	"profile":                           {},
	"profile-type":                      {},
	"promoted-purchase-id":              {},
	"promotional-text":                  {},
	"public-key":                        {},
	"public-link-limit":                 {},
	"provider":                          {},
	"quantity":                          {},
	"queue-id":                          {},
	"ref-name":                          {},
	"reference-name":                    {},
	"region":                            {},
	"release-date":                      {},
	"report-id":                         {},
	"report-type":                       {},
	"request-id":                        {},
	"resolved":                          {},
	"removed":                           {},
	"response":                          {},
	"response-fields":                   {},
	"response-state":                    {},
	"return-price-point":                {},
	"return-url":                        {},
	"review-detail":                     {},
	"review-id":                         {},
	"roles":                             {},
	"rule-id":                           {},
	"rule-language-version":             {},
	"rule-set-id":                       {},
	"run-id":                            {},
	"schedule":                          {},
	"schedule-id":                       {},
	"scheme":                            {},
	"scm-provider-id":                   {},
	"sdk":                               {},
	"scoped-player-id":                  {},
	"score":                             {},
	"screenshot-id":                     {},
	"search-detail-id":                  {},
	"secret":                            {},
	"segment-id":                        {},
	"set-id":                            {},
	"settings-file":                     {},
	"service-id":                        {},
	"shell":                             {},
	"skip-validation":                   {},
	"sku":                               {},
	"sort":                              {},
	"stars":                             {},
	"start-date":                        {},
	"state":                             {},
	"state-dir":                         {},
	"status":                            {},
	"submission":                        {},
	"submission-id":                     {},
	"submission-type":                   {},
	"submitted":                         {},
	"subtitle":                          {},
	"subtitle-color":                    {},
	"subscription-group-version-fields": {},
	"subscription-id":                   {},
	"subscription-version-fields":       {},
	"source-subscription-id":            {},
	"subtype":                           {},
	"target-subscription-id":            {},
	"team-id":                           {},
	"term":                              {},
	"territories":                       {},
	"territory":                         {},
	"territory-fields":                  {},
	"territory-limit":                   {},
	"territory-availability":            {},
	"test-notes":                        {},
	"tester":                            {},
	"tester-id":                         {},
	"tier":                              {},
	"time-code":                         {},
	"title":                             {},
	"title-color":                       {},
	"treatment-id":                      {},
	"type":                              {},
	"udid":                              {},
	"until-ref":                         {},
	"upload":                            {},
	"upload-file-id":                    {},
	"uploaded":                          {},
	"url":                               {},
	"uses-non-exempt-encryption":        {},
	"uses-third-party-content":          {},
	"value":                             {},
	"variant-id":                        {},
	"vendor":                            {},
	"vendor-id":                         {},
	"version":                           {},
	"version-id":                        {},
	"version-localization":              {},
	"visible-for-all-users":             {},
	"visible-in-app-store":              {},
	"watch":                             {},
	"watch-debounce":                    {},
	"watch-raw-dir":                     {},
	"watch-review-dir":                  {},
	"webhook":                           {},
	"webhook-id":                        {},
	"whats-new":                         {},
	"workers":                           {},
	"workflow-id":                       {},
	"xcode-version":                     {},
	"xcodebuild-flag":                   {},
}

func isUUIDLike(name string) bool {
	if len(name) != 36 {
		return false
	}
	for i, r := range name {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'f' {
			continue
		}
		return false
	}
	return true
}

func sanitizeCommandName(commandName string) string {
	commandName = strings.ToLower(strings.Join(strings.Fields(commandName), " "))
	if commandName == "" {
		return ""
	}
	if commandName == "asc" || strings.HasPrefix(commandName, "asc ") {
		return commandName
	}
	return "asc " + commandName
}

func shouldSkipCommand(commandPath string) bool {
	switch commandPath {
	case "", "asc", "asc completion", "asc version", "asc telemetry", "asc telemetry status", "asc telemetry enable", "asc telemetry disable", "asc telemetry reset-id", "asc telemetry on", "asc telemetry off":
		return true
	default:
		return false
	}
}

func commandFamily(commandPath string) string {
	parts := strings.Fields(commandPath)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

func durationMillis(d time.Duration) uint32 {
	if d <= 0 {
		return 0
	}
	ms := d.Milliseconds()
	if ms > int64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(ms)
}

func durationBucket(d time.Duration) string {
	ms := d.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	switch {
	case ms < 100:
		return "lt_100ms"
	case ms < 500:
		return "100ms_500ms"
	case ms < 1000:
		return "500ms_1s"
	case ms < 5000:
		return "1s_5s"
	case ms < 30000:
		return "5s_30s"
	default:
		return "gte_30s"
	}
}
