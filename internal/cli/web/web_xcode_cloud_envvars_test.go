package web

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/hkdf"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestEnvVarsList_EmptyList(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					body := `{"id":"wf-1","content":{"name":"Test WF","environment_variables":[]}}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    req,
					}, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsListCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	// JSON output with empty variables
	if !strings.Contains(stdout, `"variables"`) {
		t.Fatalf("expected variables key in output, got %q", stdout)
	}
}

func TestEnvVarsList_MissingProductID(t *testing.T) {
	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsListCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--workflow-id", "wf-1",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	_, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
		err := cmd.Exec(context.Background(), nil)
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected flag.ErrHelp, got %v", err)
		}
	})
	if !strings.Contains(stderr, "--product-id is required") {
		t.Fatalf("expected product-id error in stderr, got %q", stderr)
	}
}

func TestEnvVarsList_MissingWorkflowID(t *testing.T) {
	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsListCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--product-id", "prod-1",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	_, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
		err := cmd.Exec(context.Background(), nil)
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected flag.ErrHelp, got %v", err)
		}
	})
	if !strings.Contains(stderr, "--workflow-id is required") {
		t.Fatalf("expected workflow-id error in stderr, got %q", stderr)
	}
}

func TestEnvVarsList_TableOutput(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					body := `{
						"id": "wf-1",
						"content": {
							"name": "Test WF",
							"environment_variables": [
								{"id":"ev-1","name":"MY_VAR","value":{"plaintext":"hello"}},
								{"id":"ev-2","name":"MY_SECRET","value":{"redacted_value":"***"}}
							]
						}
					}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    req,
					}, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsListCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--output", "table",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	for _, token := range []string{"Name", "Type", "Value", "MY_VAR", "plaintext", "hello", "MY_SECRET", "secret", "(redacted)"} {
		if !strings.Contains(stdout, token) {
			t.Fatalf("expected table output to include %q, got %q", token, stdout)
		}
	}
}

func TestEnvVarsList_JSONOutput(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					body := `{
						"id": "wf-1",
						"content": {
							"name": "Test WF",
							"environment_variables": [
								{"id":"ev-1","name":"FOO","value":{"plaintext":"bar"}}
							]
						}
					}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    req,
					}, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsListCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	var result CIEnvVarsListResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("expected valid JSON output, got parse error: %v\noutput: %q", err, stdout)
	}
	if result.WorkflowID != "wf-1" {
		t.Fatalf("expected workflow_id %q, got %q", "wf-1", result.WorkflowID)
	}
	if len(result.Variables) != 1 || result.Variables[0].Name != "FOO" {
		t.Fatalf("unexpected variables: %+v", result.Variables)
	}
}

func TestEnvVarsSetPlaintext_Success(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	var putBody []byte

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodGet {
						body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[]}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					}
					if req.Method == http.MethodPut {
						var err error
						putBody, err = io.ReadAll(req.Body)
						if err != nil {
							t.Fatalf("failed to read PUT body: %v", err)
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    req,
						}, nil
					}
					t.Fatalf("unexpected method: %s", req.Method)
					return nil, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsSetCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--name", "MY_VAR",
		"--value", "hello",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	var setResult CIEnvVarsSetResult
	if err := json.Unmarshal([]byte(stdout), &setResult); err != nil {
		t.Fatalf("expected valid JSON output, got parse error: %v\noutput: %q", err, stdout)
	}
	if setResult.Name != "MY_VAR" {
		t.Fatalf("expected name %q, got %q", "MY_VAR", setResult.Name)
	}
	if setResult.Type != "plaintext" {
		t.Fatalf("expected type %q, got %q", "plaintext", setResult.Type)
	}
	if setResult.Action != "created" {
		t.Fatalf("expected action %q, got %q", "created", setResult.Action)
	}
	if setResult.WorkflowName != "WF" {
		t.Fatalf("expected workflow_name %q, got %q", "WF", setResult.WorkflowName)
	}
	// Verify PUT body contains the plaintext value
	if !strings.Contains(string(putBody), `"plaintext"`) {
		t.Fatalf("expected plaintext in PUT body, got %q", string(putBody))
	}
	if !strings.Contains(string(putBody), "hello") {
		t.Fatalf("expected value 'hello' in PUT body, got %q", string(putBody))
	}
}

func TestEnvVarsSetPlaintext_UpdateExisting(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	var putBody []byte

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodGet {
						body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[{"id":"existing-id","name":"MY_VAR","value":{"plaintext":"old"}}]}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					}
					if req.Method == http.MethodPut {
						var err error
						putBody, err = io.ReadAll(req.Body)
						if err != nil {
							t.Fatalf("failed to read PUT body: %v", err)
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    req,
						}, nil
					}
					return nil, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsSetCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--name", "MY_VAR",
		"--value", "updated",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	var setResult CIEnvVarsSetResult
	if err := json.Unmarshal([]byte(stdout), &setResult); err != nil {
		t.Fatalf("expected valid JSON output, got parse error: %v\noutput: %q", err, stdout)
	}
	if setResult.Action != "updated" {
		t.Fatalf("expected action %q, got %q", "updated", setResult.Action)
	}
	// Verify the PUT body contains the updated value and reuses the existing ID
	if !strings.Contains(string(putBody), "updated") {
		t.Fatalf("expected 'updated' in PUT body, got %q", string(putBody))
	}
	if !strings.Contains(string(putBody), "existing-id") {
		t.Fatalf("expected existing ID preserved in PUT body, got %q", string(putBody))
	}
	// The PUT body is the raw content (not wrapped), verify no duplication
	vars, _ := webcore.ExtractEnvVars(json.RawMessage(putBody))
	if len(vars) != 1 {
		t.Fatalf("expected 1 var (no duplication), got %d", len(vars))
	}
}

func TestEnvVarsSet_MissingFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing product-id",
			args:    []string{"--workflow-id", "wf-1", "--name", "X", "--value", "Y"},
			wantErr: "--product-id is required",
		},
		{
			name:    "missing workflow-id",
			args:    []string{"--product-id", "prod-1", "--name", "X", "--value", "Y"},
			wantErr: "--workflow-id is required",
		},
		{
			name:    "missing name",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--value", "Y"},
			wantErr: "--name is required",
		},
		{
			name:    "missing value",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "X"},
			wantErr: "--value is required",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, depsStdout, depsStderr := newWebTestDeps()
			cmd := webXcodeCloudEnvVarsSetCommand(d)
			if err := cmd.FlagSet.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			_, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				err := cmd.Exec(context.Background(), nil)
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected flag.ErrHelp, got %v", err)
				}
			})
			if !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("expected %q in stderr, got %q", tt.wantErr, stderr)
			}
		})
	}
}

