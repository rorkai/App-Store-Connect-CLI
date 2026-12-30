package ads

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kballard/go-shellquote"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func TestAdsRootRegistersPlatformV1AsDefault(t *testing.T) {
	root := NewAdsCommand(newAdsTestDeps())
	if findCommand(root, "platform") != nil {
		t.Fatal("nested Platform compatibility namespace must not exist before release")
	}
	for _, spec := range appleads.PlatformEndpointSpecs() {
		cmd := findCommand(root, spec.CommandPath...)
		if cmd == nil || cmd.Exec == nil {
			t.Fatalf("missing executable command asc ads %s", strings.Join(spec.CommandPath, " "))
		}
		assertSpecFlags(t, cmd, spec)
		if spec.Context == appleads.ContextAdAccount && cmd.FlagSet.Lookup("ad-account") == nil {
			t.Fatalf("asc ads %s missing --ad-account", strings.Join(spec.CommandPath, " "))
		}
		if cmd.FlagSet.Lookup("org") != nil {
			t.Fatalf("asc ads %s must not expose legacy --org", strings.Join(spec.CommandPath, " "))
		}
		if (strings.Join(spec.CommandPath, " ") == "ad-accounts view" || strings.Join(spec.CommandPath, " ") == "ad-accounts update") && cmd.FlagSet.Lookup("id") != nil {
			t.Fatalf("asc ads %s must use --ad-account for both the path and context", strings.Join(spec.CommandPath, " "))
		}
	}
	if findCommand(root, "api", "request") == nil {
		t.Fatal("missing root Platform v1 raw request command")
	}
}

func TestAdsRawResponseCommandsExposeJSONOnlyOutput(t *testing.T) {
	tests := []struct {
		path []string
		args []string
	}{
		{path: []string{"campaigns", "find"}},
		{path: []string{"reports", "apps", "campaigns"}},
		{path: []string{"api", "request"}},
		{path: []string{"assets", "upload"}},
		{path: []string{"campaigns", "pause"}, args: []string{"--campaign", "1"}},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.path, " "), func(t *testing.T) {
			root := NewAdsCommand(newAdsTestDeps())
			path := test.path
			cmd := findCommand(root, path...)
			if cmd == nil {
				t.Fatalf("missing command asc ads %s", strings.Join(path, " "))
			}
			output := cmd.FlagSet.Lookup("output")
			if output == nil {
				t.Fatalf("asc ads %s missing --output", strings.Join(path, " "))
			}
			if output.DefValue != "json" {
				t.Fatalf("asc ads %s --output default = %q, want json", strings.Join(path, " "), output.DefValue)
			}
			args := append(append([]string(nil), test.args...), "--output", "table")
			if err := cmd.Parse(args); err != nil {
				t.Fatalf("asc ads %s parse error: %v", strings.Join(path, " "), err)
			}
			if err := cmd.Exec(context.Background(), nil); err == nil || !errors.Is(err, flag.ErrHelp) || !strings.Contains(err.Error(), `(got "table")`) {
				t.Fatalf("asc ads %s accepted --output table for a raw response: %v", strings.Join(path, " "), err)
			}
		})
	}

	for _, format := range []string{"table", "markdown"} {
		output := format
		pretty := false
		if _, err := validateAdsRawOutput(shared.OutputFlags{Output: &output, Pretty: &pretty}); err == nil || !strings.Contains(err.Error(), `(got "`+format+`")`) {
			t.Fatalf("validateAdsRawOutput(%q) error = %v", format, err)
		}
	}
}

