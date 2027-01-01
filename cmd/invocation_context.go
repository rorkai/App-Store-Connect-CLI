package cmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/suggest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

type invocationAnalysis struct {
	command      *ffcli.Command
	shape        telemetry.InvocationShape
	unknownToken string
	unknownIndex int
	unknownFlag  bool
	// moreUnknownFlags names the other flags a leaf command does not define.
	moreUnknownFlags []string
	// afterEmpty is set when an empty argument comes before unknownToken.
	afterEmpty bool
}

type commandPathRecoveryRule struct {
	invalid     []string
	destination []string
	validate    func(*flag.FlagSet, map[string]struct{}) bool
}

var commonCommandPathRecoveryRules = []commandPathRecoveryRule{
	{
		invalid:     []string{"reviewsubmissions", "list"},
		destination: []string{"review", "submissions", "list"},
		validate:    validateReviewSubmissionsListRecovery,
	},
	{
		invalid:     []string{"testflight", "groups", "builds", "list"},
		destination: []string{"testflight", "groups", "list"},
		validate:    validateTestFlightGroupsListRecovery,
	},
}

func commonCommandPathRecoveryError(invalid string) error {
	return fmt.Errorf("unknown command `%s`", shared.SanitizeTerminal(invalid))
}

func analyzeInvocation(root *ffcli.Command, args []string) invocationAnalysis {
	current := root
	sawFlag, sawEmpty := false, false

	for i := 0; i < len(args); {
		token := args[i]
		if token == "" {
			sawEmpty = true
			i++
			continue
		}
		if token == "--" {
			if i+1 >= len(args) {
				return invocationAnalysis{command: current, shape: shapeForCommand(current, sawFlag)}
			}
			if sub := findDirectSubcommand(current, args[i+1]); sub != nil {
				current = sub
				i += 2
				continue
			}
			if len(current.Subcommands) > 0 {
				if current.Name == "snitch" {
					return invocationAnalysis{command: current, shape: telemetry.InvocationShapeLeaf}
				}
				return invocationAnalysis{
					command:      current,
					shape:        telemetry.InvocationShapeUnknownChild,
					unknownToken: args[i+1],
				}
			}
			return invocationAnalysis{command: current, shape: telemetry.InvocationShapeLeaf}
		}
		if sub := findDirectSubcommand(current, token); sub != nil {
			current = sub
			i++
			continue
		}
		if isHelpToken(token) {
			sawFlag = true
			i++
			continue
		}
		if strings.HasPrefix(token, "-") && token != "-" {
			next, consumed := consumeFlagToken(current.FlagSet, token, args, i)
			if consumed {
				sawFlag = true
				i = next
				continue
			}
			return invocationAnalysis{
				command:      current,
				shape:        shapeForCommand(current, true),
				unknownToken: token,
				unknownIndex: i,
				unknownFlag:  true,

				moreUnknownFlags: laterUnknownFlags(current, args, i),
			}
		}
		if len(current.Subcommands) > 0 {
			if current.Name == "snitch" {
				return invocationAnalysis{command: current, shape: telemetry.InvocationShapeLeaf}
			}
			return invocationAnalysis{
				command:      current,
				shape:        telemetry.InvocationShapeUnknownChild,
				unknownToken: token,
				afterEmpty:   sawEmpty,
			}
		}
		return invocationAnalysis{command: current, shape: telemetry.InvocationShapeLeaf}
	}

	return invocationAnalysis{command: current, shape: shapeForCommand(current, sawFlag)}
}

func shapeForCommand(command *ffcli.Command, sawFlag bool) telemetry.InvocationShape {
	if command == nil || len(command.Subcommands) == 0 {
		return telemetry.InvocationShapeLeaf
	}
	if sawFlag {
		return telemetry.InvocationShapeGroupWithFlags
	}
	return telemetry.InvocationShapeBareGroup
}

func shouldRenderConciseUnknownChild(root *ffcli.Command, analysis invocationAnalysis, commandName string) bool {
	if analysis.shape != telemetry.InvocationShapeUnknownChild || analysis.command == nil {
		return false
	}
	return analysis.command == root || !preservesLegacyChild(analysis, commandName)
}

func printConciseUnknownCommand(stderr io.Writer, analysis invocationAnalysis, commandName string, suggestions []string) string {
	fmt.Fprintf(stderr, "Error: %s\n", unknownCommandError(analysis, commandName))
	note := unknownChildNote(commandName, analysis.unknownToken)
	if note != "" {
		fmt.Fprintln(stderr, note)
		note += " "
	}

	if len(suggestions) > 0 {
		fmt.Fprintln(stderr, "Try:")
		for _, suggestion := range suggestions {
			fmt.Fprintf(stderr, "  %s\n", suggestion)
		}
	} else {
		// Nothing was confident enough to name a target. Curated task hints cover
		// that remaining case: a plausible verb this group never had, in a group
		// worth describing.
		printUnknownChildTaskHints(stderr, commandName)
		for _, task := range unknownChildTaskHints[commandName] {
			suggestions = append(suggestions, task.command)
		}
	}
	fmt.Fprintln(stderr, "For help:")
	fmt.Fprintf(stderr, "  %s --help\n", commandName)

	if command, ok := appIDOperandCommand(commandName, analysis.unknownToken); ok {
		suggestions = []string{command + " APP_ID"}
	} else if command, ok := buildUUIDOperandCommand(commandName, analysis.unknownToken); ok {
		suggestions = []string{command + " BUILD_ID"}
	}
	if len(suggestions) == 0 {
		return note + "Run " + commandName + " --help to see supported commands."
	}
	return note + "Try " + strings.Join(suggestions, " or ") + "."
}

