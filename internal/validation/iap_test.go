package validation

import (
	"strings"
	"testing"
)

func TestIAPReviewReadinessChecks_Empty(t *testing.T) {
	checks := iapReviewReadinessChecks(nil)
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d (%v)", len(checks), checks)
	}
}

func TestIAPReviewReadinessChecks_WarnsWithAscCommands(t *testing.T) {
	for _, test := range []struct {
		state           string
		wantRemediation []string
		wantCommands    []string
	}{
		{
			state: "MISSING_METADATA",
			wantRemediation: []string{
				`asc iap versions list --iap-id "iap-1" --include localizations`,
				`asc iap versions create --iap-id "iap-1"`,
				`asc iap versions localizations create --version-id "VERSION_ID"`,
				`asc iap pricing availability set --iap-id "iap-1"`,
				`asc iap pricing schedules create --iap-id "iap-1"`,
				`asc iap review-screenshots create --iap-id "iap-1"`,
			},
		},
		{
			// A READY_TO_SUBMIT IAP is complete; it reaches App Review as an
			// inAppPurchaseVersions item in the app's review submission.
			state: "READY_TO_SUBMIT",
			wantCommands: []string{
				`asc iap versions list --iap-id "iap-1"`,
				`asc review items add --submission "SUBMISSION_ID" --item-type inAppPurchaseVersions --item-id "VERSION_ID"`,
			},
		},
	} {
		t.Run(test.state, func(t *testing.T) {
			checks := iapReviewReadinessChecks([]IAP{
				{ID: "iap-1", Name: "Pro", ProductID: "com.example.pro", State: test.state},
			})
			if len(checks) != 1 || checks[0].ID != "iap.review_readiness.needs_attention" || checks[0].Severity != SeverityWarning {
				t.Fatalf("expected one needs_attention warning, got %v", checks)
			}
			if strings.HasSuffix(checks[0].Remediation, "in App Store Connect") {
				t.Fatalf("remediation sends the caller to the website: %q", checks[0].Remediation)
			}
			for _, want := range test.wantRemediation {
				if !strings.Contains(checks[0].Remediation, want) {
					t.Fatalf("remediation %q does not name %q", checks[0].Remediation, want)
				}
			}
			resolution := checks[0].Resolution
			if test.wantCommands == nil {
				if resolution != nil {
					t.Fatalf("expected no resolution, got %+v", resolution)
				}
				return
			}
			if resolution == nil || resolution.Fixability != FixabilityAPIFixable || !resolution.NeedsUserInput {
				t.Fatalf("expected an api-fixable resolution with placeholders, got %+v", resolution)
			}
			if strings.Join(resolution.Commands, "\n") != strings.Join(test.wantCommands, "\n") {
				t.Fatalf("resolution commands = %q, want %q", resolution.Commands, test.wantCommands)
			}
		})
	}
}

func TestIAPReviewReadinessChecks_AllowsInReview(t *testing.T) {
	checks := iapReviewReadinessChecks([]IAP{
		{ID: "iap-1", State: "IN_REVIEW"},
		{ID: "iap-2", State: "WAITING_FOR_REVIEW"},
		{ID: "iap-3", State: "APPROVED"},
	})
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d (%v)", len(checks), checks)
	}
}

func TestIAPReviewReadinessChecks_IgnoresRemovedFromSale(t *testing.T) {
	checks := iapReviewReadinessChecks([]IAP{
		{ID: "iap-1", State: "REMOVED_FROM_SALE"},
		{ID: "iap-2", State: "DEVELOPER_REMOVED_FROM_SALE"},
	})
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d (%v)", len(checks), checks)
	}
}

func TestIAPFetchChecks_EmptyReasonReturnsNil(t *testing.T) {
	checks := iapFetchChecks("")
	if len(checks) != 0 {
		t.Fatalf("expected no checks for empty reason, got %d", len(checks))
	}
}

func TestIAPFetchChecks_ReturnsInfoCheck(t *testing.T) {
	checks := iapFetchChecks("account cannot read IAPs")
	if len(checks) != 1 {
		t.Fatalf("expected 1 check, got %d", len(checks))
	}
	if checks[0].ID != "iap.readiness.unverified" {
		t.Fatalf("expected iap.readiness.unverified, got %s", checks[0].ID)
	}
	if checks[0].Severity != SeverityInfo {
		t.Fatalf("expected info severity, got %s", checks[0].Severity)
	}
}

func TestValidateIncludesIAPChecks(t *testing.T) {
	input := Input{
		AppID:     "app-1",
		VersionID: "ver-1",
		IAPs: []IAP{
			{ID: "iap-1", Name: "Coins", ProductID: "com.example.coins", State: "MISSING_METADATA"},
		},
	}
	report := Validate(input, false)
	if !hasCheckID(report.Checks, "iap.review_readiness.needs_attention") {
		t.Fatalf("expected IAP check in unified validate, got %+v", report.Checks)
	}
}

func TestValidateIncludesIAPFetchSkipReason(t *testing.T) {
	input := Input{
		AppID:              "app-1",
		VersionID:          "ver-1",
		IAPFetchSkipReason: "forbidden",
	}
	report := Validate(input, false)
	if !hasCheckID(report.Checks, "iap.readiness.unverified") {
		t.Fatalf("expected iap.readiness.unverified in unified validate, got %+v", report.Checks)
	}
}
