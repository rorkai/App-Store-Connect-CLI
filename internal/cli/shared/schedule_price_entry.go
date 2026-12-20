package shared

import (
	"strconv"
	"strings"
	"time"
)

const SchedulePriceDateLayout = "2006-01-02"

type SchedulePriceEntry struct {
	TerritoryID  string
	PricePointID string
	StartDate    string
	EndDate      string
	Manual       bool
	StartAt      *time.Time
	EndAt        *time.Time
}

func NewSchedulePriceEntry(territoryID, pricePointID, startDate, endDate string, manual bool) SchedulePriceEntry {
	return SchedulePriceEntry{
		TerritoryID:  strings.ToUpper(strings.TrimSpace(territoryID)),
		PricePointID: strings.TrimSpace(pricePointID),
		StartDate:    strings.TrimSpace(startDate),
		EndDate:      strings.TrimSpace(endDate),
		Manual:       manual,
		StartAt:      ParseSchedulePriceDate(startDate),
		EndAt:        ParseSchedulePriceDate(endDate),
	}
}

func ParseSchedulePriceDate(value string) *time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(SchedulePriceDateLayout, value)
	if err != nil {
		return nil
	}
	normalized := DateOnlyUTC(parsed.UTC())
	return &normalized
}

func DateOnlyUTC(value time.Time) time.Time {
	return time.Date(value.UTC().Year(), value.UTC().Month(), value.UTC().Day(), 0, 0, 0, 0, time.UTC)
}

func ScheduleDateFromUnixSeconds(seconds float64) string {
	if seconds <= 0 {
		return ""
	}
	return time.Unix(int64(seconds), 0).UTC().Format(SchedulePriceDateLayout)
}

// SchedulePriceEntryActiveOn reports whether entry applies on date, a pricing
// date from PricingDate.
func SchedulePriceEntryActiveOn(entry SchedulePriceEntry, date time.Time) bool {
	return PriceActiveOn(entry.StartAt, entry.EndAt, date)
}

func SchedulePriceEntryIsNewer(candidate, existing SchedulePriceEntry) bool {
	switch {
	case candidate.StartAt == nil && existing.StartAt != nil:
		return false
	case candidate.StartAt != nil && existing.StartAt == nil:
		return true
	case candidate.StartAt != nil && existing.StartAt != nil:
		if !candidate.StartAt.Equal(*existing.StartAt) {
			return candidate.StartAt.After(*existing.StartAt)
		}
	}
	if candidate.Manual != existing.Manual {
		return candidate.Manual && !existing.Manual
	}
	return candidate.PricePointID > existing.PricePointID
}

// FindActiveSchedulePriceEntry returns the territory's price that applies on
// date, a pricing date from PricingDate.
func FindActiveSchedulePriceEntry(entries []SchedulePriceEntry, territoryID string, date time.Time) (SchedulePriceEntry, bool) {
	territoryID = strings.ToUpper(strings.TrimSpace(territoryID))
	if territoryID == "" {
		return SchedulePriceEntry{}, false
	}

	var best SchedulePriceEntry
	found := false

	for _, entry := range entries {
		if entry.TerritoryID != territoryID {
			continue
		}
		if !SchedulePriceEntryActiveOn(entry, date) {
			continue
		}
		if !found || SchedulePriceEntryIsNewer(entry, best) {
			best = entry
			found = true
		}
	}

	return best, found
}

func DedupeSchedulePriceEntries(entries []SchedulePriceEntry) []SchedulePriceEntry {
	if len(entries) < 2 {
		return entries
	}

	unique := make([]SchedulePriceEntry, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		key := strings.Join([]string{
			entry.TerritoryID,
			entry.PricePointID,
			entry.StartDate,
			entry.EndDate,
			strconv.FormatBool(entry.Manual),
		}, "|")
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, entry)
	}

	return unique
}
