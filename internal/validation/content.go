package validation

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

var placeholderPhrases = []string{
	"lorem ipsum dolor sit amet",
}

// These markers are case-sensitive because their lowercase spellings can be
// ordinary product vocabulary, especially "todo" applications.
var placeholderMarkers = []string{"TODO", "TBD", "FIXME"}

// Lowercase "android" is a robot in fiction, so outside keywords only the
// capitalized platform name is matched.
var otherPlatformMarkers = []string{"Android", "ANDROID"}

var otherPlatformPhrases = []string{
	"google play",
	"play store",
	"galaxy store",
	"amazon appstore",
	"amazon app store",
	"appgallery",
	"windows phone",
}

// Bare "beta" is excluded: beta blockers, beta waves, and portfolio beta are
// legitimate product vocabulary.
var unfinishedFeaturePhrases = []string{
	"coming soon",
	"pre-release",
	"prerelease",
	"beta version",
	"beta build",
	"beta release",
	"public beta",
	"open beta",
	"closed beta",
}

var testWordPhrases = []string{
	"test build",
	"test version",
	"debug build",
	"debug version",
	"demo build",
	"demo version",
	"for testing purposes",
	"for testing only",
}

type contentRule struct {
	id       string
	severity Severity
	patterns []*regexp.Regexp
	// keywordPatterns replace patterns for the comma-separated keywords field.
	keywordPatterns []*regexp.Regexp
	message         string
	remediation     string
}

var contentRules = sync.OnceValue(func() []contentRule {
	return []contentRule{
		{
			id:          "content.placeholder_text",
			severity:    SeverityWarning,
			patterns:    []*regexp.Regexp{contentPhrasePattern(placeholderPhrases), contentMarkerPattern(placeholderMarkers)},
			message:     "%s contains placeholder text (%s)",
			remediation: "Replace the placeholder copy with the final listing text",
		},
		{
			id:              "content.other_platforms",
			severity:        SeverityWarning,
			patterns:        []*regexp.Regexp{contentMarkerPattern(otherPlatformMarkers), contentPhrasePattern(otherPlatformPhrases)},
			keywordPatterns: []*regexp.Regexp{contentPhrasePattern(append([]string{"android"}, otherPlatformPhrases...))},
			message:         "%s mentions another mobile platform or app store (%s)",
			remediation:     "Remove names of other mobile platforms and app marketplaces from App Store metadata",
		},
		{
			id:          "content.unfinished_features",
			severity:    SeverityInfo,
			patterns:    []*regexp.Regexp{contentPhrasePattern(unfinishedFeaturePhrases)},
			message:     "%s describes unfinished or pre-release functionality (%s)",
			remediation: "Describe only what this build already does; keep beta and roadmap wording out of App Store metadata",
		},
		{
			id:          "content.test_words",
			severity:    SeverityWarning,
			patterns:    []*regexp.Regexp{contentPhrasePattern(testWordPhrases)},
			message:     "%s describes the app as a test, debug, or demo build (%s)",
			remediation: "Remove test, debug, and demo wording from App Store metadata; use TestFlight test information instead",
		},
	}
})

type contentField struct {
	field        string
	label        string
	value        string
	locale       string
	resourceType string
	resourceID   string
}

type contentMatch struct {
	start int
	end   int
}

// LocalizationContentChecks returns the content findings for localized text.
func LocalizationContentChecks(versionLocs []VersionLocalization, appInfoLocs []AppInfoLocalization) []CheckResult {
	return contentChecks(versionLocs, appInfoLocs)
}

func contentChecks(versionLocs []VersionLocalization, appInfoLocs []AppInfoLocalization) []CheckResult {
	fields := make([]contentField, 0, len(versionLocs)*4+len(appInfoLocs)*2)

	for _, loc := range versionLocs {
		base := contentField{locale: loc.Locale, resourceType: "appStoreVersionLocalization", resourceID: loc.ID}
		fields = append(
			fields,
			contentFieldWith(base, "description", "description", loc.Description),
			contentFieldWith(base, "keywords", "keywords", loc.Keywords),
			contentFieldWith(base, "whatsNew", "what's new", loc.WhatsNew),
			contentFieldWith(base, "promotionalText", "promotional text", loc.PromotionalText),
		)
	}

	for _, loc := range appInfoLocs {
		base := contentField{locale: loc.Locale, resourceType: "appInfoLocalization", resourceID: loc.ID}
		fields = append(
			fields,
			contentFieldWith(base, "name", "name", loc.Name),
			contentFieldWith(base, "subtitle", "subtitle", loc.Subtitle),
		)
	}

	var checks []CheckResult
	for _, field := range fields {
		if strings.TrimSpace(field.value) == "" {
			continue
		}
		for _, rule := range contentRules() {
			patterns := rule.patterns
			if field.field == "keywords" && rule.keywordPatterns != nil {
				patterns = rule.keywordPatterns
			}
			matches := findContentMatches(field.value, field.locale, patterns)
			if len(matches) == 0 {
				continue
			}
			checks = append(checks, CheckResult{
				ID:           rule.id,
				Severity:     rule.severity,
				Locale:       field.locale,
				Field:        field.field,
				ResourceType: field.resourceType,
				ResourceID:   field.resourceID,
				Message:      fmt.Sprintf(rule.message, field.label, quoteContentMatches(matches)),
				Remediation:  rule.remediation,
			})
		}
	}

	return checks
}

