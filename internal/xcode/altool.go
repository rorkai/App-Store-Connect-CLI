package xcode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

var altoolValidationErrorPrefixes = []*lazyregexp.Regexp{
	{Expr: `(?i)^[[:space:]]*\*{3}[[:space:]]*error:[[:space:]]*`},
	{Expr: `(?i)^[[:space:]]*[0-9]{4}-[0-9]{2}-[0-9]{2}[[:space:]]+[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]+)?[[:space:]]+error:[[:space:]]*`},
}

type ValidateOptions struct {
	IPAPath    string
	PKGPath    string
	APIKey     string
	APIIssuer  string
	P8FilePath string
	LogWriter  io.Writer
}

type ValidateResult struct {
	IPAPath   string `json:"ipa_path,omitempty"`
	PKGPath   string `json:"pkg_path,omitempty"`
	Validated bool   `json:"validated"`
}

type BuildStatusOptions struct {
	AppleID            string
	BundleID           string
	BundleVersion      string
	BundleShortVersion string
	Platform           string
	APIKey             string
	APIIssuer          string
	P8FilePath         string
	LogWriter          io.Writer
}

type BuildStatusResult struct {
	BuildStatus      string   `json:"build_status,omitempty"`
	DeliveryUUID     string   `json:"delivery_uuid,omitempty"`
	ImportStatus     string   `json:"import_status,omitempty"`
	ProcessingErrors []string `json:"processing_errors,omitempty"`
}

func ensureAltoolAvailable(ctx context.Context) error {
	if err := ensureXcodeAvailable(ctx); err != nil {
		return err
	}
	if _, err := trustedXcodeToolPathFn(ctx, "xcrun", nil); err != nil {
		if isTrustedXcodeToolUnavailable(err, "xcrun") {
			return &CommandFailureError{message: "xcrun not available; install Xcode and ensure the active developer directory is configured", err: err}
		}
		return fmt.Errorf("locate xcrun: %w", err)
	}
	return nil
}

func Validate(ctx context.Context, opts ValidateOptions) (*ValidateResult, error) {
	opts = normalizeValidateOptions(opts)
	if err := validateValidateOptions(opts); err != nil {
		return nil, err
	}
	if err := ensureAltoolAvailable(ctx); err != nil {
		return nil, err
	}
	if opts.P8FilePath != "" {
		if err := validateExistingFile(opts.P8FilePath, "--p8-file-path"); err != nil {
			return nil, err
		}
	}
	artifactPath := opts.IPAPath
	artifactFlag := "--ipa"
	artifactName := "IPA"
	platform := ""
	if opts.PKGPath != "" {
		artifactPath = opts.PKGPath
		artifactFlag = "--pkg"
		artifactName = "PKG"
		platform = "macos"
	}
	validatedArtifact, _, err := secureopen.OpenExistingRegularFileNoFollow(artifactPath, artifactName, artifactFlag)
	if err != nil {
		return nil, err
	}
	defer validatedArtifact.Close()
	validatedInfo, err := validatedArtifact.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect validated %s: %w", artifactName, err)
	}
	snapshotPath, cleanupSnapshot, err := snapshotValidationArtifact(ctx, validatedArtifact, validatedInfo.Size(), strings.ToLower(filepath.Ext(artifactPath)))
	if err != nil {
		return nil, fmt.Errorf("prepare %s for validation: %w", artifactName, err)
	}
	defer cleanupSnapshot()
	snapshotArtifact, snapshotInfo, err := secureopen.OpenExistingRegularFileNoFollow(snapshotPath, artifactName+" validation snapshot", artifactFlag)
	if err != nil {
		return nil, fmt.Errorf("open %s validation snapshot: %w", artifactName, err)
	}
	defer snapshotArtifact.Close()
	if platform == "" {
		platform, err = inferValidatePlatformFromFile(snapshotArtifact, snapshotInfo.Size())
		if err != nil {
			return nil, err
		}
	}
	if err := runAltoolValidate(ctx, buildValidateCommand(opts, platform, snapshotPath), opts.LogWriter); err != nil {
		return nil, err
	}
	return &ValidateResult{
		IPAPath:   opts.IPAPath,
		PKGPath:   opts.PKGPath,
		Validated: true,
	}, nil
}

