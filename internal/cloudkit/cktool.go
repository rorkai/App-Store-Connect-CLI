package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/credentialenv"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

type cktoolRunnerFunc func(ctx context.Context, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error

var runCKToolFn cktoolRunnerFunc = xcode.RunCKTool

// SetRunCKToolForTesting replaces the cktool subprocess runner in tests.
func SetRunCKToolForTesting(fn func(ctx context.Context, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error) func() {
	previous := runCKToolFn
	if fn == nil {
		runCKToolFn = xcode.RunCKTool
	} else {
		runCKToolFn = fn
	}
	return func() { runCKToolFn = previous }
}

func buildCKToolEnv(envKey, token string) []string {
	base := os.Environ()
	filtered := make([]string, 0, len(base)+1)
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if credentialenv.IsSensitive(name) {
			continue
		}
		filtered = append(filtered, entry)
	}
	if strings.TrimSpace(token) != "" {
		filtered = append(filtered, envKey+"="+strings.TrimSpace(token))
	}
	return filtered
}

func execCKTool(ctx context.Context, args []string, envKey, token string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	err := runCKToolFn(ctx, args, buildCKToolEnv(envKey, token), nil, &stdout, &stderr)
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.String(), stderr.String(), fmt.Errorf("cktool %s failed: %s: %w", args[0], detail, err)
		}
		return stdout.String(), stderr.String(), fmt.Errorf("cktool %s failed: %w", args[0], err)
	}
	return stdout.String(), stderr.String(), nil
}

// ExportSchema exports a container's .ckdb schema using cktool.
func ExportSchema(ctx context.Context, teamID, containerID, environment, token string) ([]byte, error) {
	args := []string{
		"export-schema",
		"--team-id", strings.TrimSpace(teamID),
		"--container-id", strings.TrimSpace(containerID),
		"--environment", strings.TrimSpace(environment),
	}
	stdout, _, err := execCKTool(ctx, args, envCKToolManagement, token)
	if err != nil {
		return nil, err
	}
	return []byte(stdout), nil
}

// ValidateSchema validates a local .ckdb schema file against a container environment.
func ValidateSchema(ctx context.Context, teamID, containerID, environment, filePath, token string) (string, error) {
	args := []string{
		"validate-schema",
		"--team-id", strings.TrimSpace(teamID),
		"--container-id", strings.TrimSpace(containerID),
		"--environment", strings.TrimSpace(environment),
		"--file", filePath,
	}
	stdout, stderr, err := execCKTool(ctx, args, envCKToolManagement, token)
	if err != nil {
		return "", err
	}
	msg := strings.TrimSpace(stdout)
	if msg == "" {
		msg = strings.TrimSpace(stderr)
	}
	return msg, nil
}

// ImportSchema imports a local .ckdb schema file into the development environment.
func ImportSchema(ctx context.Context, teamID, containerID, environment, filePath string, validate bool, token string) (string, error) {
	environment = strings.ToLower(strings.TrimSpace(environment))
	if environment != "development" {
		return "", fmt.Errorf("cktool import-schema only supports the development environment; promote schemas to production in CloudKit Console")
	}
	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(fmt.Sprintf("cktool import-schema %s (%s)", strings.TrimSpace(containerID), environment))); err != nil {
		return "", err
	}
	args := []string{
		"import-schema",
		"--team-id", strings.TrimSpace(teamID),
		"--container-id", strings.TrimSpace(containerID),
		"--environment", environment,
		"--file", filePath,
	}
	if validate {
		args = append(args, "--validate")
	}
	stdout, stderr, err := execCKTool(ctx, args, envCKToolManagement, token)
	if err != nil {
		return "", err
	}
	msg := strings.TrimSpace(stdout)
	if msg == "" {
		msg = strings.TrimSpace(stderr)
	}
	return msg, nil
}

// CKToolQueryRequest configures a cktool query-records fallback invocation.
type CKToolQueryRequest struct {
	TeamID      string
	Container   string
	Environment string
	Database    string
	Zone        string
	RecordType  string
	Filters     []string
	SortBy      []string
	DesiredKeys []string
	Limit       int
	Paginate    bool
}

// QueryRecordsCKTool queries records via cktool using a user token.
func QueryRecordsCKTool(ctx context.Context, req CKToolQueryRequest, token string) (*QueryRecordsResult, error) {
	zone := normalizeZone(req.Zone)
	limit := req.Limit
	if limit <= 0 || limit > MaxBatchSize {
		limit = MaxBatchSize
	}

	all := make([]Record, 0)
	continuation := ""
	pages := 0
	hasMore := false

	for {
		args := []string{
			"query-records",
			"--team-id", strings.TrimSpace(req.TeamID),
			"--container-id", strings.TrimSpace(req.Container),
			"--environment", strings.TrimSpace(req.Environment),
			"--database-type", strings.TrimSpace(req.Database),
			"--zone-name", zone,
			"--record-type", strings.TrimSpace(req.RecordType),
			"--limit", fmt.Sprintf("%d", limit),
		}
		if len(req.Filters) > 0 {
			args = append(args, "--filters")
			args = append(args, req.Filters...)
		}
		if len(req.SortBy) > 0 {
			args = append(args, "--sort-by")
			args = append(args, req.SortBy...)
		}
		if len(req.DesiredKeys) > 0 {
			args = append(args, "--requested-fields")
			args = append(args, req.DesiredKeys...)
		}
		if continuation != "" {
			args = append(args, "--continuation-token", continuation)
		}

		stdout, _, err := execCKTool(ctx, args, envCKToolUser, token)
		if err != nil {
			return nil, err
		}
		var page struct {
			Records           []Record `json:"records"`
			ContinuationToken string   `json:"continuationToken"`
		}
		if err := json.Unmarshal([]byte(stdout), &page); err != nil {
			return nil, fmt.Errorf("parse cktool query-records output: %w", err)
		}
		pages++
		all = append(all, page.Records...)
		continuation = strings.TrimSpace(page.ContinuationToken)
		hasMore = continuation != ""
		if !req.Paginate || !hasMore {
			break
		}
	}

	return &QueryRecordsResult{
		Container:          strings.TrimSpace(req.Container),
		Environment:        strings.TrimSpace(req.Environment),
		Database:           strings.TrimSpace(req.Database),
		Zone:               zone,
		RecordType:         strings.TrimSpace(req.RecordType),
		Records:            all,
		Count:              len(all),
		PagesFetched:       pages,
		HasMore:            hasMore,
		ContinuationMarker: continuation,
	}, nil
}
