package asc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestNotaryClient(t *testing.T, serverURL string) *Client {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	c := &Client{
		httpClient: &http.Client{},
		keyID:      "TEST_KEY",
		issuerID:   "TEST_ISSUER",
		privateKey: key,
	}
	if serverURL != "" {
		c.SetNotaryBaseURL(serverURL)
	}
	return c
}

const (
	testNotarySHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testSubmissionID = "550e8400-e29b-41d4-a716-446655440000"
)

func TestGenerateNotaryJWT(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	token, err := GenerateNotaryJWT("KEY_ID", "ISSUER_ID", key)
	if err != nil {
		t.Fatalf("GenerateNotaryJWT() error: %v", err)
	}

	if token == "" {
		t.Fatal("expected non-empty token")
	}

	// Token should have 3 parts (header.payload.signature)
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 token parts, got %d", len(parts))
	}
}

func TestGenerateNotaryJWT_BackdatesIssuedAtForClockSkew(t *testing.T) {
	privateKey := testJWTPrivateKey(t)

	before := time.Now()
	tokenString, err := GenerateNotaryJWT("KEY123", "ISS456", privateKey)
	if err != nil {
		t.Fatalf("GenerateNotaryJWT() error: %v", err)
	}
	after := time.Now()

	claims := parseJWTClaims(t, tokenString, privateKey)
	assertJWTIssuedAtSkew(t, claims.IssuedAt, claims.ExpiresAt, before, after, tokenLifetime)
}

func TestGenerateNotaryJWT_NormalizesIdentifiers(t *testing.T) {
	privateKey := testJWTPrivateKey(t)

	tokenString, err := GenerateNotaryJWT("  KEY123\n", "\tISS456  ", privateKey)
	if err != nil {
		t.Fatalf("GenerateNotaryJWT() error: %v", err)
	}

	token, claims := parseJWT(t, tokenString, privateKey)
	if claims.Issuer != "ISS456" {
		t.Fatalf("issuer claim = %q, want ISS456", claims.Issuer)
	}
	if keyID, ok := token.Header["kid"].(string); !ok || keyID != "KEY123" {
		t.Fatalf("key ID header = %#v, want KEY123", token.Header["kid"])
	}
}

func TestGenerateNotaryJWT_WhitespaceIssuerUsesUserSubjectClaim(t *testing.T) {
	privateKey := testJWTPrivateKey(t)

	tokenString, err := GenerateNotaryJWT("KEY123", " \t\n ", privateKey)
	if err != nil {
		t.Fatalf("GenerateNotaryJWT() error: %v", err)
	}

	_, claims := parseJWT(t, tokenString, privateKey)
	if claims.Issuer != "" {
		t.Fatalf("issuer claim = %q, want empty", claims.Issuer)
	}
	if claims.Subject != "user" {
		t.Fatalf("subject claim = %q, want user", claims.Subject)
	}
}

func TestGenerateNotaryJWT_RejectsWhitespaceKeyID(t *testing.T) {
	privateKey := testJWTPrivateKey(t)

	_, err := GenerateNotaryJWT(" \t\n ", "ISS456", privateKey)
	if !errors.Is(err, ErrMissingKeyID) {
		t.Fatalf("GenerateNotaryJWT() error = %v, want ErrMissingKeyID", err)
	}
}