func TestPlatformAppSearchValidationAndRepeatedStoreFronts(t *testing.T) {
	spec, ok := appleads.PlatformEndpointByCommandPath("apps", "search")
	if !ok {
		t.Fatal("missing platform apps search")
	}
	fs, flags := bindEndpointFlags(newAdsTestDeps(), spec, "test")
	_, err := collectQuery(spec, flags)
	if err == nil || !strings.Contains(err.Error(), "--query, --cpids, or --return-owned-apps") {
		t.Fatalf("empty search error = %v", err)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing {
		t.Fatalf("empty search diagnostic = %+v, %t; want required_input_missing", diagnostic, ok)
	}
	if err := fs.Set("query", "ab"); err != nil {
		t.Fatal(err)
	}
	if _, err := collectQuery(spec, flags); err == nil || !strings.Contains(err.Error(), "at least 3 characters") {
		t.Fatalf("short query error = %v", err)
	}
	if err := fs.Set("query", "test app"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("store-fronts", "us, gB"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("store-fronts", "ca"); err != nil {
		t.Fatal(err)
	}
	query, err := collectQuery(spec, flags)
	if err != nil {
		t.Fatalf("collectQuery() error: %v", err)
	}
	if got := query["storeFronts"]; len(got) != 3 || got[0] != "US" || got[1] != "GB" || got[2] != "CA" {
		t.Fatalf("storeFronts = %#v, want repeated US, GB, and CA", got)
	}
}

func TestPlatformAppSearchRejectsInvalidStoreFronts(t *testing.T) {
	spec, _ := appleads.PlatformEndpointByCommandPath("apps", "search")
	for _, occurrences := range [][]string{{"US,,GB"}, {"USA"}, {"U1"}, {"US", "CA,USA"}} {
		t.Run(strings.Join(occurrences, " "), func(t *testing.T) {
			fs, flags := bindEndpointFlags(newAdsTestDeps(), spec, "test")
			if err := fs.Set("query", "test"); err != nil {
				t.Fatal(err)
			}
			for _, storefronts := range occurrences {
				if err := fs.Set("store-fronts", storefronts); err != nil {
					t.Fatal(err)
				}
			}
			_, err := collectQuery(spec, flags)
			if err == nil {
				t.Fatalf("storefronts %q unexpectedly accepted", occurrences)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != "--store-fronts" {
				t.Fatalf("storefronts %q diagnostic = %+v, %t; want invalid_input on --store-fronts", occurrences, diagnostic, ok)
			}
		})
	}
}

func TestEndpointHelpDocumentsJSONBodyMetadata(t *testing.T) {
	root := NewAdsCommand(newAdsTestDeps())
	specs := []struct {
		prefix []string
		specs  []appleads.EndpointSpec
	}{
		{prefix: nil, specs: appleads.PlatformEndpointSpecs()},
	}
	for _, group := range specs {
		for _, spec := range group.specs {
			if spec.BodyKind == appleads.BodyNone {
				continue
			}
			path := append(append([]string(nil), group.prefix...), spec.CommandPath...)
			cmd := findCommand(root, path...)
			if cmd == nil {
				t.Fatalf("missing command asc ads %s", strings.Join(path, " "))
			}
			for _, want := range []string{
				"Schema: " + spec.BodyType,
				"Shape: " + bodyShape(spec.BodyKind),
				"Required: " + bodyRequired(spec),
			} {
				if !strings.Contains(cmd.LongHelp, want) {
					t.Fatalf("asc ads %s LongHelp = %q, want %q", strings.Join(path, " "), cmd.LongHelp, want)
				}
			}
		}
	}
}

func TestEndpointHelpExamplesRunAsWritten(t *testing.T) {
	for _, spec := range appleads.PlatformEndpointSpecs() {
		help := findCommand(NewAdsCommand(newAdsTestDeps()), spec.CommandPath...).LongHelp
		_, examples, _ := strings.Cut(help, "\nExamples:\n")
		for _, line := range strings.Split(examples, "\n") {
			if !strings.HasPrefix(line, "  asc ads ") {
				continue
			}
			fields, err := shellquote.Split(line)
			if err != nil {
				t.Fatalf("split %q: %v", line, err)
			}
			cmd := findCommand(NewAdsCommand(newAdsTestDeps()), fields[2:2+len(spec.CommandPath)]...)
			if err := cmd.FlagSet.Parse(fields[2+len(spec.CommandPath):]); err != nil {
				t.Fatalf("example %q: %v", line, err)
			}
			if cmd.FlagSet.NArg() != 0 {
				t.Fatalf("example %q: unexpected arguments %q", line, cmd.FlagSet.Args())
			}
			for _, param := range spec.QueryParams {
				if param.Required && len(param.Allowed) > 0 {
					if err := validateAllowed(param, cmd.FlagSet.Lookup(param.Flag).Value.String()); err != nil {
						t.Fatalf("example %q: %v", line, err)
					}
				}
			}
		}
	}
}

func TestPlatformNegativeKeywordResourceFlagsAreSemantic(t *testing.T) {
	root := NewAdsCommand(newAdsTestDeps())
	for _, action := range []string{"view", "update", "delete"} {
		cmd := findCommand(root, "negative-keywords", action)
		if cmd == nil {
			t.Fatalf("missing direct v1 negative-keywords %s command", action)
		}
		if cmd.FlagSet.Lookup("negative-keyword") == nil {
			t.Fatalf("negative-keywords %s missing --negative-keyword", action)
		}
		if cmd.FlagSet.Lookup("keyword") != nil {
			t.Fatalf("negative-keywords %s must not expose the targeting --keyword flag", action)
		}
	}
}

func TestPlatformQueriesRequireSelectorBodyBeforeAuth(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
	root := NewAdsCommand(newAdsTestDeps())
	for _, path := range [][]string{
		{"apps", "eligibility", "find"},
		{"targeting-keywords", "find"},
		{"negative-keywords", "find"},
	} {
		spec, ok := appleads.PlatformEndpointByCommandPath(path...)
		if !ok {
			t.Fatalf("missing platform endpoint %q", strings.Join(path, " "))
		}
		if !spec.CLIRequiresBody {
			t.Fatalf("%q must require a selector body at the CLI boundary", strings.Join(path, " "))
		}
		cmd := findCommand(root, path...)
		if cmd == nil || cmd.FlagSet.Lookup("file") == nil {
			t.Fatalf("asc ads %s must expose --file", strings.Join(path, " "))
		}
		if strings.TrimSpace(spec.BodyExample) == "" {
			t.Errorf("%q help must show a starter selector payload", strings.Join(path, " "))
		} else if err := validateEndpointBody(spec, json.RawMessage(spec.BodyExample), false); err != nil {
			t.Errorf("%q starter payload rejected: %v", strings.Join(path, " "), err)
		}
		_, flags := bindEndpointFlags(newAdsTestDeps(), spec, strings.Join(path, " "))
		err := executeEndpoint(context.Background(), newAdsTestDeps(), spec, flags)
		if !errors.Is(err, flag.ErrHelp) {
			t.Errorf("%q missing body error = %v, want pre-auth --file usage error", strings.Join(path, " "), err)
		}
		if got, want := err.Error(), "--file"; got != want {
			t.Errorf("%q missing body error = %q, want exact %q", strings.Join(path, " "), got, want)
		}
		diagnostic, ok := shared.DiagnosticFromError(err)
		if !ok {
			t.Errorf("%q missing body error has no structured diagnostic", strings.Join(path, " "))
			continue
		}
		if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--file" {
			t.Errorf("%q diagnostic = %+v, want required_input_missing for --file", strings.Join(path, " "), diagnostic)
		}
	}
}

func TestPlatformQueryMigrationValidation(t *testing.T) {
	var querySpecs []appleads.EndpointSpec
	schemaCounts := map[string]int{}
	for _, spec := range appleads.PlatformEndpointSpecs() {
		if spec.Method == "POST" && strings.HasSuffix(spec.Path, "/query") {
			querySpecs = append(querySpecs, spec)
			schemaCounts[spec.BodyType]++
		}
	}
	if got, want := len(querySpecs), 39; got != want {
		t.Fatalf("Platform query endpoint count = %d, want %d", got, want)
	}
	wantSchemaCounts := map[string]int{
		"QueryRequest":                        16,
		"AppsReportingRequest":                5,
		"BrandsReportingRequest":              5,
		"RecommendationQueryRequest":          6,
		"AuditQuery":                          1,
		"CreativeRejectionReasonQueryRequest": 1,
		"EligibilityQueryRequest":             1,
		"ImpressionShareQueryRequest":         1,
		"PolicyAssignmentQueryRequest":        1,
		"SearchTermPopularityQueryRequest":    1,
		"LowVolumeSearchTermQueryRequest":     1,
	}
	if !reflect.DeepEqual(schemaCounts, wantSchemaCounts) {
		t.Fatalf("Platform query schemas = %#v, want %#v", schemaCounts, wantSchemaCounts)
	}
	for schema := range wantSchemaCounts {
		wantFields := schema != "AuditQuery"
		wantReport := schema == "AppsReportingRequest" || schema == "BrandsReportingRequest"
		wantTimeRange := wantReport || schema == "ImpressionShareQueryRequest" || schema == "SearchTermPopularityQueryRequest" || schema == "LowVolumeSearchTermQueryRequest"
		if got := platformQuerySupportsFields(schema); got != wantFields {
			t.Errorf("platformQuerySupportsFields(%q) = %v, want %v", schema, got, wantFields)
		}
		if got := platformQuerySupportsTimeRange(schema); got != wantTimeRange {
			t.Errorf("platformQuerySupportsTimeRange(%q) = %v, want %v", schema, got, wantTimeRange)
		}
		if got := platformQueryIsReport(schema); got != wantReport {
			t.Errorf("platformQueryIsReport(%q) = %v, want %v", schema, got, wantReport)
		}
	}

	validV1 := json.RawMessage(`{"filters":[{"field":"id","operator":"EQUALS","value":"123"}],"sorting":[{"field":"id","order":"DESC"}],"pagination":{"offset":0,"pageSize":5}}`)
	validAppsReport := json.RawMessage(`{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"timeRange":{"start":"2026-08-01","end":"2026-08-02","timeZone":"ORTZ","granularity":"DAILY"},"fields":["impressions"],"pagination":{"offset":0,"pageSize":5}}`)
	validCategorySuggestion := json.RawMessage(`{"filters":[{"field":"queryType","operator":"EQUALS","value":["SEARCH"]},{"field":"category","operator":"LIKE","value":["music"]}]}`)
	validPhraseSuggestion := json.RawMessage(`{"filters":[{"field":"queryType","operator":"EQUALS","value":["SEARCH"]},{"field":"phrase","operator":"LIKE","value":["music"]}]}`)
	validChangeHistory := json.RawMessage(`{"filters":[{"field":"eventTime","operator":"GREATER_THAN","value":"2026-08-01"},{"field":"entityType","operator":"IN","value":["Campaign"]}],"sorting":[{"field":"eventTime","order":"DESC"}],"pagination":{"offset":0,"pageSize":5}}`)
	validPromotedObjectQuery := json.RawMessage(`{"filters":[{"field":"promotedObjectId","operator":"EQUALS","value":["123"]},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}],"pagination":{"offset":0,"pageSize":5}}`)
	validSearchTermPopularity := json.RawMessage(`{"filters":[{"field":"countryOrRegion","operator":"EQUALS","value":"US"}],"sorting":[{"field":"rankInGenre","sortOrder":"DESC"}],"pagination":{"offset":0,"pageSize":5}}`)
	legacyConditions := json.RawMessage(`{"conditions":null}`)
	for _, spec := range querySpecs {
		t.Run(strings.Join(spec.CommandPath, "-"), func(t *testing.T) {
			validBody := validV1
			switch {
			case spec.BodyType == "SearchTermPopularityQueryRequest":
				validBody = validSearchTermPopularity
			case spec.BodyType == "LowVolumeSearchTermQueryRequest":
				validBody = json.RawMessage(spec.BodyExample)
			case spec.BodyType == "AppsReportingRequest":
				validBody = validAppsReport
			case spec.BodyType == "AuditQuery":
				validBody = validChangeHistory
			case spec.Name == "platform-query-category-suggestions":
				validBody = validCategorySuggestion
			case spec.Name == "platform-query-phrase-suggestions":
				validBody = validPhraseSuggestion
			case spec.BodyType == "RecommendationQueryRequest":
				validBody = validPromotedObjectQuery
			}
			if err := validateEndpointBody(spec, validBody, false); err != nil {
				t.Fatalf("valid Platform v1 query rejected: %v", err)
			}
			fieldsErr := validatePlatformQueryMigration(spec, json.RawMessage(`{"fields":null}`))
			if platformQuerySupportsFields(spec.BodyType) {
				if fieldsErr != nil {
					t.Fatalf("%s must accept its documented top-level fields member: %v", spec.BodyType, fieldsErr)
				}
			} else if fieldsErr == nil || !strings.Contains(fieldsErr.Error(), `has no field-projection member`) {
				t.Fatalf("%s fields error = %v, want schema-specific rejection", spec.BodyType, fieldsErr)
			}
			err := validateEndpointBody(spec, legacyConditions, false)
			if err == nil || !strings.Contains(err.Error(), `"conditions" -> "filters"`) {
				t.Fatalf("legacy conditions error = %v, want migration hint", err)
			}
		})
	}

	campaigns, ok := appleads.PlatformEndpointByCommandPath("campaigns", "find")
	if !ok {
		t.Fatal("missing campaigns find")
	}
	if err := validateEndpointBody(campaigns, json.RawMessage(`{"filters":[{"field":"name","operator":"STARTS_WITH","value":"x"}],"sorting":[{"field":"id","order":"DESC"}]}`), false); err != nil {
		t.Fatalf("renamed v1 operator and sort order rejected: %v", err)
	}
	searchTermPopularity, ok := appleads.PlatformEndpointByCommandPath("insights", "search-term-popularity", "find")
	if !ok {
		t.Fatal("missing search term popularity find")
	}
	if err := validateEndpointBody(searchTermPopularity, json.RawMessage(`{"sorting":[{"field":"rankInGenre","sortOrder":"ASC"}]}`), false); err != nil {
		t.Fatalf("runtime search term popularity sort key rejected: %v", err)
	}
	if err := validateEndpointBody(searchTermPopularity, json.RawMessage(`{"sorting":[{"field":"rankInGenre","order":"ASC"}]}`), false); err == nil || !strings.Contains(err.Error(), `sorting "order" -> "sortOrder"`) {
		t.Fatalf("documentation-only search term popularity sort key error = %v, want runtime migration hint", err)
	}
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{name: "filter values", body: `{"filters":[{"field":"id","operator":"IN","values":null}]}`, want: `"values" -> "value"`},
		{name: "order by", body: `{"orderBy":null}`, want: `"orderBy" -> "sorting"`},
		{name: "sort order", body: `{"sorting":[{"field":"id","sortOrder":null}]}`, want: `"sortOrder" -> "order"`},
		{name: "pagination limit", body: `{"pagination":{"limit":null}}`, want: `"pagination.limit" -> "pagination.pageSize"`},
		{name: "legacy starts with", body: `{"filters":[{"field":"name","operator":"STARTSWITH","value":"x"}]}`, want: `"STARTSWITH"/"ENDSWITH" -> "STARTS_WITH"/"ENDS_WITH"`},
		{name: "legacy sort direction", body: `{"sorting":[{"field":"id","order":"DESCENDING"}]}`, want: `"ASCENDING"/"DESCENDING" -> "ASC"/"DESC"`},
		{name: "selector field projection", body: `{"selector":{"fields":["id"]}}`, want: `"selector.fields" -> top-level "fields"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateEndpointBody(campaigns, json.RawMessage(test.body), false)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validateEndpointBody() error = %v, want %q", err, test.want)
			}
		})
	}

	report, ok := appleads.PlatformEndpointByCommandPath("reports", "apps", "campaigns")
	if !ok {
		t.Fatal("missing app campaign report")
	}
	if err := validateEndpointBody(report, json.RawMessage(`{"fields":["campaignId"],"timeRange":{"start":"2026-08-01","end":"2026-08-02"},"options":{"includeRows":["GRAND_TOTAL"]}}`), false); err != nil {
		t.Fatalf("valid v1 report fields rejected: %v", err)
	}
	reportErr := validateEndpointBody(report, json.RawMessage(`{"startTime":null,"endTime":null,"timeZone":null,"granularity":null,"returnRecordsWithNoMetrics":null,"returnRowTotals":null,"returnGrandTotals":null,"selector":{"fields":null,"conditions":[{"field":"id","operator":"STARTSWITH","values":null}],"orderBy":[{"field":"id","sortOrder":"DESCENDING"}],"pagination":{"limit":null}}}`), false)
	for _, want := range []string{
		`"selector"`,
		`"conditions" -> "filters"`,
		`"values" -> "value"`,
		`"orderBy" -> "sorting"`,
		`"sortOrder" -> "order"`,
		`"pagination.limit" -> "pagination.pageSize"`,
		`"STARTSWITH"/"ENDSWITH" -> "STARTS_WITH"/"ENDS_WITH"`,
		`"ASCENDING"/"DESCENDING" -> "ASC"/"DESC"`,
		`"selector.fields" -> top-level "fields"`,
		`"startTime" -> "timeRange.start"`,
		`"endTime" -> "timeRange.end"`,
		`"timeZone" -> "timeRange.timeZone"`,
		`"granularity" -> "timeRange.granularity"`,
		`"returnRecordsWithNoMetrics": true -> add "EMPTY_METRICS"`,
		`remove "returnRowTotals"`,
		`"returnGrandTotals": true -> add "GRAND_TOTAL"`,
	} {
		if reportErr == nil || !strings.Contains(reportErr.Error(), want) {
			t.Fatalf("legacy report selector error = %v, want complete migration hint containing %q", reportErr, want)
		}
	}

	searchTermReport, ok := appleads.PlatformEndpointByCommandPath("reports", "apps", "search-terms")
	if !ok {
		t.Fatal("missing app search term report")
	}
	if err := validateEndpointBody(searchTermReport, json.RawMessage(`{"returnRecordsWithNoMetrics":true}`), false); err == nil || !strings.Contains(err.Error(), `remove "returnRecordsWithNoMetrics"; search term reports don't support EMPTY_METRICS`) {
		t.Fatalf("search term empty-metrics migration error = %v, want unsupported hint", err)
	}

	brandReport, ok := appleads.PlatformEndpointByCommandPath("reports", "brands", "campaigns")
	if !ok {
		t.Fatal("missing brand campaign report")
	}
	if err := validateEndpointBody(brandReport, json.RawMessage(`{"returnRecordsWithNoMetrics":null}`), false); err == nil || !strings.Contains(err.Error(), `BrandsOptions doesn't support EMPTY_METRICS`) {
		t.Fatalf("brand empty-metrics migration error = %v, want unsupported hint", err)
	}

	impressionShare, ok := appleads.PlatformEndpointByCommandPath("insights", "impression-share", "find")
	if !ok {
		t.Fatal("missing impression-share query")
	}
	impressionErr := validateEndpointBody(impressionShare, json.RawMessage(`{"name":null,"dateRange":null,"startTime":null}`), false)
	for _, want := range []string{`remove "name"`, `"dateRange" -> explicit "timeRange.start" and "timeRange.end"`, `"startTime" -> "timeRange.start"`} {
		if impressionErr == nil || !strings.Contains(impressionErr.Error(), want) {
			t.Fatalf("impression-share migration error = %v, want %q", impressionErr, want)
		}
	}

	createAd, ok := appleads.PlatformEndpointByCommandPath("ads", "create")
	if !ok {
		t.Fatal("missing ads create")
	}
	if err := validateEndpointBody(createAd, json.RawMessage(`{"conditions":null,"values":null,"orderBy":null}`), true); err != nil {
		t.Fatalf("non-query body must not use the query migration guard: %v", err)
	}
}

func TestPlatformQueryMigrationValidationPrecedesAuth(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
	spec, ok := appleads.PlatformEndpointByCommandPath("campaigns", "find")
	if !ok {
		t.Fatal("missing campaigns find")
	}
	file := filepath.Join(t.TempDir(), "query.json")
	if err := os.WriteFile(file, []byte(`{"conditions":[{"field":"id","operator":"EQUALS","values":["123"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, flags := bindEndpointFlags(newAdsTestDeps(), spec, "campaigns find")
	if err := fs.Set("file", file); err != nil {
		t.Fatal(err)
	}
	err := executeEndpoint(context.Background(), newAdsTestDeps(), spec, flags)
	if err == nil || !strings.Contains(err.Error(), `"conditions" -> "filters"`) || strings.Contains(err.Error(), "configuration not found") {
		t.Fatalf("executeEndpoint() error = %v, want migration validation before auth", err)
	}
	if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "filters") || strings.Contains(hint, "123") {
		t.Fatalf("expected filter migration without the supplied value, got %q", hint)
	}
}

func TestPlatformKeywordQuerySelectorValidation(t *testing.T) {
	tests := []struct {
		name    string
		path    []string
		body    string
		wantErr string
	}{
		{
			name:    "targeting empty filters",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"filters":[]}`,
			wantErr: "id, adGroupId, or campaignId",
		},
		{
			name:    "targeting legacy v5 conditions selector",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"conditions":[{"field":"campaignId","operator":"EQUALS","values":["campaign-1"]}]}`,
			wantErr: `"conditions" -> "filters"`,
		},
		{
			name:    "negative legacy v5 conditions selector",
			path:    []string{"negative-keywords", "find"},
			body:    `{"conditions":[{"field":"adGroupId","operator":"EQUALS","values":["ad-group-1"]}]}`,
			wantErr: `"conditions" -> "filters"`,
		},
		{
			name:    "targeting null legacy conditions key",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS","value":"campaign-1"}],"conditions":null}`,
			wantErr: `"conditions" -> "filters"`,
		},
		{
			name:    "targeting null legacy values key in filter",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS","value":"campaign-1","values":null}]}`,
			wantErr: `"values" -> "value"`,
		},
		{
			name:    "targeting legacy v5 values in filter",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"filters":[{"field":"campaignId","operator":"IN","values":["campaign-1"]}]}`,
			wantErr: `"values" -> "value"`,
		},
		{
			name:    "negative legacy v5 values in filter",
			path:    []string{"negative-keywords", "find"},
			body:    `{"filters":[{"field":"adGroupId","operator":"IN","values":["ad-group-1"]}]}`,
			wantErr: `"values" -> "value"`,
		},
		{
			name:    "targeting irrelevant filter",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"filters":[{"field":"name","operator":"EQUALS","value":"ignored"}]}`,
			wantErr: "id, adGroupId, or campaignId",
		},
		{
			name: "targeting id",
			path: []string{"targeting-keywords", "find"},
			body: `{"filters":[{"field":"id","operator":"EQUALS","value":"keyword-1"}]}`,
		},
		{
			name: "targeting ad group",
			path: []string{"targeting-keywords", "find"},
			body: `{"filters":[{"field":"adGroupId","operator":"EQUALS","value":"ad-group-1"}]}`,
		},
		{
			name: "targeting campaign",
			path: []string{"targeting-keywords", "find"},
			body: `{"filters":[{"field":"campaignId","operator":"EQUALS","value":"campaign-1"}]}`,
		},
		{
			name:    "negative empty filters",
			path:    []string{"negative-keywords", "find"},
			body:    `{"filters":[]}`,
			wantErr: "id or adGroupId",
		},
		{
			name:    "negative irrelevant filter",
			path:    []string{"negative-keywords", "find"},
			body:    `{"filters":[{"field":"name","operator":"EQUALS","value":"ignored"}]}`,
			wantErr: "id or adGroupId",
		},
		{
			name: "negative id",
			path: []string{"negative-keywords", "find"},
			body: `{"filters":[{"field":"id","operator":"EQUALS","value":"negative-keyword-1"}]}`,
		},
		{
			name: "negative ad group",
			path: []string{"negative-keywords", "find"},
			body: `{"filters":[{"field":"adGroupId","operator":"EQUALS","value":"ad-group-1"}]}`,
		},
		{
			name:    "negative campaign without null ad group",
			path:    []string{"negative-keywords", "find"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS","value":"campaign-1"}]}`,
			wantErr: "campaignId plus an adGroupId filter with operator IS_NULL",
		},
		{
			name:    "negative null ad group without campaign",
			path:    []string{"negative-keywords", "find"},
			body:    `{"filters":[{"field":"adGroupId","operator":"IS_NULL"}]}`,
			wantErr: "campaignId plus an adGroupId filter with operator IS_NULL",
		},
		{
			name: "negative campaign",
			path: []string{"negative-keywords", "find"},
			body: `{"filters":[{"field":"campaignId","operator":"EQUALS","value":"campaign-1"},{"field":"adGroupId","operator":"IS_NULL"}]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, ok := appleads.PlatformEndpointByCommandPath(test.path...)
			if !ok {
				t.Fatalf("missing platform endpoint %q", strings.Join(test.path, " "))
			}
			err := validateEndpointBody(spec, json.RawMessage(test.body), false)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validateEndpointBody() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateEndpointBody() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestPlatformKeywordQuerySelectorValidationPrecedesAuth(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
	for _, path := range [][]string{
		{"targeting-keywords", "find"},
		{"negative-keywords", "find"},
	} {
		t.Run(strings.Join(path, "-"), func(t *testing.T) {
			spec, ok := appleads.PlatformEndpointByCommandPath(path...)
			if !ok {
				t.Fatalf("missing platform endpoint %q", strings.Join(path, " "))
			}
			file := filepath.Join(t.TempDir(), "query.json")
			if err := os.WriteFile(file, []byte(`{"filters":[{"field":"name","operator":"EQUALS","value":"ignored"}]}`), 0o600); err != nil {
				t.Fatal(err)
			}
			fs, flags := bindEndpointFlags(newAdsTestDeps(), spec, strings.Join(path, " "))
			if err := fs.Set("file", file); err != nil {
				t.Fatal(err)
			}
			err := executeEndpoint(context.Background(), newAdsTestDeps(), spec, flags)
			if err == nil || !strings.Contains(err.Error(), "id") || strings.Contains(err.Error(), "configuration not found") {
				t.Fatalf("executeEndpoint() error = %v, want selector validation before auth", err)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "campaignId") || (path[0] == "negative-keywords" && !strings.Contains(hint, "IS_NULL")) {
				t.Fatalf("missing campaign selector guidance in %q", hint)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != "--file" {
				t.Fatalf("selector error diagnostic = %+v, %v; want invalid_input for --file", diagnostic, ok)
			}
		})
	}
}

func TestPlatformCampaignCreateRiskConfirmationPrecedesAuth(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))

	campaign, ok := appleads.PlatformEndpointByCommandPath("campaigns", "create")
	if !ok {
		t.Fatal("missing platform campaign create")
	}
	if !campaign.RiskConfirm || campaign.RiskConfirmBodyField != "status" || campaign.RiskConfirmBodyValue != "PAUSED" {
		t.Fatalf("campaign risk metadata = %+v, want paused exception", campaign)
	}
	for _, test := range []struct {
		name    string
		payload string
		confirm bool
		want    string
	}{
		{name: "missing status", payload: `{ "name": "agent-test" }`, want: `--confirm is required unless status is explicitly "PAUSED"; otherwise acknowledge potential Apple Ads spend, billing, delivery, targeting, or access impact`},
		{name: "enabled", payload: `{ "status": "ENABLED" }`, want: `--confirm is required unless status is explicitly "PAUSED"; otherwise acknowledge potential Apple Ads spend, billing, delivery, targeting, or access impact`},
		{name: "paused", payload: `{ "status": "PAUSED" }`, want: "ads: configuration not found; run 'asc ads auth login' to store Apple Ads credentials, set ASC_ADS_* environment credentials, or pass --ads-profile"},
		{name: "enabled confirmed", payload: `{ "status": "ENABLED" }`, confirm: true, want: "ads: configuration not found; run 'asc ads auth login' to store Apple Ads credentials, set ASC_ADS_* environment credentials, or pass --ads-profile"},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "campaign.json")
			if err := os.WriteFile(file, []byte(test.payload), 0o600); err != nil {
				t.Fatal(err)
			}
			_, flags := bindEndpointFlags(newAdsTestDeps(), campaign, "campaigns create")
			*flags.file = file
			if flags.confirm != nil {
				*flags.confirm = test.confirm
			}
			err := executeEndpoint(context.Background(), newAdsTestDeps(), campaign, flags)
			if err == nil {
				t.Fatalf("campaign create unexpectedly succeeded, want %q", test.want)
			}
			if !errors.Is(err, flag.ErrHelp) && strings.HasPrefix(test.want, "--confirm") {
				t.Fatalf("campaign create error = %v, want usage error", err)
			}
			if got := err.Error(); got != test.want {
				t.Fatalf("campaign create error = %q, want exact %q", got, test.want)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); strings.HasPrefix(test.want, "--confirm") && (!ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--confirm") {
				t.Fatalf("campaign create diagnostic = %+v, %v; want required_input_missing for --confirm", diagnostic, ok)
			}
		})
	}
}

func TestPlatformCampaignUpdateConfirmBeforeAuth(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))

	campaign, ok := appleads.PlatformEndpointByCommandPath("campaigns", "update")
	if !ok {
		t.Fatal("missing platform campaigns update")
	}
	if !campaign.RiskConfirm {
		t.Fatal("campaigns update must carry spend-risk confirmation metadata")
	}

	tests := []struct {
		name    string
		payload string
		confirm bool
		want    string
	}{
		{name: "paused name-only update is safe", payload: `{"name":"paused-name","status":"PAUSED"}`, want: "ads: configuration not found; run 'asc ads auth login' to store Apple Ads credentials, set ASC_ADS_* environment credentials, or pass --ads-profile"},
		{name: "missing status", payload: `{"name":"name-only"}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "enabled status", payload: `{"status":"ENABLED"}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "daily budget", payload: `{"status":"PAUSED","dailyBudget":1}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "budget order", payload: `{"status":"PAUSED","budgetOrder":"b1"}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "targeting", payload: `{"status":"PAUSED","targeting":{}}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "bid", payload: `{"status":"PAUSED","bid":1}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "start", payload: `{"status":"PAUSED","start":"2026-08-15"}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "resume", payload: `{"status":"PAUSED","resume":true}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "enabled field", payload: `{"status":"PAUSED","enabled":true}`, want: `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`},
		{name: "confirmed spend update", payload: `{"status":"ENABLED","dailyBudget":1}`, confirm: true, want: "ads: configuration not found; run 'asc ads auth login' to store Apple Ads credentials, set ASC_ADS_* environment credentials, or pass --ads-profile"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "campaign-update.json")
			if err := os.WriteFile(file, []byte(test.payload), 0o600); err != nil {
				t.Fatal(err)
			}
			_, flags := bindEndpointFlags(newAdsTestDeps(), campaign, "campaigns update")
			if err := flags.flagSet.Set("campaign", "c1"); err != nil {
				t.Fatal(err)
			}
			*flags.file = file
			if flags.confirm != nil {
				*flags.confirm = test.confirm
			}
			err := executeEndpoint(context.Background(), newAdsTestDeps(), campaign, flags)
			if err == nil {
				t.Fatalf("campaign update unexpectedly succeeded, want %q", test.want)
			}
			if got := err.Error(); got != test.want {
				t.Fatalf("campaign update error = %q, want exact %q", got, test.want)
			}
			if strings.HasPrefix(test.want, "--confirm") && !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("campaign update error = %v, want usage classification", err)
			}
		})
	}
}

func TestPlatformSpendRiskMutationsRequireConfirmationBeforeAuth(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
	for _, command := range []string{
		"ad-accounts create",
		"ad-groups create",
		"ad-groups update",
		"ads create",
		"ads update",
		"budget-orders create",
		"budget-orders update",
		"targeting-keywords create",
		"targeting-keywords update",
		"targeting-keywords create-bulk",
		"targeting-keywords update-bulk",
		"negative-keywords create",
		"negative-keywords update",
		"negative-keywords create-bulk",
		"negative-keywords update-bulk",
		"recommendations daily-budgets apply",
		"recommendations daily-budgets dismiss",
		"recommendations target-cpas apply",
		"recommendations target-cpas dismiss",
	} {
		t.Run(command, func(t *testing.T) {
			spec, ok := appleads.PlatformEndpointByCommandPath(strings.Fields(command)...)
			if !ok {
				t.Fatalf("missing %q", command)
			}
			if spec.RequiresConfirm || !spec.RiskConfirm || spec.RiskConfirmBodyField != "" {
				t.Fatalf("%q risk metadata = %+v, want unconditional risk confirmation", command, spec)
			}
			_, flags := bindEndpointFlags(newAdsTestDeps(), spec, command)
			for _, param := range spec.PathParams {
				if param.Required && !param.ContextValue {
					if err := flags.flagSet.Set(param.Flag, "resource-id"); err != nil {
						t.Fatal(err)
					}
				}
			}
			err := executeEndpoint(context.Background(), newAdsTestDeps(), spec, flags)
			if !errors.Is(err, flag.ErrHelp) || err.Error() != "--confirm is required to acknowledge potential Apple Ads spend, billing, delivery, targeting, or access impact" {
				t.Fatalf("%q error = %v, want exact pre-auth confirmation usage error", command, err)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--confirm" {
				t.Fatalf("%q diagnostic = %+v, %v; want required_input_missing for --confirm", command, diagnostic, ok)
			}
		})
	}
}

func bodyShape(kind appleads.BodyKind) string {
	switch kind {
	case appleads.BodyObject:
		return "JSON object"
	case appleads.BodyArray:
		return "JSON array"
	case appleads.BodyMultipart:
		return "multipart/form-data"
	default:
		return string(kind)
	}
}

func bodyRequired(spec appleads.EndpointSpec) string {
	if spec.BodyOptional && !spec.CLIRequiresBody {
		return "no"
	}
	return "yes"
}

func TestPlatformAdAccountUpdateBodySafeguards(t *testing.T) {
	spec, ok := appleads.PlatformEndpointByCommandPath("ad-accounts", "update")
	if !ok {
		t.Fatal("missing platform ad-account update")
	}

	if err := validateEndpointBody(spec, json.RawMessage(`{"productFeatures":["APPSTORE_APP_MANUAL"]}`), true); err == nil || !strings.Contains(err.Error(), "productFeatures") {
		t.Fatalf("productFeatures error = %v", err)
	}
	delegations := json.RawMessage(`{"delegations":[{"resourceId":"123","resourceType":"CONTENT_PROVIDER"}]}`)
	delegationErr := validateEndpointBody(spec, delegations, false)
	if delegationErr == nil || !strings.Contains(delegationErr.Error(), "--confirm") {
		t.Fatalf("delegation confirm error = %v", delegationErr)
	}
	if diagnostic, ok := shared.DiagnosticFromError(delegationErr); !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--confirm" {
		t.Fatalf("delegation confirm diagnostic = %+v, %v; want required_input_missing for --confirm", diagnostic, ok)
	}
	if err := validateEndpointBody(spec, delegations, true); err != nil {
		t.Fatalf("confirmed delegations error: %v", err)
	}
	if err := validateEndpointBody(spec, json.RawMessage(`{"delegations":[{"resourceId":"123"}]}`), true); err == nil || !strings.Contains(err.Error(), "resourceType") {
		t.Fatalf("delegation shape error = %v", err)
	}
	if spec.RequiresConfirm {
		t.Fatal("ad-account update must not require confirmation for every payload")
	}
	if err := validateEndpointBody(spec, json.RawMessage(`{"name":"Renamed"}`), false); err != nil {
		t.Fatalf("name-only update without confirmation error: %v", err)
	}
}

func TestPlatformAdAccountCreateRequiresOneProductFeature(t *testing.T) {
	spec, _ := appleads.PlatformEndpointByCommandPath("ad-accounts", "create")
	for _, test := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "empty", body: `{"name":"Account","productFeatures":[]}`, wantErr: true},
		{name: "both", body: `{"name":"Account","productFeatures":["APPSTORE_APP_MANUAL","BUSINESS_BRAND_MANUAL"]}`, wantErr: true},
		{name: "invalid", body: `{"name":"Account","productFeatures":["OTHER"]}`, wantErr: true},
		{name: "app", body: `{"name":"Account","productFeatures":["APPSTORE_APP_MANUAL"]}`},
		{name: "brand", body: `{"name":"Account","productFeatures":["BUSINESS_BRAND_MANUAL"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateEndpointBody(spec, json.RawMessage(test.body), true)
			if (err != nil) != test.wantErr {
				t.Fatalf("error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}

func TestRawPlatformRequestUsesEndpointRiskMetadata(t *testing.T) {
	if !rawPlatformRequestRequiresConfirm("POST", "v1/ad-accounts", nil) {
		t.Fatal("ad-account create must require confirmation before payload/auth work")
	}
	if rawPlatformRequestRequiresConfirm("PUT", "v1/ad-accounts/123", json.RawMessage(`{"name":"Renamed"}`)) {
		t.Fatal("name-only ad-account update must not require confirmation")
	}
	if !rawPlatformRequestRequiresConfirm("PUT", "v1/ad-accounts/123", json.RawMessage(`{"delegations":[]}`)) {
		t.Fatal("delegation replacement must require confirmation")
	}
	if !rawPlatformRequestRequiresConfirm("POST", "v1/unknown-mutation", nil) {
		t.Fatal("unknown POST must fail closed behind confirmation")
	}
	if !rawPlatformRequestRequiresConfirm("POST", "v1/campaigns", nil) {
		t.Fatal("campaign create without a body must require confirmation")
	}
	if rawPlatformRequestRequiresConfirm("POST", "v1/campaigns", json.RawMessage(`{"status":"PAUSED"}`)) {
		t.Fatal("paused campaign create must use the safe body exception")
	}
	if rawPlatformRequestRequiresConfirm("POST", "v1/campaigns/query", nil) {
		t.Fatal("known read-only campaign query must not require confirmation")
	}
	if rawPlatformRequestRequiresConfirm("PUT", "v1/campaigns/campaign-1", json.RawMessage(`{"name":"Paused","status":"PAUSED"}`)) {
		t.Fatal("paused name-only campaign update must use the safe body exception")
	}
	if !rawPlatformRequestRequiresConfirm("PUT", "v1/campaigns/campaign-1", json.RawMessage(`{"status":"PAUSED","dailyBudget":1}`)) {
		t.Fatal("campaign budget update must require confirmation")
	}
	if got, want := rawPlatformRequestConfirmMessage("PUT", "v1/campaigns/campaign-1", json.RawMessage(`{"status":"PAUSED","dailyBudget":1}`)), `--confirm is required unless status is "PAUSED" and only non-spend fields are changed`; got != want {
		t.Fatalf("campaign update confirmation message = %q, want %q", got, want)
	}
	if rawPlatformRequestRequiresConfirm("POST", "v1/metadata/apps/supported-languages/query", nil) {
		t.Fatal("known read-only POST query must not require confirmation")
	}
	if rawPlatformRequestRequiresPrePayloadConfirmation("PUT", "v1/ad-accounts/123") {
		t.Fatal("body-scoped ad-account update confirmation must wait for the payload")
	}
	if rawPlatformRequestRequiresPrePayloadConfirmation("POST", "v1/metadata/apps/supported-languages/query") {
		t.Fatal("known read-only POST query must remain confirmation-free before the payload")
	}
	if !rawPlatformRequestRequiresPrePayloadConfirmation("POST", "v1/unknown-mutation") {
		t.Fatal("unknown POST must fail closed before payload work")
	}
	if rawPlatformRequestRequiresConfirm("GET", "v1/unknown-read", nil) {
		t.Fatal("unknown GET must remain confirmation-free")
	}
	want := "--confirm is required to acknowledge " + riskConfirmationImpact
	if got := rawPlatformRequestConfirmMessage("POST", "v1/ad-accounts", nil); got != want {
		t.Fatalf("ad-account create confirmation message = %q, want %q", got, want)
	}
}

func TestValidateRawPlatformAdAccountPathIDRejectsDeleteMismatch(t *testing.T) {
	err := validateRawPlatformAdAccountPathID(newAdsTestDeps(), "DELETE", "v1/ad-accounts/PATH_ACCOUNT", "CONTEXT_ACCOUNT")
	if err == nil || !strings.Contains(err.Error(), "must match the v1/ad-accounts path ID") {
		t.Fatalf("validateRawPlatformAdAccountPathID() error = %v, want path/context mismatch", err)
	}
}

func TestRiskConfirmationHonorsExplicitSafeBodyValue(t *testing.T) {
	spec := appleads.EndpointSpec{
		RiskConfirm:          true,
		RiskConfirmBodyField: "status",
		RiskConfirmBodyValue: "PAUSED",
	}
	if riskConfirmationRequired(spec, json.RawMessage(`{"status":"PAUSED"}`)) {
		t.Fatal("explicitly paused payload must not require spend confirmation")
	}
	for _, body := range []string{`{"status":"ENABLED"}`, `{}`, `{"status":123}`, `not-json`} {
		if !riskConfirmationRequired(spec, json.RawMessage(body)) {
			t.Fatalf("payload %s unexpectedly bypassed spend confirmation", body)
		}
	}
}

func TestPlatformCampaignDeleteCommandsRequireConfirmationFirst(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
	for _, command := range [][]string{
		{"campaigns", "delete"},
		{"ad-groups", "delete"},
		{"ads", "delete"},
		{"targeting-keywords", "delete"},
		{"negative-keywords", "delete"},
		{"budget-orders", "delete"},
	} {
		spec, ok := appleads.PlatformEndpointByCommandPath(command...)
		if !ok {
			t.Fatalf("missing %q", strings.Join(command, " "))
		}
		fs, flags := bindEndpointFlags(newAdsTestDeps(), spec, "test")
		setRequiredPathParams(t, fs, spec)
		if err := executeEndpoint(context.Background(), newAdsTestDeps(), spec, flags); !errors.Is(err, flag.ErrHelp) || !strings.Contains(err.Error(), "--confirm is required") {
			t.Errorf("%q unconfirmed error = %v, want confirmation usage error", strings.Join(command, " "), err)
		}
	}
}

func TestPlatformGeoSearchSerializesFixtureQueryNames(t *testing.T) {
	spec, ok := appleads.PlatformEndpointByCommandPath("geo", "search")
	if !ok {
		t.Fatal("missing geo search")
	}
	fs, flags := bindEndpointFlags(newAdsTestDeps(), spec, "test")
	if err := fs.Parse([]string{
		"--supply-source", "appstore",
		"--query", "San Francisco",
		"--entity", "Locality",
		"--country-code", "us",
		"--eligible",
		"--offset", "20",
		"--page-size", "50",
	}); err != nil {
		t.Fatal(err)
	}
	query, err := collectQuery(spec, flags)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := query.Encode(), "countrycode=US&eligible=true&entity=Locality&offset=20&pageSize=50&query=San+Francisco&supplySource=APPSTORE"; got != want {
		t.Fatalf("geo query = %q, want %q", got, want)
	}
	if err := fs.Set("page-size", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := collectQuery(spec, flags); err == nil || !strings.Contains(err.Error(), "--page-size must be greater than 0") {
		t.Fatalf("zero page size error = %v, want pre-network validation", err)
	}
	_, flags = bindEndpointFlags(newAdsTestDeps(), spec, "test")
	*flags.queryStrings["supplySource"] = "MAPS"
	*flags.queryStrings["query"] = "x"
	if _, err := collectQuery(spec, flags); err == nil || !strings.Contains(err.Error(), "at least 2 characters") {
		t.Fatalf("short geo query error = %v", err)
	}
}

func TestPlatformCampaignPathIDsAreStringsButAdamIDIsNumeric(t *testing.T) {
	campaign, _ := appleads.PlatformEndpointByCommandPath("campaigns", "view")
	fs, flags := bindEndpointFlags(newAdsTestDeps(), campaign, "test")
	if err := fs.Set("campaign", "campaign_external_01"); err != nil {
		t.Fatal(err)
	}
	params, err := collectPathParams(campaign, flags)
	if err != nil || params["id"] != "campaign_external_01" {
		t.Fatalf("campaign path params = %#v, error = %v", params, err)
	}

	locales, _ := appleads.PlatformEndpointByCommandPath("apps", "locales", "find")
	fs, flags = bindEndpointFlags(newAdsTestDeps(), locales, "test")
	if err := fs.Set("adam-id", "not-a-number"); err != nil {
		t.Fatal(err)
	}
	if _, err := collectPathParams(locales, flags); err == nil || !strings.Contains(err.Error(), "--adam-id must be an integer") {
		t.Fatalf("adam ID error = %v", err)
	}
}

func TestPlatformCampaignPauseResumeWorkflowsUseStringIDsAndSafeConfirmation(t *testing.T) {
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
	root := NewAdsCommand(newAdsTestDeps())
	for _, test := range []struct {
		name         string
		needsConfirm bool
	}{
		{name: "pause"},
		{name: "resume", needsConfirm: true},
	} {
		name := test.name
		command := findCommand(root, "campaigns", name)
		if command == nil || command.Exec == nil {
			t.Fatalf("missing executable direct v1 campaigns %s", name)
		}
		if command.FlagSet.Lookup("ad-account") == nil || command.FlagSet.Lookup("org") != nil {
			t.Fatalf("direct v1 campaigns %s context flags are incorrect", name)
		}
		if err := command.FlagSet.Set("campaign", "campaign_external_01"); err != nil {
			t.Fatal(err)
		}
		err := command.Exec(context.Background(), nil)
		if test.needsConfirm {
			if !errors.Is(err, flag.ErrHelp) || err.Error() != "--confirm is required" {
				t.Fatalf("direct v1 campaigns %s unconfirmed error = %v, want confirmation usage error", name, err)
			}
		} else if errors.Is(err, flag.ErrHelp) && strings.Contains(err.Error(), "--confirm") {
			t.Fatalf("direct v1 campaigns %s unexpectedly requires confirmation: %v", name, err)
		}
	}
}

func TestCollectQueryValidatesEndpointSpecificLimitsAndEnums(t *testing.T) {
	customReports := appleads.EndpointSpec{
		Version:     appleads.APIVersionPlatformV1,
		QueryParams: []appleads.ParamSpec{{Name: "limit", Flag: "limit", Type: appleads.ParamInt, Max: 50}},
	}
	fs, flags := bindEndpointFlags(newAdsTestDeps(), customReports, "test")
	if err := fs.Parse([]string{"--limit", "0"}); err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	if _, err := collectQuery(customReports, flags); err == nil || !strings.Contains(err.Error(), "--limit must be between 1 and 50") {
		t.Fatalf("custom reports explicit zero limit error = %v, want min 1 error", err)
	}

	_, flags = bindEndpointFlags(newAdsTestDeps(), customReports, "test")
	*flags.queryInts["limit"] = 51
	if _, err := collectQuery(customReports, flags); err == nil || !strings.Contains(err.Error(), "--limit must be between 1 and 50") {
		t.Fatalf("custom reports limit error = %v, want max 50 error", err)
	}

	resources, _ := appleads.PlatformEndpointByCommandPath("advertiser-resources", "list")
	_, flags = bindEndpointFlags(newAdsTestDeps(), resources, "test")
	*flags.queryStrings["resourceType"] = "CONTENT_PROVIDER,APP"
	if _, err := collectQuery(resources, flags); err == nil || !strings.Contains(err.Error(), "--resource-type must be one of: CONTENT_PROVIDER, BUSINESS_BRAND") {
		t.Fatalf("resource type error = %v, want enum validation", err)
	}
}

func TestCollectPathParamsRequiresDocumentedIdentifiers(t *testing.T) {
	app, _ := appleads.PlatformEndpointByCommandPath("apps", "view")
	_, flags := bindEndpointFlags(newAdsTestDeps(), app, "test")
	if _, err := collectPathParams(app, flags); err == nil || !strings.Contains(err.Error(), "--adam-id is required") {
		t.Fatalf("path error = %v, want adam ID required", err)
	}

	*flags.pathStrings["adamId"] = "123"
	params, err := collectPathParams(app, flags)
	if err != nil {
		t.Fatalf("collectPathParams() error: %v", err)
	}
	if params["adamId"] != "123" {
		t.Fatalf("adamId = %q, want 123", params["adamId"])
	}

	*flags.pathStrings["adamId"] = "not-a-number"
	if _, err := collectPathParams(app, flags); err == nil || !strings.Contains(err.Error(), "--adam-id must be an integer") {
		t.Fatalf("path error = %v, want integer validation", err)
	}
}

func TestRawPlatformRequestRequiresAdAccount(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		path     string
		requires bool
		wantErr  string
	}{
		{name: "me", method: "GET", path: "v1/me", requires: false},
		{name: "acls absolute", method: "GET", path: "https://api.ads.apple.com/v1/acls", requires: false},
		{name: "org", method: "GET", path: "v1/orgs/123", requires: false},
		{name: "advertiser resources", method: "GET", path: "v1/advertiser-resources?resourceType=APP", requires: false},
		{name: "create ad account", method: "POST", path: "v1/ad-accounts", requires: false},
		{name: "list ad accounts defaults scoped", method: "GET", path: "v1/ad-accounts", requires: true},
		{name: "view ad account", method: "GET", path: "v1/ad-accounts/123", requires: true},
		{name: "update ad account", method: "PUT", path: "v1/ad-accounts/123", requires: true},
		{name: "unknown defaults scoped", method: "GET", path: "v1/future-resource", requires: true},
		{name: "reject wrong host", method: "GET", path: "https://example.com/v1/me", wantErr: "Apple Ads Platform API v1 URL"},
		{name: "reject userinfo", method: "GET", path: "https://example.com@api.ads.apple.com/v1/me", wantErr: "Apple Ads Platform API v1 URL"},
		{name: "reject legacy version", method: "GET", path: "v5/me", wantErr: "start with v1/"},
		{name: "reject traversal", method: "GET", path: "v1/../me", wantErr: "path traversal"},
		{name: "reject encoded traversal", method: "GET", path: "v1/%2e%2e/campaigns", wantErr: "path traversal"},
		{name: "reject network path", method: "GET", path: "v1//example.com/campaigns", wantErr: "must not escape"},
		{name: "reject embedded absolute URL", method: "GET", path: "v1/https://example.com/campaigns", wantErr: "must not escape"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kind, err := rawPlatformRequestContextKind(tt.method, tt.path)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("rawPlatformRequestContextKind() error: %v", err)
			}
			if requires := kind == appleads.ContextAdAccount; requires != tt.requires {
				t.Fatalf("requires = %t, want %t", requires, tt.requires)
			}
		})
	}
}

func TestRawPlatformRequestRejectsMultipartEndpoints(t *testing.T) {
	if got := rawPlatformRequestMultipartMessage("POST", "v1/assets/upload"); got == "" {
		t.Fatal("rawPlatformRequestMultipartMessage() = empty, want dedicated multipart guidance")
	} else {
		for _, want := range []string{"multipart", "asc ads assets upload"} {
			if !strings.Contains(got, want) {
				t.Fatalf("rawPlatformRequestMultipartMessage() = %q, want %q", got, want)
			}
		}
	}
	if got := rawPlatformRequestMultipartMessage("POST", "v1/campaigns"); got != "" {
		t.Fatalf("rawPlatformRequestMultipartMessage() for JSON endpoint = %q, want empty", got)
	}
}

func TestResolveAdAccountIDPrecedenceDoesNotUseLegacyOrg(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "ENV_ACCOUNT")
	if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{
		OrgID:       "LEGACY_ORG",
		AdAccountID: "CONFIG_ACCOUNT",
	}}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	explicit := "FLAG_ACCOUNT"
	got, source, err := resolveAdAccountIDWithSource(commonFlags{AdAccount: &explicit}, appleads.Credentials{OrgID: "PROFILE_ORG", AdAccountID: "PROFILE_ACCOUNT"})
	if err != nil || got != "FLAG_ACCOUNT" || source != "--ad-account" {
		t.Fatalf("explicit resolution = %q %q %v", got, source, err)
	}
	got, source, err = resolveAdAccountIDWithSource(commonFlags{}, appleads.Credentials{OrgID: "PROFILE_ORG", AdAccountID: "PROFILE_ACCOUNT"})
	if err != nil || got != "ENV_ACCOUNT" || source != "ASC_ADS_AD_ACCOUNT_ID" {
		t.Fatalf("env resolution = %q %q %v", got, source, err)
	}
	t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "")
	got, source, err = resolveAdAccountIDWithSource(commonFlags{}, appleads.Credentials{Profile: "ads", OrgID: "PROFILE_ORG", AdAccountID: "PROFILE_ACCOUNT"})
	if err != nil || got != "PROFILE_ACCOUNT" || source != "Ads profile ad_account_id" {
		t.Fatalf("profile resolution = %q %q %v", got, source, err)
	}
	got, source, err = resolveAdAccountIDWithSource(commonFlags{}, appleads.Credentials{Profile: "profile-without-account", OrgID: "PROFILE_ORG"})
	if err != nil || got != "" || source != "" {
		t.Fatalf("empty named profile must not inherit root ad account: %q %q %v", got, source, err)
	}
	got, source, err = resolveAdAccountIDWithSource(commonFlags{}, appleads.Credentials{OrgID: "PROFILE_ORG"})
	if err != nil || got != "CONFIG_ACCOUNT" || source != "ads.ad_account_id" {
		t.Fatalf("config resolution = %q %q %v", got, source, err)
	}
	if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{OrgID: "LEGACY_ORG"}}); err != nil {
		t.Fatalf("SaveAt(legacy) error: %v", err)
	}
	got, source, err = resolveAdAccountIDWithSource(commonFlags{}, appleads.Credentials{OrgID: "PROFILE_ORG"})
	if err != nil || got != "" || source != "" {
		t.Fatalf("legacy org must not resolve as ad account: %q %q %v", got, source, err)
	}
}

func TestNamedAdsProfileWithoutAdAccountDoesNotInheritAnotherProfileDefault(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	setAdsResolverTestEnv(t)
	t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "")
	if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{
		DefaultKeyName: "profile-a",
		AdAccountID:    "ACCOUNT_A",
		Keys: []config.AdsCredential{
			{Name: "profile-a", ClientID: "A", TeamID: "T", KeyID: "K", PrivateKeyPath: "a.pem", AdAccountID: "ACCOUNT_A"},
			{Name: "profile-b", ClientID: "B", TeamID: "T", KeyID: "K", PrivateKeyPath: "b.pem"},
		},
	}}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	profile := "profile-b"
	credentials, err := resolveCredentials(commonFlags{AdsProfile: &profile})
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	got, source, err := resolveAdAccountIDWithSource(commonFlags{}, credentials)
	if err != nil || got != "" || source != "" {
		t.Fatalf("profile-b ad account = %q source=%q error=%v, want no inherited account", got, source, err)
	}
	_, _, err = resolvePlatformClientAndAdAccountID(t.Context(), newAdsTestDeps(), commonFlags{AdsProfile: &profile}, appleads.ContextAdAccount)
	if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "asc ads auth discover") || !strings.Contains(hint, "--ad-account") || strings.Contains(hint, profile) {
		t.Fatalf("expected account discovery without the profile name, got %q", hint)
	}
}