func TestEnvVarsSetSecret_Success(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	var putBody []byte
	serverKeyB64 := "0xm9f0gX7lzArxrChNrDVUR3MKxueb1DdheWBeLndCVOqoiEsT2jxqZW6cHsIuDGDykvYWgQ1qaPBSxCNFXEUg=="

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					path := req.URL.Path
					switch {
					case req.Method == http.MethodGet && strings.Contains(path, "/workflows-v15/"):
						body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[]}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					case req.Method == http.MethodGet && strings.Contains(path, "/keys/client-encryption"):
						body := `{"key":"` + serverKeyB64 + `"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					case req.Method == http.MethodPut:
						var err error
						putBody, err = io.ReadAll(req.Body)
						if err != nil {
							t.Fatalf("failed to read PUT body: %v", err)
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    req,
						}, nil
					}
					t.Fatalf("unexpected request: %s %s", req.Method, path)
					return nil, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsSetCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--name", "MY_SECRET",
		"--value", "s3cret",
		"--secret",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	var setResult CIEnvVarsSetResult
	if err := json.Unmarshal([]byte(stdout), &setResult); err != nil {
		t.Fatalf("expected valid JSON output, got parse error: %v\noutput: %q", err, stdout)
	}
	if setResult.Name != "MY_SECRET" {
		t.Fatalf("expected name %q, got %q", "MY_SECRET", setResult.Name)
	}
	if setResult.Type != "secret" {
		t.Fatalf("expected type %q, got %q", "secret", setResult.Type)
	}
	if setResult.WorkflowName != "WF" {
		t.Fatalf("expected workflow_name %q, got %q", "WF", setResult.WorkflowName)
	}
	// Verify PUT body contains ciphertext (not plaintext)
	if !strings.Contains(string(putBody), `"ciphertext"`) {
		t.Fatalf("expected ciphertext in PUT body, got %q", string(putBody))
	}
	if strings.Contains(string(putBody), "s3cret") {
		t.Fatalf("plaintext value should not appear in PUT body")
	}
}

func TestEnvVarsSetSecret_EncryptionKeyFetchFails(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					path := req.URL.Path
					if strings.Contains(path, "/workflows-v15/") {
						body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[]}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					}
					if strings.Contains(path, "/keys/client-encryption") {
						return &http.Response{
							StatusCode: http.StatusInternalServerError,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"error":"server error"}`)),
							Request:    req,
						}, nil
					}
					return nil, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsSetCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--name", "MY_SECRET",
		"--value", "s3cret",
		"--secret",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runWithWebTestDeps(depsStdout, depsStderr, func() {
		err := cmd.Exec(context.Background(), nil)
		if err == nil {
			t.Fatal("expected error when encryption key fetch fails")
		}
		if !strings.Contains(err.Error(), "encryption key") {
			t.Fatalf("expected encryption key error, got %v", err)
		}
	})
}

func TestEnvVarsDelete_Success(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	var putBody []byte

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodGet {
						body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[{"id":"ev-1","name":"DELETE_ME","value":{"plaintext":"bye"}},{"id":"ev-2","name":"KEEP_ME","value":{"plaintext":"stay"}}]}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					}
					if req.Method == http.MethodPut {
						var err error
						putBody, err = io.ReadAll(req.Body)
						if err != nil {
							t.Fatalf("failed to read PUT body: %v", err)
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    req,
						}, nil
					}
					return nil, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsDeleteCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--name", "DELETE_ME",
		"--confirm",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	var delResult CIEnvVarsDeleteResult
	if err := json.Unmarshal([]byte(stdout), &delResult); err != nil {
		t.Fatalf("expected valid JSON output, got parse error: %v\noutput: %q", err, stdout)
	}
	if delResult.Name != "DELETE_ME" {
		t.Fatalf("expected name %q, got %q", "DELETE_ME", delResult.Name)
	}
	if delResult.WorkflowName != "WF" {
		t.Fatalf("expected workflow_name %q, got %q", "WF", delResult.WorkflowName)
	}
	if delResult.WorkflowID != "wf-1" {
		t.Fatalf("expected workflow_id %q, got %q", "wf-1", delResult.WorkflowID)
	}
	// Verify PUT body does not contain deleted var but keeps the other
	if strings.Contains(string(putBody), "DELETE_ME") {
		t.Fatalf("deleted var should not appear in PUT body")
	}
	if !strings.Contains(string(putBody), "KEEP_ME") {
		t.Fatalf("kept var should appear in PUT body, got %q", string(putBody))
	}
}

func TestEnvVarsDelete_NotFound(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	resolveSessionFn = func(
		ctx context.Context,
		appleID, password, twoFactorCode string,
	) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[{"id":"ev-1","name":"OTHER","value":{"plaintext":"val"}}]}}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    req,
					}, nil
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsDeleteCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--name", "NONEXISTENT",
		"--confirm",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runWithWebTestDeps(depsStdout, depsStderr, func() {
		err := cmd.Exec(context.Background(), nil)
		if err == nil {
			t.Fatal("expected error for nonexistent var")
		}
		if !strings.Contains(err.Error(), "not found") {
			t.Fatalf("expected 'not found' error, got %v", err)
		}
		if strings.Contains(err.Error(), "xcode-cloud env-vars delete failed:") {
			t.Fatalf("expected raw not-found error, got %v", err)
		}
		if strings.Contains(err.Error(), "web session is unauthorized or expired") {
			t.Fatalf("expected no auth hint for not-found error, got %v", err)
		}
	})
}

func TestEnvVarsDelete_MissingFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing product-id",
			args:    []string{"--workflow-id", "wf-1", "--name", "X"},
			wantErr: "--product-id is required",
		},
		{
			name:    "missing workflow-id",
			args:    []string{"--product-id", "prod-1", "--name", "X"},
			wantErr: "--workflow-id is required",
		},
		{
			name:    "missing name",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--confirm"},
			wantErr: "--name is required",
		},
		{
			name:    "missing confirm",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "X"},
			wantErr: "--confirm is required",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, depsStdout, depsStderr := newWebTestDeps()
			cmd := webXcodeCloudEnvVarsDeleteCommand(d)
			if err := cmd.FlagSet.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			_, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				err := cmd.Exec(context.Background(), nil)
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected flag.ErrHelp, got %v", err)
				}
			})
			if !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("expected %q in stderr, got %q", tt.wantErr, stderr)
			}
		})
	}
}

func TestEnvVarsGroupReturnsErrHelp(t *testing.T) {
	d, _, _ := newWebTestDeps()
	cmd := webXcodeCloudEnvVarsCommand(d)
	err := cmd.Exec(context.Background(), nil)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", err)
	}
}

func newTestECIESKeyPair(t *testing.T) (*ecdh.PrivateKey, string) {
	t.Helper()

	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	pub := priv.PublicKey().Bytes()
	if len(pub) != 65 || pub[0] != 0x04 {
		t.Fatalf("unexpected public key encoding: len=%d", len(pub))
	}
	return priv, base64.StdEncoding.EncodeToString(pub[1:])
}