func BuildStatus(ctx context.Context, opts BuildStatusOptions) (*BuildStatusResult, error) {
	opts = normalizeBuildStatusOptions(opts)
	if err := validateBuildStatusOptions(opts); err != nil {
		return nil, err
	}
	if err := ensureAltoolAvailable(ctx); err != nil {
		return nil, err
	}
	if opts.P8FilePath != "" {
		if err := validateExistingFile(opts.P8FilePath, "--p8-file-path"); err != nil {
			return nil, err
		}
	}

	output, err := runAltoolAndCapture(ctx, buildBuildStatusCommand(opts), opts.LogWriter, "build-status")
	if err != nil {
		return nil, err
	}
	return parseBuildStatusOutput(output), nil
}

// SupportsBuildStatusBundleID reports whether the current altool help output
// advertises a dedicated --bundle-id flag for build-status lookups.
func SupportsBuildStatusBundleID(ctx context.Context) bool {
	helpOutput, err := altoolHelpOutputFn(ctx)
	if err != nil {
		return false
	}
	return strings.Contains(helpOutput, "--bundle-id ")
}

func validateValidateOptions(opts ValidateOptions) error {
	hasIPA := opts.IPAPath != ""
	hasPKG := opts.PKGPath != ""
	if !hasIPA && !hasPKG {
		return fmt.Errorf("--ipa or --pkg is %w", inputerror.ErrRequired)
	}
	if hasIPA && hasPKG {
		return fmt.Errorf("--ipa and --pkg are mutually exclusive")
	}
	if hasIPA && !strings.EqualFold(filepath.Ext(opts.IPAPath), ".ipa") {
		return fmt.Errorf("--ipa must end with .ipa")
	}
	if hasPKG && !strings.EqualFold(filepath.Ext(opts.PKGPath), ".pkg") {
		return fmt.Errorf("--pkg must end with .pkg")
	}
	if (opts.APIKey == "") != (opts.APIIssuer == "") {
		return fmt.Errorf("--api-key and --api-issuer must be provided together")
	}
	return nil
}

func validateBuildStatusOptions(opts BuildStatusOptions) error {
	if opts.AppleID == "" {
		return missingFlag("--apple-id")
	}
	if opts.BundleVersion == "" {
		return missingFlag("--bundle-version")
	}
	if (opts.APIKey == "") != (opts.APIIssuer == "") {
		return fmt.Errorf("--api-key and --api-issuer must be provided together")
	}
	return nil
}

func normalizeValidateOptions(opts ValidateOptions) ValidateOptions {
	opts.IPAPath = strings.TrimSpace(opts.IPAPath)
	opts.PKGPath = strings.TrimSpace(opts.PKGPath)
	opts.APIKey = strings.TrimSpace(opts.APIKey)
	opts.APIIssuer = strings.TrimSpace(opts.APIIssuer)
	opts.P8FilePath = strings.TrimSpace(opts.P8FilePath)
	return opts
}

func normalizeBuildStatusOptions(opts BuildStatusOptions) BuildStatusOptions {
	opts.AppleID = strings.TrimSpace(opts.AppleID)
	opts.BundleID = strings.TrimSpace(opts.BundleID)
	opts.BundleVersion = strings.TrimSpace(opts.BundleVersion)
	opts.BundleShortVersion = strings.TrimSpace(opts.BundleShortVersion)
	opts.Platform = strings.TrimSpace(opts.Platform)
	opts.APIKey = strings.TrimSpace(opts.APIKey)
	opts.APIIssuer = strings.TrimSpace(opts.APIIssuer)
	opts.P8FilePath = strings.TrimSpace(opts.P8FilePath)
	return opts
}

func inferValidatePlatformFromFile(ipa *os.File, size int64) (string, error) {
	info, err := readIPABundleInfoFromReaderAt(ipa, size)
	if err != nil {
		return "", inputErrorFrom("--ipa", fmt.Errorf("inspect IPA metadata before validation: %w", err))
	}
	if platform := mapAppStorePlatformToAltoolType(info.Platform); platform != "" {
		return platform, nil
	}
	return "ios", nil
}