func printConciseUnknownFlag(stderr io.Writer, root *ffcli.Command, analysis invocationAnalysis, commandName string, args []string) string {
	flagName := unknownFlagName(analysis)
	if hint := printRemovedFlagHint(stderr, commandName, flagName, analysis.command.FlagSet); hint != "" {
		return hint
	}
	if name, ok := flagLookupName(flagName); ok && name == rootProfileFlagName &&
		root != nil && root.FlagSet != nil && root.FlagSet.Lookup(name) != nil {
		// `--profile` is accepted after the command name, so it is never an
		// unknown flag there and placement is never the failure. It only
		// reaches this path when no profile name could be read from the
		// invocation, so report exactly that.
		fmt.Fprintf(
			stderr,
			"Error: `%s` needs a profile name; pass `--%s=NAME`.\nFor help:\n  asc --help\n",
			shared.SanitizeTerminal(flagName),
			rootProfileFlagName,
		)
		return "Use --profile=NAME before the command."
	}
	fmt.Fprintf(stderr, "Error: %s\n", unknownFlagError(analysis, commandName))
	if name, ok := flagLookupName(flagName); ok && commandName == "asc analytics download" && name == "date" {
		const lookup = "asc analytics view --request-id REQUEST_ID --processing-date YYYY-MM-DD --paginate --output json"
		const download = "asc analytics download --request-id REQUEST_ID --instance-id INSTANCE_ID"
		const segments = " --all-segments --output-dir OUTPUT_DIR"
		fmt.Fprintln(stderr, "Find the report instance for a date first (read `.data[].instances[].id`):")
		fmt.Fprintln(stderr, "  "+lookup)
		fmt.Fprintln(stderr, "Then download it with:")
		fmt.Fprintln(stderr, "  "+download)
		fmt.Fprintln(stderr, "For a multi-segment instance, download the complete report with:")
		fmt.Fprintln(stderr, "  "+download+segments)
		fmt.Fprintln(stderr, "For help:")
		fmt.Fprintf(stderr, "  %s --help\n", commandName)
		return "Find the instance in data[].instances[].id using " + lookup + ". Download it with " + download + ". For all segments use " + download + segments + "."
	}
	if suggestion, safeSuggestion, notes, ok := filterSuggestion(analysis, commandName, args); ok {
		fmt.Fprintf(stderr, "Try:\n  %s\n", suggestion)
		for _, note := range notes {
			fmt.Fprintln(stderr, note)
		}
		fmt.Fprintf(stderr, "For help:\n  %s --help\n", commandName)
		return strings.TrimSpace("Try " + safeSuggestion + ". " + strings.Join(notes, " "))
	}
	// A recovery path that later became a real command, such as
	// `testflight groups builds list`, still recovers when every flag belongs
	// to the old destination.
	if _, suggested, canonical, ok := commonCommandPathRecovery(root, invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}, args); ok {
		fmt.Fprintf(stderr, "Try:\n  %s\nFor help:\n  %s --help\n", suggested, commandName)
		return "Use " + canonical + ". Run " + canonical + " --help for supported flags."
	}
	if name, ok := flagLookupName(flagName); ok && name != "version" && root != nil && root.FlagSet != nil && root.FlagSet.Lookup(name) != nil {
		fmt.Fprintf(
			stderr,
			"`%s` is a global flag; the flag and any required valid value must appear before the command name.\nFor help:\n  asc --help\n",
			shared.SanitizeTerminal(flagName),
		)
		return "Pass the global flag --" + name + " before the command name. Run asc --help for details."
	}
	var subcommandHint string
	if name, ok := flagLookupName(flagName); ok {
		if matchedFlag, accepting, nested := subcommandFlagMatches(analysis.command, root, name); len(accepting) > 0 {
			suggestions := make([]string, 0, len(accepting))
			for _, subcommand := range accepting {
				suggestions = append(suggestions, commandName+" "+subcommand+" --help")
			}
			if nested {
				fmt.Fprintf(stderr, "Did you mean a subcommand? Under these subcommands, actions accept `--%s`: %s\n", matchedFlag, strings.Join(accepting, ", "))
				subcommandHint = "The --" + matchedFlag + " flag is accepted under these subcommands. See " + strings.Join(suggestions, " or ") + "."
			} else {
				fmt.Fprintf(stderr, "Did you mean a subcommand? These accept `--%s`: %s\n", matchedFlag, strings.Join(accepting, ", "))
				subcommandHint = "The --" + matchedFlag + " flag is accepted by these subcommands. See " + strings.Join(suggestions, " or ") + "."
			}
		}
	}

	suggestions := unknownFlagSuggestions(
		analysis.command.FlagSet,
		flagName,
		unknownFlagSuggestionOptions{allowSelectorFallback: true, passed: passedFlagNames(args)},
	)
	var filterHint string
	if len(suggestions) == 0 && subcommandHint == "" {
		filterHint = filterFlagsHint(analysis.command.FlagSet, commandName, flagName)
	}
	printFlagSuggestions(stderr, suggestions)
	if filterHint != "" {
		fmt.Fprintln(stderr, filterHint)
	}
	fmt.Fprintln(stderr, "For help:")
	fmt.Fprintf(stderr, "  %s --help\n", commandName)
	if subcommandHint != "" {
		return subcommandHint
	}
	if len(suggestions) > 0 {
		return "Try --" + strings.Join(suggestions, " or --") + ". Run " + commandName + " --help for details."
	}
	if filterHint != "" {
		return filterHint
	}
	return ""
}

func subcommandFlagMatches(command, root *ffcli.Command, name string) (string, []string, bool) {
	if command == nil || name == "" {
		return "", nil, false
	}

	candidates := make([]string, 0, 1+len(flagSynonyms[name]))
	candidates = append(candidates, name)
	candidates = append(candidates, flagSynonyms[name]...)

	for _, candidate := range candidates {
		if accepting := directSubcommandsWithFlag(command, candidate); len(accepting) > 0 {
			return candidate, accepting, false
		}
		if command == root {
			continue
		}
		if accepting := nestedSubcommandsWithFlag(command, candidate); len(accepting) > 0 {
			return candidate, accepting, true
		}
	}

	return "", nil, false
}

func directSubcommandsWithFlag(command *ffcli.Command, flagName string) []string {
	var accepting []string
	for _, sub := range command.Subcommands {
		if sub == nil || isDeprecatedCommandHelp(sub.ShortHelp) {
			continue
		}
		if sub.FlagSet != nil && sub.FlagSet.Lookup(flagName) != nil {
			accepting = append(accepting, sub.Name)
		}
	}
	return accepting
}