func TestAdsAuthDiscoveryPreservesInt64Identifiers(t *testing.T) {
	const largeID = "9007199254740993"
	if got := discoveryUserSummary(json.RawMessage(`{"userId":` + largeID + `}`)); got != largeID {
		t.Fatalf("discoveryUserSummary() = %q, want %q", got, largeID)
	}

	accounts, err := summarizePlatformACLAccounts(
		appleads.RawResponse(`{"result":{"acls":[{"adAccount":{"id":`+largeID+`,"orgId":`+largeID+`,"name":"Large"},"roles":["Admin"]}]}}`),
		largeID,
	)
	if err != nil {
		t.Fatalf("summarizePlatformACLAccounts() error: %v", err)
	}
	if len(accounts) != 1 || accounts[0].AdAccountID != largeID || accounts[0].OrgID != largeID || accounts[0].Name != "Large" || !accounts[0].Active {
		t.Fatalf("accounts = %+v, want exact active int64 identifiers", accounts)
	}
	if got := strings.Join(accounts[0].Roles, ","); got != "Admin" {
		t.Fatalf("roles = %q, want Admin", got)
	}
}

func TestPlatformAssetQueryDefaultBody(t *testing.T) {
	spec, _ := appleads.PlatformEndpointByCommandPath("assets", "find")
	d := newAdsTestDeps()
	fs, flags := bindEndpointFlags(d, spec, "assets find")
	body, err := readBody(d, spec, flags)
	if err != nil || string(body) != "{}" {
		t.Fatalf("default asset query = %s, error = %v, want empty JSON object", body, err)
	}
	file := filepath.Join(t.TempDir(), "query.json")
	const query = `{"pagination":{"offset":0,"pageSize":1}}`
	if err := os.WriteFile(file, []byte(query), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("file", file); err != nil {
		t.Fatal(err)
	}
	if body, err := readBody(d, spec, flags); err != nil || string(body) != query {
		t.Fatalf("explicit asset query = %s, error = %v, want %s", body, err, query)
	}
}

func TestPlatformOptionalBodyAndUnboundedLimit(t *testing.T) {
	spec := appleads.EndpointSpec{
		Name:         "platform-query",
		Method:       "POST",
		Path:         "v1/resources/query",
		Version:      appleads.APIVersionPlatformV1,
		Context:      appleads.ContextAdAccount,
		BodyKind:     appleads.BodyObject,
		BodyOptional: true,
		QueryParams: []appleads.ParamSpec{{
			Name: "limit",
			Flag: "limit",
			Type: appleads.ParamInt,
		}},
	}
	fs, flags := bindEndpointFlags(newAdsTestDeps(), spec, "platform query")
	body, err := readBody(newAdsTestDeps(), spec, flags)
	if err != nil || body != nil {
		t.Fatalf("optional body = %s error = %v, want nil", body, err)
	}
	if err := fs.Set("limit", "50000"); err != nil {
		t.Fatalf("Set(limit) error: %v", err)
	}
	query, err := collectQuery(spec, flags)
	if err != nil || query.Get("limit") != "50000" {
		t.Fatalf("query = %v error = %v", query, err)
	}
	if got := appleads.MaxPageLimit(spec); got != 0 {
		t.Fatalf("MaxPageLimit() = %d, want no cap", got)
	}
}

func TestCollectQueryHonorsGenericIntegerMax(t *testing.T) {
	spec := appleads.EndpointSpec{
		Name:    "platform-page-size",
		Method:  "GET",
		Path:    "v1/resources",
		Version: appleads.APIVersionPlatformV1,
		QueryParams: []appleads.ParamSpec{{
			Name: "pageSize",
			Flag: "page-size",
			Type: appleads.ParamInt,
			Max:  50,
		}},
	}
	_, flags := bindEndpointFlags(newAdsTestDeps(), spec, "platform page-size")
	*flags.queryInts["pageSize"] = 50
	query, err := collectQuery(spec, flags)
	if err != nil {
		t.Fatalf("collectQuery(max) error: %v", err)
	}
	if got := query.Get("pageSize"); got != "50" {
		t.Fatalf("pageSize at max = %q, want 50", got)
	}

	*flags.queryInts["pageSize"] = 51
	if _, err := collectQuery(spec, flags); err == nil || !strings.Contains(err.Error(), "--page-size must be at most 50") {
		t.Fatalf("collectQuery(max+1) error = %v, want max validation", err)
	}

	spec.QueryParams[0].Max = 0
	*flags.queryInts["pageSize"] = 50000
	query, err = collectQuery(spec, flags)
	if err != nil {
		t.Fatalf("collectQuery(unbounded) error: %v", err)
	}
	if got := query.Get("pageSize"); got != "50000" {
		t.Fatalf("unbounded pageSize = %q, want 50000", got)
	}
}

func TestResolveCredentialsPrefersExplicitProfileAndStrictRejectsMixedSources(t *testing.T) {
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	if err := appleads.StoreCredentialsConfigAt("profile-a", appleads.Credentials{
		ClientID:       "CLIENT",
		TeamID:         "TEAM",
		KeyID:          "KEY",
		PrivateKeyPath: "private-key.pem",
		OrgID:          "ORG",
	}, configPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt() error: %v", err)
	}

	profileName := "profile-a"
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")
	credentials, err := resolveCredentials(commonFlags{AdsProfile: &profileName})
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if credentials.Profile != "profile-a" || credentials.AccessToken != "" || credentials.ClientID != "CLIENT" {
		t.Fatalf("credentials = %+v, want stored profile over access token", credentials)
	}

	t.Setenv("ASC_ADS_STRICT_AUTH", "1")
	_, err = resolveCredentials(commonFlags{AdsProfile: &profileName})
	if err == nil || !strings.Contains(err.Error(), "mixed Apple Ads authentication sources") {
		t.Fatalf("strict mixed source error = %v", err)
	}
}

func TestEnvCredentialsRejectsInvalidPrivateKeyBase64(t *testing.T) {
	t.Setenv("ASC_ADS_CLIENT_ID", "CLIENT")
	t.Setenv("ASC_ADS_TEAM_ID", "TEAM")
	t.Setenv("ASC_ADS_KEY_ID", "KEY")
	t.Setenv("ASC_ADS_PRIVATE_KEY_B64", "not-base64")

	_, _, err := envCredentials()
	if err == nil || !strings.Contains(err.Error(), "ASC_ADS_PRIVATE_KEY_B64 is not valid base64") {
		t.Fatalf("envCredentials() error = %v, want invalid base64 error", err)
	}
}

func TestResolveCredentialsStrictRejectsAccessTokenAndKeyEnv(t *testing.T) {
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")
	t.Setenv("ASC_ADS_STRICT_AUTH", "1")
	t.Setenv("ASC_ADS_CLIENT_ID", "CLIENT")
	t.Setenv("ASC_ADS_TEAM_ID", "TEAM")
	t.Setenv("ASC_ADS_KEY_ID", "KEY")
	t.Setenv("ASC_ADS_PRIVATE_KEY_PATH", "private-key.pem")

	_, err := resolveCredentials(commonFlags{})
	if err == nil || !strings.Contains(err.Error(), "mixed Apple Ads authentication sources") {
		t.Fatalf("resolveCredentials() error = %v, want mixed source error", err)
	}
}

func TestResolveCredentialsRejectsPartialEnvBeforeStoredFallback(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_CLIENT_ID", "CLIENT")
	if err := appleads.StoreCredentialsConfigAt("profile-a", appleads.Credentials{
		ClientID:       "STORED_CLIENT",
		TeamID:         "STORED_TEAM",
		KeyID:          "STORED_KEY",
		PrivateKeyPath: "stored-private-key.pem",
		OrgID:          "ORG",
	}, configPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt() error: %v", err)
	}

	_, err := resolveCredentials(commonFlags{})
	if err == nil || !strings.Contains(err.Error(), "incomplete Apple Ads environment credentials") {
		t.Fatalf("resolveCredentials() error = %v, want incomplete env error", err)
	}
}

func TestCollectQueryIncludesAllowedValidValues(t *testing.T) {
	resources, _ := appleads.PlatformEndpointByCommandPath("advertiser-resources", "list")
	_, flags := bindEndpointFlags(newAdsTestDeps(), resources, "test")
	*flags.queryStrings["resourceType"] = "CONTENT_PROVIDER"
	query, err := collectQuery(resources, flags)
	if err != nil {
		t.Fatalf("collectQuery() error: %v", err)
	}
	want := url.Values{"resourceType": {"CONTENT_PROVIDER"}}
	if query.Encode() != want.Encode() {
		t.Fatalf("query = %s, want %s", query.Encode(), want.Encode())
	}
}

func findCommand(root *ffcli.Command, path ...string) *ffcli.Command {
	current := root
	for _, part := range path {
		var next *ffcli.Command
		for _, sub := range current.Subcommands {
			if sub.Name == part {
				next = sub
				break
			}
		}
		if next == nil {
			return nil
		}
		current = next
	}
	return current
}

func assertSpecFlags(t *testing.T, cmd *ffcli.Command, spec appleads.EndpointSpec) {
	t.Helper()
	for _, name := range []string{"ads-profile", "output"} {
		if cmd.FlagSet.Lookup(name) == nil {
			t.Fatalf("asc ads %s missing --%s", strings.Join(spec.CommandPath, " "), name)
		}
	}
	for _, param := range spec.PathParams {
		if cmd.FlagSet.Lookup(param.Flag) == nil {
			t.Fatalf("asc ads %s missing --%s", strings.Join(spec.CommandPath, " "), param.Flag)
		}
	}
	for _, param := range spec.QueryParams {
		if cmd.FlagSet.Lookup(param.Flag) == nil {
			t.Fatalf("asc ads %s missing --%s", strings.Join(spec.CommandPath, " "), param.Flag)
		}
	}
	if spec.BodyKind != appleads.BodyNone && cmd.FlagSet.Lookup("file") == nil {
		t.Fatalf("asc ads %s missing --file", strings.Join(spec.CommandPath, " "))
	}
	if spec.RequiresConfirm && cmd.FlagSet.Lookup("confirm") == nil {
		t.Fatalf("asc ads %s missing --confirm", strings.Join(spec.CommandPath, " "))
	}
	if spec.RiskConfirm && cmd.FlagSet.Lookup("confirm") == nil {
		t.Fatalf("asc ads %s missing spend-risk --confirm", strings.Join(spec.CommandPath, " "))
	}
	if spec.SupportsPaginate && cmd.FlagSet.Lookup("paginate") == nil {
		t.Fatalf("asc ads %s missing --paginate", strings.Join(spec.CommandPath, " "))
	}
}

func TestReadBodyReadsStdinPayload(t *testing.T) {
	spec, ok := appleads.PlatformEndpointByCommandPath("insights", "search-term-popularity", "find")
	if !ok {
		t.Fatal("missing insights search-term-popularity find")
	}

	payload := `{"timeRange":{"start":"2026-07-05","end":"2026-08-08","granularity":"WEEKLY_SUN_SAT"}}`
	d := newAdsTestDeps()
	d.IO.In = strings.NewReader(payload)

	_, flags := bindEndpointFlags(d, spec, "insights search-term-popularity find")
	*flags.file = "-"
	body, err := readBody(d, spec, flags)
	if err != nil {
		t.Fatalf("readBody(stdin) error: %v", err)
	}
	if string(body) != payload {
		t.Fatalf("readBody(stdin) = %q, want %q", string(body), payload)
	}
}

// setRequiredPathParams gives every required path parameter of spec a value, so
// that --confirm is the only missing input.
func setRequiredPathParams(t *testing.T, fs *flag.FlagSet, spec appleads.EndpointSpec) {
	t.Helper()
	for _, param := range spec.PathParams {
		if param.ContextValue || !param.Required {
			continue
		}
		if err := fs.Set(param.Flag, "1"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPlatformChangeHistoryQueryRequiresTimeAndEntityFilters(t *testing.T) {
	spec, ok := appleads.PlatformEndpointByCommandPath("change-history", "find")
	if !ok {
		t.Fatal("missing change-history find")
	}
	for name, test := range map[string]struct{ body, wantErr string }{
		"no filters":    {`{}`, "requires an eventTime filter"},
		"no entityType": {`{"filters":[{"field":"eventTime","operator":"GREATER_THAN","value":"2026-08-01"}]}`, "requires an entityType filter"},
		"help example":  {spec.BodyExample, ""},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateEndpointBody(spec, json.RawMessage(test.body), false)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validateEndpointBody() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateEndpointBody() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestPlatformLowVolumeSearchTermsQueryRequiresAppFilter(t *testing.T) {
	spec, ok := appleads.PlatformEndpointByCommandPath("insights", "low-volume-search-terms", "find")
	if !ok {
		t.Fatal("missing insights low-volume-search-terms find")
	}
	body := json.RawMessage(`{"filters":[{"field":"countryOrRegion","operator":"EQUALS","value":"US"}]}`)
	if err := validateEndpointBody(spec, body, false); err == nil || !strings.Contains(err.Error(), "requires a promotedObjectId filter") {
		t.Fatalf("validateEndpointBody() error = %v, want the missing promotedObjectId filter", err)
	}
	for _, key := range []string{"order", "sortOrder"} {
		body := json.RawMessage(`{"filters":[{"field":"promotedObjectId","operator":"EQUALS","value":["1"]}],"sorting":[{"field":"taps","` + key + `":"DESC"}]}`)
		if err := validateEndpointBody(spec, body, false); err != nil {
			t.Errorf("sorting with %q: %v", key, err)
		}
	}
}

func TestPlatformSuggestionQueryValidation(t *testing.T) {
	tests := []struct {
		name    string
		path    []string
		body    string
		wantErr string
	}{
		{
			name:    "category empty filters",
			path:    []string{"suggestions", "categories", "find"},
			body:    `{"filters":[]}`,
			wantErr: "requires filters",
		},
		{
			name: "category search with single values outside an array",
			path: []string{"suggestions", "categories", "find"},
			body: `{"filters":[{"field":"queryType","operator":"EQUALS","value":"SEARCH"},{"field":"category","operator":"IN","value":"music"}]}`,
		},
		{
			name:    "category search with EQUALS rejected",
			path:    []string{"suggestions", "categories", "find"},
			body:    `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SEARCH"]},{"field":"category","operator":"EQUALS","value":["music"]}]}`,
			wantErr: "operator IN or LIKE",
		},
		{
			name:    "phrase suggestion missing promotedObjectType",
			path:    []string{"suggestions", "phrases", "find"},
			body:    `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SUGGESTION"]},{"field":"promotedObjectId","operator":"EQUALS","value":["123456"]}]}`,
			wantErr: "promotedObjectId and promotedObjectType",
		},
		{
			name:    "category search without category filter",
			path:    []string{"suggestions", "categories", "find"},
			body:    `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SEARCH"]}]}`,
			wantErr: "queryType SEARCH requires a category filter",
		},
		{
			name:    "phrase suggestion with unsupported promotedObjectType",
			path:    []string{"suggestions", "phrases", "find"},
			body:    `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SUGGESTION"]},{"field":"promotedObjectId","operator":"EQUALS","value":["123456"]},{"field":"promotedObjectType","operator":"EQUALS","value":["APP"]}]}`,
			wantErr: "promotedObjectType must be APPSTORE_APP or BUSINESS_BRAND",
		},
		{
			name:    "phrase suggestion with numeric promotedObjectType",
			path:    []string{"suggestions", "phrases", "find"},
			body:    `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SUGGESTION"]},{"field":"promotedObjectId","operator":"EQUALS","value":["123456"]},{"field":"promotedObjectType","operator":"EQUALS","value":[123]}]}`,
			wantErr: "promotedObjectType must be APPSTORE_APP or BUSINESS_BRAND",
		},
		{
			name:    "phrase suggestion with IN on promotedObjectId",
			path:    []string{"suggestions", "phrases", "find"},
			body:    `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SUGGESTION"]},{"field":"promotedObjectId","operator":"IN","value":["123456"]},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`,
			wantErr: "promotedObjectId filter must use operator EQUALS",
		},
		{
			name: "phrase suggestion with a single value outside an array",
			path: []string{"suggestions", "phrases", "find"},
			body: `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SUGGESTION"]},{"field":"promotedObjectId","operator":"EQUALS","value":123456},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`,
		},
		{
			name: "keyword suggestion with a single value outside an array",
			path: []string{"suggestions", "keywords", "find"},
			body: `{"filters":[{"field":"promotedObjectId","operator":"EQUALS","value":"123456"},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`,
		},
		{
			name:    "keyword suggestion with a Boolean value",
			path:    []string{"suggestions", "keywords", "find"},
			body:    `{"filters":[{"field":"promotedObjectId","operator":"EQUALS","value":true},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`,
			wantErr: "non-empty JSON array of strings",
		},
		{
			name:    "keyword suggestion with a blank value",
			path:    []string{"suggestions", "keywords", "find"},
			body:    `{"filters":[{"field":"promotedObjectId","operator":"EQUALS","value":" "},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`,
			wantErr: "must not contain empty strings",
		},
		{
			name:    "daily budget recommendation without promotedObjectType",
			path:    []string{"recommendations", "daily-budgets", "find"},
			body:    `{"filters":[{"field":"promotedObjectId","operator":"EQUALS","value":["123456"]}]}`,
			wantErr: "filters must include promotedObjectId and promotedObjectType",
		},
		{
			name: "phrase suggestion with a numeric promotedObjectId",
			path: []string{"suggestions", "phrases", "find"},
			body: `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SUGGESTION"]},{"field":"promotedObjectId","operator":"EQUALS","value":[123456]},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`,
		},
		{
			name: "category valid search",
			path: []string{"suggestions", "categories", "find"},
			body: `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SEARCH"]},{"field":"category","operator":"LIKE","value":["music"]}]}`,
		},
		{
			name: "phrase valid suggestion",
			path: []string{"suggestions", "phrases", "find"},
			body: `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SUGGESTION"]},{"field":"promotedObjectId","operator":"EQUALS","value":["123456"]},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, ok := appleads.PlatformEndpointByCommandPath(test.path...)
			if !ok {
				t.Fatalf("missing platform endpoint %q", strings.Join(test.path, " "))
			}
			err := validateEndpointBody(spec, json.RawMessage(test.body), false)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validateEndpointBody() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateEndpointBody() error = %v, want %q", err, test.wantErr)
			}
			if hint := shared.JSONRecoveryHint(err); hint == "" {
				t.Fatal("expected JSON recovery hint on suggestion validation failure")
			}
		})
	}
}

func TestPlatformAppsReportValidation(t *testing.T) {
	origNow := reportNow
	reportNow = func() time.Time { return time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { reportNow = origNow })
	tests := []struct {
		name     string
		path     []string
		body     string
		wantErr  string
		wantHint string
	}{
		{
			name:     "timeRange that is not an object",
			path:     []string{"reports", "apps", "campaigns"},
			body:     `{"timeRange":"LAST_7_DAYS"}`,
			wantErr:  "timeRange must hold an object; found type string",
			wantHint: "timeRange must hold an object; found type string",
		},
		{
			name:     "fraction in a whole number field",
			path:     []string{"reports", "apps", "campaigns"},
			body:     `{"pagination":{"pageSize":-1.5}}`,
			wantErr:  "pagination.pageSize must hold a whole number; found a fraction",
			wantHint: "pagination.pageSize must hold a whole number; found a fraction. ",
		},
		{
			name:     "number too large for a whole number field",
			path:     []string{"reports", "apps", "campaigns"},
			body:     `{"pagination":{"offset":1e99}}`,
			wantErr:  "pagination.offset must hold a whole number; found a number outside the supported range",
			wantHint: "pagination.offset must hold a whole number; found a number outside the supported range. ",
		},
		{
			name:     "whole number written with an exponent",
			path:     []string{"reports", "apps", "campaigns"},
			body:     `{"pagination":{"pageSize":1e2}}`,
			wantErr:  "pagination.pageSize must hold a whole number; found a number written with a decimal point or an exponent",
			wantHint: "pagination.pageSize must hold a whole number; found a number written with a decimal point or an exponent. ",
		},
		{
			name: "missing timeRange is optional",
			path: []string{"reports", "apps", "campaigns"},
			body: `{"fields":["impressions"],"groupBy":["countryOrRegion"]}`,
		},
		{
			name: "partial timeRange with only start is allowed",
			path: []string{"reports", "apps", "campaigns"},
			body: `{"timeRange":{"start":"2026-08-01"},"fields":["impressions"]}`,
		},
		{
			name:    "invalid start date",
			path:    []string{"reports", "apps", "search-terms"},
			body:    `{"timeRange":{"start":"2026/08/01","end":"2026-08-05"}}`,
			wantErr: "YYYY-MM-DD",
		},
		{
			name:    "start after end",
			path:    []string{"reports", "apps", "keywords"},
			body:    `{"timeRange":{"start":"2026-08-10","end":"2026-08-05"}}`,
			wantErr: "must not be after",
		},
		{
			name:    "invalid timeZone",
			path:    []string{"reports", "apps", "ad-groups"},
			body:    `{"timeRange":{"start":"2026-08-01","end":"2026-08-05","timeZone":"PST"}}`,
			wantErr: "ORTZ or UTC",
		},
		{
			name:    "invalid granularity",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"timeRange":{"start":"2026-08-01","end":"2026-08-05","granularity":"YEARLY"}}`,
			wantErr: "HOURLY, DAILY, WEEKLY, MONTHLY",
		},
		{
			name:    "empty metrics combined with groupBy",
			path:    []string{"reports", "apps", "search-terms"},
			body:    `{"timeRange":{"start":"2026-08-01","end":"2026-08-05"},"groupBy":["countryOrRegion"],"options":{"includeRows":["EMPTY_METRICS"]}}`,
			wantErr: "cannot combine EMPTY_METRICS with groupBy",
		},
		{
			name:    "invalid pagination pageSize",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"timeRange":{"start":"2026-08-01","end":"2026-08-05"},"pagination":{"offset":0,"pageSize":0}}`,
			wantErr: "pagination.pageSize must be >= 1",
		},
		{
			name:    "keyword report without campaignId",
			path:    []string{"reports", "apps", "keywords"},
			body:    `{"timeRange":{"start":"2026-08-01","end":"2026-08-05","granularity":"DAILY"}}`,
			wantErr: "keyword reports require a campaignId filter",
		},
		{
			name:     "keyword report grouped by unsupported dimension",
			path:     []string{"reports", "apps", "keywords"},
			body:     `{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"groupBy":["gender"]}`,
			wantErr:  `keyword reports can't group by "gender"`,
			wantHint: "keyword reports support only these groupBy values: deviceClass, countryOrRegion",
		},
		{
			name:    "campaign report grouped by unsupported dimension",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"groupBy":["adGroupId"]}`,
			wantErr: `campaign reports can't group by "adGroupId"`,
		},
		{
			name:     "unsupported includeRows value",
			path:     []string{"reports", "apps", "campaigns"},
			body:     `{"options":{"includeRows":["ROW_TOTALS"]}}`,
			wantErr:  `options.includeRows value "ROW_TOTALS" is not supported`,
			wantHint: "options.includeRows accepts only GRAND_TOTAL and EMPTY_METRICS",
		},
		{
			name:     "unsupported includeRows value in a search term report",
			path:     []string{"reports", "apps", "search-terms"},
			body:     `{"options":{"includeRows":["ROW_TOTALS"]}}`,
			wantErr:  `options.includeRows value "ROW_TOTALS" is not supported`,
			wantHint: "options.includeRows accepts only GRAND_TOTAL. ",
		},
		{
			name:    "hourly granularity starting more than 365 days ago",
			path:    []string{"reports", "apps", "keywords"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"timeRange":{"start":"2020-01-01","end":"2020-01-02","granularity":"HOURLY"}}`,
			wantErr: "HOURLY granularity requires timeRange.start within the last 365 days",
		},
		{
			name:    "hourly granularity starting more than 365 days ago without an end date",
			path:    []string{"reports", "apps", "keywords"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"timeRange":{"start":"2020-01-01","granularity":"HOURLY"}}`,
			wantErr: "HOURLY granularity requires timeRange.start within the last 365 days",
		},
		{
			name: "hourly granularity starting exactly 366 days ago",
			path: []string{"reports", "apps", "keywords"},
			body: `{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"timeRange":{"start":"2025-08-14","end":"2025-08-15","granularity":"HOURLY"}}`,
		},
		{
			name:     "search term report in UTC",
			path:     []string{"reports", "apps", "search-terms"},
			body:     `{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"timeRange":{"start":"2026-08-01","end":"2026-08-05","timeZone":"UTC"}}`,
			wantErr:  "search term reports only support timeRange.timeZone ORTZ",
			wantHint: "search term reports only support timeRange.timeZone ORTZ",
		},
		{
			name:    "ad report with hourly granularity",
			path:    []string{"reports", "apps", "ads"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"timeRange":{"start":"2026-08-01","end":"2026-08-02","granularity":"HOURLY"}}`,
			wantErr: "ad reports don't support HOURLY granularity",
		},
		{
			name:    "daily granularity over 90 days",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"timeRange":{"start":"2026-01-01","end":"2026-06-30","granularity":"DAILY"}}`,
			wantErr: "DAILY granularity requires a timeRange of 90 days or less",
		},
		{
			name:    "daily granularity across 91 days",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"timeRange":{"start":"2026-01-01","end":"2026-04-01","granularity":"DAILY"}}`,
			wantErr: "DAILY granularity requires a timeRange of 90 days or less",
		},
		{
			name:    "hourly granularity across 8 days",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"timeRange":{"start":"2026-01-01","end":"2026-01-08","granularity":"HOURLY"}}`,
			wantErr: "HOURLY granularity requires a timeRange of 7 days or less",
		},
		{
			name:    "weekly granularity under 14 days",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"timeRange":{"start":"2026-08-01","end":"2026-08-07","granularity":"WEEKLY"}}`,
			wantErr: "WEEKLY granularity requires a timeRange of at least 14 days",
		},
		{
			name: "monthly granularity across three months that include February",
			path: []string{"reports", "apps", "campaigns"},
			body: `{"timeRange":{"start":"2026-02-01","end":"2026-04-30","granularity":"MONTHLY"}}`,
		},
		{
			name: "monthly granularity across 90 days that end before three calendar months",
			path: []string{"reports", "apps", "campaigns"},
			body: `{"timeRange":{"start":"2026-06-01","end":"2026-08-29","granularity":"MONTHLY"}}`,
		},
		{
			name:    "monthly granularity under 90 days and three months",
			path:    []string{"reports", "apps", "campaigns"},
			body:    `{"timeRange":{"start":"2026-02-01","end":"2026-04-29","granularity":"MONTHLY"}}`,
			wantErr: "MONTHLY granularity requires a timeRange of at least 90 days",
		},
		{
			name: "daily granularity across 90 days",
			path: []string{"reports", "apps", "campaigns"},
			body: `{"timeRange":{"start":"2026-01-01","end":"2026-03-31","granularity":"DAILY"}}`,
		},
		{
			name: "valid report payload",
			path: []string{"reports", "apps", "search-terms"},
			body: `{"filters":[{"field":"campaignId","operator":"EQUALS","value":["123"]}],"timeRange":{"start":"2026-08-01","end":"2026-08-05","timeZone":"ORTZ","granularity":"DAILY"},"fields":["impressions"],"groupBy":["countryOrRegion"],"pagination":{"offset":0,"pageSize":20}}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, ok := appleads.PlatformEndpointByCommandPath(test.path...)
			if !ok {
				t.Fatalf("missing platform endpoint %q", strings.Join(test.path, " "))
			}
			err := validateEndpointBody(spec, json.RawMessage(test.body), false)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validateEndpointBody() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateEndpointBody() error = %v, want %q", err, test.wantErr)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.HasPrefix(hint, "Fix the JSON in --file: "+test.wantHint) || strings.Contains(hint, "ROW_TOTALS") {
				t.Fatalf("JSONRecoveryHint = %q, want the broken rule %q without values from the file", hint, test.wantHint)
			}
		})
	}
}

