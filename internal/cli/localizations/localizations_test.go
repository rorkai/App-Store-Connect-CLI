package localizations

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

type localizationsRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn localizationsRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestLocalizationsListAppInfoJSONPreservesCollectionEnvelope(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	calledCollectionEndpoint := false
	transport := localizationsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("unexpected method: %s %s", req.Method, req.URL.String())
		}
		switch req.URL.Path {
		case "/v1/apps/100000001/appInfos":
			if req.URL.Query().Get("include") != "" {
				t.Errorf("JSON output should not request include=appInfoLocalizations, got query %q", req.URL.RawQuery)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"appInfos","id":"info-1","attributes":{"appStoreState":"READY_FOR_SALE"}}]}`)),
			}, nil
		case "/v1/appInfos/info-1/appInfoLocalizations":
			calledCollectionEndpoint = true
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"Demo"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/appInfos/info-1/appInfoLocalizations?cursor=abc","next":"https://api.appstoreconnect.apple.com/v1/appInfos/info-1/appInfoLocalizations?cursor=def"},"meta":{"paging":{"total":2,"limit":1}}}`)),
			}, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	client, err := asc.NewClientWithHTTPClient("KEY_ID", "ISSUER_ID", keyPath, &http.Client{Transport: transport})
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error: %v", err)
	}

	var stdout, stderr bytes.Buffer
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }
	d.IO.Out = &stdout
	d.IO.ErrOut = &stderr

	cmd := newLocalizationsListCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--app", "100000001", "--type", "app-info", "--output", "json"}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatalf("exec failed: %v (stderr=%q)", err, stderr.String())
	}
	if !calledCollectionEndpoint {
		t.Fatal("expected JSON output to fetch /v1/appInfos/info-1/appInfoLocalizations directly")
	}

	var decoded struct {
		Links struct {
			Self string `json:"self"`
			Next string `json:"next"`
		} `json:"links"`
		Meta struct {
			Paging struct {
				Total int `json:"total"`
				Limit int `json:"limit"`
			} `json:"paging"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("decode stdout json: %v (%q)", err, stdout.String())
	}
	if !strings.Contains(decoded.Links.Self, "cursor=abc") || !strings.Contains(decoded.Links.Next, "cursor=def") {
		t.Fatalf("collection links not preserved: %+v", decoded.Links)
	}
	if decoded.Meta.Paging.Total != 2 || decoded.Meta.Paging.Limit != 1 {
		t.Fatalf("collection meta not preserved: %+v", decoded.Meta.Paging)
	}
}

func TestAppInfoAttemptedFieldsKeepsWhitespaceOnlyValues(t *testing.T) {
	got := appInfoAttemptedFields(updateAppInfoParams{
		name:              " ",
		privacyChoicesURL: "\t",
	})

	want := []string{"name", "privacyChoicesUrl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("appInfoAttemptedFields() = %v, want %v", got, want)
	}
}

func TestVersionAttemptedFieldsKeepsWhitespaceOnlyValues(t *testing.T) {
	got := versionAttemptedFields(updateVersionParams{
		description: " ",
		supportURL:  "\n",
	})

	want := []string{"description", "supportUrl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("versionAttemptedFields() = %v, want %v", got, want)
	}
}

func TestLocalizationUploadReportedErrorUsesBatchWriteError(t *testing.T) {
	cause := errors.New("boom")
	err := localizationUploadReportedError(2, cause, "")
	if _, ok := errors.AsType[*shared.BatchWriteError](err); !ok {
		t.Fatalf("expected *shared.BatchWriteError, got %T", err)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("expected error to wrap cause %v, got %v", cause, err)
	}
	if want := "localizations upload: 2 locale(s) failed: boom"; err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}

	refused := localizationUploadReportedError(1, readonly.ErrRefused, "")
	if !errors.Is(refused, readonly.ErrRefused) {
		t.Fatalf("expected readonly.ErrRefused to be preserved, got %v", refused)
	}

	firstErr := errors.New("first locale failed")
	secondErr := errors.New("second locale failed")
	joined := localizationUploadReportedError(2, errors.Join(firstErr, secondErr), "")
	if !errors.Is(joined, firstErr) {
		t.Fatalf("expected joined batch error to wrap firstErr, got %v", joined)
	}
	if errors.Is(joined, secondErr) {
		t.Fatalf("expected joined batch error to preserve only firstErr as cause, got %v", joined)
	}

	conflict := &asc.APIError{StatusCode: http.StatusConflict, Code: "ENTITY_ERROR"}
	readback401 := &asc.APIError{StatusCode: http.StatusUnauthorized, Code: "NOT_AUTHORIZED"}
	unknown := &shared.MutationOutcomeUnknownError{Err: fmt.Errorf("readback failed: %w", errors.Join(context.DeadlineExceeded, readback401, asc.ErrBearerTokenExpired))}
	mixed := localizationUploadReportedError(2, errors.Join(conflict, unknown), "")
	if _, ok := errors.AsType[*shared.MutationOutcomeUnknownError](mixed); !ok {
		t.Fatalf("mixed batch error = %v, want the unknown outcome kept", mixed)
	}
	if apiErr, ok := errors.AsType[*asc.APIError](mixed); !ok || apiErr != conflict {
		t.Fatalf("mixed batch API error = %v, want the first locale's 409 and not the readback 401", apiErr)
	}
	if hint := errfmt.JSONBearerTokenRecoveryHint(mixed); hint == "" {
		t.Fatalf("mixed batch error = %v, want the later locale's expired bearer token to keep its renewal hint", mixed)
	}

	rateLimited := &asc.APIError{StatusCode: http.StatusTooManyRequests, Code: "RATE_LIMIT_EXCEEDED"}
	deterministic := localizationUploadReportedError(2, errors.Join(rateLimited, fmt.Errorf("update locale: %w", asc.ErrBearerTokenExpired)), "")
	if apiErr, ok := errors.AsType[*asc.APIError](deterministic); !ok || apiErr != rateLimited {
		t.Fatalf("deterministic batch API error = %v, want the first locale's 429", apiErr)
	}
	if hint := errfmt.JSONRecoveryHint("asc localizations upload", deterministic); hint != "" {
		t.Fatalf("deterministic batch JSON recovery hint = %q, want none so the rate-limit guidance stays", hint)
	}
}
