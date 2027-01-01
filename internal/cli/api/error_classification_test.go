package api

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRequestErrorClassifiesNonCollectionPaginateAsValidation(t *testing.T) {
	err := requestError(
		fmt.Errorf("api: page 1: %w", asc.ErrRawPaginationNotCollection),
		"GET",
		"/v1/appStoreVersions/123",
		"asc versions view --version-id 123",
		true,
	)
	if !errors.Is(err, asc.ErrRawPaginationNotCollection) {
		t.Fatalf("expected ErrRawPaginationNotCollection in chain, got %v", err)
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error classification for non-collection --paginate, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatalf("expected diagnostic on error, got %v", err)
	}
	if diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != "--paginate" {
		t.Fatalf("diagnostic = %+v, want code=%q parameter=%q", diag, shared.DiagnosticInvalidInput, "--paginate")
	}
}

func TestPrintResponseClassifiesMalformedJSON(t *testing.T) {
	var out bytes.Buffer
	err := printResponse(&out, []byte("<html>error</html>"), false)
	if err == nil {
		t.Fatal("expected error for malformed JSON response")
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error classification for malformed JSON response, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticRequestFailed {
		t.Fatalf("diagnostic = %+v (ok=%t), want %q", diag, ok, shared.DiagnosticRequestFailed)
	}
}
