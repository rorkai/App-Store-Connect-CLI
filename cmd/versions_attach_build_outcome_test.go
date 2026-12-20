package cmd

import (
	"cmp"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRunVersionsAttachBuildTypesExplicitBuildRefusals(t *testing.T) {
	proof := func(appID, version, platform, state string) string {
		return `{"data":{"type":"builds","id":"build-46","attributes":{"version":"46","processingState":"` + state + `"},"relationships":{"app":{"data":{"type":"apps","id":"` + appID + `"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-1"}}}},"included":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"` + version + `","platform":"` + platform + `"}}]}`
	}
	args := []string{"versions", "attach-build", "--app", "123456789", "--version", "1.2.0", "--build-id", "build-46"}

	for _, test := range []struct {
		name          string
		proof         string
		args          []string
		wantErr       string
		wantKind      string
		wantCode      string
		wantParameter string
		wantJSONHint  string
	}{
		{name: "another app", proof: proof("987654321", "1.2.0", "IOS", "VALID"), args: args, wantErr: `build "build-46" belongs to app "987654321", not "123456789"`, wantCode: "invalid_input", wantParameter: "--build-id"},
		{name: "another version", proof: proof("123456789", "9.9.9", "IOS", "VALID"), args: args, wantErr: `build "build-46" belongs to marketing train "prv-1", not version "1.2.0"`, wantCode: "invalid_input", wantParameter: "--build-id"},
		{name: "another platform", proof: proof("123456789", "1.2.0", "MAC_OS", "VALID"), args: args, wantErr: `build "build-46" belongs to platform "MAC_OS", not "IOS"`, wantCode: "invalid_input", wantParameter: "--build-id"},
		{name: "app linkage omitted", proof: strings.Replace(proof("123456789", "1.2.0", "IOS", "VALID"), `"app":{"data":{"type":"apps","id":"123456789"}}`, `"app":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/builds/build-46/app"}}`, 1), args: args, wantErr: `build "build-46" belongs to app "", not "123456789"`, wantKind: "internal_error"},
		{name: "marketing train version omitted", proof: proof("123456789", "", "IOS", "VALID"), args: args, wantErr: `build "build-46" belongs to marketing train "prv-1", not version "1.2.0"`, wantKind: "internal_error"},
		{name: "still processing", proof: proof("123456789", "1.2.0", "IOS", "PROCESSING"), args: args, wantErr: "build 46 (build-46) is still processing; add --wait", wantCode: "state_not_ready"},
		{name: "another app for a build the CLI selected", proof: proof("987654321", "1.2.0", "IOS", "VALID"), args: []string{"versions", "attach-build", "--app", "123456789", "--version", "1.2.0", "--latest"}, wantErr: `build "build-46" belongs to app "987654321", not "123456789"`, wantKind: "internal_error"},
		{name: "another version as JSON", proof: proof("123456789", "9.9.9", "IOS", "VALID"), args: append([]string{"--error-format", "json"}, args...), wantCode: "invalid_input", wantParameter: "--build-id", wantJSONHint: "does not belong to the selected app, version, or platform"},
		{name: "still processing as JSON", proof: proof("123456789", "1.2.0", "IOS", "PROCESSING"), args: append([]string{"--error-format", "json"}, args...), wantCode: "state_not_ready", wantJSONHint: "still processing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			outcome := setupBuildFailureOutcomeTest(t, func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/appStoreVersions":
					return buildFailureJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.0","platform":"IOS"}}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1":
					return buildFailureJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.0"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/preReleaseVersions":
					return buildFailureJSONResponse(http.StatusOK, `{"data":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.2.0","platform":"IOS"}}],"links":{}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/builds":
					return buildFailureJSONResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-46","attributes":{"version":"46","processingState":"VALID","uploadedDate":"2026-10-01T10:00:00Z"}}],"links":{}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-46":
					return buildFailureJSONResponse(http.StatusOK, test.proof)
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				return buildFailureJSONResponse(http.StatusInternalServerError, "")
			})

			var code int
			_, stderr := captureCommandOutput(t, func() {
				code = Run(test.args, "1.0.0")
			})

			if code != ExitError {
				t.Fatalf("exit = %d, want %d", code, ExitError)
			}
			got := outcome.context
			wantKind := cmp.Or(test.wantKind, "expected_negative")
			if string(got.OutcomeKind) != wantKind || got.DiagnosticCode != test.wantCode || got.FailureParameter != test.wantParameter {
				t.Fatalf("outcome = %q %q on %q, want %s %q on %q", got.OutcomeKind, got.DiagnosticCode, got.FailureParameter, wantKind, test.wantCode, test.wantParameter)
			}
			if test.wantJSONHint == "" {
				if !strings.Contains(stderr, test.wantErr) {
					t.Fatalf("stderr = %q, want %q", stderr, test.wantErr)
				}
				return
			}
			var envelope struct {
				Error struct {
					Type string `json:"type"`
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &envelope); err != nil {
				t.Fatalf("stderr = %q, want a JSON error: %v", stderr, err)
			}
			if envelope.Error.Type != test.wantCode || !strings.Contains(envelope.Error.Hint, test.wantJSONHint) {
				t.Fatalf("error = %+v, want %s with a hint containing %q", envelope.Error, test.wantCode, test.wantJSONHint)
			}
		})
	}
}