func nestedSubcommandsWithFlag(command *ffcli.Command, flagName string) []string {
	var accepting []string
	for _, sub := range command.Subcommands {
		if sub == nil || isDeprecatedCommandHelp(sub.ShortHelp) {
			continue
		}
		if len(directSubcommandsWithFlag(sub, flagName)) > 0 {
			accepting = append(accepting, sub.Name)
		}
	}
	return accepting
}

func passedFlagNames(args []string) []string {
	var names []string
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if name, ok := flagLookupName(arg); ok {
			name, _, _ = strings.Cut(name, "=")
			names = append(names, name)
		}
	}
	return names
}

func flagLookupName(token string) (string, bool) {
	if !hasValidFlagPrefix(token) {
		return "", false
	}
	name := strings.TrimLeft(token, "-")
	return name, name != ""
}

func unknownCommandError(analysis invocationAnalysis, commandName string) error {
	token := analysis.unknownToken
	if all, words := len(strings.Fields(token)), commandWords(token); all > 1 && len(words) < all {
		token = strings.Join(words, " ")
	}
	token = shared.SanitizeTerminal(token)
	if analysis.afterEmpty {
		return fmt.Errorf("unknown command `%s %s`; remove the empty argument \"\" before `%s`", commandName, token, token)
	}
	return fmt.Errorf("unknown command `%s %s`", commandName, token)
}

func unknownFlagName(analysis invocationAnalysis) string {
	return strings.SplitN(analysis.unknownToken, "=", 2)[0]
}

func unknownFlagError(analysis invocationAnalysis, commandName string) error {
	also := ""
	if len(analysis.moreUnknownFlags) > 0 {
		also = "; also unknown: `" + strings.Join(analysis.moreUnknownFlags, "`, `") + "`"
	}
	return fmt.Errorf(
		"unknown flag `%s` for `%s`%s",
		shared.SanitizeTerminal(unknownFlagName(analysis)),
		commandName,
		also,
	)
}

var longFlagPattern = &lazyregexp.Regexp{Expr: `^--[a-z][a-z0-9-]*$`}

// laterUnknownFlags names the long flags after args[first], itself an unknown
// flag, that the leaf command does not define either. A command that takes
// words may mean them as words.
func laterUnknownFlags(command *ffcli.Command, args []string, first int) []string {
	if len(command.Subcommands) > 0 || shared.UsageDeclaresOperands(command.ShortUsage) {
		return nil
	}
	firstName, _, _ := strings.Cut(args[first], "=")
	var unknown []string
	for i := first + 1; i < len(args) && args[i] != "--"; {
		if next, consumed := consumeFlagToken(command.FlagSet, args[i], args, i); consumed {
			i = next
			continue
		}
		name, _, _ := strings.Cut(args[i], "=")
		// --profile belongs to asc itself and is accepted after the command.
		if longFlagPattern.MatchString(name) && name != "--"+rootProfileFlagName && !isHelpToken(args[i]) && name != firstName && !slices.Contains(unknown, name) {
			unknown = append(unknown, name)
		}
		i++
	}
	return unknown
}

func visibleSubcommandNames(command *ffcli.Command) []string {
	if command == nil {
		return nil
	}
	names := make([]string, 0, len(command.Subcommands))
	for _, subcommand := range command.Subcommands {
		if subcommand == nil || isDeprecatedCommandHelp(subcommand.ShortHelp) {
			continue
		}
		names = append(names, subcommand.Name)
	}
	return names
}

func isDeprecatedFlagHelp(help string) bool {
	normalized := strings.ToLower(strings.TrimSpace(help))
	return strings.HasPrefix(normalized, "deprecated") ||
		strings.HasPrefix(normalized, "[deprecated") ||
		strings.HasSuffix(normalized, " (deprecated)")
}

func isDeprecatedCommandHelp(help string) bool {
	normalized := strings.ToLower(strings.TrimSpace(help))
	return strings.HasPrefix(normalized, "deprecated") ||
		strings.HasPrefix(normalized, "manage deprecated ") ||
		strings.HasSuffix(normalized, "(deprecated by apple).")
}

func commonCommandPathRecovery(root *ffcli.Command, analysis invocationAnalysis, args []string) (string, string, string, bool) {
	return commonCommandPathRecoveryForOS(root, analysis, args, runtime.GOOS)
}

func commonCommandPathRecoveryForOS(root *ffcli.Command, analysis invocationAnalysis, args []string, goos string) (string, string, string, bool) {
	if analysis.shape != telemetry.InvocationShapeUnknownChild {
		return "", "", "", false
	}

	commandStart := leadingCommandArgIndex(root, args)
	commandArgs := args[commandStart:]
	if analysis.command == root && root != nil && strings.EqualFold(analysis.unknownToken, root.Name) {
		return repeatedProgramNameRecovery(root, args, commandStart, goos)
	}
	for _, rule := range commonCommandPathRecoveryRules {
		if !hasExactCommandPrefix(commandArgs, rule.invalid) {
			continue
		}
		destination := resolveRecoveryDestination(rule.destination)
		suffix := commandArgs[len(rule.invalid):]
		if destination == nil {
			continue
		}
		if !isTerminalRecoveryHelpSuffix(suffix) {
			resolved, err := resolveFlagAliases(destination, suffix, nil)
			if err != nil {
				continue
			}
			suffix = resolved
			provided, valid := commandSuffixUsesDefinedFlags(destination, suffix)
			if !valid || shared.ValidateBoundOutputFlags(destination.FlagSet) != nil ||
				(rule.validate != nil && !rule.validate(destination.FlagSet, provided)) {
				continue
			}
			suffix = redactFlagValues(destination.FlagSet, suffix, isSecretFlagName)
		}
		invalid := "asc " + strings.Join(rule.invalid, " ")
		suggestedArgs := recoverySuggestedRootArgs(root, args[:commandStart])
		suggestedArgs = append(suggestedArgs, rule.destination...)
		suggestedArgs = append(suggestedArgs, suffix...)
		suggested, ok := renderSuggestedCommandForOS(suggestedArgs, goos)
		if !ok {
			continue
		}
		return invalid, suggested, "asc " + strings.Join(rule.destination, " "), true
	}
	return "", "", "", false
}

