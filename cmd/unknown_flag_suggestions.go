package cmd

import (
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/suggest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// maxUnknownFlagSuggestions caps the `Try:` block. Three lines stay scannable
// and keep a wrong guess from burying the flag the caller wanted.
const maxUnknownFlagSuggestions = 3

// flagSynonyms maps a spelling operators actually type, in telemetry, to the
// canonical flag names that spelling means, in preference order. A target is
// only ever printed when the command being invoked really defines it, so an
// entry can list every canonical form the CLI uses for that concept.
var flagSynonyms = map[string][]string{
	"app":         {"bundle"},
	"app-id":      {"app", "id"},
	"asc-app-id":  {"app", "id"},
	"all":         {"paginate"},
	"app-info-id": {"info-id", "app-info"},
	"build":       {"build-id", "build-number"},
	"build-id":    {"build", "build-number"},
	"bundle":      {"bundle-id", "identifier"},
	"bundle-id":   {"bundle", "identifier"},
	"cursor":      {"next", "paginate"},
	"custom-page": {"custom-page-id"},
	"dir":         {"path", "output-dir"},
	"file":        {"ipa", "pkg", "path", "dir"},
	"group":       {"group-id"},
	"group-id":    {"group"},
	"id":          {"availability", "app"},
	"lang":        {"locale", "locales"},
	"language":    {"locale", "locales"},
	"notes":       {"whats-new"},
	"page-id":     {"custom-page-id"},
	"path":        {"file", "dir", "ipa"},
	"submission":  {"id"},
	"territories": {"territory"},
	"territory":   {"territories"},
	"timeout":     {"verify-timeout"},
	"version":     {"version-id", "app-store-version-id"},
	"version-id":  {"version", "app-store-version-id", "id"},

	"count":       {"limit"},
	"max":         {"limit"},
	"max-results": {"limit"},
	"order":       {"sort"},
	"page-size":   {"limit"},
	"per-page":    {"limit"},

	"app-store-version-id": {"version-id"},
	"in-app-purchase-id":   {"iap-id"},
}

// conditionalSynonym is a synonym target that is only right when the target's
// own help text agrees. `--output` is the format selector on most commands but
// a filesystem destination on a few, and only the latter can be what a caller
// meant by `--path`.
type conditionalSynonym struct {
	target string
	when   func(usage string) bool
}

// conditionalSynonyms holds the synonyms that depend on the target's help text.
var conditionalSynonyms = map[string][]conditionalSynonym{
	"path": {{target: "output", when: isPathValuedUsage}},
	"dir":  {{target: "output", when: isPathValuedUsage}},
	"file": {{target: "output", when: isPathValuedUsage}},
	"output-dir": {
		{target: "output", when: isPathValuedUsage},
		{target: "dir", when: isOutputDestinationUsage},
		{target: "path", when: isOutputDestinationUsage},
	},
	"output-file": {
		{target: "output", when: isPathValuedUsage},
		{target: "file", when: isOutputDestinationUsage},
		{target: "path", when: isOutputDestinationUsage},
	},
	"format": {{target: "output", when: func(usage string) bool { return !isPathValuedUsage(usage) }}},
	"output": {{target: "format", when: func(usage string) bool { return strings.Contains(strings.ToLower(usage), "output format") }}},
	"app":    {{target: "id", when: (&lazyregexp.Regexp{Expr: `(?i)\bapp IDs?\b`}).MatchString}},
	// Most `--app` flags also take a bundle ID.
	"bundle-id": {{target: "app", when: (&lazyregexp.Regexp{Expr: `(?i)\bbundle ID\b`}).MatchString}},
	"app-store-version-id": {
		{target: "version", when: (&lazyregexp.Regexp{Expr: `(?i)\bversion IDs?\b`}).MatchString},
	},
	// Subscriptions, Game Center and customer groups also use --group-id.
	"beta-group": {{target: "group", when: isBetaGroupUsage}, {target: "group-id", when: isBetaGroupUsage}},
	// builds info takes the filter only with --latest.
	"status": {{target: "processing-state", when: func(usage string) bool { return !strings.Contains(usage, "for --latest") }}},
	// Only a `--path` whose help names the artifact, never a metadata directory.
	"ipa": {{target: "path", when: (&lazyregexp.Regexp{Expr: `(?i)\bipa\b`}).MatchString}},
	"pkg": {{target: "path", when: (&lazyregexp.Regexp{Expr: `(?i)\bpkg\b`}).MatchString}},
}

var otherGroupUsagePattern = &lazyregexp.Regexp{Expr: `(?i)subscription group|game center|app[ -]group|storekit`}

// isBetaGroupUsage reports whether a group flag takes a TestFlight group. Some
// of those flags only say "Group ID", so the other kinds are ruled out.
func isBetaGroupUsage(usage string) bool {
	return !otherGroupUsagePattern.MatchString(usage)
}

// pathValuedUsagePattern matches help text that describes a filesystem
// destination, such as "Output CSV file path", "Path for the newly re-signed
// IPA", or "Output directory for signing files", and not a format selector such
// as "Output format: json, table, markdown".
var pathValuedUsagePattern = &lazyregexp.Regexp{Expr: `(?i)\b(paths?|directory|directories|folder|destination)\b`}

var outputDestinationUsagePattern = &lazyregexp.Regexp{Expr: `(?i)\b(output|write|save|export|destination)\b`}

func isOutputDestinationUsage(usage string) bool {
	if !outputDestinationUsagePattern.MatchString(usage) {
		return false
	}
	lower := strings.ToLower(usage)
	if strings.Contains(lower, "output format") {
		return false
	}
	return isPathValuedUsage(usage) || strings.Contains(lower, "file")
}

// isPathValuedUsage reports whether a flag's help text describes a filesystem
// destination rather than a value such as an output format.
func isPathValuedUsage(usage string) bool {
	return pathValuedUsagePattern.MatchString(usage)
}

// identifierFlagNouns names the resource words whose flag spellings operators
// most often invent (`--app` on a build-scoped command, for example). Only
// these open the selector fallback, so an ordinary typo still relies on the
// nearest-name ranking instead of a list of unrelated identifier flags.
var identifierFlagNouns = map[string]struct{}{
	"app": {}, "application": {}, "build": {}, "bundle": {}, "certificate": {},
	"device": {}, "experience": {}, "group": {}, "iap": {}, "item": {}, "key": {},
	"localization": {}, "page": {}, "product": {}, "profile": {}, "run": {}, "screenshot": {},
	"submission": {}, "subscription": {}, "tester": {}, "user": {},
	"version": {}, "workflow": {},
}

// identifierUsagePattern matches a flag whose help text names an identifier as
// a word of its own, such as "Build ID" or "Filter by profile ID(s)". Those
// flags are the selectors a caller was reaching for when they invented an
// identifier flag. Underscored and angle-bracketed spellings are excluded so a
// filename template such as "AuthKey_<KEY_ID>.p8" does not read as a selector.
var identifierUsagePattern = &lazyregexp.Regexp{Expr: `(^|[^A-Za-z_<])IDs?([^A-Za-z_>]|$)`}

// guidanceFlagPattern extracts the long-form flags a removed-alias message
// already names, so the `Try:` block never repeats them.
var guidanceFlagPattern = &lazyregexp.Regexp{Expr: `--([a-z][a-z0-9-]*)`}

type unknownFlagSuggestionOptions struct {
	// allowSelectorFallback permits the identifier-selector tier. It stays off
	// for removed aliases, whose message already names the replacement.
	allowSelectorFallback bool
	// exclude lists flag names, without leading dashes, that the surrounding
	// diagnostic already printed.
	exclude []string
	// passed lists flags already on the command line; the selector tier never
	// suggests one of them.
	passed []string
}

// unknownFlagSuggestions ranks up to maxUnknownFlagSuggestions defined flags of
// one command for an unknown flag spelling. Tiers, highest first:
//
//  1. curated synonyms for that spelling, including the ones that depend on the
//     target's help text;
//  2. nearest defined flag name by prefix and edit distance (suggest.Flags);
//  3. when the spelling is an invented identifier and nothing above matched,
//     the command's own identifier selectors.
//
// Every returned name is defined on the provided flag set, so a suggestion can
// never name a flag the command does not accept.
func unknownFlagSuggestions(flags *flag.FlagSet, flagName string, options unknownFlagSuggestionOptions) []string {
	name := strings.ToLower(strings.TrimLeft(strings.TrimSpace(flagName), "-"))
	if flags == nil || name == "" {
		return nil
	}

	candidates := suggestibleFlags(flags)
	if len(candidates) == 0 {
		return nil
	}

	defined := make(map[string]string, len(candidates))
	names := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if !answersUnknownFlag(name, candidate) {
			continue
		}
		defined[candidate.Name] = candidate.Usage
		names = append(names, candidate.Name)
	}

	skip := map[string]struct{}{name: {}}
	for _, excluded := range options.exclude {
		skip[strings.ToLower(strings.TrimLeft(strings.TrimSpace(excluded), "-"))] = struct{}{}
	}

	suggestions := make([]string, 0, maxUnknownFlagSuggestions)
	add := func(candidate string) {
		if len(suggestions) >= maxUnknownFlagSuggestions {
			return
		}
		if _, skipped := skip[candidate]; skipped {
			return
		}
		if _, ok := defined[candidate]; !ok {
			return
		}
		skip[candidate] = struct{}{}
		suggestions = append(suggestions, candidate)
	}

	for _, synonym := range flagSynonyms[name] {
		add(synonym)
	}
	rejected := map[string]struct{}{}
	for _, conditional := range conditionalSynonyms[name] {
		usage, ok := defined[conditional.target]
		if !ok {
			continue
		}
		if conditional.when(usage) {
			add(conditional.target)
		} else {
			rejected[conditional.target] = struct{}{}
		}
	}
	if name == "id" {
		// Every identifier flag's name ends in `id`. The ones that name the
		// caller answer `--id` only when nothing names a resource.
		resources := slices.DeleteFunc(slices.Clone(names), func(candidate string) bool {
			_, ok := authIdentityFlags[candidate]
			return ok
		})
		if len(suggestions) > 0 || len(suggest.Flags(name, resources)) > 0 {
			names = resources
		}
	}
	for _, nearest := range suggest.Flags(name, names) {
		if _, ok := rejected[nearest]; !ok {
			add(nearest)
		}
	}
	if len(suggestions) == 0 && options.allowSelectorFallback {
		// add drops a selector that takes another resource's ID.
		if selector := identifierSelectorFlag(name, candidates); selector != "" && !slices.Contains(options.passed, selector) {
			add(selector)
		}
	}
	return suggestions
}

