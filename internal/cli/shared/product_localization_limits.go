package shared

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// App Store Connect limits for in-app purchase and subscription localizations,
// counted in UTF-16 code units: an emoji outside the Basic Multilingual Plane
// counts as two.
const (
	ProductLocalizationNameMinLength        = 2
	ProductLocalizationNameMaxLength        = 35
	ProductLocalizationDescriptionMaxLength = 55
)

// ProductLocalizationDescriptionConstraints declares the --description limit
// that ValidateProductLocalizationDescription enforces.
var ProductLocalizationDescriptionConstraints = CommandConstraints{Rules: []ConstraintRule{{
	Kind: "maxLength", Flags: []string{"--description"}, Maximum: new(ProductLocalizationDescriptionMaxLength), Unit: "utf16CodeUnits", TrimSpace: true,
}}}

// ProductLocalizationLength counts value the way App Store Connect does.
func ProductLocalizationLength(value string) int {
	return len(utf16.Encode([]rune(value)))
}

// ProductLocalizationDescriptionTooLong reports whether a description, as sent
// after trimming, exceeds App Store Connect's limit.
func ProductLocalizationDescriptionTooLong(description string) bool {
	return ProductLocalizationLength(strings.TrimSpace(description)) > ProductLocalizationDescriptionMaxLength
}

// ValidateProductLocalizationDescription rejects an overlong --description.
func ValidateProductLocalizationDescription(d *Deps, description string) error {
	if ProductLocalizationDescriptionTooLong(description) {
		return WithMaxLengthDiagnostic(d.InvalidUsageErrorf("--description must be at most %d characters (got %d)", ProductLocalizationDescriptionMaxLength, ProductLocalizationLength(strings.TrimSpace(description))), "--description", ProductLocalizationDescriptionMaxLength)
	}
	return nil
}

// ValidateProductLocalizationDescriptionImportValues rejects an overlong
// description in one locale's import values.
func ValidateProductLocalizationDescriptionImportValues(values map[string]string) error {
	if ProductLocalizationDescriptionTooLong(values["description"]) {
		return fmt.Errorf("field \"description\" must be at most %d characters (got %d)", ProductLocalizationDescriptionMaxLength, ProductLocalizationLength(strings.TrimSpace(values["description"])))
	}
	return nil
}