func buildValidateCommand(opts ValidateOptions, platform, artifactPath string) []string {
	if strings.TrimSpace(platform) == "" {
		platform = "ios"
	}
	args := []string{
		"altool",
		"--validate-app",
		"--file", artifactPath,
		"--type", platform,
	}
	if opts.APIKey != "" {
		args = append(args, "--apiKey", opts.APIKey)
	}
	if opts.APIIssuer != "" {
		args = append(args, "--apiIssuer", opts.APIIssuer)
	}
	if opts.P8FilePath != "" {
		args = append(args, "--p8-file-path", opts.P8FilePath)
	}
	return args
}

func buildBuildStatusCommand(opts BuildStatusOptions) []string {
	platform := mapAppStorePlatformToAltoolType(opts.Platform)
	if platform == "" {
		platform = "ios"
	}
	args := []string{
		"altool",
		"--build-status",
		"--apple-id", opts.AppleID,
		"--bundle-version", opts.BundleVersion,
		"--platform", platform,
		"--output-format", "json",
	}
	if opts.BundleID != "" {
		args = append(args, "--bundle-id", opts.BundleID)
	}
	if opts.BundleShortVersion != "" {
		args = append(args, "--bundle-short-version-string", opts.BundleShortVersion)
	}
	if opts.APIKey != "" {
		args = append(args, "--apiKey", opts.APIKey)
	}
	if opts.APIIssuer != "" {
		args = append(args, "--apiIssuer", opts.APIIssuer)
	}
	if opts.P8FilePath != "" {
		args = append(args, "--p8-file-path", opts.P8FilePath)
	}
	return args
}

func mapAppStorePlatformToAltoolType(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "IOS":
		return "ios"
	case "TV_OS":
		return "appletvos"
	case "VISION_OS":
		return "visionos"
	case "MAC_OS":
		return "macos"
	default:
		return ""
	}
}

func runAltoolValidate(ctx context.Context, args []string, logWriter io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd, err := trustedXcodeCommand(ctx, "xcrun", args, nil)
	if err != nil {
		return err
	}
	outputTail := newTailBuffer(xcodebuildErrorTailLimit)
	combinedOutput := io.Writer(outputTail)
	if logWriter != nil {
		combinedOutput = io.MultiWriter(logWriter, outputTail)
	}
	serializedOutput := &synchronizedWriter{writer: combinedOutput}
	stdoutOutput := newAltoolValidationOutputWriter(serializedOutput)
	stderrOutput := newAltoolValidationOutputWriter(serializedOutput)
	cmd.Stdout = stdoutOutput
	cmd.Stderr = stderrOutput
	if err := runXcodeCommand(cmd); err != nil {
		failureOutput := newAltoolValidationFailureOutput(
			append(stdoutOutput.Details(), stderrOutput.Details()...),
			outputTail,
			xcodebuildErrorTailLimit,
		)
		return formatCommandOutputError(ctx, err, failureOutput, "validate", "xcrun altool", true)
	}

	details := append(stdoutOutput.Details(), stderrOutput.Details()...)
	details = UniqueDiagnosticDetails(details)
	details = boundDiagnosticDetails(details, xcodebuildErrorTailLimit)
	if len(details) == 0 {
		return nil
	}
	return &CommandFailureError{message: fmt.Sprintf("xcrun altool validate failed: %s", strings.Join(details, "; "))}
}

// altoolValidationFailureOutput renders the diagnostics altool already
// classified ahead of the raw output tail, so a recognized failure survives the
// trailing upload progress noise that would otherwise evict it. It mirrors
// xcodeDiagnosticBuffer: an untruncated tail is reported verbatim, and the
// rendered message stays within the same byte budget.
type altoolValidationFailureOutput struct {
	details []string
	tail    *tailBuffer
	limit   int
}

func newAltoolValidationFailureOutput(details []string, tail *tailBuffer, limit int) *altoolValidationFailureOutput {
	return &altoolValidationFailureOutput{
		details: UniqueDiagnosticDetails(details),
		tail:    tail,
		limit:   max(0, limit),
	}
}