func isSparseFieldFlag(name string) bool {
	return name == "fields" || strings.HasSuffix(name, "-fields")
}

// answersUnknownFlag reports whether candidate can hold the kind of value the
// unknown spelling name asks for. Sparse-field flags answer only sparse-field
// spellings, and a flag that takes one resource's ID never answers a spelling
// that names another resource: an app ID is not a grace period ID.
func answersUnknownFlag(name string, candidate *flag.Flag) bool {
	asksForFields := strings.HasSuffix(name, "fields") || suggest.Distance(name[strings.LastIndexByte(name, '-')+1:], "fields") <= 1
	if asksForFields || isSparseFieldFlag(candidate.Name) {
		return asksForFields && isSparseFieldFlag(candidate.Name)
	}
	if name == "id" || !isInventedIdentifierFlag(name) {
		return true
	}
	if !isInventedIdentifierFlag(candidate.Name) && !isIdentifierSelectorFlag(candidate.Name, candidate.Usage) {
		return true
	}
	resource, candidateResource := identifierResource(name), identifierResource(candidate.Name)
	if resource == candidateResource || strings.HasSuffix(resource, "-"+candidateResource) || strings.HasSuffix(candidateResource, "-"+resource) {
		return true
	}
	noun := resource[strings.LastIndexByte(resource, '-')+1:]
	for _, match := range usageIDNounPattern.FindAllStringSubmatch(candidate.Usage, -1) {
		usageNoun := strings.ToLower(match[1])
		if usageNoun == noun || slices.Contains(identifierNounUsageWords[noun], usageNoun) || slices.Contains(identifierNounUsageWords[resource], usageNoun) {
			return true
		}
	}
	_, known := identifierFlagNouns[noun]
	return !known && suggest.Distance(name, candidate.Name) <= maxIdentifierTypoDistance
}

