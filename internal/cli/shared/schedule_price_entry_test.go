package shared

import (
	"testing"
	"time"
)

func TestFindActiveSchedulePriceEntryAndDedupe(t *testing.T) {
	date := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	entries := []SchedulePriceEntry{
		NewSchedulePriceEntry("usa", "pp-old", "2026-01-01", "2026-10-01", true),
		NewSchedulePriceEntry("USA", "pp-auto", "2026-09-01", "", false),
		NewSchedulePriceEntry("USA", "pp-manual", "2026-09-01", "", true),
		NewSchedulePriceEntry("USA", "pp-manual", "2026-09-01", "", true),
		NewSchedulePriceEntry("USA", "pp-future", "2026-11-01", "", true),
	}

	deduped := DedupeSchedulePriceEntries(entries)
	if len(deduped) != 4 {
		t.Fatalf("len(deduped) = %d, want 4", len(deduped))
	}

	got, ok := FindActiveSchedulePriceEntry(deduped, "usa", date)
	if !ok {
		t.Fatal("expected active schedule price entry")
	}
	if got.PricePointID != "pp-manual" {
		t.Fatalf("PricePointID = %q, want %q", got.PricePointID, "pp-manual")
	}
}