func TestSubmitNotarization_SendsRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if !strings.HasSuffix(r.URL.Path, "/notary/v2/submissions") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		// Verify Authorization header is present
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("expected Bearer auth, got %q", auth)
		}

		body, _ := io.ReadAll(r.Body)
		var req NotarySubmissionRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("parse request: %v", err)
		}
		if req.Sha256 != testNotarySHA256 {
			t.Errorf("expected sha256 %s, got %s", testNotarySHA256, req.Sha256)
		}
		if req.SubmissionName != "MyApp.zip" {
			t.Errorf("expected name MyApp.zip, got %s", req.SubmissionName)
		}

		resp := NotarySubmissionResponse{
			Data: NotarySubmissionResponseData{
				Type: "newSubmissions",
				ID:   "sub-123",
				Attributes: NotarySubmissionResponseAttributes{
					AwsAccessKeyID:     "AKID",
					AwsSecretAccessKey: "SECRET",
					AwsSessionToken:    "TOKEN",
					Bucket:             "notary-submissions-prod",
					Object:             "obj-key",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		mustEncodeJSON(t, w, resp)
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	ctx := context.Background()

	resp, err := client.SubmitNotarization(ctx, "  "+strings.ToUpper(testNotarySHA256)+"  ", "MyApp.zip")
	if err != nil {
		t.Fatalf("SubmitNotarization() error: %v", err)
	}

	if resp.Data.ID != "sub-123" {
		t.Errorf("expected ID sub-123, got %s", resp.Data.ID)
	}
	if resp.Data.Attributes.AwsAccessKeyID != "AKID" {
		t.Errorf("expected AKID, got %s", resp.Data.Attributes.AwsAccessKeyID)
	}
	if resp.Data.Attributes.Bucket != "notary-submissions-prod" {
		t.Errorf("expected bucket notary-submissions-prod, got %s", resp.Data.Attributes.Bucket)
	}
	if resp.Data.Attributes.Object != "obj-key" {
		t.Errorf("expected object obj-key, got %s", resp.Data.Attributes.Object)
	}
}

func TestSubmitNotarization_ErrorResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		mustEncodeJSON(t, w, map[string]any{
			"errors": []map[string]string{
				{"code": "FORBIDDEN", "title": "Forbidden", "detail": "Invalid credentials"},
			},
		})
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	_, err := client.SubmitNotarization(context.Background(), testNotarySHA256, "test.zip")
	if err == nil {
		t.Fatal("expected error for 403 response")
	}
}

func TestSubmitNotarization_RejectsInvalidSHA256BeforeRequest(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	_, err := client.SubmitNotarization(context.Background(), "not-a-sha256", "test.zip")
	if err == nil || !strings.Contains(err.Error(), "64 hexadecimal") {
		t.Fatalf("SubmitNotarization() error = %v, want strict SHA-256 validation error", err)
	}
	if requests != 0 {
		t.Fatalf("got %d requests for invalid hash, want 0", requests)
	}
}

func TestValidateNotarySHA256(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		want      string
		wantError bool
	}{
		{name: "empty", value: "", wantError: true},
		{name: "short", value: "abc123", wantError: true},
		{name: "long", value: testNotarySHA256 + "0", wantError: true},
		{name: "non hexadecimal", value: strings.Repeat("g", 64), wantError: true},
		{name: "uppercase and whitespace", value: "  " + strings.ToUpper(testNotarySHA256) + "  ", want: testNotarySHA256},
		{name: "valid", value: testNotarySHA256, want: testNotarySHA256},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateNotarySHA256(tt.value)
			if tt.wantError {
				if err == nil {
					t.Fatal("validateNotarySHA256() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("validateNotarySHA256() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("validateNotarySHA256() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGetNotarizationStatus_SendsRequest(t *testing.T) {
	tests := []struct {
		name   string
		status NotarySubmissionStatus
	}{
		{"accepted", NotaryStatusAccepted},
		{"in progress", NotaryStatusInProgress},
		{"invalid", NotaryStatusInvalid},
		{"rejected", NotaryStatusRejected},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("expected GET, got %s", r.Method)
				}
				if !strings.HasSuffix(r.URL.Path, "/notary/v2/submissions/"+testSubmissionID) {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}

				resp := NotarySubmissionStatusResponse{
					Data: NotarySubmissionStatusData{
						ID:   testSubmissionID,
						Type: "submissions",
						Attributes: NotarySubmissionStatusAttributes{
							Status:      tt.status,
							Name:        "test.zip",
							CreatedDate: "2026-01-15T10:00:00Z",
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				mustEncodeJSON(t, w, resp)
			}))
			defer server.Close()

			client := newTestNotaryClient(t, server.URL)
			resp, err := client.GetNotarizationStatus(context.Background(), "  "+testSubmissionID+"  ")
			if err != nil {
				t.Fatalf("GetNotarizationStatus() error: %v", err)
			}

			if resp.Data.Attributes.Status != tt.status {
				t.Errorf("expected status %s, got %s", tt.status, resp.Data.Attributes.Status)
			}
			if resp.Data.ID != testSubmissionID {
				t.Errorf("expected ID %s, got %s", testSubmissionID, resp.Data.ID)
			}
			if resp.Data.Attributes.Name != "test.zip" {
				t.Errorf("expected name test.zip, got %s", resp.Data.Attributes.Name)
			}
		})
	}
}

func TestGetNotarizationStatus_ErrorResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		mustWriteBody(t, w, `{"errors":[{"code":"NOT_FOUND","title":"Not Found","detail":"Submission not found"}]}`)
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	_, err := client.GetNotarizationStatus(context.Background(), testSubmissionID)
	if err == nil {
		t.Fatal("expected error for 404 response")
	}
}

func TestNotaryRequestsRetryTransientStatusOnlyForReads(t *testing.T) {
	tests := []struct {
		name         string
		call         func(*Client) error
		wantMethod   string
		wantAttempts int32
		wantErr      bool
	}{
		{
			name: "status read succeeds after 503",
			call: func(c *Client) error {
				_, err := c.GetNotarizationStatus(context.Background(), testSubmissionID)
				return err
			},
			wantMethod:   http.MethodGet,
			wantAttempts: 2,
		},
		{
			name: "submission is sent once on 503",
			call: func(c *Client) error {
				_, err := c.SubmitNotarization(context.Background(), testNotarySHA256, "test.zip")
				return err
			},
			wantMethod:   http.MethodPost,
			wantAttempts: 1,
			wantErr:      true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setFastRetryEnv(t, "2")
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tt.wantMethod {
					t.Errorf("method = %s, want %s", r.Method, tt.wantMethod)
				}
				if attempts.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					mustWriteBody(t, w, `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE","title":"Service Unavailable"}]}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				mustWriteBody(t, w, `{"data":{"id":"`+testSubmissionID+`","type":"submissions","attributes":{"status":"Accepted"}}}`)
			}))
			defer server.Close()

			err := tt.call(newTestNotaryClient(t, server.URL))
			if tt.wantErr {
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
					t.Fatalf("error = %v, want the 503 API error", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := attempts.Load(); got != tt.wantAttempts {
				t.Fatalf("attempts = %d, want %d", got, tt.wantAttempts)
			}
		})
	}
}

func TestGetNotarizationLogs_SendsRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if !strings.HasSuffix(r.URL.Path, "/notary/v2/submissions/"+testSubmissionID+"/logs") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		resp := NotarySubmissionLogsResponse{
			Data: NotarySubmissionLogsData{
				ID:   testSubmissionID,
				Type: "submissionsLog",
				Attributes: NotarySubmissionLogsAttributes{
					DeveloperLogURL: "https://example.com/logs/" + testSubmissionID + ".json",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		mustEncodeJSON(t, w, resp)
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	resp, err := client.GetNotarizationLogs(context.Background(), "  "+testSubmissionID+"  ")
	if err != nil {
		t.Fatalf("GetNotarizationLogs() error: %v", err)
	}

	if resp.Data.Attributes.DeveloperLogURL != "https://example.com/logs/"+testSubmissionID+".json" {
		t.Errorf("unexpected log URL: %s", resp.Data.Attributes.DeveloperLogURL)
	}
	if resp.Data.ID != testSubmissionID {
		t.Errorf("unexpected ID: %s", resp.Data.ID)
	}
}

func TestGetNotarizationLogs_ErrorResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		mustWriteBody(t, w, `{"errors":[{"code":"NOT_FOUND","title":"Not Found","detail":"Logs not available"}]}`)
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	_, err := client.GetNotarizationLogs(context.Background(), testSubmissionID)
	if err == nil {
		t.Fatal("expected error for 404 response")
	}
}

func TestNotarizationRequestIDsRejectInvalidValuesBeforeRequest(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
	}))
	defer server.Close()

	invalidIDs := []string{
		"",
		"sub-456",
		"550e8400e29b41d4a716446655440000",
		"urn:uuid:" + testSubmissionID,
		"{" + testSubmissionID + "}",
		"550e8400-e29b-41d4-a716-44665544000g",
		"550e8400-e29b-41d4-a716-446655440000?admin=true",
		"550e8400-e29b-41d4-a716-446655440000/logs",
	}

	for _, id := range invalidIDs {
		client := newTestNotaryClient(t, server.URL)
		if _, err := client.GetNotarizationStatus(context.Background(), id); err == nil {
			t.Errorf("GetNotarizationStatus(%q) error = nil, want validation error", id)
		}
		if _, err := client.GetNotarizationLogs(context.Background(), id); err == nil {
			t.Errorf("GetNotarizationLogs(%q) error = nil, want validation error", id)
		}
	}
	if requests != 0 {
		t.Fatalf("got %d requests for invalid IDs, want 0", requests)
	}
}

func TestValidateNotarySubmissionID(t *testing.T) {
	got, err := validateNotarySubmissionID("  " + testSubmissionID + "  ")
	if err != nil {
		t.Fatalf("validateNotarySubmissionID() error = %v", err)
	}
	if got != testSubmissionID {
		t.Fatalf("validateNotarySubmissionID() = %q, want %q", got, testSubmissionID)
	}

	if _, err := validateNotarySubmissionID(strings.ToUpper(testSubmissionID)); err != nil {
		t.Fatalf("uppercase canonical UUID rejected: %v", err)
	}
}

func TestListNotarizations_SendsRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if !strings.HasSuffix(r.URL.Path, "/notary/v2/submissions") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		resp := NotarySubmissionsListResponse{
			Data: []NotarySubmissionStatusData{
				{
					ID:   "sub-1",
					Type: "submissions",
					Attributes: NotarySubmissionStatusAttributes{
						Status:      NotaryStatusAccepted,
						Name:        "app1.zip",
						CreatedDate: "2026-01-10T10:00:00Z",
					},
				},
				{
					ID:   "sub-2",
					Type: "submissions",
					Attributes: NotarySubmissionStatusAttributes{
						Status:      NotaryStatusInProgress,
						Name:        "app2.zip",
						CreatedDate: "2026-01-15T10:00:00Z",
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		mustEncodeJSON(t, w, resp)
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	resp, err := client.ListNotarizations(context.Background())
	if err != nil {
		t.Fatalf("ListNotarizations() error: %v", err)
	}

	if len(resp.Data) != 2 {
		t.Fatalf("expected 2 submissions, got %d", len(resp.Data))
	}
	if resp.Data[0].ID != "sub-1" {
		t.Errorf("expected ID sub-1, got %s", resp.Data[0].ID)
	}
	if resp.Data[0].Attributes.Status != NotaryStatusAccepted {
		t.Errorf("expected Accepted, got %s", resp.Data[0].Attributes.Status)
	}
	if resp.Data[1].ID != "sub-2" {
		t.Errorf("expected ID sub-2, got %s", resp.Data[1].ID)
	}
	if resp.Data[1].Attributes.Status != NotaryStatusInProgress {
		t.Errorf("expected In Progress, got %s", resp.Data[1].Attributes.Status)
	}
}

func TestListNotarizations_ErrorResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		mustWriteBody(t, w, `{"errors":[{"code":"UNAUTHORIZED","title":"Unauthorized"}]}`)
	}))
	defer server.Close()

	client := newTestNotaryClient(t, server.URL)
	_, err := client.ListNotarizations(context.Background())
	if err == nil {
		t.Fatal("expected error for 401 response")
	}
}

func TestUploadToS3Helpers(t *testing.T) {
	// We can't easily test UploadToS3 against a mock since it builds URLs from bucket/object,
	// but we can test the crypto helpers and validation.

	// Test sha256Hex
	data := []byte("test data")
	hash := sha256Hex(data)
	h := sha256.Sum256(data)
	expected := hex.EncodeToString(h[:])
	if hash != expected {
		t.Errorf("sha256Hex: got %s, want %s", hash, expected)
	}

	// Test deriveSigningKey produces non-empty result
	sigKey := deriveSigningKey("secret", "20260206", "us-west-2", "s3")
	if len(sigKey) == 0 {
		t.Fatal("deriveSigningKey returned empty key")
	}

	// Test hmacSHA256 produces consistent results
	mac1 := hmacSHA256([]byte("key"), []byte("data"))
	mac2 := hmacSHA256([]byte("key"), []byte("data"))
	if hex.EncodeToString(mac1) != hex.EncodeToString(mac2) {
		t.Fatal("hmacSHA256 not deterministic")
	}

	// Test different keys produce different MACs
	mac3 := hmacSHA256([]byte("other-key"), []byte("data"))
	if hex.EncodeToString(mac1) == hex.EncodeToString(mac3) {
		t.Fatal("different keys should produce different MACs")
	}

	encoded, err := encodeS3ObjectPath("AROARQRX7CZS3PRF6ZA5L:22390004-2418-4edc-bb06-661cca8cf6e0")
	if err != nil {
		t.Fatalf("encodeS3ObjectPath() error: %v", err)
	}
	if !strings.Contains(encoded, "%3A") {
		t.Fatalf("expected encoded path to contain %%3A, got %q", encoded)
	}
	if !strings.HasPrefix(encoded, "/") {
		t.Fatalf("expected encoded path to start with '/', got %q", encoded)
	}
	if strings.Contains(encoded, "//") {
		t.Fatalf("unexpected double slash in encoded path: %q", encoded)
	}
}

func mustEncodeJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func mustWriteBody(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := w.Write([]byte(body)); err != nil {
		t.Errorf("write response: %v", err)
	}
}

func TestUploadToS3_Validation(t *testing.T) {
	validCredentials := S3Credentials{
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		SessionToken:    "token",
		Bucket:          "bucket",
		Object:          "object",
	}

	tests := []struct {
		name   string
		mutate func(*S3Credentials)
		want   string
	}{
		{name: "access key ID", mutate: func(creds *S3Credentials) { creds.AccessKeyID = "" }, want: "S3 access key ID is required"},
		{name: "secret access key", mutate: func(creds *S3Credentials) { creds.SecretAccessKey = "" }, want: "S3 secret access key is required"},
		{name: "session token", mutate: func(creds *S3Credentials) { creds.SessionToken = "" }, want: "S3 session token is required"},
		{name: "bucket", mutate: func(creds *S3Credentials) { creds.Bucket = "" }, want: "S3 bucket is required"},
		{name: "bucket traversal", mutate: func(creds *S3Credentials) { creds.Bucket = "bad..bucket" }, want: "invalid S3 bucket"},
		{name: "bucket host injection", mutate: func(creds *S3Credentials) { creds.Bucket = "evil.com/path#" }, want: "invalid S3 bucket"},
		{name: "bucket too short", mutate: func(creds *S3Credentials) { creds.Bucket = "ab" }, want: "length must be between 3 and 63"},
		{name: "bucket leading dot", mutate: func(creds *S3Credentials) { creds.Bucket = ".leading-dot" }, want: "must start and end with lowercase alphanumeric"},
		{name: "object", mutate: func(creds *S3Credentials) { creds.Object = "" }, want: "S3 object is required"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			creds := validCredentials
			tt.mutate(&creds)
			err := UploadToS3(context.Background(), creds, strings.NewReader("data"), testNotarySHA256, 4, "application/octet-stream")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("UploadToS3() error = %v, want %q", err, tt.want)
			}
		})
	}

	err := UploadToS3(context.Background(), validCredentials, strings.NewReader("data"), "", 4, "application/octet-stream")
	if err == nil || !strings.Contains(err.Error(), "payload hash") {
		t.Fatalf("UploadToS3() error = %v, want payload hash error", err)
	}

	err = UploadToS3(context.Background(), validCredentials, strings.NewReader("data"), testNotarySHA256, 0, "application/octet-stream")
	if err == nil || !strings.Contains(err.Error(), "content length") {
		t.Fatalf("UploadToS3() error = %v, want content length error", err)
	}
}

func TestUploadToS3_RejectsInvalidPayloadHashBeforeRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	creds := S3Credentials{
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		SessionToken:    "token",
		Bucket:          "bucket",
		Object:          "object",
	}
	err := UploadToS3(ctx, creds, strings.NewReader("data"), "not-a-sha256", 4, "application/octet-stream")
	if err == nil || !strings.Contains(err.Error(), "64 hexadecimal") {
		t.Fatalf("UploadToS3() error = %v, want strict SHA-256 validation error", err)
	}
}

func TestCompleteMultipartUploadClassifiesResponseBody(t *testing.T) {
	const diagnosticLimit = 200
	const omittedMarker = "OMITTED-DIAGNOSTIC-MARKER"

	tests := []struct {
		name            string
		body            string
		wantErrorPrefix string
		checkDiagnostic bool
	}{
		{
			name: "embedded error after keepalive whitespace and prolog",
			body: " \r\n\t<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
				"<Error><Code>InternalError</Code><Message>retry the upload</Message></Error>" +
				"\x1b" + strings.Repeat("x", diagnosticLimit) + omittedMarker,
			wantErrorPrefix: "complete multipart upload failed: ",
			checkDiagnostic: true,
		},
		{
			name: "normal completion result",
			body: "\n<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
				"<CompleteMultipartUploadResult xmlns=\"http://s3.amazonaws.com/doc/2006-03-01/\">" +
				"<Bucket>example</Bucket><Key>archive.zip</Key><ETag>\"etag\"</ETag>" +
				"</CompleteMultipartUploadResult>\n<!-- completed -->\n ",
		},
		{
			name:            "unexpected response root",
			body:            "<?xml version=\"1.0\"?><UnexpectedResult><Message>unknown</Message></UnexpectedResult>",
			wantErrorPrefix: "unexpected complete multipart upload response: ",
		},
		{
			name: "truncated completion result",
			body: "<?xml version=\"1.0\"?>" +
				"<CompleteMultipartUploadResult><Bucket>example</Bucket>",
			wantErrorPrefix: "parse complete multipart upload response: ",
		},
		{
			name: "second root after completion result",
			body: "<CompleteMultipartUploadResult></CompleteMultipartUploadResult>" +
				"<Error><Code>InternalError</Code></Error>",
			wantErrorPrefix: "parse complete multipart upload response: ",
		},
		{
			name: "non-whitespace data after completion result",
			body: "<CompleteMultipartUploadResult></CompleteMultipartUploadResult>" +
				"unexpected trailing data",
			wantErrorPrefix: "parse complete multipart upload response: ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPost {
					t.Fatalf("method = %s, want POST", req.Method)
				}
				if req.URL.Path != "/archive.zip" {
					t.Fatalf("path = %q, want /archive.zip", req.URL.Path)
				}
				if req.URL.Query().Get("uploadId") != "upload-123" {
					t.Fatalf("uploadId = %q, want upload-123", req.URL.Query().Get("uploadId"))
				}
				mustWriteBody(t, w, tt.body)
			}))
			t.Cleanup(server.Close)
			serverURL, err := url.Parse(server.URL)
			if err != nil {
				t.Fatalf("parse test server URL: %v", err)
			}

			err = completeMultipartUploadWithClient(
				context.Background(),
				server.Client(),
				serverURL.Host,
				"/archive.zip",
				S3Credentials{AccessKeyID: "key", SecretAccessKey: "secret"},
				"upload-123",
				[]s3CompletedPart{{PartNumber: 1, ETag: "\"etag\""}},
			)
			if tt.wantErrorPrefix == "" {
				if err != nil {
					t.Fatalf("completeMultipartUpload() error = %v, want nil", err)
				}
				return
			}

			if err == nil {
				t.Fatal("completeMultipartUpload() error = nil, want response classification error")
			}
			if !strings.HasPrefix(err.Error(), tt.wantErrorPrefix) {
				t.Fatalf("error = %q, want prefix %q", err, tt.wantErrorPrefix)
			}
			if !tt.checkDiagnostic {
				return
			}

			const errorPrefix = "complete multipart upload failed: "
			diagnostic := strings.TrimPrefix(err.Error(), errorPrefix)
			if !strings.Contains(diagnostic, "<Code>InternalError</Code>") || !strings.Contains(diagnostic, "<Message>retry the upload</Message>") {
				t.Fatalf("diagnostic = %q, want S3 code and message", diagnostic)
			}
			if strings.Contains(diagnostic, "\x1b") {
				t.Fatalf("diagnostic contains control character: %q", diagnostic)
			}
			if strings.Contains(diagnostic, omittedMarker) {
				t.Fatalf("diagnostic contains content beyond limit: %q", diagnostic)
			}
			if len(diagnostic) > diagnosticLimit {
				t.Fatalf("diagnostic length = %d, want <= %d", len(diagnostic), diagnosticLimit)
			}
		})
	}
}

func TestCompleteMultipartUploadReportsPartialBodyReadError(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "128")
		w.WriteHeader(http.StatusBadGateway)
		mustWriteBody(t, w, "<Error><Code>InternalError</Code>")
	}))
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}

	err = completeMultipartUploadWithClient(
		context.Background(),
		server.Client(),
		serverURL.Host,
		"/archive.zip",
		S3Credentials{AccessKeyID: "key", SecretAccessKey: "secret"},
		"upload-123",
		[]s3CompletedPart{{PartNumber: 1, ETag: "\"etag\""}},
	)
	if err == nil || !strings.Contains(err.Error(), "read complete multipart upload response") {
		t.Fatalf("completeMultipartUpload() error = %v, want response read error", err)
	}
}

func TestEncodeS3Query(t *testing.T) {
	values := url.Values{}
	values.Set("uploads", "")
	if got := encodeS3Query(values); got != "uploads=" {
		t.Fatalf("expected uploads=, got %q", got)
	}

	values = url.Values{}
	values.Add("partNumber", "2")
	values.Add("partNumber", "1")
	values.Set("uploadId", "foo:bar")
	got := encodeS3Query(values)
	want := "partNumber=1&partNumber=2&uploadId=foo%3Abar"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestCalculateMultipartPartSize(t *testing.T) {
	defaultSize := int64(notaryS3DefaultPartSizeBytes)
	size := calculateMultipartPartSize(notaryS3MaxSingleUploadBytes + 1)
	if size != defaultSize {
		t.Fatalf("expected default size %d, got %d", defaultSize, size)
	}

	huge := defaultSize*notaryS3MaxParts + 1
	size = calculateMultipartPartSize(huge)
	if size <= defaultSize {
		t.Fatalf("expected size > %d for huge payload, got %d", defaultSize, size)
	}
	if size*notaryS3MaxParts < huge {
		t.Fatalf("expected size to cover payload, got %d for %d bytes", size, huge)
	}
}

func TestNormalizeETag(t *testing.T) {
	if got := normalizeETag("\"abc\""); got != "\"abc\"" {
		t.Fatalf("expected quoted etag to be preserved, got %q", got)
	}
	if got := normalizeETag("abc"); got != "\"abc\"" {
		t.Fatalf("expected etag to be quoted, got %q", got)
	}
}

func TestSubmitNotarization_EmptyInputs(t *testing.T) {
	client := newTestNotaryClient(t, "")

	ctx := context.Background()

	_, err := client.SubmitNotarization(ctx, "", "name.zip")
	if err == nil {
		t.Fatal("expected error for empty sha256")
	}

	_, err = client.SubmitNotarization(ctx, testNotarySHA256, "")
	if err == nil {
		t.Fatal("expected error for empty name")
	}
}

func TestNotarySubmissionRequestJSON(t *testing.T) {
	req := NotarySubmissionRequest{
		Sha256:         testNotarySHA256,
		SubmissionName: "app.zip",
	}

	data, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var parsed map[string]string
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed["sha256"] != testNotarySHA256 {
		t.Errorf("expected sha256 %s, got %s", testNotarySHA256, parsed["sha256"])
	}
	if parsed["submissionName"] != "app.zip" {
		t.Errorf("expected submissionName app.zip, got %s", parsed["submissionName"])
	}
}

func TestNotarySubmissionResponseJSON(t *testing.T) {
	raw := `{
		"data": {
			"type": "newSubmissions",
			"id": "sub-abc",
			"attributes": {
				"awsAccessKeyId": "AKID",
				"awsSecretAccessKey": "SECRET",
				"awsSessionToken": "TOKEN",
				"bucket": "my-bucket",
				"object": "my-object"
			}
		}
	}`

	var resp NotarySubmissionResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if resp.Data.ID != "sub-abc" {
		t.Errorf("unexpected ID: %s", resp.Data.ID)
	}
	if resp.Data.Type != "newSubmissions" {
		t.Errorf("unexpected type: %s", resp.Data.Type)
	}
	if resp.Data.Attributes.AwsAccessKeyID != "AKID" {
		t.Errorf("unexpected access key: %s", resp.Data.Attributes.AwsAccessKeyID)
	}
	if resp.Data.Attributes.AwsSecretAccessKey != "SECRET" {
		t.Errorf("unexpected secret: %s", resp.Data.Attributes.AwsSecretAccessKey)
	}
	if resp.Data.Attributes.AwsSessionToken != "TOKEN" {
		t.Errorf("unexpected token: %s", resp.Data.Attributes.AwsSessionToken)
	}
	if resp.Data.Attributes.Bucket != "my-bucket" {
		t.Errorf("unexpected bucket: %s", resp.Data.Attributes.Bucket)
	}
	if resp.Data.Attributes.Object != "my-object" {
		t.Errorf("unexpected object: %s", resp.Data.Attributes.Object)
	}
}

func TestNotaryStatusResponseJSON(t *testing.T) {
	raw := `{
		"data": {
			"id": "sub-status",
			"type": "submissions",
			"attributes": {
				"status": "Accepted",
				"name": "myapp.zip",
				"createdDate": "2026-01-15T10:30:00Z"
			}
		}
	}`

	var resp NotarySubmissionStatusResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if resp.Data.Attributes.Status != NotaryStatusAccepted {
		t.Errorf("unexpected status: %s", resp.Data.Attributes.Status)
	}
	if resp.Data.Attributes.Name != "myapp.zip" {
		t.Errorf("unexpected name: %s", resp.Data.Attributes.Name)
	}
	if resp.Data.Attributes.CreatedDate != "2026-01-15T10:30:00Z" {
		t.Errorf("unexpected date: %s", resp.Data.Attributes.CreatedDate)
	}
}

func TestNotaryLogsResponseJSON(t *testing.T) {
	raw := `{
		"data": {
			"id": "sub-log",
			"type": "submissionsLog",
			"attributes": {
				"developerLogUrl": "https://example.com/log.json"
			}
		}
	}`

	var resp NotarySubmissionLogsResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if resp.Data.ID != "sub-log" {
		t.Errorf("unexpected ID: %s", resp.Data.ID)
	}
	if resp.Data.Type != "submissionsLog" {
		t.Errorf("unexpected type: %s", resp.Data.Type)
	}
	if resp.Data.Attributes.DeveloperLogURL != "https://example.com/log.json" {
		t.Errorf("unexpected log URL: %s", resp.Data.Attributes.DeveloperLogURL)
	}
}

func TestResolveNotaryBaseURL(t *testing.T) {
	client := newTestNotaryClient(t, "")

	// Default should be NotaryBaseURL
	if got := client.resolveNotaryBaseURL(); got != NotaryBaseURL {
		t.Errorf("expected %s, got %s", NotaryBaseURL, got)
	}

	// Override
	client.SetNotaryBaseURL("http://localhost:9999")
	if got := client.resolveNotaryBaseURL(); got != "http://localhost:9999" {
		t.Errorf("expected http://localhost:9999, got %s", got)
	}
}

const (
	notaryLogSignature = "asc-sentinel-notary-log-signature"
	notaryLogTestURL   = "https://notary-artifacts-prod.s3.amazonaws.com/prod/developer_log.json?X-Amz-Signature=" + notaryLogSignature
)

// newNotaryLogTestClient connects every HTTPS host to a local TLS server, so
// the real allowed hostnames run over a real connection.
func newNotaryLogTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)

	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = "example.com"
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}

	client := newTestNotaryClient(t, "")
	client.httpClient = &http.Client{Transport: transport}
	return client
}

func TestDownloadNotarizationLogSendsNoCredentials(t *testing.T) {
	const logBody = `{"status":"Accepted","issues":null}`

	tests := []struct {
		name      string
		url       string
		wantQuery string
	}{
		{name: "S3 signature v4", url: notaryLogTestURL, wantQuery: "X-Amz-Signature=" + notaryLogSignature},
		{
			name:      "S3 signature v2",
			url:       "https://notary-artifacts-prod.s3.amazonaws.com/log.json?AWSAccessKeyId=key&Signature=sig&Expires=1",
			wantQuery: "AWSAccessKeyId=key&Signature=sig&Expires=1",
		},
		{
			name:      "Apple host",
			url:       "https://osxapps-ssl.itunes.apple.com/itunes-assets/developer_log.json?accessKey=key",
			wantQuery: "accessKey=key",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newNotaryLogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Authorization"); got != "" {
					t.Errorf("Authorization = %q, want none", got)
				}
				if r.Method != http.MethodGet || r.URL.RawQuery != test.wantQuery {
					t.Errorf("request = %s ?%s, want GET ?%s", r.Method, r.URL.RawQuery, test.wantQuery)
				}
				_, _ = io.WriteString(w, logBody)
			})

			got, err := client.DownloadNotarizationLog(context.Background(), test.url)
			if err != nil {
				t.Fatalf("DownloadNotarizationLog() error: %v", err)
			}
			if string(got) != logBody {
				t.Fatalf("log = %q, want %q", got, logBody)
			}
		})
	}
}

func TestDownloadNotarizationLogRejectsUnsafeURLs(t *testing.T) {
	const signed = "?X-Amz-Signature=" + notaryLogSignature

	tests := []struct {
		name string
		url  string
	}{
		{name: "empty", url: " "},
		{name: "plain http", url: "http://notary-artifacts-prod.s3.amazonaws.com/log.json" + signed},
		{name: "untrusted host", url: "https://logs.example.com/log.json" + signed},
		{name: "allowed name as a prefix", url: "https://s3.amazonaws.com.example.com/log.json" + signed},
		{name: "allowed name in userinfo", url: "https://s3.amazonaws.com@example.com/log.json" + signed},
		{name: "userinfo on an allowed host", url: "https://user:pass@notary-artifacts-prod.s3.amazonaws.com/log.json" + signed},
		{name: "port on an allowed host", url: "https://notary-artifacts-prod.s3.amazonaws.com:8443/log.json" + signed},
		{name: "unsigned AWS host", url: "https://notary-artifacts-prod.s3.amazonaws.com/log.json"},
		{name: "CDN outside the expected providers", url: "https://logs.azureedge.net/log.json" + signed},
		{name: "unparseable", url: "https://notary-artifacts-prod.s3.amazonaws.com/\x7f" + signed},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newTestNotaryClient(t, "")
			client.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Errorf("unexpected request to %s", req.URL.Host)
				return nil, errors.New("unexpected request")
			})}

			_, err := client.DownloadNotarizationLog(context.Background(), test.url)
			if err == nil {
				t.Fatal("expected rejection")
			}
			if strings.Contains(err.Error(), notaryLogSignature) {
				t.Fatalf("error leaks the signature: %v", err)
			}
		})
	}
}

func TestDownloadNotarizationLogDoesNotFollowRedirects(t *testing.T) {
	var requests atomic.Int32
	client := newNotaryLogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "https://logs.example.com/log.json", http.StatusFound)
	})

	_, err := client.DownloadNotarizationLog(context.Background(), notaryLogTestURL)
	if err == nil {
		t.Fatal("expected redirect failure")
	}
	if strings.Contains(err.Error(), notaryLogSignature) {
		t.Fatalf("error leaks the signature: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
}

func TestDownloadNotarizationLogEnforcesSizeLimit(t *testing.T) {
	client := newNotaryLogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		chunk := bytes.Repeat([]byte(" "), 1<<20)
		for written := 0; written <= notaryLogMaxBytes; written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})

	got, err := client.DownloadNotarizationLog(context.Background(), notaryLogTestURL)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("error = %v, want size limit failure", err)
	}
	if got != nil {
		t.Fatalf("got %d bytes, want none", len(got))
	}
}

func TestDownloadNotarizationLogRejectsBadResponses(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "not JSON", status: http.StatusOK, body: "<Error/>", wantErr: "not valid JSON"},
		{name: "empty body", status: http.StatusOK, wantErr: "not valid JSON"},
		{name: "expired URL", status: http.StatusForbidden, body: "<Error>" + notaryLogSignature + "</Error>", wantErr: "403"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newNotaryLogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			})

			_, err := client.DownloadNotarizationLog(context.Background(), notaryLogTestURL)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			if strings.Contains(err.Error(), notaryLogSignature) {
				t.Fatalf("error leaks the signature: %v", err)
			}
		})
	}
}

func TestNotaryS3HTTPClientRefusesRedirects(t *testing.T) {
	var followed atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirectServer.Close)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, redirectServer.URL+"/archive.zip", strings.NewReader("zip"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 secret")
	req.Header.Set("X-Amz-Security-Token", "secret-session-token")
	resp, err := newNotaryS3HTTPClient().Do(req)
	if err != nil {
		t.Fatalf("Do() error = %v, want 307 non-redirect response", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want 307", resp.StatusCode)
	}
	if followed.Load() {
		t.Fatal("expected S3 HTTP client not to follow redirects or forward credentials")
	}
}

func TestUploadMultipartToS3ReusesOneConnection(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Query().Has("uploads"):
			mustWriteBody(t, w, `<InitiateMultipartUploadResult><UploadId>upload-123</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("ETag", `"etag-1"`)
		case r.Method == http.MethodPost:
			mustWriteBody(t, w, `<CompleteMultipartUploadResult><ETag>"etag"</ETag></CompleteMultipartUploadResult>`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.StartTLS()
	t.Cleanup(server.Close)

	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test server certificate
	}

	creds := S3Credentials{
		AccessKeyID:     "AKIA_TEST",
		SecretAccessKey: "secret",
		Bucket:          "notary-submissions-test",
		Object:          "prod/abc/app.zip",
	}
	if err := uploadMultipartToS3(context.Background(), creds, strings.NewReader("payload"), 7, "application/zip"); err != nil {
		t.Fatalf("uploadMultipartToS3() error = %v", err)
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("multipart upload opened %d connections, want 1 shared connection", got)
	}
}

func TestUploadMultipartPartRetriesTransientStatusAndResignsRequest(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")

	creds := S3Credentials{
		AccessKeyID:     "AKIA_TEST",
		SecretAccessKey: "secret",
		SessionToken:    "session-token",
		Bucket:          "notary-submissions-test",
		Object:          "prod/abc/app.zip",
	}
	partBytes := []byte("multipart-part-payload")
	expectedHash := sha256Hex(partBytes)

	t.Run("retries 503 and 429 until success", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempt := attempts.Add(1)
			if r.Method != http.MethodPut {
				t.Errorf("attempt %d: method = %s, want PUT", attempt, r.Method)
			}
			if r.URL.Path != "/prod/abc/app.zip" {
				t.Errorf("attempt %d: path = %s, want /prod/abc/app.zip", attempt, r.URL.Path)
			}
			if r.URL.Query().Get("partNumber") != "2" || r.URL.Query().Get("uploadId") != "upload-123" {
				t.Errorf("attempt %d: query = %s, want partNumber=2&uploadId=upload-123", attempt, r.URL.RawQuery)
			}
			if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
				t.Errorf("attempt %d: missing SigV4 Authorization header %q", attempt, r.Header.Get("Authorization"))
			}
			if r.Header.Get("X-Amz-Date") == "" {
				t.Errorf("attempt %d: missing X-Amz-Date header", attempt)
			}
			if r.Header.Get("X-Amz-Content-Sha256") != expectedHash {
				t.Errorf("attempt %d: X-Amz-Content-Sha256 = %q, want %q", attempt, r.Header.Get("X-Amz-Content-Sha256"), expectedHash)
			}
			if r.Header.Get("X-Amz-Security-Token") != creds.SessionToken {
				t.Errorf("attempt %d: X-Amz-Security-Token = %q, want %q", attempt, r.Header.Get("X-Amz-Security-Token"), creds.SessionToken)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("attempt %d: read body: %v", attempt, err)
			}
			if !bytes.Equal(body, partBytes) {
				t.Errorf("attempt %d: body = %q, want %q", attempt, body, partBytes)
			}

			switch attempt {
			case 1:
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, "<Error><Code>SlowDown</Code></Error>")
			case 2:
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, "<Error><Code>TooManyRequests</Code></Error>")
			default:
				w.Header().Set("ETag", `"part-etag"`)
				w.WriteHeader(http.StatusOK)
			}
		}))
		t.Cleanup(server.Close)

		host := strings.TrimPrefix(server.URL, "https://")
		etag, err := uploadMultipartPart(context.Background(), server.Client(), host, "/prod/abc/app.zip", creds, "upload-123", 2, partBytes)
		if err != nil {
			t.Fatalf("uploadMultipartPart() error = %v", err)
		}
		if etag != `"part-etag"` {
			t.Fatalf("etag = %q, want %q", etag, `"part-etag"`)
		}
		if got := attempts.Load(); got != 3 {
			t.Fatalf("attempts = %d, want 3", got)
		}
	})

	t.Run("does not retry 403 forbidden", func(t *testing.T) {
		var attempts atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
		}))
		t.Cleanup(server.Close)

		host := strings.TrimPrefix(server.URL, "https://")
		_, err := uploadMultipartPart(context.Background(), server.Client(), host, "/prod/abc/app.zip", creds, "upload-123", 2, partBytes)
		if err == nil || !strings.Contains(err.Error(), "403") {
			t.Fatalf("uploadMultipartPart() error = %v, want 403 status error", err)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("attempts = %d, want 1", got)
		}
	})
}