func (o *altoolValidationFailureOutput) String() string {
	tail := strings.TrimSpace(o.tail.String())
	if !o.tail.Truncated() {
		return tail
	}

	detail := strings.Join(boundDiagnosticDetails(o.details, min(o.limit/2, xcodeDiagnosticPrefixLimit)), "; ")
	switch {
	case detail == "":
		return tail
	case tail == "":
		return detail
	}

	tail = strings.TrimSpace(truncateUTF8Suffix(tail, o.limit-len(detail)-len("\n")))
	if tail == "" {
		return detail
	}
	return detail + "\n" + tail
}

func (o *altoolValidationFailureOutput) Truncated() bool {
	return o.tail.Truncated()
}

func (o *altoolValidationFailureOutput) TruncationDescription() string {
	if len(o.details) == 0 {
		return o.tail.TruncationDescription()
	}
	return fmt.Sprintf("output truncated to %d bytes; preserving recognized errors and final output", o.limit)
}

func boundDiagnosticDetails(details []string, maxBytes int) []string {
	if maxBytes <= 0 {
		return nil
	}

	bounded := make([]string, 0, len(details))
	usedBytes := 0
	for _, detail := range details {
		separatorBytes := 0
		if len(bounded) > 0 {
			separatorBytes = len("; ")
		}
		remaining := maxBytes - usedBytes - separatorBytes
		if remaining <= 0 {
			break
		}

		boundedDetail := truncateUTF8Prefix(detail, remaining)
		if boundedDetail == "" {
			break
		}
		bounded = append(bounded, boundedDetail)
		usedBytes += separatorBytes + len(boundedDetail)
		if len(boundedDetail) < len(detail) {
			break
		}
	}
	return bounded
}

type altoolValidationOutputWriter struct {
	logWriter   io.Writer
	line        []byte
	details     []string
	seen        map[string]struct{}
	detailBytes int
}

type synchronizedWriter struct {
	mu     sync.Mutex
	writer io.Writer
}

func (w *synchronizedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writer.Write(p)
}

func newAltoolValidationOutputWriter(logWriter io.Writer) *altoolValidationOutputWriter {
	return &altoolValidationOutputWriter{
		logWriter: logWriter,
		seen:      make(map[string]struct{}),
	}
}

func (w *altoolValidationOutputWriter) Write(p []byte) (int, error) {
	written := len(p)
	var err error
	if w.logWriter != nil {
		written, err = w.logWriter.Write(p)
	}
	w.consume(p[:written])
	return written, err
}

func (w *altoolValidationOutputWriter) Details() []string {
	if len(w.line) > 0 {
		w.recordLine()
	}
	return append([]string(nil), w.details...)
}

func (w *altoolValidationOutputWriter) consume(p []byte) {
	for len(p) > 0 {
		newline := bytes.IndexByte(p, '\n')
		if newline < 0 {
			w.appendLine(p)
			return
		}
		w.appendLine(p[:newline])
		w.recordLine()
		p = p[newline+1:]
	}
}

func (w *altoolValidationOutputWriter) appendLine(fragment []byte) {
	remaining := xcodebuildErrorTailLimit - len(w.line)
	if remaining <= 0 {
		return
	}
	if len(fragment) > remaining {
		fragment = fragment[:remaining]
	}
	w.line = append(w.line, fragment...)
}

func (w *altoolValidationOutputWriter) recordLine() {
	detail, ok := parseAltoolValidationErrorLine(string(w.line))
	w.line = w.line[:0]
	if !ok {
		return
	}

	separatorBytes := 0
	if len(w.details) > 0 {
		separatorBytes = len("; ")
	}
	remaining := xcodebuildErrorTailLimit - w.detailBytes - separatorBytes
	if remaining <= 0 {
		return
	}
	detail = truncateUTF8Prefix(detail, remaining)
	if detail == "" {
		return
	}
	if _, exists := w.seen[detail]; exists {
		return
	}
	w.seen[detail] = struct{}{}
	w.details = append(w.details, detail)
	w.detailBytes += separatorBytes + len(detail)
}