// repeatedProgramNameRecovery names the command `asc asc builds list` meant:
// the same args without the repeated program name. Root flags may sit on
// either side of the repeated name. When the rest is not a real command
// path, it names the help of the deepest command that is.
func repeatedProgramNameRecovery(root *ffcli.Command, args []string, commandStart int, goos string) (string, string, string, bool) {
	rest := args[commandStart+1:]
	pathStart := leadingCommandArgIndex(root, rest)
	if pathStart == len(rest) {
		return "", "", "", false
	}
	current := &ffcli.Command{Subcommands: registry.NewCatalog("").CommandsFor(rest[pathStart])}
	path := []string{root.Name}
	end := pathStart
	for ; end < len(rest) && !strings.HasPrefix(rest[end], "-"); end++ {
		sub := findDirectSubcommand(current, rest[end])
		if sub == nil {
			break
		}
		path = append(path, sub.Name)
		current = sub
	}
	if len(path) < 2 {
		return "", "", "", false
	}
	// A group takes no flags or operands of its own besides --help. A leaf's
	// suffix is repeated only when every token is a flag the leaf defines,
	// with every value replaced by its placeholder, because any leaf may take
	// a credential such as a webhook URL; anything else gets the leaf's help.
	suffix := rest[end:]
	resolved := end == len(rest) || isTerminalRecoveryHelpSuffix(suffix)
	if !resolved && len(current.Subcommands) == 0 {
		if _, valid := commandSuffixUsesDefinedFlags(current, suffix); valid {
			suffix = redactFlagValues(current.FlagSet, suffix, nil)
			resolved = true
		}
	}
	canonical := strings.Join(path, " ")
	suggestedArgs := recoverySuggestedRootArgs(root, append(slices.Clone(args[:commandStart]), rest[:pathStart]...))
	if resolved {
		suggestedArgs = append(append(suggestedArgs, rest[pathStart:end]...), suffix...)
	} else {
		suggestedArgs = append(append(suggestedArgs, path[1:]...), "--help")
	}
	suggested, ok := renderSuggestedCommandForOS(suggestedArgs, goos)
	if !ok {
		suggested = canonical
	}
	return root.Name + " " + root.Name, suggested, canonical, true
}

func resolveRecoveryDestination(path []string) *ffcli.Command {
	if len(path) == 0 {
		return nil
	}

	// Build only a fresh destination factory so value validation can use the
	// real flag parsers without mutating the parsed command or root report state.
	destinationRoot := &ffcli.Command{Subcommands: registry.NewCatalog("").CommandsFor(path[0])}
	return resolveCommandPath(destinationRoot, path)
}

func resolveCommandPath(root *ffcli.Command, path []string) *ffcli.Command {
	current := root
	for _, part := range path {
		current = findDirectSubcommand(current, part)
		if current == nil {
			return nil
		}
	}
	return current
}

func isTerminalRecoveryHelpSuffix(suffix []string) bool {
	return len(suffix) == 1 && (suffix[0] == "--help" || suffix[0] == "-h")
}

func commandSuffixUsesDefinedFlags(command *ffcli.Command, suffix []string) (map[string]struct{}, bool) {
	provided := make(map[string]struct{})
	if command == nil {
		return nil, false
	}
	for i := 0; i < len(suffix); {
		token := suffix[i]
		if !hasValidFlagPrefix(token) {
			return nil, false
		}

		trimmed := strings.TrimLeft(token, "-")
		name, inlineValue, hasInlineValue := strings.Cut(trimmed, "=")
		item := command.FlagSet.Lookup(name)
		if item == nil {
			return nil, false
		}
		provided[name] = struct{}{}
		if hasInlineValue {
			if err := item.Value.Set(inlineValue); err != nil {
				return nil, false
			}
			i++
			continue
		}
		if isBoolFlag(item) {
			if i+1 < len(suffix) {
				if _, err := strconv.ParseBool(suffix[i+1]); err == nil {
					if err := item.Value.Set(suffix[i+1]); err != nil {
						return nil, false
					}
					i += 2
					continue
				}
			}
			if err := item.Value.Set("true"); err != nil {
				return nil, false
			}
			i++
			continue
		}
		if i+1 >= len(suffix) || strings.HasPrefix(suffix[i+1], "-") {
			return nil, false
		}
		if err := item.Value.Set(suffix[i+1]); err != nil {
			return nil, false
		}
		i += 2
	}
	return provided, true
}

// redactFlagValues replaces the value of each flag that redact reports, or of
// every flag when redact is nil, in a suffix that
// commandSuffixUsesDefinedFlags accepted with the flag's placeholder.
func redactFlagValues(flags *flag.FlagSet, suffix []string, redact func(name string) bool) []string {
	redacted := slices.Clone(suffix)
	if flags == nil {
		return redacted
	}
	for i, token := range redacted {
		if !strings.HasPrefix(token, "-") {
			continue
		}
		dashes := token[:len(token)-len(strings.TrimLeft(token, "-"))]
		name, _, hasInlineValue := strings.Cut(token[len(dashes):], "=")
		item := flags.Lookup(name)
		if item == nil || isBoolFlag(item) || (redact != nil && !redact(name)) {
			continue
		}
		if hasInlineValue {
			redacted[i] = dashes + name + "=" + filterFlagPlaceholder(name)
		} else if i+1 < len(redacted) {
			redacted[i+1] = filterFlagPlaceholder(name)
		}
	}
	return redacted
}

