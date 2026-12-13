package cmdtest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func runWebEnvVarsWithStdin(t *testing.T, stdin string, args ...string) (string, string, int) {
	t.Helper()

	d, stdout, stderr := newTestDeps(t, nil)
	d.IO.In = strings.NewReader(stdin)
	code := cmd.RunWithDeps(args, "1.2.3", d)
	return stdout.String(), stderr.String(), code
}

func TestWebXcodeCloudEnvVarsSetHelpListsStdinFlags(t *testing.T) {
	stdout, stderr, code := runWebEnvVarsWithStdin(t, "", "web", "xcode-cloud", "env-vars", "set", "--help")
	if code != cmd.ExitSuccess {
		t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitSuccess, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	for _, want := range []string{"--value-stdin", "--batch-stdin"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("help stdout missing %q: %q", want, stdout)
		}
	}
}

func TestWebXcodeCloudEnvVarsSetStdinUsageErrors(t *testing.T) {
	setCmdtestHome(t)
	restoreSession := webcmd.SetResolveWebSession(func(context.Context, string, string, string, string) (*webcore.AuthSession, string, error) {
		t.Fatal("web session must not be resolved when input validation fails")
		return nil, "", nil
	})
	t.Cleanup(restoreSession)

	const secretSentinel = "CMDTEST_SECRET_DO_NOT_ECHO_999"

	tests := []struct {
		name      string
		stdin     string
		args      []string
		wantInErr string
	}{
		{
			name:      "value and value-stdin conflict",
			stdin:     "abc",
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value", "v", "--value-stdin"},
			wantInErr: "--value and --value-stdin are mutually exclusive",
		},
		{
			name:      "batch-stdin conflicts with single-variable flags",
			stdin:     `[{"name":"K","value":"1"}]`,
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin", "--secret"},
			wantInErr: "--batch-stdin cannot be combined with",
		},
		{
			name:      "value-stdin empty",
			stdin:     "\n",
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value-stdin"},
			wantInErr: "stdin value is empty",
		},
		{
			name:      "batch-stdin invalid JSON hides secret",
			stdin:     `[{"name":"K","value":"` + secretSentinel + `"`,
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			wantInErr: "invalid JSON",
		},
		{
			name:      "batch-stdin invalid JSON error-format json hides secret",
			stdin:     `[{"name":"K","value":"` + secretSentinel + `"`,
			args:      []string{"--error-format", "json", "web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			wantInErr: `"type":"usage_error"`,
		},
		{
			name:      "batch-stdin duplicate names hide secret",
			stdin:     `[{"name":"API_KEY","value":"` + secretSentinel + `","secret":true},{"name":"api_key","value":"other"}]`,
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			wantInErr: "duplicate variable name",
		},
		{
			name:      "batch-stdin secret null hides secret",
			stdin:     `[{"name":"API_KEY","value":"` + secretSentinel + `","secret":null}]`,
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			wantInErr: `"secret" must be a boolean`,
		},
		{
			name:      "batch-stdin unknown field hides key sentinel",
			stdin:     `[{"name":"API_KEY","value":"v","` + secretSentinel + `":true}]`,
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			wantInErr: "unknown field",
		},
		{
			name:      "value-stdin invalid UTF-8 hides secret",
			stdin:     secretSentinel + "\xff\n",
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "API_KEY", "--value-stdin"},
			wantInErr: "must be valid UTF-8",
		},
		{
			name:      "batch-stdin unpaired surrogate hides secret",
			stdin:     `[{"name":"API_KEY","value":"` + secretSentinel + `\ud800"}]`,
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			wantInErr: "unpaired JSON Unicode surrogate",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := runWebEnvVarsWithStdin(t, tt.stdin, tt.args...)
			if code != cmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitUsage, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, tt.wantInErr) {
				t.Fatalf("stderr = %q, want %q", stderr, tt.wantInErr)
			}
			if strings.Contains(stderr, secretSentinel) {
				t.Fatalf("secret leaked in stderr: %q", stderr)
			}
		})
	}
}

