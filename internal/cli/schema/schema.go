package schema

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

//go:embed schema_index.json.gz
var schemaIndexData []byte

// Endpoint is a compact representation of an API endpoint.
type Endpoint struct {
	Method               string                         `json:"method"`
	Path                 string                         `json:"path"`
	Parameters           []Parameter                    `json:"parameters,omitempty"`
	RequestSchema        string                         `json:"requestSchema,omitempty"`
	RequestAttributes    map[string]any                 `json:"requestAttributes,omitempty"`
	RequestRelationships map[string]RequestRelationship `json:"requestRelationships,omitempty"`
	ResponseSchema       string                         `json:"responseSchema,omitempty"`
	getAction            string
}

type indexedEndpoint struct {
	Endpoint
	GetAction string `json:"getAction,omitempty"`
}

// RequestRelationship describes a JSON:API relationship accepted by a request.
type RequestRelationship struct {
	ResourceType string `json:"resourceType"`
	Cardinality  string `json:"cardinality"`
	Required     bool   `json:"required"`
}

// Parameter describes a query/path parameter.
type Parameter struct {
	Name     string   `json:"name"`
	In       string   `json:"in"`
	Type     string   `json:"type,omitempty"`
	Enum     []string `json:"enum,omitempty"`
	Maximum  int      `json:"maximum,omitempty"`
	Required bool     `json:"required,omitempty"`
}

// loadIndex decodes the embedded schema index once per process.
// Callers must treat the returned slice and any nested slices or maps as read-only.
var loadIndex = sync.OnceValues(func() ([]Endpoint, error) {
	gzReader, err := gzip.NewReader(bytes.NewReader(schemaIndexData))
	if err != nil {
		return nil, fmt.Errorf("schema index: %w", err)
	}

	var indexed []indexedEndpoint
	decoder := json.NewDecoder(gzReader)
	err = decoder.Decode(&indexed)
	if err == nil {
		// Read through EOF to validate the gzip trailer and reject trailing JSON.
		err = decoder.Decode(new(json.RawMessage))
		switch {
		case errors.Is(err, io.EOF):
			err = nil
		case err == nil:
			err = fmt.Errorf("unexpected JSON after endpoints")
		}
	}
	closeErr := gzReader.Close()
	if err != nil {
		return nil, fmt.Errorf("schema index: %w", err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("schema index: %w", closeErr)
	}

	endpoints := make([]Endpoint, 0, len(indexed))
	for _, item := range indexed {
		endpoint := item.Endpoint
		endpoint.getAction = item.GetAction
		endpoints = append(endpoints, endpoint)
	}
	return endpoints, nil
})

// EndpointCount returns the number of endpoints in the embedded schema index.
func EndpointCount() (int, error) {
	endpoints, err := loadIndex()
	if err != nil {
		return 0, err
	}
	return len(endpoints), nil
}

func matchEndpoint(e Endpoint, query string) bool {
	if method, path, exact := parseExactEndpointQuery(query); exact {
		return strings.EqualFold(e.Method, method) && e.Path == path
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if isActionDotNotationQuery(q) {
		return strings.EqualFold(pathToActionDotNotation(e), q) ||
			strings.EqualFold(pathToVersionedActionDotNotation(e), q)
	}
	if strings.Contains(strings.ToLower(e.Path), q) {
		return true
	}
	combined := strings.ToLower(e.Method + " " + e.Path)
	if strings.Contains(combined, q) {
		return true
	}
	dotNotation := pathToDotNotation(e.Method, e.Path)
	return strings.Contains(strings.ToLower(dotNotation), q)
}

func isActionDotNotationQuery(query string) bool {
	normalized := strings.ToLower(strings.TrimSpace(query))
	lastDot := strings.LastIndex(normalized, ".")
	if lastDot <= 0 {
		return false
	}
	action := normalized[lastDot+1:]
	switch action {
	case "list", "get", "create", "update", "delete":
		return true
	default:
		return false
	}
}

func parseExactEndpointQuery(query string) (string, string, bool) {
	parts := strings.Fields(strings.TrimSpace(query))
	if len(parts) != 2 || !strings.HasPrefix(parts[1], "/") {
		return "", "", false
	}

	method := strings.ToUpper(parts[0])
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete:
		return method, parts[1], true
	default:
		return "", "", false
	}
}

func pathToDotNotation(method, path string) string {
	trimmed := strings.TrimPrefix(path, "/")
	parts := strings.Split(trimmed, "/")

	var segments []string
	for _, p := range parts {
		if strings.HasPrefix(p, "v") && len(p) <= 3 {
			continue
		}
		if strings.HasPrefix(p, "{") {
			continue
		}
		segments = append(segments, p)
	}

	result := strings.Join(segments, ".")
	if method != "" && method != "GET" {
		result = strings.ToLower(method) + ":" + result
	}
	return result
}

func pathToActionDotNotation(endpoint Endpoint) string {
	dotPath := pathToDotNotation("", endpoint.Path)
	if dotPath == "" {
		return ""
	}

	action := strings.ToLower(endpoint.Method)
	switch endpoint.Method {
	case http.MethodGet:
		action = getEndpointAction(endpoint)
	case http.MethodPost:
		action = "create"
	case http.MethodPatch:
		action = "update"
	case http.MethodDelete:
		action = "delete"
	}

	if action == "" {
		return dotPath
	}
	return dotPath + "." + action
}

func pathToVersionedActionDotNotation(endpoint Endpoint) string {
	actionPath := pathToActionDotNotation(endpoint)
	trimmed := strings.TrimPrefix(endpoint.Path, "/")
	version, _, found := strings.Cut(trimmed, "/")
	if !found || !strings.HasPrefix(version, "v") || len(version) > 3 {
		return actionPath
	}
	return version + "." + actionPath
}

func getEndpointAction(endpoint Endpoint) string {
	switch endpoint.getAction {
	case "get", "list":
		return endpoint.getAction
	}

	trimmed := strings.TrimSuffix(endpoint.Path, "/")
	if lastSlash := strings.LastIndex(trimmed, "/"); lastSlash >= 0 {
		lastSegment := trimmed[lastSlash+1:]
		if strings.HasPrefix(lastSegment, "{") && strings.HasSuffix(lastSegment, "}") {
			return "get"
		}
	}
	return "list"
}

func normalizeMethodFilter(d *shared.Deps, raw string) (string, error) {
	method := strings.ToUpper(strings.TrimSpace(raw))
	if method == "" {
		return "", nil
	}

	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete:
		return method, nil
	default:
		return "", d.InvalidUsageErrorf("invalid --method %q (allowed: GET, POST, PATCH, DELETE)", method)
	}
}

