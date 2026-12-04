package validation

import (
	"strings"
	"testing"
)

func TestAgeRatingChecks_UnansweredDeclarationIsOneBlocker(t *testing.T) {
	checks := AgeRatingChecks(&AgeRatingDeclaration{AppInfoID: "info-1"})
	if len(checks) != 1 || checks[0].ID != "age_rating.missing_field" || checks[0].Field != "" {
		t.Fatalf("checks = %+v, want one age_rating.missing_field for the whole declaration", checks)
	}
	if !strings.Contains(checks[0].Message, "datingAndRelationships, sharedLocation") || !strings.HasSuffix(checks[0].Message, "violenceRealisticProlongedGraphicOrSadistic") {
		t.Fatalf("message = %q, want every unanswered question listed", checks[0].Message)
	}
}

func TestAgeRatingChecks_Complete(t *testing.T) {
	trueValue := true
	falseValue := false
	level := "NONE"
	decl := AgeRatingDeclaration{
		DatingAndRelationships:              &falseValue,
		SharedLocation:                      &falseValue,
		Advertising:                         &falseValue,
		Gambling:                            &falseValue,
		HealthOrWellnessTopics:              &falseValue,
		LootBox:                             &falseValue,
		MessagingAndChat:                    &trueValue,
		ParentalControls:                    &trueValue,
		AgeAssurance:                        &falseValue,
		SocialMedia:                         &trueValue,
		SocialMediaAgeRestricted:            &falseValue,
		UnrestrictedWebAccess:               &falseValue,
		UserGeneratedContent:                &trueValue,
		AlcoholTobaccoOrDrugUseOrReferences: &level,
		Contests:                            &level,
		GamblingSimulated:                   &level,
		GunsOrOtherWeapons:                  &level,
		MedicalOrTreatmentInformation:       &level,
		ProfanityOrCrudeHumor:               &level,
		SexualContentGraphicAndNudity:       &level,
		SexualContentOrNudity:               &level,
		HorrorOrFearThemes:                  &level,
		MatureOrSuggestiveThemes:            &level,
		ViolenceCartoonOrFantasy:            &level,
		ViolenceRealistic:                   &level,
		ViolenceRealisticProlongedGraphicOrSadistic: &level,
	}

	checks := AgeRatingChecks(&decl)
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d", len(checks))
	}
}

func TestAgeRatingChecks_RequiresSocialMediaFields(t *testing.T) {
	falseValue := false
	declaration := &AgeRatingDeclaration{
		SocialMedia: &falseValue,
	}

	checks := AgeRatingChecks(declaration)
	if !hasCheckField(checks, "socialMediaAgeRestricted") {
		t.Fatalf("expected missing socialMediaAgeRestricted check, got %#v", checks)
	}
	if hasCheckField(checks, "socialMedia") {
		t.Fatalf("did not expect missing socialMedia check, got %#v", checks)
	}
}

func hasCheckField(checks []CheckResult, field string) bool {
	for _, check := range checks {
		if check.Field == field {
			return true
		}
	}
	return false
}

func TestAgeRatingChecksKorea45(t *testing.T) {
	for _, rating := range []string{"ALL", "TWELVE_PLUS"} {
		checks := AgeRatingChecks(&AgeRatingDeclaration{KoreaAgeRatingOverride: &rating})
		if hasCheckField(checks, "koreaAgeRatingOverride") {
			t.Errorf("valid Korea rating %s rejected", rating)
		}
	}
}
