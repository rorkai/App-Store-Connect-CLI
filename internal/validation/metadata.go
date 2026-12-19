package validation

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// MetadataLengthIssue describes one over-limit metadata field.
type MetadataLengthIssue struct {
	Field  string
	Length int
	Limit  int
	Unit   string
}

// Message reports the field's length, its limit, and how much to remove.
func (i MetadataLengthIssue) Message() string {
	verb := "is"
	if i.Field == "keywords" {
		verb = "are"
	}
	over := i.Length - i.Limit
	overUnit := i.Unit
	if over == 1 {
		overUnit = strings.TrimSuffix(overUnit, "s")
	}
	return fmt.Sprintf("%s %s %d %s; App Store Connect allows at most %d. Remove at least %d %s.", i.Field, verb, i.Length, i.Unit, i.Limit, over, overUnit)
}

// VersionLocalizationLengthIssues returns over-limit fields for one version localization.
func VersionLocalizationLengthIssues(loc VersionLocalization) []MetadataLengthIssue {
	return metadataLengthIssues([]metadataLengthField{
		{field: "description", value: loc.Description, limit: LimitDescription},
		{field: "keywords", value: loc.Keywords, limit: LimitKeywords, length: KeywordFieldLength, unit: keywordLengthUnit},
		{field: "whatsNew", value: loc.WhatsNew, limit: LimitWhatsNew},
		{field: "promotionalText", value: loc.PromotionalText, limit: LimitPromotionalText},
		{field: "marketingUrl", value: loc.MarketingURL, limit: LimitMarketingURL},
		{field: "supportUrl", value: loc.SupportURL, limit: LimitSupportURL},
	})
}

// AppInfoLocalizationLengthIssues returns over-limit fields for one app-info localization.
func AppInfoLocalizationLengthIssues(loc AppInfoLocalization) []MetadataLengthIssue {
	return metadataLengthIssues([]metadataLengthField{
		{field: "name", value: loc.Name, limit: LimitName},
		{field: "subtitle", value: loc.Subtitle, limit: LimitSubtitle},
		{field: "privacyPolicyUrl", value: loc.PrivacyPolicyURL, limit: LimitPrivacyPolicyURL},
		{field: "privacyChoicesUrl", value: loc.PrivacyChoicesURL, limit: LimitPrivacyChoicesURL},
	})
}

// MetadataMarkupIssue describes markup found in a plain-text metadata field.
type MetadataMarkupIssue struct {
	Field  string
	Markup string
}

// Message quotes the markup, shortened to markupQuoteLimit characters, and
// says what App Store Connect does with it.
func (i MetadataMarkupIssue) Message() string {
	markup := i.Markup
	if runes := []rune(markup); len(runes) > markupQuoteLimit {
		markup = string(runes[:markupQuoteLimit]) + "…"
	}
	if i.Field == "whatsNew" {
		return fmt.Sprintf("%s contains markup %q; App Store Connect refuses markup such as HTML tags there. Remove it.", MetadataFieldLabel(i.Field), markup)
	}
	return fmt.Sprintf("%s contains markup %q; App Store Connect Help says HTML isn't supported there.", MetadataFieldLabel(i.Field), markup)
}

const markupQuoteLimit = 80

// MetadataMarkupSeverity returns the severity for markup in a metadata field.
// App Store Connect refuses a whatsNew update with markup ("must not contain
// markup language (for example, HTML tags)"), so that is blocking. Apple's help
// only documents that the description doesn't support HTML, so it stays
// advisory.
func MetadataMarkupSeverity(field string) Severity {
	if field == "whatsNew" {
		return SeverityError
	}
	return SeverityWarning
}