func decryptTestECIES(t *testing.T, priv *ecdh.PrivateKey, ciphertextB64 string) string {
	t.Helper()

	raw, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		t.Fatalf("base64 decode ciphertext: %v", err)
	}
	if len(raw) < 32+64+12+16 {
		t.Fatalf("ciphertext too short: %d bytes", len(raw))
	}
	salt := raw[:32]
	ephPubRaw := raw[32:96]
	iv := raw[96:108]
	sealed := raw[108:]

	uncompressed := make([]byte, 65)
	uncompressed[0] = 0x04
	copy(uncompressed[1:], ephPubRaw)
	ephPub, err := ecdh.P256().NewPublicKey(uncompressed)
	if err != nil {
		t.Fatalf("import ephemeral public key: %v", err)
	}
	sharedSecret, err := priv.ECDH(ephPub)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	aesKey := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, sharedSecret, salt, []byte("")), aesKey); err != nil {
		t.Fatalf("hkdf: %v", err)
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		t.Fatalf("aes cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	plaintext, err := gcm.Open(nil, iv, sealed, nil)
	if err != nil {
		t.Fatalf("gcm open: %v", err)
	}
	return string(plaintext)
}

func TestEnvVarsSet_ValueStdinMultilineSecret(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	privKey, serverKeyB64 := newTestECIESKeyPair(t)

	tests := []struct {
		name      string
		stdin     string
		wantValue string
	}{
		{
			name:      "PEM with LF and single trailing newline",
			stdin:     "-----BEGIN TEST KEY-----\nMHcCAQEEIPEMLINE1\nLINE2SECRETBODY==\n-----END TEST KEY-----\n",
			wantValue: "-----BEGIN TEST KEY-----\nMHcCAQEEIPEMLINE1\nLINE2SECRETBODY==\n-----END TEST KEY-----",
		},
		{
			name:      "PEM with CRLF and single trailing CRLF",
			stdin:     "-----BEGIN TEST KEY-----\r\nCRLF_LINE_1\r\nCRLF_LINE_2\r\n-----END TEST KEY-----\r\n",
			wantValue: "-----BEGIN TEST KEY-----\r\nCRLF_LINE_1\r\nCRLF_LINE_2\r\n-----END TEST KEY-----",
		},
		{
			name:      "multiline preserves second trailing newline",
			stdin:     "first-line\nsecond-line\n\n",
			wantValue: "first-line\nsecond-line\n",
		},
		{
			name:      "multiline without trailing newline",
			stdin:     "first-line\nsecond-line",
			wantValue: "first-line\nsecond-line",
		},
		{
			name:      "leading trailing spaces and lone CR preserved",
			stdin:     "  secret-token\r\r\n",
			wantValue: "  secret-token\r",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var putBody []byte
			putCount := 0
			resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{
					PublicProviderID: "team-uuid",
					Client: &http.Client{
						Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
							switch {
							case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/workflows-v15/"):
								body := `{"id":"wf-1","content":{"name":"Deploy WF","actions":[{"name":"Archive"}],"environment_variables":[{"id":"ev-redacted-stars","name":"KEEP_SECRET","value":{"redacted_value":"***"}},{"id":"ev-redacted-empty","name":"KEEP_SECRET_EMPTY","value":{"redacted_value":""}},{"id":"ev-plain","name":"KEEP_PLAIN","value":{"plaintext":"keep-plain-val"}}]}}`
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(body)),
									Request:    req,
								}, nil
							case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/keys/client-encryption"):
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(`{"key":"` + serverKeyB64 + `"}`)),
									Request:    req,
								}, nil
							case req.Method == http.MethodPut:
								putCount++
								var err error
								putBody, err = io.ReadAll(req.Body)
								if err != nil {
									t.Fatalf("read PUT body: %v", err)
								}
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(`{}`)),
									Request:    req,
								}, nil
							default:
								t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
								return nil, nil
							}
						}),
					},
				}, "cache", nil
			}

			d, depsStdout, depsStderr := newWebTestDeps()
			d.IO.In = strings.NewReader(tt.stdin)
			cmd := webXcodeCloudEnvVarsSetCommand(d)
			if err := cmd.FlagSet.Parse([]string{
				"--apple-id", "user@example.com",
				"--product-id", "prod-1",
				"--workflow-id", "wf-1",
				"--name", "SIGNING_KEY",
				"--value-stdin",
				"--secret",
			}); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			stdout, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				if err := cmd.Exec(context.Background(), nil); err != nil {
					t.Fatalf("exec error: %v", err)
				}
			})

			if putCount != 1 {
				t.Fatalf("expected 1 PUT call, got %d", putCount)
			}
			if strings.Contains(stdout, tt.wantValue) || strings.Contains(stderr, tt.wantValue) {
				t.Fatalf("secret leaked in CLI output: stdout=%q stderr=%q", stdout, stderr)
			}
			if strings.Contains(string(putBody), tt.wantValue) {
				t.Fatalf("plaintext secret leaked in PUT body: %q", string(putBody))
			}

			var result CIEnvVarsSetResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("invalid JSON stdout: %v (%q)", err, stdout)
			}
			if result.WorkflowID != "wf-1" || result.WorkflowName != "Deploy WF" || result.Name != "SIGNING_KEY" || result.Type != "secret" || result.Action != "created" {
				t.Fatalf("unexpected result: %+v", result)
			}

			vars, err := webcore.ExtractEnvVars(json.RawMessage(putBody))
			if err != nil {
				t.Fatalf("ExtractEnvVars(putBody): %v", err)
			}
			if len(vars) != 4 {
				t.Fatalf("expected 4 variables in PUT body, got %d", len(vars))
			}
			if vars[0].ID != "ev-redacted-stars" || vars[0].Value.RedactedValue == nil || *vars[0].Value.RedactedValue != "***" {
				t.Fatalf("expected redacted secret preserved, got %+v", vars[0])
			}
			if vars[1].ID != "ev-redacted-empty" || vars[1].Value.RedactedValue == nil || *vars[1].Value.RedactedValue != "" {
				t.Fatalf("expected empty redacted secret preserved, got %+v", vars[1])
			}
			if vars[2].ID != "ev-plain" || vars[2].Value.Plaintext == nil || *vars[2].Value.Plaintext != "keep-plain-val" {
				t.Fatalf("expected plaintext var preserved, got %+v", vars[2])
			}
			if vars[3].Name != "SIGNING_KEY" || vars[3].Value.Ciphertext == nil || vars[3].Value.Plaintext != nil {
				t.Fatalf("expected encrypted SIGNING_KEY, got %+v", vars[3])
			}
			gotPlain := decryptTestECIES(t, privKey, *vars[3].Value.Ciphertext)
			if gotPlain != tt.wantValue {
				t.Fatalf("decrypted ciphertext = %q, want %q", gotPlain, tt.wantValue)
			}
			var rawContent map[string]json.RawMessage
			if err := json.Unmarshal(putBody, &rawContent); err != nil {
				t.Fatalf("unmarshal PUT body: %v", err)
			}
			if _, ok := rawContent["actions"]; !ok {
				t.Fatalf("expected workflow actions field preserved, got keys %v", rawContent)
			}
		})
	}
}