func contentFieldWith(base contentField, field string, label string, value string) contentField {
	base.field = field
	base.label = label
	base.value = value
	return base
}

// findContentMatches returns distinct normalized phrases in source order.
func findContentMatches(value, locale string, patterns []*regexp.Regexp) []string {
	ranges := make([]contentMatch, 0, 2)
	for _, pattern := range patterns {
		for _, location := range pattern.FindAllStringIndex(value, -1) {
			if !hasContentTokenBoundaries(value, location[0], location[1]) {
				continue
			}
			ranges = append(ranges, contentMatch{start: location[0], end: location[1]})
		}
	}
	sort.SliceStable(ranges, func(i, j int) bool {
		if ranges[i].start != ranges[j].start {
			return ranges[i].start < ranges[j].start
		}
		return ranges[i].end > ranges[j].end
	})

	seen := make(map[string]struct{})
	matches := make([]string, 0, len(ranges))
	for _, location := range ranges {
		phrase := strings.Join(strings.Fields(value[location.start:location.end]), " ")
		if !shouldReportContentMatch(value, locale, location, phrase) {
			continue
		}
		key := strings.ToLower(phrase)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		matches = append(matches, phrase)
	}
	return matches
}

// shouldReportContentMatch requires marker punctuation for TODO because the
// same uppercase word is ordinary localized copy and can be a product name.
// TBD and FIXME remain unambiguous standalone markers. In Spanish and
// Portuguese, TODO that ends an all-capitals clause is the word for
// "everything", as in "ORGANIZA TODO: tareas y notas".
func shouldReportContentMatch(value, locale string, location contentMatch, phrase string) bool {
	if phrase != "TODO" {
		return true
	}
	end := location.end
	for end < len(value) {
		runeValue, size := utf8.DecodeRuneInString(value[end:])
		if unicode.IsSpace(runeValue) {
			end += size
			continue
		}
		return strings.ContainsRune(":\uff1a-\u2013\u2014", runeValue) && !endsUppercaseTodoClause(value[:location.start], locale)
	}
	return false
}

// endsUppercaseTodoClause reports whether TODO after before continues an
// all-capitals Spanish or Portuguese clause on the same line.
func endsUppercaseTodoClause(before, locale string) bool {
	if !strings.HasPrefix(locale, "es") && !strings.HasPrefix(locale, "pt") {
		return false
	}
	if index := strings.LastIndexAny(before, "\n\r\v\f\u0085\u2028\u2029.,:;!?\u00a1\u00bf\uff1a\u2013\u2014"); index >= 0 {
		_, size := utf8.DecodeRuneInString(before[index:])
		before = before[index+size:]
	}
	words := strings.Fields(before)
	return len(words) > 0 && strings.IndexFunc(before, unicode.IsLower) < 0 &&
		strings.IndexFunc(words[len(words)-1], func(r rune) bool { return !unicode.IsUpper(r) && !unicode.IsMark(r) }) < 0
}

func quoteContentMatches(matches []string) string {
	quoted := make([]string, 0, len(matches))
	for _, match := range matches {
		quoted = append(quoted, fmt.Sprintf("%q", match))
	}
	return strings.Join(quoted, ", ")
}

func contentPhrasePattern(phrases []string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:` + contentAlternation(phrases) + `)`)
}

func contentMarkerPattern(markers []string) *regexp.Regexp {
	return regexp.MustCompile(`(?:` + contentAlternation(markers) + `)`)
}

func hasContentTokenBoundaries(value string, start, end int) bool {
	if start > 0 {
		previous, _ := utf8.DecodeLastRuneInString(value[:start])
		if isContentTokenRune(previous) {
			return false
		}
	}
	if end < len(value) {
		next, _ := utf8.DecodeRuneInString(value[end:])
		if isContentTokenRune(next) {
			return false
		}
	}
	return true
}

func isContentTokenRune(value rune) bool {
	return value == '_' || unicode.IsLetter(value) || unicode.IsNumber(value) || unicode.IsMark(value)
}

func contentAlternation(phrases []string) string {
	ordered := append([]string(nil), phrases...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return len(ordered[i]) > len(ordered[j])
	})

	parts := make([]string, 0, len(ordered))
	for _, phrase := range ordered {
		words := strings.Fields(phrase)
		escaped := make([]string, 0, len(words))
		for _, word := range words {
			escaped = append(escaped, regexp.QuoteMeta(word))
		}
		parts = append(parts, strings.Join(escaped, `[\s\v\x{0085}\p{Z}]+`))
	}
	return strings.Join(parts, "|")
}