// maxIdentifierTypoDistance is how far a misspelled identifier flag
// (`--versio-id`) may sit from the flag it meant.
const maxIdentifierTypoDistance = 2

// usageIDNounPattern reads the resource out of an ID flag's help text: the
// `period` of "Subscription grace period ID".
var usageIDNounPattern = &lazyregexp.Regexp{Expr: `(?i)(in-app purchase|[a-z]+)(?: resource)? IDs?\b`}

// identifierNounUsageWords lists the words help text uses for a resource that
// flag names spell differently.
var identifierNounUsageWords = map[string][]string{
	"application":     {"app"},
	"iap":             {"in-app purchase"},
	"image":           {"asset"},
	"in-app-purchase": {"in-app purchase"},
	"invite":          {"invitation"},
	"repo":            {"repository"},
	"user":            {"recipient"},
	"video":           {"asset"},
}

// identifierResource names the resource an identifier flag selects: `app` for
// `--app` and `--app-id`.
func identifierResource(name string) string {
	return strings.TrimSuffix(strings.TrimSuffix(name, "-ids"), "-id")
}

// suggestibleFlags lists the flags a suggestion may name: visible in help and
// not deprecated.
func suggestibleFlags(flags *flag.FlagSet) []*flag.Flag {
	visible := shared.VisibleHelpFlags(flags)
	suggestible := make([]*flag.Flag, 0, len(visible))
	for _, item := range visible {
		if item == nil || isDeprecatedFlagHelp(item.Usage) {
			continue
		}
		suggestible = append(suggestible, item)
	}
	return suggestible
}