func TestEnvVarsSet_ValueStdinPlaintextUpdatesExisting(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	var putBody []byte
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch req.Method {
					case http.MethodGet:
						body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[{"id":"ev-secret","name":"KEEP_SECRET","value":{"redacted_value":"***"}},{"id":"ev-note","name":"RELEASE_NOTES","value":{"plaintext":"old"}}]}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					case http.MethodPut:
						var err error
						putBody, err = io.ReadAll(req.Body)
						if err != nil {
							t.Fatalf("read PUT body: %v", err)
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    req,
						}, nil
					default:
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
						return nil, nil
					}
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	d.IO.In = strings.NewReader("line 1\nline 2\n")
	cmd := webXcodeCloudEnvVarsSetCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--name", "RELEASE_NOTES",
		"--value-stdin",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})

	if strings.Contains(stdout, "line 1") || strings.Contains(stderr, "line 1") {
		t.Fatalf("value echoed in output: stdout=%q stderr=%q", stdout, stderr)
	}
	var result CIEnvVarsSetResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON stdout: %v (%q)", err, stdout)
	}
	if result.Type != "plaintext" || result.Action != "updated" {
		t.Fatalf("unexpected result: %+v", result)
	}
	vars, err := webcore.ExtractEnvVars(json.RawMessage(putBody))
	if err != nil {
		t.Fatalf("ExtractEnvVars: %v", err)
	}
	if len(vars) != 2 {
		t.Fatalf("expected 2 vars, got %d", len(vars))
	}
	if vars[0].Value.RedactedValue == nil || *vars[0].Value.RedactedValue != "***" {
		t.Fatalf("expected redacted var preserved, got %+v", vars[0])
	}
	if vars[1].ID != "ev-note" || vars[1].Value.Plaintext == nil || *vars[1].Value.Plaintext != "line 1\nline 2" {
		t.Fatalf("unexpected updated plaintext var: %+v", vars[1])
	}
}