const OutputFlagHint = "asc schema always returns JSON, so omit --output. Use --pretty for indented JSON."

// NewSchemaCommand returns the schema command built on d.
func NewSchemaCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("schema", flag.ExitOnError)
	listAll := fs.Bool("list", false, "List all endpoints (compact summary)")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")
	method := fs.String("method", "", "Filter by HTTP method (GET, POST, PATCH, DELETE)")

	return &ffcli.Command{
		Name:       "schema",
		ShortUsage: "asc schema [flags] [query]",
		ShortHelp:  "Inspect App Store Connect API endpoint schemas at runtime.",
		LongHelp: `Inspect App Store Connect API endpoint schemas at runtime.

Query by fuzzy path substring, exact method+path, or exact action dot notation.
Dot notation uses .list, .get, .create, .update, or .delete actions. Prefix an
action with v1. or v2. to select an exact API version when both exist. Queries
with no matches return an empty JSON array. Results include parameters, request
attributes and relationships, and response schema names as machine-readable JSON.

This lets agents self-serve API field names, parameter types, and allowed
values without pre-stuffed documentation.

Examples:
  asc schema apps                           # All endpoints matching "apps"
  asc schema "GET /v1/apps"                 # Exact method+path match
  asc schema apps.list                      # Dot-notation query
  asc schema v2.gameCenterAchievements.get  # Version-qualified dot notation
  asc schema --method POST apps             # Only POST endpoints for apps
  asc schema --list                         # List all 1200+ endpoints
  asc schema --list --method DELETE          # List all DELETE endpoints
  asc schema "builds" --pretty              # Pretty-print results`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			queryArgs, err := shared.ParseInterspersedFlags(fs, args)
			if misplaced, ok := errors.AsType[shared.FlagAfterTerminatorError](err); ok {
				fmt.Fprintf(d.IO.ErrOut, "Note: %s\n", misplaced)
				err = nil
			}
			if err != nil {
				if err.Error() == "flag provided but not defined: --output" {
					return shared.WithJSONRecoveryHint(d.UsageError(OutputFlagHint), OutputFlagHint)
				}
				return d.UsageErr(err)
			}

			endpoints, err := loadIndex()
			if err != nil {
				return err
			}

			methodFilter, err := normalizeMethodFilter(d, *method)
			if err != nil {
				return err
			}

			if *listAll {
				if len(queryArgs) > 0 {
					return d.UsageError("--list does not accept a query")
				}
				return listEndpoints(d.IO.Out, endpoints, methodFilter, *pretty)
			}

			if len(queryArgs) == 0 || strings.TrimSpace(strings.Join(queryArgs, " ")) == "" {
				return d.MissingUsageError("query argument is required (or use --list)")
			}

			query := strings.Join(queryArgs, " ")
			return queryEndpoints(d.IO.Out, endpoints, query, methodFilter, *pretty)
		},
	}
}

func listEndpoints(w io.Writer, endpoints []Endpoint, methodFilter string, pretty bool) error {
	type summary struct {
		Method         string `json:"method"`
		Path           string `json:"path"`
		ResponseSchema string `json:"responseSchema,omitempty"`
		ParamCount     int    `json:"paramCount"`
	}

	results := make([]summary, 0)
	for _, e := range endpoints {
		if methodFilter != "" && e.Method != methodFilter {
			continue
		}
		results = append(results, summary{
			Method:         e.Method,
			Path:           e.Path,
			ResponseSchema: e.ResponseSchema,
			ParamCount:     len(e.Parameters),
		})
	}

	return printJSON(w, results, pretty)
}

func queryEndpoints(w io.Writer, endpoints []Endpoint, query, methodFilter string, pretty bool) error {
	results := make([]Endpoint, 0)
	for _, e := range endpoints {
		if methodFilter != "" && e.Method != methodFilter {
			continue
		}
		if matchEndpoint(e, query) {
			results = append(results, e)
		}
	}

	return printJSON(w, results, pretty)
}

func printJSON(w io.Writer, data any, pretty bool) error {
	enc := json.NewEncoder(w)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(data)
}