func isFilterFlagName(flagName string) bool {
	name := strings.TrimLeft(strings.TrimSpace(flagName), "-")
	if idx := strings.IndexByte(name, '='); idx >= 0 {
		name = name[:idx]
	}
	return name == "filter" || strings.HasPrefix(name, "filter[")
}

func isCommandFilterFlag(item *flag.Flag) bool {
	if item == nil {
		return false
	}
	usage := strings.ToLower(strings.TrimSpace(item.Usage))
	if strings.HasPrefix(usage, "filter by") {
		return true
	}
	return item.Name == "exclude-expired" && strings.HasPrefix(usage, "exclude expired")
}

func filterFlagsHint(flags *flag.FlagSet, commandName, flagName string) string {
	if flags == nil || commandName == "" || !isFilterFlagName(flagName) {
		return ""
	}
	var filterFlags []string
	for _, item := range suggestibleFlags(flags) {
		if isCommandFilterFlag(item) {
			filterFlags = append(filterFlags, item.Name)
		}
	}
	if len(filterFlags) == 0 {
		return ""
	}
	return commandName + " has no --filter flag. Filter directly with: --" + strings.Join(filterFlags, ", --") + "."
}

// identifierSelectorFlag answers an invented identifier spelling with the one
// flag that names the resource the command acts on, and only when that flag is
// the command's only required input. `asc builds groups list --app` has no near
// name, but the command selects its resource one way only, with `--build-id`.
// A command that takes several required inputs is left alone: guessing which
// one the caller meant would be worse than the plain unknown-flag error.
func identifierSelectorFlag(name string, candidates []*flag.Flag) string {
	if !isInventedIdentifierFlag(name) {
		return ""
	}

	selector := ""
	selectors := 0
	otherRequired := 0
	for _, candidate := range candidates {
		switch {
		case isIdentifierSelectorFlag(candidate.Name, candidate.Usage):
			selector = candidate.Name
			selectors++
		case isRequiredInputFlag(candidate.Usage):
			otherRequired++
		}
	}
	if selectors != 1 || otherRequired > 0 {
		return ""
	}
	return selector
}