func parseAltoolValidationErrorLine(line string) (string, bool) {
	for _, pattern := range altoolValidationErrorPrefixes {
		if match := pattern.FindStringIndex(line); match != nil {
			detail := strings.TrimSpace(line[match[1]:])
			if detail == "" {
				detail = "altool reported an unspecified validation error"
			}
			return detail, true
		}
	}
	return "", false
}

func runAltoolAndCapture(ctx context.Context, args []string, logWriter io.Writer, action string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd, err := trustedXcodeCommand(ctx, "xcrun", args, nil)
	if err != nil {
		return "", err
	}
	var stdout strings.Builder
	var stderr strings.Builder
	outputTail := newTailBuffer(xcodebuildErrorTailLimit)
	stdoutWriter := io.Writer(&stdout)
	stderrWriter := io.Writer(io.MultiWriter(&stderr, outputTail))
	if logWriter != nil {
		syncedLog := &synchronizedWriter{writer: logWriter}
		stdoutWriter = io.MultiWriter(syncedLog, &stdout)
		stderrWriter = io.MultiWriter(syncedLog, &stderr, outputTail)
	}
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter
	if err := runXcodeCommand(cmd); err != nil {
		detail := strings.TrimSpace(outputTail.String())
		if detail == "" {
			detail = strings.TrimSpace(mergeCapturedCommandOutput(stdout.String(), stderr.String()))
		}
		if detail != "" {
			if outputTail.Truncated() {
				return "", fmt.Errorf("xcrun altool %s failed (showing last %d bytes): %s", action, xcodebuildErrorTailLimit, detail)
			}
			return "", fmt.Errorf("xcrun altool %s failed: %s", action, detail)
		}
		return "", fmt.Errorf("xcrun altool %s failed: %w", action, err)
	}
	return mergeCapturedCommandOutput(stdout.String(), stderr.String()), nil
}

func mergeCapturedCommandOutput(stdout, stderr string) string {
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

func readAltoolHelpOutput(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd, err := trustedXcodeCommand(ctx, "xcrun", []string{"altool", "--help"}, nil)
	if err != nil {
		return "", err
	}
	var stdout strings.Builder
	var stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := runXcodeCommand(cmd); err != nil {
		return "", err
	}
	return mergeCapturedCommandOutput(stdout.String(), stderr.String()), nil
}

func parseBuildStatusOutput(output string) *BuildStatusResult {
	if result, ok := parseBuildStatusJSONOutput(output); ok {
		return result
	}
	return parseBuildStatusTextOutput(output)
}

func parseBuildStatusJSONOutput(output string) (*BuildStatusResult, bool) {
	payload, ok := extractBuildStatusJSONValue(output)
	if !ok {
		return nil, false
	}

	result := &BuildStatusResult{}
	populateBuildStatusResultFromJSON(result, payload)
	if result.BuildStatus == "" && result.DeliveryUUID == "" && result.ImportStatus == "" && len(result.ProcessingErrors) == 0 {
		return nil, false
	}
	result.ProcessingErrors = UniqueDiagnosticDetails(result.ProcessingErrors)
	return result, true
}

func extractBuildStatusJSONValue(output string) (any, bool) {
	for i := 0; i < len(output); i++ {
		if output[i] != '{' && output[i] != '[' {
			continue
		}

		decoder := json.NewDecoder(strings.NewReader(output[i:]))
		var payload any
		if err := decoder.Decode(&payload); err == nil {
			return payload, true
		}
	}
	return nil, false
}

func populateBuildStatusResultFromJSON(result *BuildStatusResult, value any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			switch normalizeBuildStatusKey(key) {
			case "buildstatus":
				if result.BuildStatus == "" {
					result.BuildStatus = jsonStringValue(nested)
				}
			case "deliveryuuid", "deliveryid":
				if result.DeliveryUUID == "" {
					result.DeliveryUUID = jsonStringValue(nested)
				}
			case "importstatus":
				if result.ImportStatus == "" {
					result.ImportStatus = jsonStringValue(nested)
				}
			case "processingerrors":
				result.ProcessingErrors = append(result.ProcessingErrors, extractBuildStatusJSONProcessingErrors(nested)...)
			}
			populateBuildStatusResultFromJSON(result, nested)
		}
	case []any:
		for _, nested := range typed {
			populateBuildStatusResultFromJSON(result, nested)
		}
	}
}