// These validators intentionally mirror only side-effect-free checks performed
// before authentication by the mapped destinations. Keep their tests in
// sync when those commands add or change semantic flag constraints.
func validateReviewSubmissionsListRecovery(fs *flag.FlagSet, provided map[string]struct{}) bool {
	next := recoveryFlagValue(fs, "next")
	if shared.ValidateNextURL(next) != nil {
		return false
	}
	if strings.TrimSpace(next) != "" {
		for _, name := range []string{"app", "global", "platform", "state", "limit", "item-fields", "include"} {
			if _, ok := provided[name]; ok {
				return false
			}
		}
	}
	limit := recoveryIntFlagValue(fs, "limit")
	if limit != 0 && (limit < 1 || limit > 200) {
		return false
	}
	if _, err := shared.NormalizeAppStoreVersionPlatforms(recoveryFlagValue(fs, "platform")); err != nil {
		return false
	}
	if _, err := shared.NormalizeReviewSubmissionStates(recoveryFlagValue(fs, "state")); err != nil {
		return false
	}
	if _, err := shared.NormalizeSelection(recoveryFlagValue(fs, "item-fields"), []string{
		"state", "appStoreVersion", "appCustomProductPageVersion", "appStoreVersionExperiment",
		"appStoreVersionExperimentV2", "appEvent", "backgroundAssetVersion", "gameCenterAchievementVersion",
		"gameCenterActivityVersion", "gameCenterChallengeVersion", "gameCenterLeaderboardSetVersion",
		"gameCenterLeaderboardVersion", "inAppPurchaseVersion", "subscriptionVersion", "subscriptionGroupVersion",
	}, "--item-fields"); err != nil {
		return false
	}
	if _, err := shared.NormalizeSelection(recoveryFlagValue(fs, "include"), []string{
		"app", "items", "appStoreVersionForReview", "submittedByActor", "lastUpdatedByActor",
	}, "--include"); err != nil {
		return false
	}

	if strings.TrimSpace(next) != "" {
		return true
	}
	return shared.ResolveAppID(recoveryFlagValue(fs, "app")) != ""
}

func validateTestFlightGroupsListRecovery(fs *flag.FlagSet, provided map[string]struct{}) bool {
	limit := recoveryIntFlagValue(fs, "limit")
	if limit != 0 && (limit < 1 || limit > 200) {
		return false
	}
	next := recoveryFlagValue(fs, "next")
	if shared.ValidateNextURL(next) != nil ||
		(recoveryBoolFlagValue(fs, "internal") && recoveryBoolFlagValue(fs, "external")) {
		return false
	}

	appID := recoveryFlagValue(fs, "app")
	buildID := strings.TrimSpace(recoveryFlagValue(fs, "build-id"))
	_, appIDSet := provided["app"]
	_, buildIDSet := provided["build-id"]
	if buildIDSet && buildID == "" {
		return false
	}
	if buildID != "" {
		if appIDSet && strings.TrimSpace(appID) == "" {
			return false
		}
		for _, name := range []string{"global", "limit", "next", "paginate"} {
			if _, ok := provided[name]; ok {
				return false
			}
		}
		return true
	}

	if recoveryBoolFlagValue(fs, "global") && strings.TrimSpace(appID) != "" {
		return false
	}
	if recoveryBoolFlagValue(fs, "global") || strings.TrimSpace(next) != "" || shared.ResolveAppID(appID) != "" {
		return true
	}
	return false
}

func recoveryFlagValue(fs *flag.FlagSet, name string) string {
	if fs == nil {
		return ""
	}
	if item := fs.Lookup(name); item != nil {
		return item.Value.String()
	}
	return ""
}

func recoveryBoolFlagValue(fs *flag.FlagSet, name string) bool {
	item := fs.Lookup(name)
	if item == nil {
		return false
	}
	value, ok := item.Value.(flag.Getter)
	if !ok {
		return false
	}
	result, _ := value.Get().(bool)
	return result
}

func recoveryIntFlagValue(fs *flag.FlagSet, name string) int {
	item := fs.Lookup(name)
	if item == nil {
		return 0
	}
	value, ok := item.Value.(flag.Getter)
	if !ok {
		return 0
	}
	result, _ := value.Get().(int)
	return result
}

func hasValidFlagPrefix(token string) bool {
	if token == "" || token == "-" || token == "--" {
		return false
	}
	return strings.HasPrefix(token, "-") && !strings.HasPrefix(token, "---")
}

func recoverySuggestedRootArgs(root *ffcli.Command, args []string) []string {
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); {
		token := args[i]
		if root == nil || root.FlagSet == nil || !hasValidFlagPrefix(token) {
			filtered = append(filtered, token)
			i++
			continue
		}

		trimmed := strings.TrimLeft(token, "-")
		name, _, hasInlineValue := strings.Cut(trimmed, "=")
		item := root.FlagSet.Lookup(name)
		if item == nil {
			filtered = append(filtered, token)
			i++
			continue
		}

		next := i + 1
		if !hasInlineValue && !isBoolFlag(item) && next < len(args) {
			next++
		}
		if name != "report" && name != "report-file" {
			filtered = append(filtered, args[i:next]...)
		}
		i = next
	}
	return filtered
}

func leadingCommandArgIndex(root *ffcli.Command, args []string) int {
	if root == nil {
		return 0
	}
	for i := 0; i < len(args); {
		next, consumed := consumeFlagToken(root.FlagSet, args[i], args, i)
		if !consumed {
			return i
		}
		i = next
	}
	return len(args)
}

func hasExactCommandPrefix(args, prefix []string) bool {
	if len(args) < len(prefix) {
		return false
	}
	for i := range prefix {
		if !strings.EqualFold(args[i], prefix[i]) {
			return false
		}
	}
	return true
}

func renderSuggestedCommandForOS(args []string, goos string) (string, bool) {
	rendered := make([]string, 0, len(args)+1)
	rendered = append(rendered, "asc")
	for _, arg := range args {
		if goos == "windows" && !isWindowsRecoverySafeArg(arg) {
			return "", false
		}
		rendered = append(rendered, shellSafeCommandArg(arg))
	}
	return strings.Join(rendered, " "), true
}

func isWindowsRecoverySafeArg(arg string) bool {
	if arg == "" {
		return false
	}
	for _, r := range arg {
		isASCIILetterOrDigit := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9')
		if !isASCIILetterOrDigit && !strings.ContainsRune("_+=:./-", r) {
			return false
		}
	}
	return true
}