func TestPlatformKeywordQueryFilterOperatorAndValueValidation(t *testing.T) {
	tests := []struct {
		name    string
		path    []string
		body    string
		wantErr string
	}{
		{
			name:    "targeting missing value on EQUALS",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS"}]}`,
			wantErr: "requires a non-empty value",
		},
		{
			name:    "targeting scalar value on IN",
			path:    []string{"targeting-keywords", "find"},
			body:    `{"filters":[{"field":"campaignId","operator":"IN","value":"123"}]}`,
			wantErr: "requires a non-empty JSON array value",
		},
		{
			name:    "negative value on IS_NULL rejected",
			path:    []string{"negative-keywords", "find"},
			body:    `{"filters":[{"field":"campaignId","operator":"EQUALS","value":"123"},{"field":"adGroupId","operator":"IS_NULL","value":"bad"}]}`,
			wantErr: "must not include value",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, ok := appleads.PlatformEndpointByCommandPath(test.path...)
			if !ok {
				t.Fatalf("missing platform endpoint %q", strings.Join(test.path, " "))
			}
			err := validateEndpointBody(spec, json.RawMessage(test.body), false)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateEndpointBody() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExecuteEndpointRetriesKeywordConcurrentUpdate(t *testing.T) {
	previousDelays := concurrentUpdateRetryDelays
	concurrentUpdateRetryDelays = []time.Duration{0, 0}
	t.Cleanup(func() { concurrentUpdateRetryDelays = previousDelays })

	for _, path := range [][]string{
		{"targeting-keywords", "update-bulk"},
		{"negative-keywords", "update-bulk"},
	} {
		t.Run(strings.Join(path, "-")+"/recovers", func(t *testing.T) {
			setAdsResolverTestEnv(t)
			t.Setenv("ASC_MAX_RETRIES", "3")
			t.Setenv("ASC_ADS_ACCESS_TOKEN", "test-token")
			t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "123")

			spec, ok := appleads.PlatformEndpointByCommandPath(path...)
			if !ok {
				t.Fatalf("missing endpoint %v", path)
			}
			attempts := 0
			d := newAdsTestDeps()
			d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
			d.IO.Out = io.Discard
			d.HTTPTransport = func() http.RoundTripper {
				return roundTripFunc(func(r *http.Request) (*http.Response, error) {
					attempts++
					if attempts < 2 {
						return &http.Response{
							StatusCode: http.StatusConflict,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"CONCURRENT_UPDATE","message":"Concurrent update"}}`)),
						}, nil
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"result":{"id":"kw-1"}}`)),
					}, nil
				})
			}

			body := `{"text":"example","matchType":"EXACT"}`
			if strings.HasSuffix(path[len(path)-1], "-bulk") {
				body = `{"items":[{"correlationId":"1","data":{"text":"example","matchType":"EXACT"}}]}`
			}
			file := filepath.Join(t.TempDir(), "kw.json")
			if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			fs, flags := bindEndpointFlags(d, spec, strings.Join(path, " "))
			if err := fs.Set("file", file); err != nil {
				t.Fatal(err)
			}
			if err := fs.Set("confirm", "true"); err != nil {
				t.Fatal(err)
			}
			if err := executeEndpoint(context.Background(), d, spec, flags); err != nil {
				t.Fatalf("executeEndpoint() error = %v, want recovery on retry", err)
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
		})

		t.Run(strings.Join(path, "-")+"/exhausted_hint", func(t *testing.T) {
			setAdsResolverTestEnv(t)
			t.Setenv("ASC_MAX_RETRIES", "3")
			t.Setenv("ASC_ADS_ACCESS_TOKEN", "test-token")
			t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "123")

			spec, ok := appleads.PlatformEndpointByCommandPath(path...)
			if !ok {
				t.Fatalf("missing endpoint %v", path)
			}
			attempts := 0
			d := newAdsTestDeps()
			d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
			d.IO.Out = io.Discard
			d.HTTPTransport = func() http.RoundTripper {
				return roundTripFunc(func(r *http.Request) (*http.Response, error) {
					attempts++
					return &http.Response{
						StatusCode: http.StatusConflict,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"CONCURRENT_UPDATE","message":"Concurrent update"}}`)),
					}, nil
				})
			}

			body := `{"text":"example","matchType":"EXACT"}`
			if strings.HasSuffix(path[len(path)-1], "-bulk") {
				body = `{"items":[{"correlationId":"1","data":{"text":"example","matchType":"EXACT"}}]}`
			}
			file := filepath.Join(t.TempDir(), "kw.json")
			if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			fs, flags := bindEndpointFlags(d, spec, strings.Join(path, " "))
			if err := fs.Set("file", file); err != nil {
				t.Fatal(err)
			}
			if err := fs.Set("confirm", "true"); err != nil {
				t.Fatal(err)
			}
			err := executeEndpoint(context.Background(), d, spec, flags)
			if err == nil {
				t.Fatal("expected error after retries exhausted")
			}
			if attempts != 3 {
				t.Fatalf("attempts = %d, want 3 (1 initial + 2 retries)", attempts)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "create-bulk") {
				t.Fatalf("JSONRecoveryHint = %q, want create-bulk guidance", hint)
			}
		})
	}

	t.Run("preserves_409_on_cancel_during_backoff", func(t *testing.T) {
		setAdsResolverTestEnv(t)
		t.Setenv("ASC_MAX_RETRIES", "3")
		t.Setenv("ASC_ADS_ACCESS_TOKEN", "test-token")
		t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "123")

		prev := concurrentUpdateRetryDelays
		concurrentUpdateRetryDelays = []time.Duration{5 * time.Second}
		t.Cleanup(func() { concurrentUpdateRetryDelays = prev })

		spec, ok := appleads.PlatformEndpointByCommandPath("targeting-keywords", "update-bulk")
		if !ok {
			t.Fatal("missing targeting-keywords update-bulk spec")
		}
		ctx, cancel := context.WithCancel(context.Background())
		d := newAdsTestDeps()
		d.Timeout = func(c context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(c) }
		d.IO.Out = io.Discard
		d.HTTPTransport = func() http.RoundTripper {
			return roundTripFunc(func(r *http.Request) (*http.Response, error) {
				cancel()
				return &http.Response{
					StatusCode: http.StatusConflict,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"CONCURRENT_UPDATE","message":"Concurrent update"}}`)),
				}, nil
			})
		}
		file := filepath.Join(t.TempDir(), "kw.json")
		if err := os.WriteFile(file, []byte(`{"items":[{"correlationId":"1","data":{"text":"example","matchType":"EXACT"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		fs, flags := bindEndpointFlags(d, spec, "targeting-keywords update-bulk")
		if err := fs.Set("file", file); err != nil {
			t.Fatal(err)
		}
		if err := fs.Set("confirm", "true"); err != nil {
			t.Fatal(err)
		}
		err := executeEndpoint(ctx, d, spec, flags)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected wrapped context.Canceled on cancel during backoff, got: %v", err)
		}
		if !isConcurrentUpdateConflict(err) {
			t.Fatalf("expected preserved 409 CONCURRENT_UPDATE error on cancel, got: %v", err)
		}
		if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "create-bulk") {
			t.Fatalf("expected create-bulk JSON recovery hint on canceled 409, got: %q", hint)
		}
	})

	t.Run("honors_max_retries_zero", func(t *testing.T) {
		setAdsResolverTestEnv(t)
		t.Setenv("ASC_MAX_RETRIES", "0")
		t.Setenv("ASC_ADS_ACCESS_TOKEN", "test-token")
		t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "123")

		spec, ok := appleads.PlatformEndpointByCommandPath("targeting-keywords", "update-bulk")
		if !ok {
			t.Fatal("missing targeting-keywords update-bulk spec")
		}
		attempts := 0
		d := newAdsTestDeps()
		d.Timeout = func(c context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(c) }
		d.IO.Out = io.Discard
		d.HTTPTransport = func() http.RoundTripper {
			return roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{
					StatusCode: http.StatusConflict,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"CONCURRENT_UPDATE","message":"Concurrent update"}}`)),
				}, nil
			})
		}
		file := filepath.Join(t.TempDir(), "kw.json")
		if err := os.WriteFile(file, []byte(`{"items":[{"correlationId":"1","data":{"text":"example","matchType":"EXACT"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		fs, flags := bindEndpointFlags(d, spec, "targeting-keywords update-bulk")
		if err := fs.Set("file", file); err != nil {
			t.Fatal(err)
		}
		if err := fs.Set("confirm", "true"); err != nil {
			t.Fatal(err)
		}
		if err := executeEndpoint(context.Background(), d, spec, flags); err == nil {
			t.Fatal("expected 409 error when retries are disabled")
		}
		if attempts != 1 {
			t.Fatalf("attempts = %d, want 1 when ASC_MAX_RETRIES=0", attempts)
		}
	})
}

func TestExecuteEndpointDoesNotRetryKeywordCreateOnConcurrentUpdate(t *testing.T) {
	previousDelays := concurrentUpdateRetryDelays
	concurrentUpdateRetryDelays = []time.Duration{0, 0}
	t.Cleanup(func() { concurrentUpdateRetryDelays = previousDelays })

	for _, path := range [][]string{
		{"targeting-keywords", "create"},
		{"targeting-keywords", "create-bulk"},
		{"negative-keywords", "create"},
		{"negative-keywords", "create-bulk"},
	} {
		t.Run(strings.Join(path, "-"), func(t *testing.T) {
			setAdsResolverTestEnv(t)
			t.Setenv("ASC_MAX_RETRIES", "3")
			t.Setenv("ASC_ADS_ACCESS_TOKEN", "test-token")
			t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "123")

			spec, ok := appleads.PlatformEndpointByCommandPath(path...)
			if !ok {
				t.Fatalf("missing endpoint %v", path)
			}
			attempts := 0
			d := newAdsTestDeps()
			d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
			d.IO.Out = io.Discard
			d.HTTPTransport = func() http.RoundTripper {
				return roundTripFunc(func(r *http.Request) (*http.Response, error) {
					attempts++
					return &http.Response{
						StatusCode: http.StatusConflict,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"CONCURRENT_UPDATE","message":"Concurrent update"}}`)),
					}, nil
				})
			}

			body := `{"text":"example","matchType":"EXACT"}`
			if strings.HasSuffix(path[len(path)-1], "-bulk") {
				body = `{"items":[{"correlationId":"1","data":{"text":"example","matchType":"EXACT"}}]}`
			}
			file := filepath.Join(t.TempDir(), "kw.json")
			if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			fs, flags := bindEndpointFlags(d, spec, strings.Join(path, " "))
			if err := fs.Set("file", file); err != nil {
				t.Fatal(err)
			}
			if err := fs.Set("confirm", "true"); err != nil {
				t.Fatal(err)
			}
			err := executeEndpoint(context.Background(), d, spec, flags)
			if err == nil {
				t.Fatal("expected 409 CONCURRENT_UPDATE error")
			}
			if !isConcurrentUpdateConflict(err) {
				t.Fatalf("expected 409 CONCURRENT_UPDATE conflict error, got: %v", err)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "create-bulk") {
				t.Fatalf("JSONRecoveryHint = %q, want create-bulk guidance", hint)
			}
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1 (non-idempotent create must not retry)", attempts)
			}
		})
	}
}