func extractBuildStatusJSONProcessingErrors(value any) []string {
	switch typed := value.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return nil
		}
		return []string{trimmed}
	case []any:
		var details []string
		for _, item := range typed {
			details = append(details, extractBuildStatusJSONProcessingErrors(item)...)
		}
		return details
	case map[string]any:
		var details []string
		for key, nested := range typed {
			switch normalizeBuildStatusKey(key) {
			case "code", "serverwarning", "serverwarnings":
				continue
			case "description", "detail", "details", "message", "messages":
				if text := jsonStringValue(nested); text != "" {
					details = append(details, text)
					continue
				}
			}
			details = append(details, extractBuildStatusJSONProcessingErrors(nested)...)
		}
		return details
	default:
		return nil
	}
}

func jsonStringValue(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func normalizeBuildStatusKey(key string) string {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.ReplaceAll(normalized, "-", "")
	normalized = strings.ReplaceAll(normalized, "_", "")
	normalized = strings.ReplaceAll(normalized, " ", "")
	return normalized
}

func parseBuildStatusTextOutput(output string) *BuildStatusResult {
	result := &BuildStatusResult{}
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, bufio.MaxScanTokenSize), max(bufio.MaxScanTokenSize, len(output)+1))
	inProcessingErrors := false

	for scanner.Scan() {
		line := normalizeBuildStatusLine(scanner.Text())
		if line == "" {
			continue
		}
		if inProcessingErrors {
			if key, value, ok := parseBuildStatusField(line); ok && isBuildStatusSummaryField(key) {
				inProcessingErrors = false
				assignBuildStatusField(result, key, value)
				continue
			}
			if detail := parseBuildStatusProcessingError(line); detail != "" {
				result.ProcessingErrors = append(result.ProcessingErrors, detail)
			}
			continue
		}
		if line == "PROCESSING-ERRORS:" {
			inProcessingErrors = true
			continue
		}
		if key, value, ok := parseBuildStatusField(line); ok {
			assignBuildStatusField(result, key, value)
		}
	}

	return result
}

func UniqueDiagnosticDetails(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	details := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		details = append(details, trimmed)
	}
	return details
}

func normalizeBuildStatusLine(raw string) string {
	line := strings.TrimSpace(raw)
	if line == "" {
		return ""
	}
	if strings.HasPrefix(line, "=") {
		line = strings.TrimSpace(strings.TrimLeft(line, "= "))
	}
	return line
}

func parseBuildStatusField(line string) (string, string, bool) {
	index := strings.Index(line, ":")
	if index <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(line[:index])
	value := strings.TrimSpace(line[index+1:])
	if key == "" {
		return "", "", false
	}
	for _, r := range key {
		if !unicode.IsUpper(r) && !unicode.IsDigit(r) && r != '-' {
			return "", "", false
		}
	}
	return key, value, true
}

func assignBuildStatusField(result *BuildStatusResult, key, value string) {
	if result == nil {
		return
	}
	switch normalizeBuildStatusKey(key) {
	case "buildstatus":
		result.BuildStatus = value
	case "deliveryuuid", "deliveryid":
		result.DeliveryUUID = value
	case "importstatus":
		result.ImportStatus = value
	}
}

func isBuildStatusSummaryField(key string) bool {
	switch normalizeBuildStatusKey(key) {
	case "buildstatus", "deliveryuuid", "deliveryid", "importstatus":
		return true
	default:
		return false
	}
}

func parseBuildStatusProcessingError(line string) string {
	key, value, ok := parseBuildStatusMetadataField(line)
	if ok {
		switch normalizeBuildStatusKey(key) {
		case "serverwarning", "serverwarnings", "code":
			return ""
		case "description":
			return value
		}
	}
	return strings.TrimSpace(line)
}

func parseBuildStatusMetadataField(line string) (string, string, bool) {
	index := strings.Index(line, ":")
	if index <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(line[:index])
	if key == "" {
		return "", "", false
	}
	return key, strings.TrimSpace(line[index+1:]), true
}