func TestEnvVarsSet_BatchStdinAtomic(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	privKey, serverKeyB64 := newTestECIESKeyPair(t)
	multilinePEM := "-----BEGIN TEST KEY-----\nABC123\nXYZ789\n-----END TEST KEY-----"
	newSecretVal := "rotated-api-token-secret"

	tests := []struct {
		name         string
		stdin        string
		outputFormat string
	}{
		{
			name: "JSON array",
			stdin: `[
				{"name": "EXISTING_SECRET", "value": "` + strings.ReplaceAll(multilinePEM, "\n", `\n`) + `", "secret": true},
				{"name": "EXISTING_PLAIN", "value": "updated-plain", "secret": false},
				{"name": "NEW_SECRET", "value": "` + newSecretVal + `", "secret": true},
				{"name": "NEW_PLAIN", "value": "created-plain"}
			]`,
			outputFormat: "json",
		},
		{
			name: "JSON object wrapper with table output",
			stdin: `{
				"variables": [
					{"name": "EXISTING_SECRET", "value": "` + strings.ReplaceAll(multilinePEM, "\n", `\n`) + `", "secret": true},
					{"name": "EXISTING_PLAIN", "value": "updated-plain", "secret": false},
					{"name": "NEW_SECRET", "value": "` + newSecretVal + `", "secret": true},
					{"name": "NEW_PLAIN", "value": "created-plain"}
				]
			}`,
			outputFormat: "table",
		},
		{
			name: "JSON array with markdown output",
			stdin: `[
				{"name": "EXISTING_SECRET", "value": "` + strings.ReplaceAll(multilinePEM, "\n", `\n`) + `", "secret": true},
				{"name": "EXISTING_PLAIN", "value": "updated-plain", "secret": false},
				{"name": "NEW_SECRET", "value": "` + newSecretVal + `", "secret": true},
				{"name": "NEW_PLAIN", "value": "created-plain"}
			]`,
			outputFormat: "markdown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var putBody []byte
			getWorkflowCount := 0
			getKeyCount := 0
			putCount := 0

			resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{
					PublicProviderID: "team-uuid",
					Client: &http.Client{
						Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
							switch {
							case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/workflows-v15/"):
								getWorkflowCount++
								body := `{"id":"wf-1","content":{"name":"Release WF","disabled":false,"environment_variables":[{"id":"ev-untouched-secret","name":"UNTOUCHED_SECRET","value":{"redacted_value":"***"}},{"id":"ev-untouched-empty","name":"UNTOUCHED_EMPTY_SECRET","value":{"redacted_value":""}},{"id":"ev-untouched-plain","name":"UNTOUCHED_PLAIN","value":{"plaintext":"stay-here"}},{"id":"ev-existing-secret","name":"EXISTING_SECRET","value":{"redacted_value":"***"}},{"id":"ev-existing-plain","name":"EXISTING_PLAIN","value":{"plaintext":"old-plain"}}]}}`
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(body)),
									Request:    req,
								}, nil
							case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/keys/client-encryption"):
								getKeyCount++
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(`{"key":"` + serverKeyB64 + `"}`)),
									Request:    req,
								}, nil
							case req.Method == http.MethodPut:
								putCount++
								var err error
								putBody, err = io.ReadAll(req.Body)
								if err != nil {
									t.Fatalf("read PUT body: %v", err)
								}
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(`{}`)),
									Request:    req,
								}, nil
							default:
								t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
								return nil, nil
							}
						}),
					},
				}, "cache", nil
			}

			d, depsStdout, depsStderr := newWebTestDeps()
			d.IO.In = strings.NewReader(tt.stdin)
			cmd := webXcodeCloudEnvVarsSetCommand(d)
			if err := cmd.FlagSet.Parse([]string{
				"--apple-id", "user@example.com",
				"--product-id", "prod-1",
				"--workflow-id", "wf-1",
				"--batch-stdin",
				"--output", tt.outputFormat,
			}); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			stdout, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				if err := cmd.Exec(context.Background(), nil); err != nil {
					t.Fatalf("exec error: %v", err)
				}
			})

			if getWorkflowCount != 1 || getKeyCount != 1 || putCount != 1 {
				t.Fatalf("unexpected HTTP call counts: getWorkflow=%d getKey=%d put=%d", getWorkflowCount, getKeyCount, putCount)
			}
			for _, secret := range []string{multilinePEM, "ABC123", newSecretVal, "updated-plain", "created-plain"} {
				if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
					t.Fatalf("value %q leaked in output: stdout=%q stderr=%q", secret, stdout, stderr)
				}
			}
			for _, secret := range []string{multilinePEM, "ABC123", newSecretVal} {
				if strings.Contains(string(putBody), secret) {
					t.Fatalf("secret %q leaked unencrypted in PUT body: %q", secret, string(putBody))
				}
			}

			switch tt.outputFormat {
			case "json":
				var raw map[string]any
				if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
					t.Fatalf("invalid raw JSON output: %v (%q)", err, stdout)
				}
				if raw["workflowId"] != "wf-1" || raw["workflowName"] != "Release WF" {
					t.Fatalf("expected camelCase workflowId/workflowName fields, got %v", raw)
				}
				for _, forbidden := range []string{"workflow_id", "workflow_name"} {
					if _, exists := raw[forbidden]; exists {
						t.Fatalf("unexpected snake_case field %q in %q", forbidden, stdout)
					}
				}
				var result asc.WebXcodeCloudEnvVarsBatchSetResult
				if err := json.Unmarshal([]byte(stdout), &result); err != nil {
					t.Fatalf("invalid JSON output: %v (%q)", err, stdout)
				}
				if result.WorkflowID != "wf-1" || result.WorkflowName != "Release WF" {
					t.Fatalf("unexpected workflow metadata: %+v", result)
				}
				wantItems := []asc.WebXcodeCloudEnvVarBatchSetItem{
					{Name: "EXISTING_SECRET", Type: "secret", Action: "updated"},
					{Name: "EXISTING_PLAIN", Type: "plaintext", Action: "updated"},
					{Name: "NEW_SECRET", Type: "secret", Action: "created"},
					{Name: "NEW_PLAIN", Type: "plaintext", Action: "created"},
				}
				if len(result.Variables) != len(wantItems) {
					t.Fatalf("got %d result variables, want %d: %+v", len(result.Variables), len(wantItems), result.Variables)
				}
				for i, want := range wantItems {
					if result.Variables[i] != want {
						t.Fatalf("result.Variables[%d] = %+v, want %+v", i, result.Variables[i], want)
					}
				}
			case "markdown":
				headers, rows := parseMarkdownTable(t, stdout)
				wantHeaders := []string{"Action", "Name", "Type", "Workflow", "Workflow ID"}
				if !reflect.DeepEqual(headers, wantHeaders) {
					t.Fatalf("markdown headers = %v, want %v", headers, wantHeaders)
				}
				wantRows := [][]string{
					{"updated", "EXISTING_SECRET", "secret", "Release WF", "wf-1"},
					{"updated", "EXISTING_PLAIN", "plaintext", "Release WF", "wf-1"},
					{"created", "NEW_SECRET", "secret", "Release WF", "wf-1"},
					{"created", "NEW_PLAIN", "plaintext", "Release WF", "wf-1"},
				}
				if !reflect.DeepEqual(rows, wantRows) {
					t.Fatalf("markdown rows = %v, want %v", rows, wantRows)
				}
			default:
				for _, token := range []string{"Action", "Name", "Type", "Workflow", "Workflow ID", "EXISTING_SECRET", "NEW_SECRET", "Release WF", "wf-1"} {
					if !strings.Contains(stdout, token) {
						t.Fatalf("expected %s output to include %q, got %q", tt.outputFormat, token, stdout)
					}
				}
			}

			vars, err := webcore.ExtractEnvVars(json.RawMessage(putBody))
			if err != nil {
				t.Fatalf("ExtractEnvVars(putBody): %v", err)
			}
			if len(vars) != 7 {
				t.Fatalf("expected 7 total vars (3 untouched + 2 updated + 2 created), got %d", len(vars))
			}
			if vars[0].ID != "ev-untouched-secret" || vars[0].Value.RedactedValue == nil || *vars[0].Value.RedactedValue != "***" {
				t.Fatalf("untouched redacted secret corrupted: %+v", vars[0])
			}
			if vars[1].ID != "ev-untouched-empty" || vars[1].Value.RedactedValue == nil || *vars[1].Value.RedactedValue != "" {
				t.Fatalf("untouched empty redacted secret corrupted: %+v", vars[1])
			}
			if vars[2].ID != "ev-untouched-plain" || vars[2].Value.Plaintext == nil || *vars[2].Value.Plaintext != "stay-here" {
				t.Fatalf("untouched plaintext corrupted: %+v", vars[2])
			}
			if vars[3].ID != "ev-existing-secret" || vars[3].Value.Ciphertext == nil || vars[3].Value.RedactedValue != nil {
				t.Fatalf("updated secret unexpected: %+v", vars[3])
			}
			if got := decryptTestECIES(t, privKey, *vars[3].Value.Ciphertext); got != multilinePEM {
				t.Fatalf("decrypted EXISTING_SECRET = %q, want %q", got, multilinePEM)
			}
			if vars[4].ID != "ev-existing-plain" || vars[4].Value.Plaintext == nil || *vars[4].Value.Plaintext != "updated-plain" {
				t.Fatalf("updated plain unexpected: %+v", vars[4])
			}
			if vars[5].ID == "" || vars[5].Name != "NEW_SECRET" || vars[5].Value.Ciphertext == nil {
				t.Fatalf("created secret unexpected: %+v", vars[5])
			}
			if got := decryptTestECIES(t, privKey, *vars[5].Value.Ciphertext); got != newSecretVal {
				t.Fatalf("decrypted NEW_SECRET = %q, want %q", got, newSecretVal)
			}
			if vars[6].ID == "" || vars[6].Name != "NEW_PLAIN" || vars[6].Value.Plaintext == nil || *vars[6].Value.Plaintext != "created-plain" {
				t.Fatalf("created plain unexpected: %+v", vars[6])
			}
		})
	}
}