func TestExecuteEndpointHTTP400AttachesBodyHint(t *testing.T) {
	for _, tc := range []struct {
		name       string
		path       []string
		flags      map[string]string
		body       string
		noFile     bool
		statusCode int
		want       string
		wantRule   string
	}{
		{
			name:       "http 400 with body hint",
			path:       []string{"apps", "eligibility", "find"},
			statusCode: http.StatusBadRequest,
			want:       "Use an adamId filter with a single numeric app ID from asc ads apps search --return-owned-apps.",
		},
		{
			name:       "http 400 for a category query with single filter values",
			path:       []string{"suggestions", "categories", "find"},
			body:       `{"filters":[{"field":"queryType","operator":"EQUALS","value":"SUGGESTION"},{"field":"promotedObjectId","operator":"EQUALS","value":123456},{"field":"promotedObjectType","operator":"EQUALS","value":"APPSTORE_APP"}]}`,
			statusCode: http.StatusBadRequest,
			want:       "Filters in --file need queryType EQUALS SUGGESTION with promotedObjectId and promotedObjectType, or queryType EQUALS SEARCH with a category filter using IN or LIKE. Apple documents no other filters for this query, so it takes no country. Every filter value is an array. Sorting by popularity is not supported.",
		},
		{
			name:       "http 400 for a keyword query across campaigns",
			path:       []string{"targeting-keywords", "find"},
			body:       `{"filters":[{"field":"campaignId","operator":"IN","value":[1,2]}]}`,
			statusCode: http.StatusBadRequest,
			wantRule:   "campaignId takes only EQUALS",
		},
		{
			name:       "http 500 with body hint",
			path:       []string{"apps", "eligibility", "find"},
			statusCode: http.StatusInternalServerError,
		},
		{
			name:       "http 400 without body hint",
			path:       []string{"campaigns", "find"},
			statusCode: http.StatusBadRequest,
		},
		{
			name:       "http 400 with confirm-only body hint",
			path:       []string{"campaigns", "update"},
			flags:      map[string]string{"campaign": "456", "confirm": "true"},
			statusCode: http.StatusBadRequest,
		},
		{
			name:       "http 400 drops the confirm sentence of a mixed body hint",
			path:       []string{"budget-orders", "create"},
			flags:      map[string]string{"confirm": "true"},
			statusCode: http.StatusBadRequest,
			want:       "The ad account must have an Apple Ads line of credit (LOC) configured before creation.",
		},
		{
			name:       "http 400 without --file",
			path:       []string{"assets", "find"},
			noFile:     true,
			statusCode: http.StatusBadRequest,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setAdsResolverTestEnv(t)
			t.Setenv("ASC_MAX_RETRIES", "0")
			t.Setenv("ASC_ADS_ACCESS_TOKEN", "test-token")
			t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "123")

			spec, ok := appleads.PlatformEndpointByCommandPath(tc.path...)
			if !ok {
				t.Fatalf("missing endpoint %v", tc.path)
			}
			d := newAdsTestDeps()
			d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
			d.IO.Out = io.Discard
			d.HTTPTransport = func() http.RoundTripper {
				return roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if tc.body != "" {
						if sent, err := io.ReadAll(r.Body); err != nil || string(sent) != tc.body {
							t.Errorf("sent body = %s, %v; want the file as written", sent, err)
						}
					}
					return &http.Response{
						StatusCode: tc.statusCode,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"BAD_REQUEST","message":"invalid request"}}`)),
					}, nil
				})
			}

			file := filepath.Join(t.TempDir(), "query.json")
			if err := os.WriteFile(file, []byte(cmp.Or(tc.body, `{"filters":[]}`)), 0o600); err != nil {
				t.Fatal(err)
			}
			fs, flags := bindEndpointFlags(d, spec, strings.Join(tc.path, " "))
			if !tc.noFile {
				if err := fs.Set("file", file); err != nil {
					t.Fatal(err)
				}
			}
			for flagName, flagValue := range tc.flags {
				if err := fs.Set(flagName, flagValue); err != nil {
					t.Fatal(err)
				}
			}
			err := executeEndpoint(context.Background(), d, spec, flags)
			if err == nil {
				t.Fatalf("expected HTTP %d error", tc.statusCode)
			}
			if tc.wantRule != "" {
				if got := shared.JSONRecoveryHint(err); !strings.Contains(got, tc.wantRule) {
					t.Fatalf("JSONRecoveryHint = %q, want it to contain %q", got, tc.wantRule)
				}
				return
			}
			if got := shared.JSONRecoveryHint(err); got != tc.want {
				t.Fatalf("JSONRecoveryHint = %q, want %q", got, tc.want)
			}
			textHint := ""
			if hinted, ok := errors.AsType[*shared.HintedError](err); ok {
				textHint = hinted.Hint
			}
			if textHint != tc.want {
				t.Fatalf("text hint = %q, want %q", textHint, tc.want)
			}
		})
	}
}