func stubWebEnvVarsSession(
	t *testing.T,
	workflowJSON string,
	keyStatus int,
	putStatus int,
	putBodyOut *[]byte,
	putCallsOut *int,
) {
	t.Helper()

	const (
		serverKeyB64 = "0xm9f0gX7lzArxrChNrDVUR3MKxueb1DdheWBeLndCVOqoiEsT2jxqZW6cHsIuDGDykvYWgQ1qaPBSxCNFXEUg=="
		workflowPath = "/ci/api/teams/team-uuid/products/prod-1/workflows-v15/wf-1"
		keyPath      = "/ci/auth/keys/client-encryption"
	)
	restoreSession := webcmd.SetResolveWebSession(func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && req.URL.Path == workflowPath:
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(workflowJSON)),
							Request:    req,
						}, nil
					case req.Method == http.MethodGet && req.URL.Path == keyPath:
						body := `{"key":"` + serverKeyB64 + `"}`
						if keyStatus >= 400 {
							body = `{"error":"unavailable"}`
						}
						return &http.Response{
							StatusCode: keyStatus,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					case req.Method == http.MethodPut && req.URL.Path == workflowPath:
						if putCallsOut != nil {
							*putCallsOut++
						}
						if putBodyOut != nil {
							var err error
							*putBodyOut, err = io.ReadAll(req.Body)
							if err != nil {
								t.Fatalf("read PUT body: %v", err)
							}
						}
						respBody := `{}`
						if putStatus >= 400 {
							respBody = `{"errors":[{"code":"INVALID_WORKFLOW","detail":"invalid"}]}`
						}
						return &http.Response{
							StatusCode: putStatus,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					default:
						t.Fatalf("unexpected HTTP call: %s %s", req.Method, req.URL.Path)
						return nil, nil
					}
				}),
			},
		}, "cache", nil
	})
	t.Cleanup(restoreSession)
}