func TestEnvVarsSet_BatchStdinPlaintextSkipsEncryptionKeyFetch(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	var putBody []byte
	putCount := 0
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			PublicProviderID: "team-uuid",
			Client: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/workflows-v15/"):
						body := `{"id":"wf-1","content":{"name":"WF","environment_variables":[{"id":"ev-redacted","name":"KEEP_SECRET","value":{"redacted_value":"***"}},{"id":"ev-fold","name":"S","value":{"plaintext":"old-fold"}}]}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
							Request:    req,
						}, nil
					case req.Method == http.MethodPut:
						putCount++
						var err error
						putBody, err = io.ReadAll(req.Body)
						if err != nil {
							t.Fatalf("read PUT body: %v", err)
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    req,
						}, nil
					default:
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
						return nil, nil
					}
				}),
			},
		}, "cache", nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	d.IO.In = strings.NewReader(`[{"name":"PLAIN_A","value":"alpha"},{"name":"PLAIN_B","value":"\\ud800-\ud83d\ude00"},{"name":"ſ","value":"folded"}]`)
	cmd := webXcodeCloudEnvVarsSetCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--product-id", "prod-1",
		"--workflow-id", "wf-1",
		"--batch-stdin",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})
	if putCount != 1 {
		t.Fatalf("expected 1 PUT call, got %d", putCount)
	}
	vars, err := webcore.ExtractEnvVars(json.RawMessage(putBody))
	if err != nil {
		t.Fatalf("ExtractEnvVars: %v", err)
	}
	if len(vars) != 4 || vars[0].Value.RedactedValue == nil {
		t.Fatalf("expected redacted var preserved, folded update, and 2 plaintext vars, got %+v", vars)
	}
	if vars[1].ID != "ev-fold" || vars[1].Value.Plaintext == nil || *vars[1].Value.Plaintext != "folded" {
		t.Fatalf("expected Unicode simple-fold update to preserve ID ev-fold, got %+v", vars[1])
	}
	if vars[3].Value.Plaintext == nil || *vars[3].Value.Plaintext != `\ud800-😀` {
		t.Fatalf("expected escaped backslash + valid surrogate pair in PLAIN_B, got %+v", vars[3])
	}
}

func TestEnvVarsSet_StdinValidationErrors(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		t.Fatal("resolveSessionFn must not be called when input validation fails")
		return nil, "", nil
	}

	const leakedSecret = "SUPER_SECRET_NEVER_ECHO_12345"

	tests := []struct {
		name     string
		args     []string
		stdin    string
		stdinTTY bool
		wantErr  string
	}{
		{
			name:    "empty value flag and value-stdin conflict",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value", "", "--value-stdin"},
			stdin:   "v2",
			wantErr: "--value and --value-stdin are mutually exclusive",
		},
		{
			name:    "batch-stdin conflicts with name",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin", "--name", "K"},
			stdin:   `[{"name":"A","value":"1"}]`,
			wantErr: "--batch-stdin cannot be combined with",
		},
		{
			name:    "batch-stdin conflicts with value",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin", "--value", "v"},
			stdin:   `[{"name":"A","value":"1"}]`,
			wantErr: "--batch-stdin cannot be combined with",
		},
		{
			name:    "batch-stdin conflicts with value-stdin",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin", "--value-stdin"},
			stdin:   `[{"name":"A","value":"1"}]`,
			wantErr: "--batch-stdin cannot be combined with",
		},
		{
			name:    "batch-stdin conflicts with explicit secret=false",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin", "--secret=false"},
			stdin:   `[{"name":"A","value":"1"}]`,
			wantErr: "--batch-stdin cannot be combined with",
		},
		{
			name:     "value-stdin rejects terminal stdin",
			args:     []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value-stdin"},
			stdinTTY: true,
			wantErr:  "--value-stdin needs a value piped to stdin",
		},
		{
			name:    "value-stdin rejects empty stdin",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value-stdin"},
			stdin:   "",
			wantErr: "stdin value is empty",
		},
		{
			name:    "value-stdin rejects NUL byte",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value-stdin"},
			stdin:   leakedSecret + "\x00tail",
			wantErr: "must not contain NUL bytes",
		},
		{
			name:    "value-stdin rejects oversized stdin",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value-stdin"},
			stdin:   strings.Repeat("a", shared.MaxIndirectFileValueSize+1),
			wantErr: "exceeds",
		},
		{
			name:     "batch-stdin rejects terminal stdin",
			args:     []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdinTTY: true,
			wantErr:  "--batch-stdin needs JSON piped to stdin",
		},
		{
			name:    "batch-stdin rejects empty stdin",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   "   \n",
			wantErr: "stdin JSON payload is empty",
		},
		{
			name:    "batch-stdin rejects NUL byte in name",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"API\u0000KEY","value":"` + leakedSecret + `"}]`,
			wantErr: "must not contain NUL bytes",
		},
		{
			name:    "batch-stdin rejects NUL byte in value",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"API_KEY","value":"` + leakedSecret + `\u0000tail"}]`,
			wantErr: "must not contain NUL bytes",
		},
		{
			name:    "batch-stdin rejects invalid UTF-8",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"K","value":"` + leakedSecret + "\xff" + `"}]`,
			wantErr: "must be valid UTF-8",
		},
		{
			name:    "batch-stdin rejects leading vertical tab",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   "\v" + `[{"name":"K","value":"` + leakedSecret + `"}]`,
			wantErr: "invalid JSON at byte offset 0",
		},
		{
			name:    "batch-stdin rejects leading NBSP",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   "\u00a0" + `[{"name":"K","value":"` + leakedSecret + `"}]`,
			wantErr: "invalid JSON at byte offset 0",
		},
		{
			name:    "batch-stdin rejects high surrogate paired with non-low surrogate",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"K","value":"` + leakedSecret + `\ud800\u0041"}]`,
			wantErr: "surrogate pair",
		},
		{
			name:    "batch-stdin rejects lone low surrogate",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"K","value":"` + leakedSecret + `\udc00"}]`,
			wantErr: "Unicode surrogate",
		},
		{
			name:    "batch-stdin rejects unpaired surrogate in key",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name\ud800":"K","value":"` + leakedSecret + `"}]`,
			wantErr: "unpaired JSON Unicode surrogate",
		},
		{
			name:    "batch-stdin rejects oversized stdin",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   strings.Repeat("a", maxEnvVarBatchStdinBytes+1),
			wantErr: "exceeds",
		},
		{
			name:    "batch-stdin rejects null variables array",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `{"variables":null}`,
			wantErr: "must be a JSON array",
		},
		{
			name:    "batch-stdin rejects non-array variables object",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `{"variables":{"name":"` + leakedSecret + `"}}`,
			wantErr: "must be a JSON array",
		},
		{
			name:    "batch-stdin rejects non-boolean secret",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"K","value":"` + leakedSecret + `","secret":"true"}]`,
			wantErr: `"secret" must be a boolean`,
		},
		{
			name:    "batch-stdin rejects duplicate secret key",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"K","value":"` + leakedSecret + `","secret":true,"secret":false}]`,
			wantErr: "duplicate field",
		},
		{
			name:    "batch-stdin rejects case-variant duplicate secret key",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"K","value":"` + leakedSecret + `","secret":true,"Secret":false}]`,
			wantErr: "duplicate field",
		},
		{
			name:    "batch-stdin rejects duplicate wrapper variables key",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `{"variables":[{"name":"A","value":"` + leakedSecret + `"}],"variables":[{"name":"B","value":"2"}]}`,
			wantErr: "duplicate field",
		},
		{
			name:    "batch-stdin rejects case-variant wrapper variables key",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `{"variables":[{"name":"A","value":"` + leakedSecret + `"}],"Variables":[{"name":"B","value":"2"}]}`,
			wantErr: "duplicate field",
		},
		{
			name:    "batch-stdin rejects non-object array entry",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[null]`,
			wantErr: "must be a JSON object",
		},
		{
			name:    "batch-stdin rejects raw secret text without leaking secret",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   leakedSecret,
			wantErr: "invalid JSON",
		},
		{
			name:    "batch-stdin rejects JSON string scalar without leaking secret",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `"` + leakedSecret + `"`,
			wantErr: "expected a JSON array",
		},
		{
			name:    "batch-stdin rejects unknown wrapper JSON key without leaking key name",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `{"` + leakedSecret + `_WRAPPER":[{"name":"K","value":"1"}]}`,
			wantErr: "unknown field",
		},
		{
			name:    "batch-stdin rejects trailing JSON data",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"K","value":"` + leakedSecret + `"}] {"extra":true}`,
			wantErr: "unexpected trailing JSON data",
		},
		{
			name:    "batch-stdin rejects empty array",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[]`,
			wantErr: "at least one variable",
		},
		{
			name:    "batch-stdin rejects empty object",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `{}`,
			wantErr: `requires a "variables" array`,
		},
		{
			name:    "batch-stdin rejects too many variables",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   makeOversizedEnvVarBatchJSON(maxEnvVarBatchEntries + 1),
			wantErr: "limit",
		},
		{
			name:    "batch-stdin rejects empty name without leaking secret",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"  ","value":"` + leakedSecret + `","secret":true}]`,
			wantErr: `requires a non-empty "name"`,
		},
		{
			name:    "batch-stdin rejects Unicode simple-fold duplicate names",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"S","value":"` + leakedSecret + `","secret":true},{"name":"ſ","value":"other"}]`,
			wantErr: "duplicate variable name",
		},
		{
			name:    "batch-stdin rejects missing value",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"API_KEY","secret":true}]`,
			wantErr: `requires a non-empty "value"`,
		},
		{
			name:    "batch-stdin rejects empty value",
			args:    []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:   `[{"name":"API_KEY","value":"","secret":true}]`,
			wantErr: `requires a non-empty "value"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, depsStdout, depsStderr := newWebTestDeps()
			d.IO.In = strings.NewReader(tt.stdin)
			d.IO.StdinTTY = tt.stdinTTY
			cmd := webXcodeCloudEnvVarsSetCommand(d)
			if err := cmd.FlagSet.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			stdout, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				err := cmd.Exec(context.Background(), nil)
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected flag.ErrHelp, got %v", err)
				}
			})
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("stderr = %q, want %q", stderr, tt.wantErr)
			}
			if strings.Contains(stderr, leakedSecret) {
				t.Fatalf("secret leaked in stderr: %q", stderr)
			}
		})
	}
}