// isRequiredInputFlag reports whether a flag's help text marks it required.
// Such a flag is an input the caller must name, so a command that has one
// besides its selector is ambiguous enough to leave without a suggestion.
func isRequiredInputFlag(usage string) bool {
	return strings.Contains(strings.ToLower(usage), "(required")
}

// isInventedIdentifierFlag reports whether a spelling reads as a resource
// selector: an `id` form, or a bare resource noun such as `app` or `group`.
func isInventedIdentifierFlag(name string) bool {
	if name == "id" || strings.HasSuffix(name, "-id") || strings.HasSuffix(name, "-ids") {
		return true
	}
	_, ok := identifierFlagNouns[name]
	return ok
}

// authIdentityFlags name the account, team, and credential identifiers most
// commands inherit. They identify who is calling, never which resource the
// command acts on, so they can never answer an invented resource flag.
var authIdentityFlags = map[string]struct{}{
	"apple-id": {}, "developer-team": {}, "issuer-id": {}, "key-id": {},
	"private-key-id": {}, "provider-id": {}, "public-provider-id": {},
	"team-id": {}, "two-factor-phone-id": {},
}

// isIdentifierSelectorFlag reports whether a defined flag selects the resource a
// command acts on. Sparse-field, include, and paging flags mention identifiers
// in passing without ever selecting one, and credential identifiers name the
// caller rather than the resource, so both are excluded by name.
func isIdentifierSelectorFlag(name, usage string) bool {
	if _, ok := authIdentityFlags[name]; ok {
		return false
	}
	switch {
	case name == "fields", strings.HasSuffix(name, "-fields"),
		name == "include", strings.HasSuffix(name, "-include"),
		name == "limit", strings.HasSuffix(name, "-limit"), strings.HasPrefix(name, "limit-"),
		name == "sort", name == "next", name == "output", name == "filter":
		return false
	// A filesystem destination names where output goes, never which resource
	// the command acts on.
	case name == "dir", strings.HasSuffix(name, "-dir"),
		name == "path", strings.HasSuffix(name, "-path"),
		name == "file", strings.HasSuffix(name, "-file"):
		return false
	}
	lowered := strings.ToLower(usage)
	if strings.HasPrefix(lowered, "sparse fields") || strings.Contains(lowered, "fields to include") {
		return false
	}
	return identifierUsagePattern.MatchString(usage)
}

// printFlagSuggestions writes the `Try:` block for the ranked suggestions, and
// writes nothing when there are none.
func printFlagSuggestions(w io.Writer, suggestions []string) {
	if len(suggestions) == 0 {
		return
	}
	fmt.Fprintln(w, "Try:")
	for _, suggestion := range suggestions {
		fmt.Fprintf(w, "  --%s\n", shared.SanitizeTerminal(suggestion))
	}
}

// removedFlagGuidanceSuggestions ranks the flags to print after a removed-alias
// message. A rule that names a replacement has already answered the caller, and
// a generic guess after it could only contradict that answer, so only a
// note-only rule - one with no flag to type instead - gets suggestions.
func removedFlagGuidanceSuggestions(rule removedFlagRule, flags *flag.FlagSet, flagName string) []string {
	if rule.replacement != "" {
		return nil
	}
	return unknownFlagSuggestions(flags, flagName, unknownFlagSuggestionOptions{
		exclude: guidanceFlagNames(rule),
	})
}