func TestWebXcodeCloudEnvVarsSetStdinEndToEnd(t *testing.T) {
	setCmdtestHome(t)
	const multilinePEM = "-----BEGIN TEST KEY-----\nLINE_ALPHA\nLINE_BETA\n-----END TEST KEY-----"
	const plainValue = "production-endpoint"

	t.Run("value-stdin secret", func(t *testing.T) {
		var putBody []byte
		putCalls := 0
		stubWebEnvVarsSession(
			t,
			`{"id":"wf-1","content":{"name":"Deploy","environment_variables":[{"id":"ev-keep","name":"OLD_SECRET","value":{"redacted_value":"***"}}]}}`,
			http.StatusOK,
			http.StatusOK,
			&putBody,
			&putCalls,
		)

		stdout, stderr, code := runWebEnvVarsWithStdin(
			t,
			multilinePEM+"\n",
			"web", "xcode-cloud", "env-vars", "set",
			"--product-id", "prod-1",
			"--workflow-id", "wf-1",
			"--name", "SIGNING_KEY",
			"--value-stdin",
			"--secret",
		)
		if code != cmd.ExitSuccess {
			t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitSuccess, stderr)
		}
		if stderr != "" {
			t.Fatalf("expected empty stderr, got %q", stderr)
		}
		if putCalls != 1 {
			t.Fatalf("PUT calls = %d, want 1", putCalls)
		}
		for _, fragment := range []string{multilinePEM, "LINE_ALPHA"} {
			if strings.Contains(stdout, fragment) || strings.Contains(stderr, fragment) || strings.Contains(string(putBody), fragment) {
				t.Fatalf("secret fragment %q leaked", fragment)
			}
		}
		var receipt webcmd.CIEnvVarsSetResult
		if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
			t.Fatalf("decode JSON receipt: %v (%q)", err, stdout)
		}
		if receipt.Name != "SIGNING_KEY" || receipt.Type != "secret" || receipt.Action != "created" {
			t.Fatalf("unexpected receipt: %+v", receipt)
		}
		vars, err := webcore.ExtractEnvVars(json.RawMessage(putBody))
		if err != nil {
			t.Fatalf("ExtractEnvVars: %v", err)
		}
		if len(vars) != 2 || vars[0].Value.RedactedValue == nil || *vars[0].Value.RedactedValue != "***" || vars[1].Value.Ciphertext == nil {
			t.Fatalf("unexpected PUT vars: %+v", vars)
		}
	})

	t.Run("batch-stdin atomic", func(t *testing.T) {
		var putBody []byte
		putCalls := 0
		stubWebEnvVarsSession(
			t,
			`{"id":"wf-1","content":{"name":"Deploy","environment_variables":[{"id":"ev-keep","name":"KEEP_SECRET","value":{"redacted_value":"***"}}]}}`,
			http.StatusOK,
			http.StatusOK,
			&putBody,
			&putCalls,
		)

		batchJSON := `[{"name":"SIGNING_KEY","value":"` + strings.ReplaceAll(multilinePEM, "\n", `\n`) + `","secret":true},{"name":"API_ENDPOINT","value":"` + plainValue + `"}]`
		stdout, stderr, code := runWebEnvVarsWithStdin(
			t,
			batchJSON,
			"web", "xcode-cloud", "env-vars", "set",
			"--product-id", "prod-1",
			"--workflow-id", "wf-1",
			"--batch-stdin",
		)
		if code != cmd.ExitSuccess {
			t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitSuccess, stderr)
		}
		if stderr != "" {
			t.Fatalf("expected empty stderr, got %q", stderr)
		}
		if putCalls != 1 {
			t.Fatalf("PUT calls = %d, want 1", putCalls)
		}
		for _, fragment := range []string{multilinePEM, "LINE_ALPHA", plainValue} {
			if strings.Contains(stdout, fragment) || strings.Contains(stderr, fragment) {
				t.Fatalf("value %q leaked in output", fragment)
			}
		}
		if strings.Contains(string(putBody), "LINE_ALPHA") {
			t.Fatalf("secret leaked unencrypted in PUT body: %q", string(putBody))
		}
		var rawReceipt map[string]any
		if err := json.Unmarshal([]byte(stdout), &rawReceipt); err != nil {
			t.Fatalf("decode raw JSON batch receipt: %v (%q)", err, stdout)
		}
		if rawReceipt["workflowId"] != "wf-1" || rawReceipt["workflowName"] != "Deploy" {
			t.Fatalf("expected camelCase workflowId/workflowName fields, got %v", rawReceipt)
		}
		var receipt asc.WebXcodeCloudEnvVarsBatchSetResult
		if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
			t.Fatalf("decode JSON batch receipt: %v (%q)", err, stdout)
		}
		if receipt.WorkflowID != "wf-1" || receipt.WorkflowName != "Deploy" || len(receipt.Variables) != 2 || receipt.Variables[0].Name != "SIGNING_KEY" || receipt.Variables[1].Name != "API_ENDPOINT" {
			t.Fatalf("unexpected batch receipt: %+v", receipt)
		}
		vars, err := webcore.ExtractEnvVars(json.RawMessage(putBody))
		if err != nil {
			t.Fatalf("ExtractEnvVars: %v", err)
		}
		if len(vars) != 3 || vars[0].Value.RedactedValue == nil || *vars[0].Value.RedactedValue != "***" {
			t.Fatalf("untouched redacted variable was not preserved: %+v", vars)
		}
	})
}

func TestWebXcodeCloudEnvVarsSetFailedUpdateExitCodesAndNoSecretLeak(t *testing.T) {
	setCmdtestHome(t)
	const secretVal = "CMDTEST_FAILED_PUT_SECRET_555"

	tests := []struct {
		name      string
		putStatus int
		wantExit  int
		stdin     string
		args      []string
	}{
		{
			name:      "value-stdin PUT 500",
			putStatus: http.StatusInternalServerError,
			wantExit:  cmd.ExitHTTPInternalServer,
			stdin:     secretVal + "\n",
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "MY_SECRET", "--value-stdin", "--secret"},
		},
		{
			name:      "batch-stdin PUT 422",
			putStatus: http.StatusUnprocessableEntity,
			wantExit:  cmd.ExitHTTPUnprocessable,
			stdin:     `[{"name":"MY_SECRET","value":"` + secretVal + `","secret":true}]`,
			args:      []string{"web", "xcode-cloud", "env-vars", "set", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubWebEnvVarsSession(
				t,
				`{"id":"wf-1","content":{"name":"Deploy","environment_variables":[]}}`,
				http.StatusOK,
				tt.putStatus,
				nil,
				nil,
			)

			stdout, stderr, code := runWebEnvVarsWithStdin(t, tt.stdin, tt.args...)
			if code != tt.wantExit {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, tt.wantExit, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if strings.Contains(stderr, secretVal) {
				t.Fatalf("secret leaked in stderr: %q", stderr)
			}
		})
	}
}