func TestEnvVarsSet_FailedAPIUpdateDoesNotLeakSecrets(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	_, serverKeyB64 := newTestECIESKeyPair(t)
	const secretA = "-----BEGIN TEST KEY-----\nSECRET_BODY_ALPHA\n-----END TEST KEY-----"
	const secretB = "SECRET_TOKEN_BETA_98765"

	tests := []struct {
		name           string
		args           []string
		stdin          string
		keyStatus      int
		putStatus      int
		wantPutCalls   int
		wantErrContain string
	}{
		{
			name:           "value-stdin PUT failure",
			args:           []string{"--apple-id", "user@example.com", "--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "MY_KEY", "--value-stdin", "--secret"},
			stdin:          secretA + "\n",
			keyStatus:      http.StatusOK,
			putStatus:      http.StatusInternalServerError,
			wantPutCalls:   1,
			wantErrContain: "status 500",
		},
		{
			name:           "batch-stdin PUT failure",
			args:           []string{"--apple-id", "user@example.com", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:          `[{"name":"KEY_A","value":"` + strings.ReplaceAll(secretA, "\n", `\n`) + `","secret":true},{"name":"KEY_B","value":"` + secretB + `","secret":true}]`,
			keyStatus:      http.StatusOK,
			putStatus:      http.StatusUnprocessableEntity,
			wantPutCalls:   1,
			wantErrContain: "status 422",
		},
		{
			name:           "batch-stdin encryption key failure aborts before PUT",
			args:           []string{"--apple-id", "user@example.com", "--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
			stdin:          `[{"name":"KEY_A","value":"` + strings.ReplaceAll(secretA, "\n", `\n`) + `","secret":true}]`,
			keyStatus:      http.StatusInternalServerError,
			putStatus:      http.StatusOK,
			wantPutCalls:   0,
			wantErrContain: "encryption key",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			putCalls := 0
			resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{
					PublicProviderID: "team-uuid",
					Client: &http.Client{
						Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
							switch {
							case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/workflows-v15/"):
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(`{"id":"wf-1","content":{"name":"WF","environment_variables":[{"id":"ev-keep","name":"KEEP_SECRET","value":{"redacted_value":"***"}}]}}`)),
									Request:    req,
								}, nil
							case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/keys/client-encryption"):
								body := `{"key":"` + serverKeyB64 + `"}`
								if tt.keyStatus >= 400 {
									body = `{"error":"key service unavailable"}`
								}
								return &http.Response{
									StatusCode: tt.keyStatus,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(body)),
									Request:    req,
								}, nil
							case req.Method == http.MethodPut:
								putCalls++
								return &http.Response{
									StatusCode: tt.putStatus,
									Header:     http.Header{"Content-Type": []string{"application/json"}},
									Body:       io.NopCloser(strings.NewReader(`{"errors":[{"code":"VALIDATION_ERROR","detail":"rejected"}]}`)),
									Request:    req,
								}, nil
							default:
								t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
								return nil, nil
							}
						}),
					},
				}, "cache", nil
			}

			d, depsStdout, depsStderr := newWebTestDeps()
			d.IO.In = strings.NewReader(tt.stdin)
			cmd := webXcodeCloudEnvVarsSetCommand(d)
			if err := cmd.FlagSet.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			var execErr error
			stdout, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				execErr = cmd.Exec(context.Background(), nil)
			})
			if execErr == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(execErr.Error(), tt.wantErrContain) {
				t.Fatalf("error = %v, want %q", execErr, tt.wantErrContain)
			}
			if putCalls != tt.wantPutCalls {
				t.Fatalf("PUT calls = %d, want %d", putCalls, tt.wantPutCalls)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout on failure, got %q", stdout)
			}
			for _, fragment := range []string{secretA, "SECRET_BODY_ALPHA", secretB} {
				if strings.Contains(execErr.Error(), fragment) || strings.Contains(stderr, fragment) || strings.Contains(stdout, fragment) {
					t.Fatalf("secret fragment %q leaked on failure: err=%v stderr=%q stdout=%q", fragment, execErr, stderr, stdout)
				}
			}
		})
	}
}

