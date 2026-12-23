package validation

import "testing"

func TestPricingChecks_MissingSchedule(t *testing.T) {
	checks := pricingChecks("app-1", "", false, "", "")
	if !hasCheckID(checks, "pricing.schedule.missing") {
		t.Fatalf("expected pricing.schedule.missing check, got %v", checks)
	}
}

func TestPricingChecks_Pass(t *testing.T) {
	checks := pricingChecks("app-1", "sched-1", false, "USA", "")
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d (%v)", len(checks), checks)
	}
}

func TestPricingChecks_MissingBaseTerritoryPrice(t *testing.T) {
	checks := pricingChecks("app-1", "app-1", true, "usa", "")
	if len(checks) != 1 {
		t.Fatalf("expected one check, got %d (%v)", len(checks), checks)
	}
	check := checks[0]
	if check.ID != "pricing.base_price.missing" || check.Severity != SeverityError {
		t.Fatalf("expected blocking pricing.base_price.missing, got %+v", check)
	}
	if check.Message != "app has no price set for base territory USA" {
		t.Fatalf("unexpected message %q", check.Message)
	}
	wantRemediation := `Set a price (Free counts): asc pricing schedule create --app app-1 --free --base-territory "USA" (for a paid app, use --price PRICE instead of --free)`
	if check.Remediation != wantRemediation {
		t.Fatalf("remediation = %q, want %q", check.Remediation, wantRemediation)
	}
}

func TestPricingChecks_UnverifiedSuppressesMissingBaseTerritoryPrice(t *testing.T) {
	checks := pricingChecks("app-1", "app-1", true, "USA", "pricing access unavailable")
	if hasCheckID(checks, "pricing.base_price.missing") || !hasCheckID(checks, "pricing.schedule.unverified") {
		t.Fatalf("expected only pricing.schedule.unverified, got %v", checks)
	}
}

func TestPricingChecks_UnverifiedWhenSkipped(t *testing.T) {
	checks := pricingChecks("app-1", "", false, "", "pricing access unavailable")
	if !hasCheckID(checks, "pricing.schedule.unverified") {
		t.Fatalf("expected pricing.schedule.unverified check, got %v", checks)
	}
	if hasCheckID(checks, "pricing.schedule.missing") {
		t.Fatalf("did not expect pricing.schedule.missing when pricing is unverified, got %v", checks)
	}
	if checks[0].Severity != SeverityWarning {
		t.Fatalf("expected warning severity, got %s", checks[0].Severity)
	}
}

func TestAvailabilityChecks_MissingAvailability(t *testing.T) {
	checks := availabilityChecks("app-1", "", 0, "")
	if !hasCheckID(checks, "availability.missing") {
		t.Fatalf("expected availability.missing check, got %v", checks)
	}
}

func TestAvailabilityChecks_NoTerritories(t *testing.T) {
	checks := availabilityChecks("app-1", "avail-1", 0, "")
	if !hasCheckID(checks, "availability.territories.none") {
		t.Fatalf("expected availability.territories.none check, got %v", checks)
	}
}

func TestAvailabilityChecks_Pass(t *testing.T) {
	checks := availabilityChecks("app-1", "avail-1", 3, "")
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d (%v)", len(checks), checks)
	}
}

func TestAvailabilityChecks_UnverifiedWhenSkipped(t *testing.T) {
	checks := availabilityChecks("app-1", "", 0, "availability access unavailable")
	if !hasCheckID(checks, "availability.unverified") {
		t.Fatalf("expected availability.unverified check, got %v", checks)
	}
	if hasCheckID(checks, "availability.missing") {
		t.Fatalf("did not expect availability.missing when availability is unverified, got %v", checks)
	}
	if checks[0].Severity != SeverityWarning {
		t.Fatalf("expected warning severity, got %s", checks[0].Severity)
	}
}

func TestValidateIncludesPricingAndAvailabilitySkipWarnings(t *testing.T) {
	report := Validate(Input{
		AppID:                       "app-1",
		VersionID:                   "ver-1",
		PricingFetchSkipReason:      "pricing access unavailable",
		AvailabilityFetchSkipReason: "availability access unavailable",
	}, false)
	if !hasCheckID(report.Checks, "pricing.schedule.unverified") {
		t.Fatalf("expected pricing.schedule.unverified in unified validate, got %+v", report.Checks)
	}
	if !hasCheckID(report.Checks, "availability.unverified") {
		t.Fatalf("expected availability.unverified in unified validate, got %+v", report.Checks)
	}
}

func TestValidateAvailabilitySkipSuppressesPartialCoverageAndAddsCoverageSkipCheck(t *testing.T) {
	report := Validate(Input{
		AppID:                       "app-1",
		VersionID:                   "ver-1",
		AvailabilityFetchSkipReason: "availability access unavailable",
		PricingCoverageSkipReason:   "subscription pricing coverage verification was skipped because availability access was unavailable",
		AvailableTerritories:        175,
		AppAvailableTerritories:     []string{"USA", "CAN"},
		Subscriptions: []Subscription{
			{
				ID:               "sub-1",
				State:            "APPROVED",
				PriceCount:       1,
				PriceTerritories: []string{"USA"},
			},
		},
	}, false)

	if hasCheckID(report.Checks, "subscriptions.pricing.partial_territory_coverage") {
		t.Fatalf("did not expect partial coverage check when availability is unverified, got %+v", report.Checks)
	}
	if !hasCheckID(report.Checks, "subscriptions.pricing_coverage.unverified") {
		t.Fatalf("expected pricing coverage skip check in unified validate, got %+v", report.Checks)
	}
}

func TestValidateUsesPricingUniverseInsteadOfAppSaleAvailabilityForSubscriptionMatrix(t *testing.T) {
	report := Validate(Input{
		AppID:                   "app-1",
		VersionID:               "ver-1",
		AvailableTerritories:    1,
		AppAvailableTerritories: []string{"USA"},
		PricingTerritories:      []string{"USA", "CAN"},
		PricingTerritoryCount:   2,
		Subscriptions: []Subscription{
			{
				ID:               "sub-1",
				State:            "APPROVED",
				PriceCount:       1,
				PriceTerritories: []string{"USA"},
			},
		},
	}, false)

	if !hasCheckID(report.Checks, "subscriptions.pricing.partial_territory_coverage") {
		t.Fatalf("expected unified validate to require the full pricing universe, got %+v", report.Checks)
	}
}
