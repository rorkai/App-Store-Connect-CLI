package validation

import (
	"fmt"
	"slices"
	"strings"
)

// medicalDeviceTerritories are the territories where Apple requires a
// regulated medical device status: the European Economic Area, the United
// Kingdom, and the United States.
var medicalDeviceTerritories = []string{
	"AUT", "BEL", "BGR", "HRV", "CYP", "CZE", "DNK", "EST", "FIN", "FRA",
	"DEU", "GRC", "HUN", "IRL", "ITA", "LVA", "LTU", "LUX", "MLT", "NLD",
	"POL", "PRT", "ROU", "SVK", "SVN", "ESP", "SWE", "ISL", "LIE", "NOR",
	"GBR", "USA",
}

// medicalDeviceStatusChecks reminds apps that must declare a regulated medical
// device status, as announced at https://developer.apple.com/news/?id=nyqbfz1y.
//
// The App Store Connect API does not return the status, so the reminder stays
// informational. A nil territories list means they could not be read; only a
// known list without any of the regions rules the requirement out.
func medicalDeviceStatusChecks(appID, primaryCategoryID string, ageRating *AgeRatingDeclaration, territories []string) []CheckResult {
	reason := ""
	switch strings.ToUpper(strings.TrimSpace(primaryCategoryID)) {
	case "MEDICAL":
		reason = "whose category is Medical"
	case "HEALTH_AND_FITNESS":
		reason = "whose category is Health & Fitness"
	default:
		if ageRating == nil || ageRating.MedicalOrTreatmentInformation == nil {
			return nil
		}
		switch strings.TrimSpace(*ageRating.MedicalOrTreatmentInformation) {
		case "FREQUENT", "FREQUENT_OR_INTENSE":
			reason = "whose age rating marks frequent medical or treatment information"
		default:
			return nil
		}
	}
	if len(territories) > 0 && !slices.ContainsFunc(territories, func(territory string) bool {
		return slices.Contains(medicalDeviceTerritories, territory)
	}) {
		return nil
	}

	appID = strings.TrimSpace(appID)
	return []CheckResult{{
		ID:           "medical_device.status_unverified",
		Severity:     SeverityInfo,
		ResourceType: "app",
		ResourceID:   appID,
		Message:      fmt.Sprintf("Apple requires a regulated medical device status for apps distributed in the EEA, UK, or US %s: new apps now, and existing apps by early 2027, or their updates can no longer be submitted; the App Store Connect API does not report the status", reason),
		Remediation:  fmt.Sprintf("Check the status with asc web apps medical-device view --app %q; if the app is not a regulated medical device, run asc web apps medical-device set --app %q --declared false", appID, appID),
	}}
}