type failingBodyReader struct {
	err error
}

func (r failingBodyReader) Read([]byte) (int, error) { return 0, r.err }
func (r failingBodyReader) Close() error             { return nil }

func TestDoNotaryOnceWrapsTransientTransportErrors(t *testing.T) {
	t.Run("transport error on Do", func(t *testing.T) {
		client := newTestNotaryClient(t, "https://notary.example.invalid")
		client.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, io.ErrUnexpectedEOF
		})}

		_, err := client.doNotaryOnce(context.Background(), http.MethodGet, "/notary/v2/submissions/sub-1", nil)
		if !IsRetryable(err) {
			t.Fatalf("doNotaryOnce() error = %v, want *RetryableError", err)
		}
	})

	t.Run("transient error reading response body", func(t *testing.T) {
		client := newTestNotaryClient(t, "https://notary.example.invalid")
		client.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       failingBodyReader{err: io.ErrUnexpectedEOF},
			}, nil
		})}

		_, err := client.doNotaryOnce(context.Background(), http.MethodGet, "/notary/v2/submissions/sub-1", nil)
		if !IsRetryable(err) {
			t.Fatalf("doNotaryOnce() error = %v, want *RetryableError", err)
		}
	})
}

func TestUploadMultipartToS3AbortsWithDetachedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var aborted atomic.Bool
	var abortHadDeadline atomic.Bool
	var abortCtxErr error

	prevClient := newNotaryS3HTTPClient
	newNotaryS3HTTPClient = func() *http.Client {
		return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodPost && req.URL.Query().Has("uploads"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`<InitiateMultipartUploadResult><UploadId>up-1</UploadId></InitiateMultipartUploadResult>`)),
				}, nil
			case req.Method == http.MethodPut:
				cancel()
				return nil, context.Canceled
			case req.Method == http.MethodDelete && req.URL.Query().Get("uploadId") == "up-1":
				aborted.Store(true)
				_, ok := req.Context().Deadline()
				abortHadDeadline.Store(ok)
				abortCtxErr = req.Context().Err()
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			default:
				return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.String())
			}
		})}
	}
	t.Cleanup(func() { newNotaryS3HTTPClient = prevClient })

	creds := S3Credentials{
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		SessionToken:    "session-token",
		Bucket:          "notary-bucket",
		Object:          "prod/abc/app.zip",
	}
	payload := bytes.NewReader([]byte("part-data"))
	err := uploadMultipartToS3(ctx, creds, payload, int64(payload.Len()), "application/zip")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("uploadMultipartToS3() error = %v, want context.Canceled", err)
	}
	if !aborted.Load() {
		t.Fatal("expected multipart abort DELETE request")
	}
	if abortCtxErr != nil {
		t.Fatalf("abort request context err = %v, want nil", abortCtxErr)
	}
	if !abortHadDeadline.Load() {
		t.Fatal("expected abort request context to have a bounded deadline")
	}
}