// markupPattern matches candidate markup: an HTML comment, a declaration such
// as <!DOCTYPE html>, a closing tag, or an opening or self-closing tag of an
// HTML element, with or without name=value attributes. findMarkup then drops
// the candidates that read as prose or code.
//
// The rule:
//   - HTML comments, declarations and closing tags such as </b> are markup.
//   - A tag with name=value attributes, such as <a href="..."> or
//     <img src=x>, is markup.
//   - A bare tag of a multi-letter element, such as <br>, <br/> or <div>, is
//     markup.
//   - A bare tag of a single-letter element (a, b, i, p, q, s, u) is markup
//     only when the text also closes that element, as in <i>x</i>. Alone it
//     reads as a key or a type parameter: "Press <A> to jump", "Array<Q>".
//
// Angle brackets around other words, as in "Press <Enter>", "List<String>" or
// "<help@example.com>", and comparisons such as "a<b and b>c" are not markup.
var markupPattern = regexp.MustCompile(`(?i)<!--[\s\S]*?-->|<![a-z][^<>]*>|</(?:` + htmlElementAlternation + `)\s*>|<(?:` + htmlElementAlternation + `)(?:\s+[a-z][a-z0-9:-]*\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'<>=]+))+\s*/?>|<(` + htmlElementAlternation + `)\s*/?>`)

var htmlElementNames = []string{
	"a", "abbr", "b", "blockquote", "br", "center", "code", "del", "div", "em",
	"font", "h1", "h2", "h3", "h4", "h5", "h6", "hr", "i", "img", "ins", "li",
	"mark", "ol", "p", "pre", "q", "s", "small", "span", "strike", "strong",
	"sub", "sup", "table", "tbody", "td", "th", "thead", "tr", "u", "ul",
}

var htmlElementAlternation = strings.Join(htmlElementNames, "|")

// findMarkup returns the first markup in text under the markupPattern rule, or
// "" when there is none.
func findMarkup(text string) string {
	lower := strings.ToLower(text)
	for _, m := range markupPattern.FindAllStringSubmatchIndex(text, -1) {
		if m[2] >= 0 && m[3]-m[2] == 1 && !strings.Contains(lower, "</"+strings.ToLower(text[m[2]:m[3]])+">") {
			continue
		}
		return text[m[0]:m[1]]
	}
	return ""
}

// VersionLocalizationMarkupIssues returns the fields of one version
// localization that contain markup.
func VersionLocalizationMarkupIssues(loc VersionLocalization) []MetadataMarkupIssue {
	issues := make([]MetadataMarkupIssue, 0, 2)
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "description", value: loc.Description},
		{name: "whatsNew", value: loc.WhatsNew},
	} {
		if markup := findMarkup(field.value); markup != "" {
			issues = append(issues, MetadataMarkupIssue{Field: field.name, Markup: markup})
		}
	}
	return issues
}

// MetadataMinimumLengthIssue describes one metadata field that is too short to
// be real content.
type MetadataMinimumLengthIssue struct {
	Field   string
	Length  int
	Minimum int
}

// VersionLocalizationMinimumLengthIssues returns implausibly short fields for
// one version localization. Empty values are left to the required-field
// checks, which distinguish "unset" from "too short".
func VersionLocalizationMinimumLengthIssues(loc VersionLocalization) []MetadataMinimumLengthIssue {
	return metadataMinimumLengthIssues([]metadataMinimumLengthField{
		{field: "description", value: loc.Description, minimum: MinLengthDescription},
	})
}

// AppInfoLocalizationMinimumLengthIssues returns implausibly short fields for
// one app-info localization.
func AppInfoLocalizationMinimumLengthIssues(loc AppInfoLocalization) []MetadataMinimumLengthIssue {
	return metadataMinimumLengthIssues([]metadataMinimumLengthField{
		{field: "name", value: loc.Name, minimum: MinLengthName},
	})
}

type metadataMinimumLengthField struct {
	field   string
	value   string
	minimum int
}

func metadataMinimumLengthIssues(fields []metadataMinimumLengthField) []MetadataMinimumLengthIssue {
	issues := make([]MetadataMinimumLengthIssue, 0, len(fields))
	for _, field := range fields {
		value := strings.TrimSpace(field.value)
		if value == "" {
			continue
		}
		length := utf8.RuneCountInString(value)
		if length >= field.minimum {
			continue
		}
		issues = append(issues, MetadataMinimumLengthIssue{
			Field:   field.field,
			Length:  length,
			Minimum: field.minimum,
		})
	}
	return issues
}

