package validation

import (
	"testing"
	"time"
)

func TestDuoScreenshotChecks(t *testing.T) {
	before := time.Date(2027, time.March, 31, 23, 0, 0, 0, time.UTC)
	from := time.Date(2027, time.April, 1, 0, 0, 0, 0, time.UTC)
	secondaryDuo := ScreenshotSet{ID: "set-de", DisplayType: "APP_IPHONE_DUO", Locale: "de-DE", LocalizationID: "loc-2", Screenshots: validScreenshots(1)}

	tests := []struct {
		name         string
		platform     string
		sdkName      string
		now          time.Time
		sets         []ScreenshotSet
		wantID       string
		wantSeverity Severity
	}{
		{name: "informational before April 2027", platform: "IOS", sdkName: "iphoneos27.1", now: before, sets: ipadTestSets("APP_IPHONE_65"), wantID: "screenshots.required.iphone_duo", wantSeverity: SeverityInfo},
		{name: "warns from April 2027", platform: "IOS", sdkName: "iphoneos27.1", now: from, sets: ipadTestSets("APP_IPHONE_65"), wantID: "screenshots.required.iphone_duo", wantSeverity: SeverityWarning},
		{name: "a later major SDK counts", platform: "IOS", sdkName: "iphoneos28.0", now: from, sets: ipadTestSets("APP_IPHONE_65"), wantID: "screenshots.required.iphone_duo", wantSeverity: SeverityWarning},
		{name: "a set in another locale does not satisfy the primary one", platform: "IOS", sdkName: "iphoneos27.1", now: from, sets: append(ipadTestSets("APP_IPHONE_65"), secondaryDuo), wantID: "screenshots.required.iphone_duo", wantSeverity: SeverityWarning},
		{name: "an earlier SDK needs none", platform: "IOS", sdkName: "iphoneos27.0", now: from, sets: ipadTestSets("APP_IPHONE_65")},
		{name: "an unknown SDK is never blocking", platform: "IOS", now: from, sets: ipadTestSets("APP_IPHONE_65"), wantID: "screenshots.required.iphone_duo_unverified", wantSeverity: SeverityInfo},
		{name: "an existing set passes", platform: "IOS", sdkName: "iphoneos27.1", now: from, sets: ipadTestSets("APP_IPHONE_65", "APP_IPHONE_DUO")},
		{name: "other platforms need none", platform: "TV_OS", sdkName: "appletvos27.1", now: from, sets: ipadTestSets("APP_APPLE_TV")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			report := Validate(Input{
				Platform:             test.platform,
				PrimaryLocale:        "en-US",
				VersionLocalizations: []VersionLocalization{{ID: "loc-1", Locale: "en-US"}, {ID: "loc-2", Locale: "de-DE"}},
				ScreenshotSets:       test.sets,
				BuildSDKName:         test.sdkName,
				Now:                  test.now,
			}, false)
			var got []CheckResult
			for _, check := range report.Checks {
				if check.ID == "screenshots.required.iphone_duo" || check.ID == "screenshots.required.iphone_duo_unverified" {
					got = append(got, check)
				}
			}
			if test.wantID == "" {
				if len(got) != 0 {
					t.Fatalf("checks = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].ID != test.wantID || got[0].Severity != test.wantSeverity {
				t.Fatalf("checks = %+v, want one %s with severity %s", got, test.wantID, test.wantSeverity)
			}
		})
	}
}
