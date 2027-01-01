package shared

import (
	_ "embed"
	"sync"
	"time"
)

// pricingTimeZone is the zone App Store Connect uses to decide "today" for
// price schedules. Live checks on 2026-09-27 at 00:03 UTC rejected the UTC
// date (2026-09-27) as a future appPriceSchedules start date and accepted the
// US Pacific date (2026-09-26). Apple's encoded price IDs also place schedule
// boundaries at US Pacific midnight (see docs/API_NOTES.md).
const pricingTimeZone = "America/Los_Angeles"

// americaLosAngeles is the IANA zone data for pricingTimeZone, copied from
// Go's lib/time/zoneinfo.zip. It is used when the host has no time zone
// database (Windows, minimal containers).
//
//go:embed america_los_angeles.tzif
var americaLosAngeles []byte

// pricingLocation loads pricingTimeZone once, preferring the host's time zone
// database and falling back to the embedded copy. The fixed UTC-8 fallback
// only keeps a broken build from panicking.
var pricingLocation = sync.OnceValue(func() *time.Location {
	if location, err := time.LoadLocation(pricingTimeZone); err == nil {
		return location
	}
	location, err := time.LoadLocationFromTZData(pricingTimeZone, americaLosAngeles)
	if err != nil {
		return time.FixedZone("PST", -8*60*60)
	}
	return location
})

// PacificLocation returns US Pacific Time, also on a host without a time zone
// database.
func PacificLocation() *time.Location { return pricingLocation() }

// PricingDate returns the App Store Connect pricing date that contains now:
// its US Pacific calendar day. The date is returned as midnight UTC so it
// compares directly with schedule dates parsed from YYYY-MM-DD.
func PricingDate(now time.Time) time.Time {
	local := now.In(pricingLocation())
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// PriceActiveOn reports whether a scheduled price applies on date, a pricing
// date from PricingDate. start and end are the price's schedule dates as
// midnight UTC, or nil when unbounded. Start dates are inclusive and end dates
// are exclusive: App Store Connect ends one price on the date the next one
// starts.
func PriceActiveOn(start, end *time.Time, date time.Time) bool {
	if start != nil && start.After(date) {
		return false
	}
	if end != nil && !end.After(date) {
		return false
	}
	return true
}