// MetadataFieldLabel returns the operator-facing label for a metadata field.
func MetadataFieldLabel(field string) string {
	if label, ok := metadataFieldLabels[field]; ok {
		return label
	}
	return field
}

var metadataFieldLabels = map[string]string{
	"whatsNew":          "what's new",
	"promotionalText":   "promotional text",
	"marketingUrl":      "marketing URL",
	"supportUrl":        "support URL",
	"privacyPolicyUrl":  "privacy policy URL",
	"privacyChoicesUrl": "privacy choices URL",
}

// MetadataLengthSeverity returns the severity for an over-limit metadata
// field. URL limits are documented rather than schema-backed, so they stay
// advisory while the text limits Apple publishes per field remain blocking.
func MetadataLengthSeverity(field string) Severity {
	switch field {
	case "marketingUrl", "supportUrl", "privacyPolicyUrl", "privacyChoicesUrl":
		return SeverityWarning
	default:
		return SeverityError
	}
}

type metadataLengthField struct {
	field  string
	value  string
	limit  int
	length func(string) int
	unit   string
}

func metadataLengthIssues(fields []metadataLengthField) []MetadataLengthIssue {
	issues := make([]MetadataLengthIssue, 0, len(fields))
	for _, field := range fields {
		lengthFn := field.length
		if lengthFn == nil {
			lengthFn = utf8.RuneCountInString
		}
		length := lengthFn(field.value)
		if length <= field.limit {
			continue
		}
		unit := field.unit
		if unit == "" {
			unit = "characters"
		}
		issues = append(issues, MetadataLengthIssue{
			Field:  field.field,
			Length: length,
			Limit:  field.limit,
			Unit:   unit,
		})
	}
	return issues
}

func metadataLengthChecks(versionLocs []VersionLocalization, appInfoLocs []AppInfoLocalization) []CheckResult {
	var checks []CheckResult

	for _, loc := range versionLocs {
		for _, issue := range VersionLocalizationLengthIssues(loc) {
			id, ok := versionLengthCheckIDs[issue.Field]
			if !ok {
				continue
			}
			checks = append(checks, metadataLengthCheck(id, issue, loc.Locale, "appStoreVersionLocalization", loc.ID))
		}
	}

	for _, loc := range appInfoLocs {
		for _, issue := range AppInfoLocalizationLengthIssues(loc) {
			id, ok := appInfoLengthCheckIDs[issue.Field]
			if !ok {
				continue
			}
			checks = append(checks, metadataLengthCheck(id, issue, loc.Locale, "appInfoLocalization", loc.ID))
		}
	}

	return checks
}

var versionLengthCheckIDs = map[string]string{
	"description":     "metadata.length.description",
	"keywords":        "metadata.length.keywords",
	"whatsNew":        "metadata.length.whats_new",
	"promotionalText": "metadata.length.promotional_text",
	"marketingUrl":    "metadata.length.marketing_url",
	"supportUrl":      "metadata.length.support_url",
}

var appInfoLengthCheckIDs = map[string]string{
	"name":              "metadata.length.name",
	"subtitle":          "metadata.length.subtitle",
	"privacyPolicyUrl":  "metadata.length.privacy_policy_url",
	"privacyChoicesUrl": "metadata.length.privacy_choices_url",
}

func metadataLengthCheck(id string, issue MetadataLengthIssue, locale, resourceType, resourceID string) CheckResult {
	label := MetadataFieldLabel(issue.Field)
	labeled := issue
	labeled.Field = label

	return CheckResult{
		ID:           id,
		Severity:     MetadataLengthSeverity(issue.Field),
		Locale:       locale,
		Field:        issue.Field,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Message:      labeled.Message(),
		Remediation:  fmt.Sprintf("Shorten %s to %d %s or fewer", label, issue.Limit, issue.Unit),
	}
}