func shellSafeCommandArg(arg string) string {
	arg = shared.SanitizeTerminal(arg)
	if arg == "" {
		return "''"
	}
	if strings.IndexFunc(arg, func(r rune) bool {
		isASCIILetterOrDigit := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9')
		return !isASCIILetterOrDigit && !strings.ContainsRune("_@%+=:,./-", r)
	}) == -1 {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
}

// preservesLegacyChild reports whether a removed child still runs through the
// group's own Exec so it can print its migration guidance. Every other unknown
// child, including the old `get`/`set` spellings of view/edit commands, takes
// the concise suggester instead of a bare usage dump.
func preservesLegacyChild(analysis invocationAnalysis, commandName string) bool {
	token := strings.TrimSpace(analysis.unknownToken)
	switch commandName {
	case "asc ads":
		return token == "v5"
	case "asc apps":
		return token == "create"
	case "asc review":
		return token == "items-get"
	case "asc review items":
		return token == "view"
	case "asc submit":
		return token == "create" || token == "preflight"
	default:
		return false
	}
}

func isHelpToken(token string) bool {
	if token == "" || token == "-" || token[0] != '-' {
		return false
	}
	name := token[1:]
	name = strings.TrimPrefix(name, "-")
	name, _, _ = strings.Cut(name, "=")
	return name == "h" || name == "help"
}

func parseFailureContext(analysis invocationAnalysis) telemetry.EventContext {
	kind := telemetry.ErrorKindInvalidValue
	parameter := ""
	if analysis.unknownFlag {
		kind = telemetry.ErrorKindUnknownFlag
		parameter = analysis.unknownToken
	} else if analysis.shape == telemetry.InvocationShapeUnknownChild {
		kind = telemetry.ErrorKindOther
	}
	return telemetry.EventContext{
		InvocationShape:  analysis.shape,
		ErrorKind:        kind,
		FailureStage:     telemetry.FailureStageParse,
		FailureParameter: parameter,
		OutcomeKind:      telemetry.OutcomeUsageError,
		AttemptedChild:   attemptedChildToken(analysis),
	}
}

func validationFailureContext(analysis invocationAnalysis, err error) telemetry.EventContext {
	kind := telemetry.ErrorKindOther
	switch shared.ClassifyUsageError(err) {
	case shared.UsageErrorMissingRequired:
		kind = telemetry.ErrorKindMissingRequired
	case shared.UsageErrorInvalidValue:
		kind = telemetry.ErrorKindInvalidValue
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		switch diagnostic.Code.ErrorType() {
		case shared.DiagnosticRequiredInputMissing:
			kind = telemetry.ErrorKindMissingRequired
		case shared.DiagnosticInvalidInput, shared.DiagnosticConflictingInput:
			kind = telemetry.ErrorKindInvalidValue
		}
	}
	if analysis.shape == telemetry.InvocationShapeUnknownChild {
		kind = telemetry.ErrorKindOther
	}
	return telemetry.EventContext{
		InvocationShape:  analysis.shape,
		ErrorKind:        kind,
		FailureStage:     telemetry.FailureStageValidation,
		FailureParameter: failureParameterFromError(err),
		DiagnosticCode:   diagnosticCodeFromError(err),
		OutcomeKind:      telemetry.OutcomeUsageError,
		AttemptedChild:   attemptedChildToken(analysis),
	}
}

func runtimeFailureContext(analysis invocationAnalysis, err error, exitCode int) telemetry.EventContext {
	if errors.Is(err, flag.ErrHelp) || shared.IsReportedUsageError(err) || errors.Is(err, shared.ErrMissingWebSession) || errors.Is(err, config.ErrSymlinkedConfig) || analysis.shape == telemetry.InvocationShapeUnknownChild {
		return validationFailureContext(analysis, err)
	}

	eventContext := telemetry.EventContext{
		InvocationShape:  analysis.shape,
		ErrorKind:        telemetry.ErrorKindOther,
		FailureStage:     telemetry.FailureStageExecution,
		DiagnosticCode:   diagnosticCodeFromError(err),
		HTTPStatus:       httpStatusFromError(err),
		PublicStorefront: isPublicStorefrontError(err),
		AttemptedChild:   attemptedChildToken(analysis),
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		eventContext.FailureParameter = diagnostic.Parameter
	} else if ambiguous, ok := errors.AsType[*shared.AmbiguousSelectionError](err); ok {
		// An unwrapped ambiguity names the flag that picks one candidate. Paths
		// that report it as a usage error keep their own classification above.
		eventContext.DiagnosticCode = string(shared.DiagnosticInvalidInput)
		eventContext.FailureParameter = strings.TrimSpace(ambiguous.Flag)
	}
	if apiErr, ok := errors.AsType[*asc.APIError](err); ok {
		eventContext.APIMethod, eventContext.APIPath = apiErr.RejectedRequest()
		if len(apiErr.Entries) > 0 {
			eventContext.APIErrorCode = apiErr.Code
			eventContext.APIErrorPointer = apiErr.Entries[0].Pointer
		}
	} else if adsErr, ok := errors.AsType[*appleads.APIError](err); ok {
		eventContext.APIMethod, eventContext.APIErrorCode = adsErr.RejectedRequest()
	} else if webErr, ok := errors.AsType[*webcore.APIError](err); ok {
		eventContext.APIMethod, eventContext.APIErrorCode = webErr.RejectedRequest()
	} else {
		eventContext.APIMethod, eventContext.APIPath = unansweredAPIRequest(err)
	}
	if shared.IsLocalProcessFailure(err) {
		// A local child status never describes an API result, even when the
		// child returns it in the same window in which the caller's context is
		// canceled or its deadline expires. Keep the execution stage and the
		// cancellation or timeout outcome instead of letting the child's exit
		// code fall into the API status buckets below.
		switch {
		case errors.Is(err, context.Canceled):
			eventContext.OutcomeKind = telemetry.OutcomeCancelled
		case errors.Is(err, context.DeadlineExceeded):
			eventContext.OutcomeKind = telemetry.OutcomeTransportError
		default:
			eventContext.OutcomeKind = telemetry.OutcomeInternalError
		}
		return eventContext
	}
	switch {
	case errors.Is(err, shared.ErrMissingAuth), errors.Is(err, appleads.ErrMissingCredentials), errors.Is(err, storekit.ErrMissingCredentials):
		eventContext.FailureStage = telemetry.FailureStageValidation
	case shared.IsValidationError(err), errors.Is(err, shared.ErrPending), errors.Is(err, readonly.ErrRefused), exitCode == ExitReadOnly:
		eventContext.FailureStage = telemetry.FailureStageValidation
	case errors.Is(err, context.DeadlineExceeded), errfmt.IsNetworkFailure(err):
		eventContext.FailureStage = telemetry.FailureStageRequest
	case eventContext.HTTPStatus == 409:
		eventContext.ErrorKind = telemetry.ErrorKindAPIConflict
		eventContext.FailureStage = telemetry.FailureStageRequest
	case eventContext.HTTPStatus >= 500:
		eventContext.ErrorKind = telemetry.ErrorKindAPI5xx
		eventContext.FailureStage = telemetry.FailureStageRequest
	case eventContext.HTTPStatus >= 400:
		eventContext.FailureStage = telemetry.FailureStageRequest
	case exitCode == ExitConflict:
		eventContext.ErrorKind = telemetry.ErrorKindAPIConflict
		eventContext.FailureStage = telemetry.FailureStageRequest
	case exitCode >= 60 && exitCode <= 99:
		eventContext.ErrorKind = telemetry.ErrorKindAPI5xx
		eventContext.FailureStage = telemetry.FailureStageRequest
	case exitCode == ExitAuth || exitCode == ExitNotFound || (exitCode >= 10 && exitCode <= 59):
		eventContext.FailureStage = telemetry.FailureStageRequest
	}
	eventContext.OutcomeKind = runtimeOutcomeKind(err, exitCode, eventContext)
	if eventContext.OutcomeKind == telemetry.OutcomeExpectedNegative {
		eventContext.FailureStage = telemetry.FailureStageValidation
	}
	return eventContext
}

// diagnosticOutcomeKinds is the outcome a command failure reports when its
// diagnostic is the only signal: no HTTP status, exit code, or validation
// wrapper decided it. Codes that say nothing about whose failure it was map to
// internal_error and leave the request-stage and deadline checks in charge.
var diagnosticOutcomeKinds = map[shared.DiagnosticCode]telemetry.OutcomeKind{
	shared.DiagnosticRequiredInputMissing:       telemetry.OutcomeExpectedNegative,
	shared.DiagnosticWebSessionMissing:          telemetry.OutcomeExpectedNegative,
	shared.DiagnosticWebSessionAmbiguous:        telemetry.OutcomeExpectedNegative,
	shared.DiagnosticInvalidInput:               telemetry.OutcomeExpectedNegative,
	shared.DiagnosticConflictingInput:           telemetry.OutcomeExpectedNegative,
	shared.DiagnosticPlatformWithLocalizationID: telemetry.OutcomeExpectedNegative,
	shared.DiagnosticPlatformWithAppInfo:        telemetry.OutcomeExpectedNegative,
	shared.DiagnosticPlatformWithVersionID:      telemetry.OutcomeExpectedNegative,
	shared.DiagnosticConflictingPlatforms:       telemetry.OutcomeExpectedNegative,
	shared.DiagnosticFileNotFound:               telemetry.OutcomeExpectedNegative,
	shared.DiagnosticFilePermissionDenied:       telemetry.OutcomeExpectedNegative,
	shared.DiagnosticFilePermissionsInsecure:    telemetry.OutcomeExpectedNegative,
	shared.DiagnosticFileInvalidFormat:          telemetry.OutcomeExpectedNegative,
	shared.DiagnosticKeyAlgorithmUnsupported:    telemetry.OutcomeExpectedNegative,
	shared.DiagnosticAuthenticationRejected:     telemetry.OutcomeAuthError,
	shared.DiagnosticResourceNotFound:           telemetry.OutcomeNotFound,
	shared.DiagnosticResourceConflict:           telemetry.OutcomeConflict,
	shared.DiagnosticStateNotReady:              telemetry.OutcomeExpectedNegative,
	shared.DiagnosticDSYMNotReady:               telemetry.OutcomeExpectedNegative,
	shared.DiagnosticDependencyFailed:           telemetry.OutcomeInternalError,
	shared.DiagnosticRequestFailed:              telemetry.OutcomeInternalError,
	shared.DiagnosticInternalError:              telemetry.OutcomeInternalError,
}

func runtimeOutcomeKind(err error, exitCode int, eventContext telemetry.EventContext) telemetry.OutcomeKind {
	diagnosticOutcome := diagnosticOutcomeKinds[shared.DiagnosticCode(eventContext.DiagnosticCode)]
	switch {
	case errors.Is(err, context.Canceled):
		return telemetry.OutcomeCancelled
	case errors.Is(err, shared.ErrMissingAuth), errors.Is(err, appleads.ErrMissingCredentials), errors.Is(err, storekit.ErrMissingCredentials), errors.Is(err, webcore.ErrInvalidAppleAccountCredentials), exitCode == ExitAuth:
		return telemetry.OutcomeAuthError
	case shared.IsValidationError(err), errors.Is(err, shared.ErrPending), errors.Is(err, readonly.ErrRefused), exitCode == ExitReadOnly:
		return telemetry.OutcomeExpectedNegative
	case eventContext.PublicStorefront && (eventContext.HTTPStatus == 401 || eventContext.HTTPStatus == 403):
		return telemetry.OutcomeAPIClientError
	case eventContext.HTTPStatus == 401 || eventContext.HTTPStatus == 403:
		return telemetry.OutcomeAuthError
	case eventContext.HTTPStatus == 404:
		return telemetry.OutcomeNotFound
	case eventContext.HTTPStatus == 409:
		return telemetry.OutcomeConflict
	case eventContext.HTTPStatus >= 400 && eventContext.HTTPStatus < 500:
		return telemetry.OutcomeAPIClientError
	case eventContext.HTTPStatus >= 500:
		return telemetry.OutcomeAPIServerError
	case exitCode == ExitNotFound:
		return telemetry.OutcomeNotFound
	case exitCode == ExitConflict:
		return telemetry.OutcomeConflict
	case diagnosticOutcome != "" && diagnosticOutcome != telemetry.OutcomeInternalError:
		return diagnosticOutcome
	case errors.Is(err, context.DeadlineExceeded), eventContext.FailureStage == telemetry.FailureStageRequest:
		return telemetry.OutcomeTransportError
	default:
		return telemetry.OutcomeInternalError
	}
}

// unansweredAPIRequest returns the method and path of an App Store Connect API
// request that failed before Apple answered it. Requests to any other host,
// such as Apple Ads or the web session API, return nothing.
func unansweredAPIRequest(err error) (method, path string) {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return "", ""
	}
	requestURL, parseErr := url.Parse(urlErr.URL)
	if parseErr != nil || requestURL.Scheme+"://"+requestURL.Host != asc.BaseURL {
		return "", ""
	}
	return urlErr.Op, requestURL.Path
}

