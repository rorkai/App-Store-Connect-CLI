package validation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// An SDK that Apple accepts today must not block before the April 2027 rule.
func TestValidateIPASDKFollowsRequirementDates(t *testing.T) {
	for _, test := range []struct {
		sdk  string
		now  time.Time
		want Severity
	}{
		{"iphoneos26.4", time.Date(2027, time.March, 31, 23, 0, 0, 0, time.UTC), SeverityInfo},
		{"iphoneos26.4", time.Date(2027, time.April, 1, 0, 0, 0, 0, time.UTC), SeverityWarning},
		{"iphoneos18.5", time.Date(2027, time.March, 31, 23, 0, 0, 0, time.UTC), SeverityError},
		{"iphoneos27.0", time.Date(2027, time.April, 1, 0, 0, 0, 0, time.UTC), ""},
	} {
		report := ValidateIPA(IPAInput{
			Version: "1.0", BuildNumber: "1", Now: test.now,
			Bundles: []IPABundle{{Kind: "app", Info: map[string]any{"DTSDKName": test.sdk}}},
		}, true)
		var got Severity
		for _, check := range report.Checks {
			if check.ID == CheckIPASDK {
				got = check.Severity
			}
		}
		if got != test.want {
			t.Errorf("%s at %s: severity %q, want %q", test.sdk, test.now.Format(time.DateOnly), got, test.want)
		}
	}
}

// A long value in the app must not be copied whole into a finding per nested
// bundle.
func TestValidateIPAShortensEchoedValues(t *testing.T) {
	long := strings.Repeat("9", 1<<20)
	bundles := []IPABundle{{Kind: "app", Info: map[string]any{"CFBundleIdentifier": long, "DTSDKName": long, "MinimumOSVersion": "12." + long}}}
	for range 20 {
		bundles = append(bundles, IPABundle{Kind: "extension", Info: map[string]any{"CFBundleIdentifier": long, "CFBundleVersion": long + "1"}})
	}
	report := ValidateIPA(IPAInput{BundleID: long, Version: long, BuildNumber: long, Platform: "IOS", Bundles: bundles}, false)
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Checks) < 40 || len(data) > 1<<20 {
		t.Fatalf("%d checks take %d bytes", len(report.Checks), len(data))
	}
}
