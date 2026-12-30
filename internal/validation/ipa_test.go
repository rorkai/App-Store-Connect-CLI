package validation

import (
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