// isPublicStorefrontError reports an HTTP status from an endpoint that does not
// use App Store Connect credentials, so a 401 or 403 is not an auth failure.
func isPublicStorefrontError(err error) bool {
	var storefrontError interface{ PublicStorefrontError() bool }
	if errors.As(err, &storefrontError) && storefrontError.PublicStorefrontError() {
		return true
	}
	var uploadError interface{ PresignedUploadError() bool }
	if errors.As(err, &uploadError) && uploadError.PresignedUploadError() {
		return true
	}
	return isSignedLinkRefused(err)
}

// isSignedLinkRefused reports a download whose signed link was refused.
func isSignedLinkRefused(err error) bool {
	var linkError interface{ SignedLinkRefused() bool }
	return errors.As(err, &linkError) && linkError.SignedLinkRefused()
}

func httpStatusFromError(err error) int {
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusError) {
		return 0
	}
	status := statusError.HTTPStatusCode()
	if status < 400 || status > 599 {
		return 0
	}
	return status
}

func failureParameterFromError(err error) string {
	if err == nil {
		return ""
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		return diagnostic.Parameter
	}
	primary, _, _ := strings.Cut(err.Error(), "\n")
	if beforeHint, _, hasHint := strings.Cut(primary, "Hint:"); hasHint {
		primary = beforeHint
	}
	for _, clause := range strings.Split(primary, ";") {
		fields := strings.Fields(clause)
		inBackticks := false
		for i, field := range fields {
			if inBackticks {
				if strings.Contains(field, "`") {
					inBackticks = false
				}
				continue
			}
			if strings.HasPrefix(field, "`") && strings.Count(field, "`")%2 == 1 {
				inBackticks = true
				continue
			}
			// Flags following an `asc <subcommand>` example belong to the suggested command, not the failing invocation.
			if strings.Trim(field, "`'\"(),:;") == "asc" && i+1 < len(fields) && !strings.HasPrefix(fields[i+1], "-") {
				break
			}
			// Flags after "rerun with" suggest how to recover rather than naming the failing parameter.
			if strings.EqualFold(strings.Trim(field, "`'\"(),:;."), "rerun") && i+1 < len(fields) && strings.EqualFold(fields[i+1], "with") {
				break
			}
			candidate := strings.Trim(field, "`'\"(),:;.")
			if strings.HasPrefix(candidate, "--") {
				return candidate
			}
		}
	}
	return ""
}

