package cmdtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestPerformanceDiagnosticsListNotFoundJSONHint(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/private-build/diagnosticSignatures", "limit=200"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"code":"NOT_FOUND","detail":"private-provider-detail"}]}`))
	reg.Register(asctest.GET("/v1/builds/private-build/app"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"code":"NOT_FOUND","detail":"private-provider-detail"}]}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "--error-format", "json", "performance", "diagnostics", "list", "--build-id", "private-build", "--paginate")
	if code != cmd.ExitNotFound || stdout != "" || len(reg.Requests()) != 2 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q, requests = %d", code, stdout, stderr, len(reg.Requests()))
	}
	var envelope struct {
		Error struct {
			Type       string `json:"type"`
			ExitCode   int    `json:"exit_code"`
			HTTPStatus int    `json:"http_status"`
			Hint       string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("decode stderr %q: %v", stderr, err)
	}
	if envelope.Error.Type != "resource_not_found" || envelope.Error.ExitCode != cmd.ExitNotFound || envelope.Error.HTTPStatus != http.StatusNotFound {
		t.Fatalf("unexpected error envelope: %s", stderr)
	}
	if strings.Contains(stderr, "private-build") || strings.Contains(stderr, "private-provider-detail") {
		t.Fatalf("JSON stderr contains build or provider details: %s", stderr)
	}
	if !strings.Contains(envelope.Error.Hint, "not its build number") || !strings.Contains(envelope.Error.Hint, "--app APP_ID --build-number BUILD_NUMBER --platform PLATFORM") {
		t.Fatalf("missing diagnostics recovery guidance: %s", envelope.Error.Hint)
	}
}

func TestPerformanceDiagnosticsListNotFoundHint(t *testing.T) {
	const detail = "There is no resource of type '/v1/builds/{id}/diagnosticSignatures' with id 'build-1'"
	const existsHint = "Hint: Build \"build-1\" exists, but App Store Connect has no diagnostic data for it: Apple reports diagnostics only for App Store builds after a few days of significant usage, so retrying now will not help. Read the build's TestFlight crash reports with `asc testflight crashes list --app \"app-1\" --build-id \"build-1\"`, or the metrics of the app's App Store versions with `asc performance metrics list --app \"app-1\"`.\n"
	const missingHint = "Hint: No build has ID \"build-1\". --build-id takes the build's ID, not its build number. Find it with asc builds list --app APP_ID --paginate --output json and pass the matching build's data[].id, or select the build with --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM.\n"
	const metricsMissingHint = "Hint: No build has ID \"build-1\". --build-id takes the build's ID, not its build number. Find it with asc builds list --app APP_ID --output json and pass the matching build's data[].id.\n"
	const unknownHint = "Hint: The build may exist without diagnostic data: Apple reports diagnostics for App Store versions only after a few days of significant usage. Check that the build exists with `asc builds info --build-id \"build-1\"`.\n"
	for _, test := range []struct {
		name        string
		command     []string
		path        string
		extra       []string
		query       []string
		buildStatus int
		buildBody   string
		hint        string
	}{
		{name: "build exists", buildStatus: http.StatusOK, buildBody: `{"data":{"type":"apps","id":"app-1","attributes":{"name":"App"}}}`, hint: existsHint},
		{name: "build exists paginate", extra: []string{"--paginate"}, query: []string{"limit=200"}, buildStatus: http.StatusOK, buildBody: `{"data":{"type":"apps","id":"app-1","attributes":{"name":"App"}}}`, hint: existsHint},
		{name: "build missing", buildStatus: http.StatusNotFound, buildBody: `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`, hint: missingHint},
		{name: "build lookup forbidden", buildStatus: http.StatusForbidden, buildBody: `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR"}]}`, hint: unknownHint},
		{name: "metrics view build missing", command: []string{"performance", "metrics", "view"}, path: "/v1/builds/build-1/perfPowerMetrics", buildStatus: http.StatusNotFound, buildBody: `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`, hint: metricsMissingHint},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.command == nil {
				test.command, test.path = []string{"performance", "diagnostics", "list"}, "/v1/builds/build-1/diagnosticSignatures"
			}
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(test.path, test.query...),
				asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"`+detail+`"}]}`))
			reg.Register(asctest.GET("/v1/builds/build-1/app"), asctest.JSON(test.buildStatus, test.buildBody))

			args := append(append(test.command, "--build-id", "build-1"), test.extra...)
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != cmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitNotFound, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, detail) || !strings.HasSuffix(stderr, test.hint) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want Apple's detail and one hint line %q", stderr, test.hint)
			}
		})
	}
}

func TestPerformanceDiagnosticsListSelectsBuildByNumber(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	reg := asctest.NewRegistry(t)
	reg.Register(buildsByNumberIOS42,
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"VALID"}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-42/diagnosticSignatures"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"diagnosticSignatures","id":"sig-1","attributes":{"diagnosticType":"HANGS"}}],"links":{}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "performance", "diagnostics", "list", "--app", "123456789", "--build-number", "42", "--platform", "IOS", "--output", "json")
	if code != cmd.ExitSuccess || stderr != "" || !strings.Contains(stdout, `"id":"sig-1"`) {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestPerformanceDiagnosticsListKeepsZeroMeasurementsAndPageSize(t *testing.T) {
	const body = `{"data":[{"type":"diagnosticSignatures","id":"sig-1","attributes":{"weight":0,"insight":{"referenceVersions":[{"version":"1.0","value":0}]}}},{"type":"diagnosticSignatures","id":"sig-2","attributes":{"signature":"main"}}],"links":{}}`
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/diagnosticSignatures", "limit=50"), asctest.JSON(http.StatusOK, body))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "performance", "diagnostics", "list", "--build-id", "build-1", "--limit", "50", "--paginate", "--output", "json")
	if code != cmd.ExitSuccess || stderr != "" {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	assertAnalyticsViewJSONEqual(t, stdout, body)
}