// guidanceFlagNames lists the long-form flags a removed-alias message already
// names in its guidance clause.
func guidanceFlagNames(rule removedFlagRule) []string {
	guidance := rule.replacement + " " + rule.note
	matches := guidanceFlagPattern.FindAllStringSubmatch(guidance, -1)
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match[1])
	}
	return names
}

// filterSuggestion answers the App Store Connect REST filter spellings callers
// guess (`--filter[app]=X`, `--filter app:X`, `--filter "app=X,version=7"`) by
// naming the command with the flags those filter keys map to on it. It does
// not run the command: --filter is not a flag asc maps.
//
// A key maps only to a flag of exactly that name (in any case, camelCase read
// as kebab-case) that selects the app or filters results. Values are printed only
// when every key mapped and every value was read whole; otherwise the mapped
// flags are named with placeholders, so a suggestion never carries a value the
// caller did not give that exact key. When no key maps, the usual unknown-flag
// answer applies. A key that means a different thing to Apple than to the flag
// of the same name (ambiguousFilterKeyNote) never carries a value, and its note
// is returned for the caller to print unless the filter already names the
// flag the note points to. The command's own flags the caller passed around
// the filter stay in place, unless a filter key already names them. A command
// that may write is not spelled out (filterSuggestionNeedsCaller): only the
// mapped flags are named, so a copied suggestion never confirms anything.
func filterSuggestion(analysis invocationAnalysis, commandName string, args []string) (string, string, []string, bool) {
	command := analysis.command
	if command == nil || command.FlagSet == nil {
		return "", "", nil, false
	}
	index := analysis.unknownIndex
	if index < 0 || index >= len(args) || !hasValidFlagPrefix(args[index]) {
		return "", "", nil, false
	}
	pairs, exact, ok := readFilterArgs(args[index:])
	if !ok {
		return "", "", nil, false
	}

	flags := make([]string, 0, len(pairs))
	values := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		name, mapped := filterKeyFlag(command.FlagSet, pair.key)
		if !mapped {
			exact = false
			continue
		}
		if slices.Contains(flags, name) {
			exact = false
			continue
		}
		quoted, quotable := "", isExactFilterValue(pair.value)
		if quotable {
			quoted, quotable = shared.ShellQuote(pair.value)
		}
		if !quotable {
			exact = false
		}
		flags = append(flags, name)
		values = append(values, quoted)
	}
	if len(flags) == 0 {
		return "", "", nil, false
	}

	var suggestion, safeSuggestion strings.Builder
	var notes []string
	// Copying a whole command would run it, so only a command that is safe to
	// run as suggested is spelled out.
	complete := !filterSuggestionNeedsCaller(commandName, args)
	if complete {
		suggestion.WriteString(commandName)
		safeSuggestion.WriteString(commandName)
		writeCallerFlags(&suggestion, &safeSuggestion, command.FlagSet, args[:index], flags)
	}
	for i, name := range flags {
		value := values[i]
		note, meant, ambiguous := ambiguousFilterKeyNote(command.FlagSet, name)
		if ambiguous && !slices.Contains(flags, meant) {
			notes = append(notes, note)
		}
		if !exact || ambiguous {
			value = filterFlagPlaceholder(name)
		}
		suggestion.WriteString(" --" + name + " " + value)
		safeSuggestion.WriteString(" --" + name + " " + filterFlagPlaceholder(name))
	}
	if complete {
		writeCallerFlags(&suggestion, &safeSuggestion, command.FlagSet, args[index:], flags)
	}
	return strings.TrimSpace(suggestion.String()), strings.TrimSpace(safeSuggestion.String()), notes, true
}