func diagnosticCodeFromError(err error) string {
	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		return ""
	}
	return string(diagnostic.Code)
}

func shouldRenderGroupHelp(analysis invocationAnalysis, err error) bool {
	if !errors.Is(err, flag.ErrHelp) || shared.ClassifyUsageError(err) != "" || analysis.command == nil {
		return false
	}
	if analysis.unknownToken != "" || len(analysis.command.Subcommands) == 0 || hasDefinedFlags(analysis.command.FlagSet) {
		return false
	}
	return analysis.shape == telemetry.InvocationShapeBareGroup ||
		analysis.shape == telemetry.InvocationShapeGroupWithFlags
}

func hasDefinedFlags(flagSet *flag.FlagSet) bool {
	if flagSet == nil {
		return false
	}
	found := false
	flagSet.VisitAll(func(*flag.Flag) { found = true })
	return found
}

func attemptedChildToken(analysis invocationAnalysis) string {
	if analysis.shape != telemetry.InvocationShapeUnknownChild {
		return ""
	}
	return telemetry.ClassifyAttemptedChild(analysis.unknownToken)
}

func printUnknownSubcommandSuggestion(stderr io.Writer, analysis invocationAnalysis, commandName string) {
	if analysis.shape != telemetry.InvocationShapeUnknownChild || analysis.command == nil || analysis.command.Name == "asc" {
		return
	}
	if isRemovedReviewItemDetailInvocation(analysis, commandName) {
		return
	}
	candidates := make([]string, 0, len(analysis.command.Subcommands))
	for _, sub := range analysis.command.Subcommands {
		candidates = append(candidates, sub.Name)
	}
	printSuggestions(stderr, analysis.unknownToken, candidates, "")
}

func isRemovedReviewItemDetailInvocation(analysis invocationAnalysis, commandName string) bool {
	token := strings.TrimSpace(analysis.unknownToken)
	return (commandName == "asc review" && token == "items-get") ||
		(commandName == "asc review items" && token == "view")
}

func printSuggestions(stderr io.Writer, input string, candidates []string, prefix string) {
	suggestions := suggest.Commands(input, candidates)
	printSuggestionList(stderr, suggestions, prefix)
}

func printSuggestionList(stderr io.Writer, suggestions []string, prefix string) {
	if len(suggestions) == 0 {
		return
	}
	for i, item := range suggestions {
		suggestions[i] = prefix + shared.SanitizeTerminal(item)
	}
	fmt.Fprintf(stderr, "Did you mean: %s?\n", strings.Join(suggestions, ", "))
}
