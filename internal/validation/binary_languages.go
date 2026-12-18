package validation

import (
	"fmt"
	"slices"
	"strings"
)

// CheckBinaryLanguagesMissing reports listing localizations in languages the
// inspected binary has no .lproj folder for.
const CheckBinaryLanguagesMissing = "metadata.languages.missing_from_binary"

// legacyLprojLanguages maps the English language names older projects use as
// .lproj folder names to language codes.
var legacyLprojLanguages = map[string]string{
	"dutch":    "nl",
	"english":  "en",
	"french":   "fr",
	"german":   "de",
	"italian":  "it",
	"japanese": "ja",
	"spanish":  "es",
}

// binaryLanguageChecks reports version localizations whose language the
// inspected app binary does not contain.
//
// The App Store lists an app's languages from the .lproj folders in its
// binary. Listing localizations and CFBundleLocalizations do not change that
// list, so an app that localizes its interface in code and ships only
// Base.lproj is listed in its development language alone, however many
// languages its listing has. A listing can be localized on purpose in a
// language the app does not support, so the finding is informational and
// never blocks, even with --strict.
//
// Languages are compared by their language subtag, so en.lproj covers en-GB
// and pt-BR.lproj covers pt-PT. Chinese also compares the script, so
// zh-Hans.lproj does not cover zh-Hant. The development region counts as a
// binary language.
func binaryLanguageChecks(versionID string, versionLocs []VersionLocalization, binary *BinaryLocalizations) []CheckResult {
	if binary == nil || len(versionLocs) == 0 {
		return nil
	}

	have := make(map[string]struct{})
	var shown []string
	for _, folder := range binary.Folders {
		key := languageKey(folder)
		if key == "" {
			continue
		}
		have[key] = struct{}{}
		shown = append(shown, strings.TrimSpace(folder))
	}
	if region := strings.TrimSpace(binary.DevelopmentRegion); region != "" {
		if key := languageKey(region); key != "" {
			if _, ok := have[key]; !ok {
				have[key] = struct{}{}
				shown = append(shown, region)
			}
		}
	}

	var missing []string
	for _, localization := range versionLocs {
		locale := strings.TrimSpace(localization.Locale)
		key := languageKey(locale)
		if key == "" || binaryHasLanguage(have, key) || slices.Contains(missing, locale) {
			continue
		}
		missing = append(missing, locale)
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	slices.Sort(shown)

	binaryLanguages := "none"
	if len(shown) > 0 {
		binaryLanguages = strings.Join(shown, ", ")
	}
	noun := "localizations are in languages"
	if len(missing) == 1 {
		noun = "localization is in a language"
	}
	return []CheckResult{{
		ID:           CheckBinaryLanguagesMissing,
		Severity:     SeverityInfo,
		ResourceType: "appStoreVersion",
		ResourceID:   strings.TrimSpace(versionID),
		Message: fmt.Sprintf(
			"%d listing %s the binary has no .lproj folder for (%s); the App Store lists only the binary's languages: %s",
			len(missing), noun, strings.Join(missing, ", "), binaryLanguages,
		),
		Remediation: "The App Store builds its Languages list from the binary's .lproj folders, not from listing localizations or CFBundleLocalizations. If the app supports these languages, add a <language>.lproj folder for each to the app target (an InfoPlist.strings file is enough) and upload a new build",
	}}
}

// languageKey returns the comparison key of a locale or .lproj folder name:
// its lowercase language subtag, plus the script for Chinese. It returns ""
// for Base and empty names.
func languageKey(tag string) string {
	tag = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
	if tag == "" || tag == "base" {
		return ""
	}
	if language, ok := legacyLprojLanguages[tag]; ok {
		return language
	}
	subtags := strings.Split(tag, "-")
	switch subtags[0] {
	case "nb", "nn":
		// App Store Connect has one Norwegian locale, no.
		return "no"
	case "iw":
		return "he"
	case "zh":
		for _, subtag := range subtags[1:] {
			switch subtag {
			case "hans", "cn", "sg":
				return "zh-hans"
			case "hant", "tw", "hk", "mo":
				return "zh-hant"
			}
		}
		return "zh"
	}
	return subtags[0]
}

// binaryHasLanguage reports whether the binary's language keys cover key. A
// Chinese folder without a script covers either script, and either script
// covers a Chinese locale without one.
func binaryHasLanguage(have map[string]struct{}, key string) bool {
	if _, ok := have[key]; ok {
		return true
	}
	if key != "zh" && !strings.HasPrefix(key, "zh-") {
		return false
	}
	if _, ok := have["zh"]; ok {
		return true
	}
	if key != "zh" {
		return false
	}
	_, hans := have["zh-hans"]
	_, hant := have["zh-hant"]
	return hans || hant
}
