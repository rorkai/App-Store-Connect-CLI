package shared

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestExplainPriceScheduleStartDateConflict(t *testing.T) {
	apiErr := &asc.APIError{
		StatusCode: http.StatusConflict,
		Entries: []asc.APIErrorEntry{{
			Code:   "ENTITY_ERROR.INVALID_START_DATE",
			Detail: "The entire timeline must be covered.",
		}},
	}
	err := ExplainPriceScheduleStartDateConflict(apiErr, "iap pricing schedules create: failed to create", "2026-12-07")
	if !errors.Is(err, apiErr) {
		t.Fatalf("expected original APIError in chain, got %v", err)
	}
	if !strings.Contains(err.Error(), "US Pacific time") {
		t.Fatalf("expected US Pacific time hint, got %v", err)
	}
	diag, ok := DiagnosticFromError(err)
	if !ok || diag.Code != DiagnosticInvalidInput || diag.Parameter != "--start-date" {
		t.Fatalf("diagnostic = %+v (ok=%v), want invalid_input on --start-date", diag, ok)
	}
}
