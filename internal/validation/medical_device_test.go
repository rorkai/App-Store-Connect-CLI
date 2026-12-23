package validation

import "testing"

func TestMedicalDeviceStatusReminder(t *testing.T) {
	frequent, infrequent := "FREQUENT_OR_INTENSE", "INFREQUENT"
	tests := []struct {
		name        string
		category    string
		medical     *string
		territories []string
		want        bool
	}{
		{name: "Medical in the US", category: "MEDICAL", territories: []string{"USA"}, want: true},
		{name: "Health & Fitness in the EEA outside the EU", category: "HEALTH_AND_FITNESS", territories: []string{"JPN", "NOR"}, want: true},
		{name: "territories not read", category: "MEDICAL", want: true},
		{name: "no listed region", category: "MEDICAL", territories: []string{"CHE", "JPN"}},
		{name: "frequent medical references in another category", category: "GAMES", medical: &frequent, territories: []string{"GBR"}, want: true},
		{name: "infrequent medical references in another category", category: "GAMES", medical: &infrequent, territories: []string{"GBR"}},
		{name: "another category", category: "GAMES", territories: []string{"USA"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			report := Validate(Input{
				AppID:                   "app-1",
				PrimaryCategoryID:       test.category,
				AppAvailableTerritories: test.territories,
				AgeRatingDeclaration:    &AgeRatingDeclaration{MedicalOrTreatmentInformation: test.medical},
			}, true)
			found := false
			for _, check := range report.Checks {
				if check.ID == "medical_device.status_unverified" {
					found = true
					if check.Severity != SeverityInfo {
						t.Fatalf("severity = %q, want info because the status cannot be read", check.Severity)
					}
				}
			}
			if found != test.want {
				t.Fatalf("reminder = %v, want %v", found, test.want)
			}
		})
	}
}