// filterSuggestionNeedsCaller reports whether a filter suggestion may name only
// the mapped flags: the command is not a plain read, or the caller limited the
// run with a root flag the suggestion would leave out.
func filterSuggestionNeedsCaller(commandName string, args []string) bool {
	switch commandName[strings.LastIndexByte(commandName, ' ')+1:] {
	case "list", "count", "view":
	default:
		return true
	}
	passed := passedFlagNames(args)
	return slices.Contains(passed, "read-only") || slices.Contains(passed, rootProfileFlagName)
}

// writeCallerFlags appends the flags in args that the command defines, except
// those in skip. The suggestion carries the caller's values; the safe
// suggestion names each value with a placeholder.
func writeCallerFlags(suggestion, safeSuggestion *strings.Builder, flags *flag.FlagSet, args []string, skip []string) {
	for i := 0; i < len(args); {
		if args[i] == "--" {
			break
		}
		start := i
		next, consumed := consumeFlagToken(flags, args[i], args, i)
		if !consumed {
			i++
			continue
		}
		i = next
		name, value, hasInlineValue := strings.Cut(strings.TrimLeft(args[start], "-"), "=")
		item := flags.Lookup(name)
		if item == nil || slices.Contains(skip, name) {
			continue
		}
		if isBoolFlag(item) {
			if hasInlineValue {
				if _, err := strconv.ParseBool(value); err != nil {
					continue
				}
				name += "=" + value
			} else if i < len(args) {
				if _, err := strconv.ParseBool(args[i]); err == nil {
					name += "=" + args[i]
					i++
				}
			}
			suggestion.WriteString(" --" + name)
			safeSuggestion.WriteString(" --" + name)
			continue
		}
		if !hasInlineValue && next == start+2 {
			value = args[start+1]
		}
		quoted, ok := shared.ShellQuote(value)
		if !ok || value == "" || isSecretFlagName(name) {
			quoted = filterFlagPlaceholder(name)
		}
		suggestion.WriteString(" --" + name + " " + quoted)
		safeSuggestion.WriteString(" --" + name + " " + filterFlagPlaceholder(name))
	}
}

// ambiguousFilterKeyNote reports a mapped flag whose filter key means
// something else to Apple on this command, with the note that says so and the
// flag the note points to. On /v1/builds, filter[version] is the build number
// (CFBundleVersion), while a command that filters builds by both --version and
// --build-number takes the marketing version in --version, so a value given
// for `version` could belong to either flag.
func ambiguousFilterKeyNote(flags *flag.FlagSet, name string) (note, meant string, ambiguous bool) {
	if name != "version" {
		return "", "", false
	}
	buildNumber, filtersBuilds := filterKeyFlag(flags, "buildNumber")
	if !filtersBuilds {
		return "", "", false
	}
	return "Apple's filter[version] on builds is the build number; for that, use --" + buildNumber + " BUILD_NUMBER.", buildNumber, true
}

// filterPair is one key and value read from a filter expression.
type filterPair struct {
	key   string
	value string
}

// readFilterArgs reads the filter arguments starting at args[0], which must be
// one. It returns every key and value it could read, whether every piece was
// read as a key and value, and false when args[0] is not a filter argument.
// Arguments that are not filters are skipped.
func readFilterArgs(args []string) ([]filterPair, bool, bool) {
	var pairs []filterPair
	exact := true
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if !strings.HasPrefix(args[i], "-") {
			continue
		}
		name, value, hasInlineValue := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		key, bracketed := filterBracketKey(name)
		if !bracketed && !strings.EqualFold(name, "filter") {
			if i == 0 {
				return nil, false, false
			}
			continue
		}
		if !hasInlineValue {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				value = args[i]
				if !bracketed && filterKeyPattern.MatchString(value) && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i++
					pairs = append(pairs, filterPair{key: value, value: strings.TrimSpace(args[i])})
					continue
				}
			} else {
				value = ""
			}
		}
		if bracketed {
			pairs = append(pairs, filterPair{key: key, value: strings.TrimSpace(value)})
			continue
		}
		expressionPairs, expressionExact := readFilterExpression(value)
		pairs = append(pairs, expressionPairs...)
		exact = exact && expressionExact
	}
	return pairs, exact, true
}

