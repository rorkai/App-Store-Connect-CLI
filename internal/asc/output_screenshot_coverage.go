package asc

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ScreenshotCoverageResult reports which required screenshot display types an
// App Store version has in each localization.
type ScreenshotCoverageResult struct {
	AppID         string `json:"appId"`
	VersionID     string `json:"versionId"`
	VersionString string `json:"versionString"`
	Platform      string `json:"platform"`
	PrimaryLocale string `json:"primaryLocale,omitempty"`
	// DeviceFamilySource is "ipa" when the device families came from the
	// IPA's UIDeviceFamily and "platform" when they were inferred from the
	// version's platform.
	DeviceFamilySource string                          `json:"deviceFamilySource"`
	Requirements       []ScreenshotCoverageRequirement `json:"requirements"`
	// Missing lists the required display types the primary localization
	// lacks. Other localizations fall back to the primary one, so only these
	// block submission.
	Missing       []string                         `json:"missing"`
	Complete      bool                             `json:"complete"`
	Localizations []ScreenshotCoverageLocalization `json:"localizations"`
}

// ScreenshotCoverageRequirement is one device family's required screenshot
// slot. Any of DisplayTypes satisfies it.
type ScreenshotCoverageRequirement struct {
	DeviceFamily string   `json:"deviceFamily"`
	DisplayTypes []string `json:"displayTypes"`
}

// ScreenshotCoverageLocalization is the coverage of one version localization.
type ScreenshotCoverageLocalization struct {
	Locale                string                  `json:"locale"`
	VersionLocalizationID string                  `json:"versionLocalizationId"`
	Primary               bool                    `json:"primary"`
	Uploaded              []ScreenshotCoverageSet `json:"uploaded"`
	Missing               []string                `json:"missing"`
}

// ScreenshotCoverageSet is an uploaded screenshot set and its screenshot count.
type ScreenshotCoverageSet struct {
	DisplayType     string `json:"displayType"`
	ScreenshotCount int    `json:"screenshotCount"`
}

func screenshotCoverageTables(result *ScreenshotCoverageResult, render func([]string, [][]string)) error {
	render([]string{"Version", "Platform", "Complete", "Missing"}, [][]string{{
		SanitizeTerminalText(result.VersionString),
		SanitizeTerminalText(result.Platform),
		strconv.FormatBool(result.Complete),
		SanitizeTerminalText(strings.Join(result.Missing, ", ")),
	}})

	rows := make([][]string, 0, len(result.Localizations))
	for _, item := range result.Localizations {
		uploaded := make([]string, 0, len(item.Uploaded))
		for _, set := range item.Uploaded {
			uploaded = append(uploaded, fmt.Sprintf("%s (%d)", set.DisplayType, set.ScreenshotCount))
		}
		missing := make([]string, 0, len(item.Missing))
		for _, displayType := range item.Missing {
			if !item.Primary && !slices.Contains(result.Missing, displayType) {
				displayType += " (uses primary)"
			}
			missing = append(missing, displayType)
		}
		rows = append(rows, []string{
			SanitizeTerminalText(item.Locale),
			strconv.FormatBool(item.Primary),
			SanitizeTerminalText(strings.Join(uploaded, ", ")),
			SanitizeTerminalText(strings.Join(missing, ", ")),
		})
	}
	render([]string{"Locale", "Primary", "Uploaded", "Missing"}, rows)
	return nil
}
