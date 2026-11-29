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

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "--error-format", "json", "performance", "diagnostics", "list", "--build-id", "private-build", "--paginate")
	if code != cmd.ExitNotFound || stdout != "" || len(reg.Requests()) != 1 {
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
	if !strings.Contains(envelope.Error.Hint, "asc builds info --build-id BUILD_ID") || !strings.Contains(envelope.Error.Hint, "may have no diagnostic data") {
		t.Fatalf("missing diagnostics recovery guidance: %s", envelope.Error.Hint)
	}
}

func TestPerformanceDiagnosticsListNotFoundHint(t *testing.T) {
	const detail = "There is no resource of type '/v1/builds/{id}/diagnosticSignatures' with id 'build-1'"
	const hint = "Hint: The build may exist without diagnostic data: Apple reports diagnostics for App Store versions only after a few days of significant usage. Check that the build exists with `asc builds info --build-id \"build-1\"`.\n"
	for _, test := range []struct {
		extra []string
		query []string
	}{
		{},
		{extra: []string{"--paginate"}, query: []string{"limit=200"}},
	} {
		extra := test.extra
		t.Run(strings.Join(append([]string{"default"}, extra...), " "), func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/build-1/diagnosticSignatures", test.query...),
				asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"`+detail+`"}]}`))

			args := append([]string{"performance", "diagnostics", "list", "--build-id", "build-1"}, extra...)
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != cmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitNotFound, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, detail) || !strings.HasSuffix(stderr, hint) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want Apple's detail and one hint line %q", stderr, hint)
			}
		})
	}
}