func parseMarkdownTable(t *testing.T, output string) ([]string, [][]string) {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) < 2 {
		t.Fatalf("expected markdown table with header and separator, got %q", output)
	}
	parseCells := func(line string) []string {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") {
			t.Fatalf("invalid markdown row %q in %q", line, output)
		}
		parts := strings.Split(trimmed[1:len(trimmed)-1], "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts
	}
	headers := parseCells(lines[0])
	sep := parseCells(lines[1])
	if len(sep) != len(headers) {
		t.Fatalf("markdown separator column count %d != header count %d in %q", len(sep), len(headers), output)
	}
	for _, cell := range sep {
		if strings.Trim(cell, ":-") != "" || !strings.Contains(cell, "-") {
			t.Fatalf("invalid markdown separator cell %q in %q", cell, output)
		}
	}
	rows := make([][]string, 0, len(lines)-2)
	for _, line := range lines[2:] {
		rows = append(rows, parseCells(line))
	}
	return headers, rows
}

func makeOversizedEnvVarBatchJSON(count int) string {
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i < count; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"name":"VAR_%d","value":"v"}`, i)
	}
	b.WriteByte(']')
	return b.String()
}

type deadlinePipeReader struct {
	mu        sync.Mutex
	deadline  time.Time
	deadlines []time.Time
	notify    chan struct{}
	data      chan []byte
	started   chan struct{}
	startOnce sync.Once
	exited    chan struct{}
	exitOnce  sync.Once
}

func newDeadlinePipeReader() *deadlinePipeReader {
	return &deadlinePipeReader{
		notify:  make(chan struct{}),
		data:    make(chan []byte),
		started: make(chan struct{}),
		exited:  make(chan struct{}),
	}
}

func (r *deadlinePipeReader) Read(p []byte) (int, error) {
	r.startOnce.Do(func() { close(r.started) })
	for {
		r.mu.Lock()
		deadline := r.deadline
		notify := r.notify
		r.mu.Unlock()
		if !deadline.IsZero() && !deadline.After(time.Now()) {
			r.exitOnce.Do(func() { close(r.exited) })
			return 0, os.ErrDeadlineExceeded
		}
		select {
		case chunk, ok := <-r.data:
			if !ok {
				r.exitOnce.Do(func() { close(r.exited) })
				return 0, io.EOF
			}
			return copy(p, chunk), nil
		case <-notify:
		}
	}
}

func (r *deadlinePipeReader) SetReadDeadline(t time.Time) error {
	r.mu.Lock()
	r.deadline = t
	r.deadlines = append(r.deadlines, t)
	close(r.notify)
	r.notify = make(chan struct{})
	r.mu.Unlock()
	return nil
}

type readSignalingReader struct {
	r         io.Reader
	started   chan struct{}
	startOnce sync.Once
}

func (r *readSignalingReader) Read(p []byte) (int, error) {
	r.startOnce.Do(func() { close(r.started) })
	return r.r.Read(p)
}

func TestEnvVarsSet_StdinCancellationWithStalledPipe(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		t.Fatal("resolveSessionFn must not be called when stdin read is canceled")
		return nil, "", nil
	}

	tests := []struct {
		name string
		args []string
	}{
		{
			name: "value-stdin",
			args: []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--name", "K", "--value-stdin"},
		},
		{
			name: "batch-stdin",
			args: []string{"--product-id", "prod-1", "--workflow-id", "wf-1", "--batch-stdin"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/deadline reader", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newDeadlinePipeReader()
				defer close(r.data)

				d, _, _ := newWebTestDeps()
				d.IO.In = r
				cmd := webXcodeCloudEnvVarsSetCommand(d)
				if err := cmd.FlagSet.Parse(tt.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				errCh := make(chan error, 1)
				go func() {
					errCh <- cmd.Exec(ctx, nil)
				}()

				<-r.started
				synctest.Wait()

				cancel()
				synctest.Wait()

				var execErr error
				select {
				case execErr = <-errCh:
				default:
					t.Fatal("Exec did not return after cancellation")
				}
				if !errors.Is(execErr, context.Canceled) {
					t.Fatalf("Exec error = %v, want context.Canceled", execErr)
				}
				select {
				case <-r.exited:
				default:
					t.Fatal("reader goroutine did not exit before pipe close")
				}

				r.mu.Lock()
				deadlines := append([]time.Time(nil), r.deadlines...)
				r.mu.Unlock()
				if len(deadlines) != 2 || deadlines[0].IsZero() || !deadlines[1].IsZero() {
					t.Fatalf("expected [non-zero, zero] SetReadDeadline calls, got %v", deadlines)
				}

				go func() {
					r.data <- []byte("usable-again")
				}()
				var buf [16]byte
				n, readErr := r.Read(buf[:])
				if readErr != nil || string(buf[:n]) != "usable-again" {
					t.Fatalf("reader unusable after cleared deadline: (%q, %v)", string(buf[:n]), readErr)
				}
			})
		})

		t.Run(tt.name+"/io.PipeReader", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pr, pw := io.Pipe()
				defer func() {
					_ = pw.Close()
					_ = pr.Close()
				}()

				d, _, _ := newWebTestDeps()
				d.IO.In = pr
				cmd := webXcodeCloudEnvVarsSetCommand(d)
				if err := cmd.FlagSet.Parse(tt.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				errCh := make(chan error, 1)
				go func() {
					errCh <- cmd.Exec(ctx, nil)
				}()

				synctest.Wait()

				cancel()
				synctest.Wait()

				var execErr error
				select {
				case execErr = <-errCh:
				default:
					t.Fatal("Exec did not return after cancellation")
				}
				if !errors.Is(execErr, context.Canceled) {
					t.Fatalf("Exec error = %v, want context.Canceled", execErr)
				}
				if _, writeErr := pw.Write([]byte("x")); !errors.Is(writeErr, io.ErrClosedPipe) {
					t.Fatalf("pw.Write error = %v, want io.ErrClosedPipe after read cancel", writeErr)
				}
			})
		})

		t.Run(tt.name+"/io.NopCloser", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pr, pw := io.Pipe()
				defer func() {
					_ = pw.Close()
					_ = pr.Close()
				}()

				started := make(chan struct{})
				d, _, _ := newWebTestDeps()
				d.IO.In = io.NopCloser(&readSignalingReader{r: pr, started: started})
				cmd := webXcodeCloudEnvVarsSetCommand(d)
				if err := cmd.FlagSet.Parse(tt.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				errCh := make(chan error, 1)
				go func() {
					errCh <- cmd.Exec(ctx, nil)
				}()

				<-started
				synctest.Wait()

				cancel()
				synctest.Wait()

				var execErr error
				select {
				case execErr = <-errCh:
				default:
					t.Fatal("Exec hung waiting on io.NopCloser cancellation")
				}
				if !errors.Is(execErr, context.Canceled) {
					t.Fatalf("Exec error = %v, want context.Canceled", execErr)
				}
			})
		})
	}
}
