package asc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSubscriptionPricesRowsLeavesOmittedPreservedBlank(t *testing.T) {
	var resp SubscriptionPricesResponse
	if err := json.Unmarshal([]byte(`{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"startDate":"2026-01-01"}}],"links":{}}`), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	_, rows, err := subscriptionPricesRows(&resp)
	if err != nil {
		t.Fatalf("subscriptionPricesRows() error: %v", err)
	}
	if got := rows[0][5]; got != "" {
		t.Fatalf("preserved = %q, want blank for an omitted attribute", got)
	}
}

func TestSubscriptionPricesRowsPreservesExplicitFalse(t *testing.T) {
	var resp SubscriptionPricesResponse
	if err := json.Unmarshal([]byte(`{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"preserved":false}}],"links":{}}`), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	_, rows, err := subscriptionPricesRows(&resp)
	if err != nil {
		t.Fatalf("subscriptionPricesRows() error: %v", err)
	}
	if got := rows[0][5]; got != "false" {
		t.Fatalf("preserved = %q, want explicit false", got)
	}
}

func TestPrintTable_SubscriptionIntroductoryOfferCreateSummary(t *testing.T) {
	result := &SubscriptionIntroductoryOfferCreateSummary{
		SubscriptionID: "sub-1",
		AvailabilityID: "availability-1",
		AllTerritories: true,
		DryRun:         true,
		Total:          3,
		Created:        1,
		Skipped:        1,
		Failed:         1,
		Skips: []SubscriptionIntroductoryOfferCreateSummarySkip{{
			Territory: "USA",
			Reason:    "already exists",
		}},
		Failures: []SubscriptionIntroductoryOfferCreateSummaryFailure{{
			Territory: "CAN",
			Error:     "provider rejected request",
		}},
	}

	output := captureStdout(t, func() error { return PrintTable(result) })
	for _, want := range []string{
		"Subscription ID", "sub-1", "Availability ID", "availability-1",
		"Dry Run", "true", "Total", "3", "Created", "1", "Skipped", "1", "Failed", "1",
		"Skipped Territory", "USA", "already exists", "Failed Territory", "CAN", "provider rejected request",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("expected %q in output, got: %s", want, output)
		}
	}
	if strings.Contains(output, "Territory\n") {
		t.Fatalf("all-territories summary should not expose a single-territory column: %s", output)
	}
}

func TestPrintMarkdown_SubscriptionIntroductoryOfferCreateSummary(t *testing.T) {
	result := &SubscriptionIntroductoryOfferCreateSummary{
		SubscriptionID: "sub-1",
		Territory:      "USA",
		DryRun:         true,
		Total:          1,
		Created:        1,
	}

	output := captureStdout(t, func() error { return PrintMarkdown(result) })
	for _, want := range []string{
		"Subscription ID", "sub-1", "Territory", "USA", "Dry Run", "true",
		"Total", "1", "Created", "1", "Skipped", "0", "Failed", "0",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("expected %q in output, got: %s", want, output)
		}
	}
	if strings.Contains(output, "Availability ID") {
		t.Fatalf("single-territory summary should not expose availability column: %s", output)
	}
}
