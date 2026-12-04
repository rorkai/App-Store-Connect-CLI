package asc

import (
	"strings"
	"testing"
)

func TestPrintSubscriptionPriceBulkDeleteSummary_TableAndMarkdown(t *testing.T) {
	summary := &SubscriptionPriceBulkDeleteSummary{
		SubscriptionID:  "sub-123",
		Territories:     []string{"USA", "GBR"},
		StartDate:       "2027-01-15",
		PlanType:        "UPFRONT",
		DryRun:          false,
		ContinueOnError: true,
		Total:           2,
		Deleted:         1,
		Failed:          1,
		Failures: []SubscriptionPriceBulkDeleteFailure{
			{
				Territory: "GBR",
				PriceID:   "price-2",
				StartDate: "2027-01-15",
				PlanType:  "UPFRONT",
				Error:     "API error (500): internal error",
			},
		},
	}

	tableOut := captureStdout(t, func() error {
		return PrintTable(summary)
	})
	for _, want := range []string{
		"Subscription ID",
		"Territories",
		"Start Date",
		"Plan Type",
		"sub-123",
		"USA,GBR",
		"2027-01-15",
		"UPFRONT",
		"Price ID",
		"price-2",
		"API error (500): internal error",
	} {
		if !strings.Contains(tableOut, want) {
			t.Fatalf("table output missing %q:\n%s", want, tableOut)
		}
	}

	mdOut := captureStdout(t, func() error {
		return PrintMarkdown(summary)
	})
	for _, want := range []string{
		"| Subscription ID",
		"| sub-123",
		"| USA,GBR",
		"| Territory",
		"| Price ID",
		"| price-2",
		"| API error (500): internal error",
	} {
		if !strings.Contains(mdOut, want) {
			t.Fatalf("markdown output missing %q:\n%s", want, mdOut)
		}
	}
}

func TestPrintSubscriptionPriceBulkDeleteSummary_EmptyKeepsHeadersWithoutFailures(t *testing.T) {
	empty := &SubscriptionPriceBulkDeleteSummary{}

	tableOut := captureStdout(t, func() error {
		return PrintTable(empty)
	})
	for _, want := range []string{"Subscription ID", "Dry Run", "Continue On Error", "Total", "Deleted", "Failed"} {
		if !strings.Contains(tableOut, want) {
			t.Fatalf("empty table output missing header %q:\n%s", want, tableOut)
		}
	}
	if strings.Contains(tableOut, "Price ID") {
		t.Fatalf("empty table output should not render failure subtable:\n%s", tableOut)
	}

	mdOut := captureStdout(t, func() error {
		return PrintMarkdown(empty)
	})
	for _, want := range []string{"| Subscription ID", "| Dry Run", "| Continue On Error", "| Total", "| Deleted", "| Failed"} {
		if !strings.Contains(mdOut, want) {
			t.Fatalf("empty markdown output missing header %q:\n%s", want, mdOut)
		}
	}
	if strings.Contains(mdOut, "| Territory") {
		t.Fatalf("empty markdown output should not render failure subtable:\n%s", mdOut)
	}
}

func TestPrintSubscriptionPriceBulkDeleteSummary_AllTerritoriesScope(t *testing.T) {
	summary := &SubscriptionPriceBulkDeleteSummary{
		SubscriptionID:  "sub-456",
		AllTerritories:  true,
		DryRun:          true,
		ContinueOnError: true,
		Total:           3,
	}

	mdOut := captureStdout(t, func() error {
		return PrintMarkdown(summary)
	})
	for _, want := range []string{"| Subscription ID", "| Scope", "| sub-456", "| all-territories"} {
		if !strings.Contains(mdOut, want) {
			t.Fatalf("all-territories markdown missing %q:\n%s", want, mdOut)
		}
	}
}