// readFilterExpression splits `app=X,version=7`, `app:X&version:7`, or
// `filter[app]=X&filter[version]=7` into its keys and values, and reports
// whether every piece had a key and a separator.
func readFilterExpression(expression string) ([]filterPair, bool) {
	pieces := strings.FieldsFunc(expression, func(r rune) bool { return r == ',' || r == '&' })
	pairs := make([]filterPair, 0, len(pieces))
	exact := len(pieces) > 0
	for _, piece := range pieces {
		separator := strings.IndexAny(piece, ":=")
		if separator <= 0 {
			exact = false
			continue
		}
		key := strings.TrimSpace(piece[:separator])
		if bracketKey, bracketed := filterBracketKey(key); bracketed {
			key = bracketKey
		}
		pairs = append(pairs, filterPair{key: key, value: strings.TrimSpace(piece[separator+1:])})
	}
	return pairs, exact
}

// filterBracketKey reads the key out of `filter[key]`.
func filterBracketKey(name string) (string, bool) {
	lowered := strings.ToLower(name)
	if !strings.HasPrefix(lowered, "filter[") || !strings.HasSuffix(lowered, "]") {
		return "", false
	}
	return strings.TrimSpace(name[len("filter[") : len(name)-1]), true
}

// filterKeyPattern matches a filter key that can name a flag: a camelCase or
// kebab-case word, never a dotted relationship path such as
// `preReleaseVersion.version`.
var filterKeyPattern = &lazyregexp.Regexp{Expr: `^[A-Za-z][A-Za-z0-9-]*$`}

// filterKeyFlag names the flag a filter key maps to exactly on a command: the
// flag spelled like the key, whatever its case and with or without hyphens
// (`processingState`, `PROCESSINGSTATE` and `processing-state` all name
// --processing-state), that selects the app or whose help says it filters. A
// value-less boolean flag never maps.
func filterKeyFlag(flags *flag.FlagSet, key string) (string, bool) {
	if !filterKeyPattern.MatchString(key) {
		return "", false
	}
	if flagName, ok := filterKeyAliases[strings.ToLower(key)]; ok {
		key = flagName
	}
	spelling := func(name string) string { return strings.ToLower(strings.ReplaceAll(name, "-", "")) }
	for _, candidate := range suggestibleFlags(flags) {
		if spelling(candidate.Name) != spelling(key) || isBoolFlag(candidate) {
			continue
		}
		if candidate.Name == "app" || strings.HasPrefix(strings.ToLower(candidate.Usage), "filter by") {
			return candidate.Name, true
		}
	}
	return "", false
}

// filterKeyAliases maps the Apple filter keys whose attribute name differs from
// the asc flag that filters by it, such as filter[versionString] on
// /v1/apps/{id}/appStoreVersions, which `asc versions list` takes as --version.
var filterKeyAliases = map[string]string{
	"versionstring": "version",
	"appstorestate": "state",
}

// isExactFilterValue reports whether a value was read whole: present, and not
// holding a list or another key and value.
func isExactFilterValue(value string) bool {
	return value != "" && !strings.ContainsAny(value, ",&=:[]")
}

// filterFlagPlaceholder names the value a flag takes, as in `--app APP_ID`.
// isSecretFlagName reports a flag whose value must not be echoed back in a
// suggestion, which agents and CI logs keep.
func isSecretFlagName(name string) bool {
	for _, part := range []string{"password", "secret", "token", "private-key", "api-key", "key-json"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	return false
}

func filterFlagPlaceholder(name string) string {
	if name == "app" {
		return "APP_ID"
	}
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}
