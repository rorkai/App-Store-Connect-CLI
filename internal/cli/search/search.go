package search

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/suggest"
)

const (
	defaultLimit           = 10
	canonicalIntentBoost   = 300
	exactPathTokenScore    = 60
	compoundPathTokenScore = 30
	exactLeafCommandBoost  = 40
)

var errRootProfileAfterPositional = errors.New("`--profile` must appear before positional arguments")

// SearchResponse is the machine-readable output for command discovery.
type SearchResponse struct {
	Query string `json:"query"`
	Count int    `json:"count"`
	// Commands lists the command paths of Results in rank order.
	Commands []string       `json:"commands"`
	Results  []SearchResult `json:"results"`
}

func newSearchResponse(query string, results []SearchResult) SearchResponse {
	commands := make([]string, len(results))
	for i, result := range results {
		commands[i] = result.Command
	}
	return SearchResponse{Query: query, Count: len(results), Commands: commands, Results: results}
}

// SearchResult describes a matching CLI command.
type SearchResult struct {
	Command  string   `json:"command"`
	Summary  string   `json:"summary"`
	Usage    string   `json:"usage,omitempty"`
	Score    int      `json:"score"`
	Matched  []string `json:"matched"`
	Examples []string `json:"examples,omitempty"`
}

type fieldMask uint8

const (
	fieldPath fieldMask = 1 << iota
	fieldPathExact
	fieldSummary
	fieldUsage
	fieldFlag
	fieldExample
	fieldHelp
)

type preparedDocIndex struct {
	raw           map[string]fieldMask
	stems         map[string]fieldMask
	commandNoASC  string
	leafForms     [3]string
	allNormalized []string
}

type commandDoc struct {
	Command       string
	Summary       string
	Usage         string
	Examples      []string
	PathTokens    []string
	SummaryTokens []string
	UsageTokens   []string
	ExampleTokens []string
	HelpTokens    []string
	TextTokens    []string
	FlagTokens    []string
	AllTokens     []string
	CommandRank   int
	normalized    bool
	prepared      *preparedDocIndex
}

// Index holds a pre-tokenized command discovery index for repeated searches
// over an immutable command tree.
type Index struct {
	docs      []commandDoc
	vocabDocs map[string][]int
}

type preparedTerm struct {
	raw       string
	forms     [3]string
	hasHyphen bool
}

type canonicalBoostRule struct {
	target string
	reason string
	rules  []canonicalIntentRule
}

type canonicalIntentRule struct {
	command  string
	actions  []string
	subjects []string
	reason   string
}

type authActionScope struct {
	queryToken    string
	commandPrefix string
	reasonPrefix  string
	actions       []string
}

var canonicalIntentRules = []canonicalIntentRule{
	{
		command:  "asc publish appstore",
		actions:  []string{"ship", "shipping", "publish", "release", "submit", "submission", "upload"},
		subjects: []string{"app", "appstore", "store"},
		reason:   "canonical:appstore-publish",
	},
	{
		command:  "asc publish testflight",
		actions:  []string{"ship", "shipping", "publish", "release", "distribute", "distribution", "upload"},
		subjects: []string{"beta", "testflight"},
		reason:   "canonical:testflight-publish",
	},
}

// metadataStatusSiblingLeaves names the metadata commands that must win over
// the generic metadata status fallback when a query asks for them by name.
// Nested leaves are spelled with their full path so that a query naming the
// keyword subtree resolves to the executable child instead of the flat sibling
// that happens to share the action word.
var metadataStatusSiblingLeaves = []string{
	"approve", "validate", "plan", "apply", "pull", "push", "keywords", "init",
	"keywords import", "keywords audit", "keywords plan", "keywords diff",
	"keywords localize", "keywords apply", "keywords push", "keywords sync",
}

// analyticsDashboardLeaves names the analytics pages that must win over the
// generic overview dashboard when a query asks for one of them by name.
var analyticsDashboardLeaves = []string{
	"subscriptions", "sources", "product-pages", "in-app-events", "app-clips",
	"campaigns", "sales", "offers", "benchmarks", "metrics", "retention", "cohorts",
}

var authActionScopes = []authActionScope{
	{
		queryToken:    "storekit",
		commandPrefix: "asc storekit auth",
		reasonPrefix:  "canonical:storekit-auth",
		actions:       []string{"login", "switch", "doctor", "logout"},
	},
	{
		queryToken:    "ads",
		commandPrefix: "asc ads auth",
		reasonPrefix:  "canonical:ads-auth",
		actions:       []string{"login", "discover", "switch", "token", "doctor", "logout"},
	},
	{
		queryToken:    "web",
		commandPrefix: "asc web auth",
		reasonPrefix:  "canonical:web-auth",
		actions:       []string{"login", "capabilities", "logout"},
	},
	{
		commandPrefix: "asc auth",
		reasonPrefix:  "canonical:auth",
		actions:       []string{"init", "login", "export-to-config", "export", "switch", "logout", "doctor", "issuer-id", "token"},
	},
}

type scoredResult struct {
	result   SearchResult
	rank     int
	longHelp string
}

// NewSearchCommand returns the command-discovery search command built on d.
func NewSearchCommand(d *shared.Deps, commands func() []*ffcli.Command) *ffcli.Command {
	return newSearchCommand(d, func(query string, limit int) SearchResponse {
		return SearchCommands(commands(), query, limit)
	})
}

// NewSearchCommandWithIndex returns the command-discovery search command backed
// by a pre-built Index.
func NewSearchCommandWithIndex(d *shared.Deps, idx *Index) *ffcli.Command {
	return newSearchCommand(d, func(query string, limit int) SearchResponse {
		return idx.Search(query, limit)
	})
}

func newSearchCommand(d *shared.Deps, runSearch func(query string, limit int) SearchResponse) *ffcli.Command {
	fs := d.NewFlagSet("search", flag.ExitOnError)
	output := d.BindOutputFlags(fs)
	limit := fs.Int("limit", defaultLimit, "Maximum number of results to return")

	return &ffcli.Command{
		Name:       "search",
		ShortUsage: "asc search [flags] <query>",
		ShortHelp:  "Search asc commands and examples for agent-oriented command discovery.",
		LongHelp: `Search asc commands and examples for agent-oriented command discovery.

Search is local and deterministic. It indexes the registered command tree,
including command paths, summaries, usage strings, examples, and flag names.
It does not search App Store Connect data.

Examples:
  asc search "external testers"
  asc search --output json "submit app for review"
  asc search --output table "upload build"
  asc search --limit 5 "cert profiles"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(_ context.Context, args []string) error {
			defer resetFlagSet(fs)

			args, err := parseInterspersedSearchFlags(fs, args)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := shared.ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(err)
			}
			if len(args) == 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: search query is required")
				return shared.MissingRequiredUsageError("")
			}
			if *limit <= 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --limit must be greater than 0")
				return flag.ErrHelp
			}

			query := strings.Join(args, " ")
			if strings.TrimSpace(query) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: search query is required")
				return shared.MissingRequiredUsageError("")
			}
			response := runSearch(query, *limit)
			if err := d.PrintOutputWithRenderers(
				response,
				*output.Output,
				*output.Pretty,
				func() error {
					asc.RenderTableTo(d.IO.Out, []string{"score", "command", "summary", "matched"}, searchRows(response.Results))
					return nil
				},
				func() error {
					asc.RenderMarkdownTo(d.IO.Out, []string{"score", "command", "summary", "matched"}, searchRows(response.Results))
					return nil
				},
			); err != nil {
				return fmt.Errorf("search: %w", err)
			}
			return nil
		},
	}
}

func resetFlagSet(fs *flag.FlagSet) {
	fs.VisitAll(func(f *flag.Flag) {
		_ = f.Value.Set(f.DefValue)
	})
}

func parseInterspersedSearchFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	if len(args) == 0 {
		return args, nil
	}
	if args[0] == shared.FlagTerminatorSentinel {
		return args[1:], nil
	}
	// flag.FlagSet removes a leading -- before Exec. If the first remaining
	// argument still starts with a dash, it was escaped and must stay positional.
	if strings.HasPrefix(args[0], "-") {
		return args, nil
	}

	setter := shared.NewInterspersedFlagSetter(fs)
	queryArgs := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			queryArgs = append(queryArgs, args[i+1:]...)
			break
		}

		name, value, hasValue, ok := shared.SplitInterspersedFlagArg(arg)
		if !ok {
			queryArgs = append(queryArgs, arg)
			continue
		}

		f := fs.Lookup(name)
		if f == nil {
			if name == shared.RootProfileFlagName {
				return nil, shared.NewFlagSyntaxError(errRootProfileAfterPositional)
			}
			queryArgs = append(queryArgs, arg)
			continue
		}

		if shared.IsBoolFlagValue(f) && !hasValue {
			value, hasValue = "true", true
		}

		if !hasValue {
			if i+1 >= len(args) {
				return nil, shared.NewFlagSyntaxError(fmt.Errorf("flag needs an argument: --%s", name))
			}
			i++
			value = args[i]
		}

		if err := setter.Set(f, name, value); err != nil {
			return nil, err
		}
	}

	return queryArgs, nil
}

// BuildIndex constructs a reusable search index from commands.
func BuildIndex(commands []*ffcli.Command) *Index {
	docs := collectCommandDocs(commands)
	vocabDocs := buildVocabDocs(docs)
	return &Index{
		docs:      docs,
		vocabDocs: vocabDocs,
	}
}

// Search ranks matching commands in idx for query.
func (idx *Index) Search(query string, limit int) SearchResponse {
	normalizedQuery := normalizeQuery(query)
	if limit <= 0 {
		limit = defaultLimit
	}
	if idx == nil || len(idx.docs) == 0 {
		return newSearchResponse(normalizedQuery, []SearchResult{})
	}
	return searchDocsWithVocab(idx.docs, idx.vocabDocs, normalizedQuery, limit)
}

// SearchCommands searches a command tree and returns ranked results.
func SearchCommands(commands []*ffcli.Command, query string, limit int) SearchResponse {
	normalizedQuery := normalizeQuery(query)
	if limit <= 0 {
		limit = defaultLimit
	}
	queryTokens := dropLeadingRootToken(uniqueTokens(normalizedQuery))
	if len(queryTokens) == 0 {
		return newSearchResponse(normalizedQuery, []SearchResult{})
	}

	s := streamingSearch{
		queryGroups:  prepareQueryGroups(queryTokens),
		canonical:    resolveQueryCanonicalBoost(queryTokens),
		termIDs:      make(map[string]int),
		tokenMatches: make(map[string][]tokenMatch),
		textMatches:  make(map[string][]tokenMatch),
	}
	for _, group := range s.queryGroups {
		s.addTerm(group.term)
		for _, alias := range group.aliases {
			s.addTerm(alias)
		}
	}
	s.matches = make([]streamTermMatch, len(s.terms))
	s.textScratch = make([]streamTermMatch, len(s.terms))
	for _, cmd := range commands {
		s.walk(cmd, "asc", 2)
	}

	sortScoredResults(s.results)
	results := make([]SearchResult, min(limit, len(s.results)))
	for i := range results {
		results[i] = s.results[i].result
		results[i].Examples = extractExamples(s.results[i].longHelp)
	}
	return newSearchResponse(normalizedQuery, results)
}

type streamingSearch struct {
	queryGroups  []preparedQueryToken
	canonical    canonicalBoostRule
	termIDs      map[string]int
	terms        []preparedTerm
	matches      []streamTermMatch
	tokenMatches map[string][]tokenMatch
	textMatches  map[string][]tokenMatch
	textScratch  []streamTermMatch
	folded       []byte
	results      []scoredResult
}

type streamTermMatch struct {
	fields fieldMask
	fuzzy  fuzzyMatch
}

type tokenMatch struct {
	termID int
	streamTermMatch
}

func (s *streamingSearch) addTerm(term preparedTerm) {
	if _, ok := s.termIDs[term.raw]; !ok {
		s.termIDs[term.raw] = len(s.terms)
		s.terms = append(s.terms, term)
	}
}

func (s *streamingSearch) walk(cmd *ffcli.Command, parent string, rank int) {
	if shared.HiddenFromDiscovery(cmd) {
		return
	}
	command := parent + " " + cmd.Name
	commandNoASC := command[len("asc "):]
	usage := strings.TrimSpace(cmd.ShortUsage)
	if usage == "" {
		usage = command
	}
	summary := strings.TrimSpace(cmd.ShortHelp)
	longHelp := strings.TrimSpace(cmd.LongHelp)

	clear(s.matches)
	s.scan(commandNoASC, fieldPath|fieldPathExact, s.matches)
	s.scan(summary, fieldSummary, s.matches)
	s.scan(usage, fieldUsage, s.matches)
	var examples exampleSection
	for line := range strings.SplitSeq(longHelp, "\n") {
		line = strings.TrimSpace(line)
		fields := fieldHelp
		if examples.includes(line) {
			fields |= fieldExample
		}
		s.scanCached(line, fields)
	}
	visitCommandFlagText(cmd, func(text string) { s.scanCached(text, fieldFlag) })

	leafForms := searchTokenForms(commandNoASC[strings.LastIndexByte(commandNoASC, ' ')+1:])
	score, reasons := scoreCommand(command, leafForms, s.queryGroups, s.canonical,
		func(term preparedTerm, reason string) (int, []string) {
			match := s.matches[s.termIDs[term.raw]]
			exact := commandNoASC == term.raw || command == term.raw
			return scoreTermMatch(term, reason, match.fields, match.fuzzy.token, exact)
		},
		func(term preparedTerm) fieldMask { return s.matches[s.termIDs[term.raw]].fields })
	if score > 0 {
		s.results = append(s.results, scoredResult{
			result: SearchResult{
				Command: command, Summary: summary, Usage: usage, Score: score, Matched: reasons,
			},
			rank: rank, longHelp: longHelp,
		})
	}

	for _, sub := range cmd.Subcommands {
		s.walk(sub, command, rank+1)
	}
}

// Help lines and flag descriptions often recur verbatim across the tree.
func (s *streamingSearch) scanCached(text string, field fieldMask) {
	if text == "" {
		return
	}
	matches, ok := s.textMatches[text]
	if !ok {
		clear(s.textScratch)
		s.scan(text, fieldHelp|fieldExample|fieldFlag, s.textScratch)
		for id, match := range s.textScratch {
			if match.fields != 0 || match.fuzzy.token != "" {
				matches = append(matches, tokenMatch{termID: id, streamTermMatch: match})
			}
		}
		s.textMatches[text] = matches
	}
	mergeTokenMatches(s.matches, matches, field)
}

func (s *streamingSearch) scan(text string, field fieldMask, dst []streamTermMatch) {
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			text = strings.ToLower(text)
			break
		}
	}
	for i := 0; i < len(text); {
		if !isFoldableTokenByte(text[i]) {
			i++
			continue
		}
		start := i
		caseBit := byte(0x20)
		for i < len(text) && (isFoldableTokenByte(text[i]) || text[i] == '-') {
			caseBit &= text[i]
			i++
		}
		token := text[start:i]
		var matches []tokenMatch
		var ok bool
		if caseBit == 0 {
			s.folded = append(s.folded[:0], token...)
			for j := range s.folded {
				s.folded[j] |= 0x20
			}
			matches, ok = s.tokenMatches[string(s.folded)]
			if !ok {
				matches = s.cacheToken(string(s.folded))
			}
		} else {
			matches, ok = s.tokenMatches[token]
			if !ok {
				matches = s.cacheToken(token)
			}
		}
		mergeTokenMatches(dst, matches, field)
	}
}

func mergeTokenMatches(dst []streamTermMatch, matches []tokenMatch, field fieldMask) {
	for _, candidate := range matches {
		match := &dst[candidate.termID]
		match.fields |= candidate.fields & field
		if candidate.fuzzy.token != "" && candidate.fuzzy.betterThan(match.fuzzy) {
			match.fuzzy = candidate.fuzzy
		}
	}
}

// Cache each token's effect on this query. Applying the same ordered fuzzy
// comparison in each document is equivalent to choosing its first corpus match.
func (s *streamingSearch) cacheToken(token string) []tokenMatch {
	forms := searchTokenFormsNormalized(token)
	var componentBuffer [8][3]string
	var components [][3]string
	if strings.Contains(token, "-") {
		components = componentBuffer[:0]
		for part := range strings.SplitSeq(token, "-") {
			components = append(components, searchTokenFormsNormalized(part))
		}
	}
	var matches []tokenMatch
	for id, term := range s.terms {
		var match streamTermMatch
		whole := searchTokenFormsOverlap(forms, term.forms)
		if whole {
			match.fields |= fieldPathExact
		}
		// A raw match or a compatible component stem applies in any source field.
		if token == term.raw || (!term.hasHyphen && (whole && components == nil || formsOverlapAny(components, term.forms))) {
			match.fields |= ^fieldPathExact
		}
		if fuzzyTerm(term) {
			if score, dist, ok := suggest.ScoreNormalizedCandidate(term.raw, token); ok {
				match.fuzzy = fuzzyMatch{token: token, score: score, dist: dist}
			}
		}
		if match.fields != 0 || match.fuzzy.token != "" {
			matches = append(matches, tokenMatch{termID: id, streamTermMatch: match})
		}
	}
	s.tokenMatches[token] = matches
	return matches
}

func formsOverlapAny(components [][3]string, forms [3]string) bool {
	for _, component := range components {
		if searchTokenFormsOverlap(component, forms) {
			return true
		}
	}
	return false
}

func searchDocsWithVocab(docs []commandDoc, vocabDocs map[string][]int, normalizedQuery string, limit int) SearchResponse {
	scored := scoreCommandDocsWithVocab(docs, vocabDocs, normalizedQuery)
	if len(scored) > limit {
		scored = scored[:limit]
	}

	results := make([]SearchResult, 0, len(scored))
	for _, item := range scored {
		results = append(results, item.result)
	}
	return newSearchResponse(normalizedQuery, results)
}

func collectCommandDocs(commands []*ffcli.Command) []commandDoc {
	docs := make([]commandDoc, 0, len(commands)*8)
	parents := make([]string, 0, 8)
	scratchSeen := make(map[string]struct{}, 64)
	for _, cmd := range commands {
		collectCommandDoc(&docs, cmd, parents, scratchSeen)
	}
	return docs
}

func collectCommandDoc(docs *[]commandDoc, cmd *ffcli.Command, parents []string, scratchSeen map[string]struct{}) {
	if shared.HiddenFromDiscovery(cmd) {
		return
	}

	pathParts := make([]string, 0, 1+len(parents)+1)
	pathParts = append(pathParts, "asc")
	pathParts = append(pathParts, parents...)
	pathParts = append(pathParts, cmd.Name)
	command := strings.Join(pathParts, " ")
	usage := strings.TrimSpace(cmd.ShortUsage)
	if usage == "" {
		usage = command
	}
	summary := strings.TrimSpace(cmd.ShortHelp)
	longHelp := strings.TrimSpace(cmd.LongHelp)
	examples := extractExamples(longHelp)
	flags := commandFlags(cmd)

	pathTokens := appendUniqueTokens(nil, scratchSeen, pathParts[1:]...)
	summaryTokens := uniqueTokensWithMap(summary, scratchSeen)
	usageTokens := uniqueTokensWithMap(usage, scratchSeen)
	exampleTokens := appendUniqueTokens(nil, scratchSeen, examples...)
	helpTokens := uniqueTokensWithMap(longHelp, scratchSeen)

	textTokens := mergeUniqueStrings(scratchSeen, summaryTokens, usageTokens, exampleTokens, helpTokens)
	flagTokens := appendUniqueTokens(nil, scratchSeen, flags...)
	allTokens := mergeUniqueStrings(scratchSeen, pathTokens, textTokens, flagTokens)

	doc := commandDoc{
		Command:       command,
		Summary:       summary,
		Usage:         usage,
		Examples:      examples,
		PathTokens:    pathTokens,
		SummaryTokens: summaryTokens,
		UsageTokens:   usageTokens,
		ExampleTokens: exampleTokens,
		HelpTokens:    helpTokens,
		TextTokens:    textTokens,
		FlagTokens:    flagTokens,
		AllTokens:     allTokens,
		CommandRank:   len(pathParts),
		normalized:    true,
	}
	doc.prepared = buildPreparedDocIndex(&doc, scratchSeen)
	*docs = append(*docs, doc)

	nextParents := append(parents, cmd.Name)
	for _, sub := range cmd.Subcommands {
		collectCommandDoc(docs, sub, nextParents, scratchSeen)
	}
}

func scoreCommandDocsWithVocab(docs []commandDoc, vocabDocs map[string][]int, query string) []scoredResult {
	queryTokens := dropLeadingRootToken(uniqueTokens(query))
	if len(queryTokens) == 0 {
		return nil
	}

	canonical := resolveQueryCanonicalBoost(queryTokens)
	queryGroups := prepareQueryGroups(queryTokens)
	fuzzyCandidates := make(map[string]struct{}, len(queryTokens)*2)
	for _, group := range queryGroups {
		if fuzzyTerm(group.term) {
			fuzzyCandidates[group.term.raw] = struct{}{}
		}
		for _, alias := range group.aliases {
			if fuzzyTerm(alias) {
				fuzzyCandidates[alias.raw] = struct{}{}
			}
		}
	}

	fuzzyByTerm := computeCorpusFuzzyMatches(docs, vocabDocs, fuzzyCandidates)

	results := make([]scoredResult, 0, 32)
	for docIdx := range docs {
		doc := &docs[docIdx]
		doc.ensurePrepared()
		score, matched := scorePreparedCommandDoc(docIdx, doc, queryGroups, canonical, fuzzyByTerm)
		if score <= 0 {
			continue
		}
		results = append(results, scoredResult{
			result: SearchResult{
				Command:  doc.Command,
				Summary:  doc.Summary,
				Usage:    doc.Usage,
				Score:    score,
				Matched:  matched,
				Examples: doc.Examples,
			},
			rank: doc.CommandRank,
		})
	}

	sortScoredResults(results)
	return results
}

// commandActionOrder ranks equally good matches: commands that read first,
// commands that take something away last.
func commandActionOrder(command string) int {
	leaf := command[strings.LastIndexByte(command, ' ')+1:]
	// Leaves read verb first (remove-groups) or verb last (attachments-delete).
	words := strings.Split(leaf, "-")
	for _, verb := range []string{words[0], words[len(words)-1]} {
		switch verb {
		case "get", "list", "show", "status", "view":
			return 0
		case "cancel", "delete", "expire", "remove", "revoke":
			return 2
		}
	}
	return 1
}

func sortScoredResults(results []scoredResult) {
	sort.Slice(results, func(i, j int) bool {
		if results[i].result.Score != results[j].result.Score {
			return results[i].result.Score > results[j].result.Score
		}
		if results[i].rank != results[j].rank {
			return results[i].rank < results[j].rank
		}
		if left, right := commandActionOrder(results[i].result.Command), commandActionOrder(results[j].result.Command); left != right {
			return left < right
		}
		return results[i].result.Command < results[j].result.Command
	})
}

type preparedQueryToken struct {
	raw         string
	term        preparedTerm
	aliases     []preparedTerm
	queryReason string
	aliasReason string
}

func dropLeadingRootToken(tokens []string) []string {
	if len(tokens) == 0 || tokens[0] != "asc" {
		return tokens
	}
	return tokens[1:]
}

func prepareQueryGroups(queryTokens []string) []preparedQueryToken {
	queryGroups := make([]preparedQueryToken, 0, len(queryTokens))
	for _, token := range queryTokens {
		var aliases []preparedTerm
		for _, alias := range aliasesFor(token) {
			if sameSearchStem(alias, token) {
				continue
			}
			aliases = append(aliases, prepareTerm(alias))
		}
		queryGroups = append(queryGroups, preparedQueryToken{
			raw:         token,
			term:        prepareTerm(token),
			aliases:     aliases,
			queryReason: "query:" + token,
			aliasReason: "alias:" + token,
		})
	}
	return queryGroups
}

func fuzzyTerm(term preparedTerm) bool {
	return len(term.raw) >= 4 && !term.hasHyphen
}

func scorePreparedCommandDoc(docIdx int, doc *commandDoc, queryGroups []preparedQueryToken, canonical canonicalBoostRule, fuzzyByTerm map[string]map[int]string) (int, []string) {
	return scoreCommand(doc.Command, doc.prepared.leafForms, queryGroups, canonical,
		func(term preparedTerm, reason string) (int, []string) {
			return scorePreparedTerm(doc, term, reason, fuzzyByTerm[term.raw][docIdx])
		},
		doc.prepared.lookupFields)
}

func scoreCommand(command string, leafForms [3]string, queryGroups []preparedQueryToken, canonical canonicalBoostRule, scoreTerm func(preparedTerm, string) (int, []string), lookupFields func(preparedTerm) fieldMask) (int, []string) {
	score := 0
	var reasons []string
	var seenReasons map[string]struct{}

	for _, q := range queryGroups {
		tokenScore, tokenReasons := scoreTerm(q.term, q.queryReason)
		score += tokenScore
		for _, reason := range tokenReasons {
			addReasonLazy(&reasons, &seenReasons, reason)
		}

		for _, alias := range q.aliases {
			aliasScore, aliasReasons := scoreTerm(alias, q.aliasReason)
			if aliasScore == 0 {
				continue
			}
			score += max(1, aliasScore/2)
			addReasonLazy(&reasons, &seenReasons, q.aliasReason)
			for _, reason := range aliasReasons {
				addReasonLazy(&reasons, &seenReasons, reason)
			}
		}
	}
	if len(queryGroups) > 1 {
		if leafToken, ok := exactLeafQueryTokenPrepared(leafForms, queryGroups); ok && hasSupportingQueryTokenPrepared(lookupFields, queryGroups, leafToken) {
			score += exactLeafCommandBoost
			addReasonLazy(&reasons, &seenReasons, "command-leaf:"+leafToken)
		}
	}

	if boost, reason := canonical.match(command); boost > 0 {
		score += boost
		addReasonLazy(&reasons, &seenReasons, reason)
	}

	return score, reasons
}

func addReasonLazy(reasons *[]string, seen *map[string]struct{}, reason string) {
	if reason == "" {
		return
	}
	if *seen == nil {
		*seen = make(map[string]struct{}, 8)
	}
	if _, ok := (*seen)[reason]; ok {
		return
	}
	(*seen)[reason] = struct{}{}
	*reasons = append(*reasons, reason)
}

func scorePreparedTerm(doc *commandDoc, term preparedTerm, reason, fuzzy string) (int, []string) {
	p := doc.prepared
	exact := p.commandNoASC == term.raw || doc.Command == term.raw
	return scoreTermMatch(term, reason, p.lookupFields(term), fuzzy, exact)
}

func scoreTermMatch(term preparedTerm, reason string, mask fieldMask, fuzzy string, exact bool) (int, []string) {
	if term.raw == "" {
		return 0, nil
	}

	if exact {
		return 120, []string{reason, "command:" + term.raw}
	}

	score := 0
	if mask&fieldPathExact != 0 {
		score += exactPathTokenScore
	} else if mask&fieldPath != 0 {
		score += compoundPathTokenScore
	}
	if mask&fieldSummary != 0 {
		score += 35
	}
	if mask&fieldUsage != 0 {
		score += 25
	}
	if mask&fieldFlag != 0 {
		score += 20
	}
	if mask&fieldExample != 0 {
		score += 18
	}
	if mask&fieldHelp != 0 {
		score += 10
	}

	if score == 0 {
		if fuzzy != "" && fuzzyTerm(term) {
			return 8, []string{reason, "fuzzy:" + fuzzy}
		}
		return 0, nil
	}

	reasons := make([]string, 1, 7)
	reasons[0] = reason
	if mask&(fieldPathExact|fieldPath) != 0 {
		reasons = append(reasons, "command:"+term.raw)
	}
	if mask&fieldSummary != 0 {
		reasons = append(reasons, "summary:"+term.raw)
	}
	if mask&fieldUsage != 0 {
		reasons = append(reasons, "usage:"+term.raw)
	}
	if mask&fieldFlag != 0 {
		reasons = append(reasons, "flag:"+term.raw)
	}
	if mask&fieldExample != 0 {
		reasons = append(reasons, "example:"+term.raw)
	}
	if mask&fieldHelp != 0 {
		reasons = append(reasons, "help:"+term.raw)
	}
	return score, reasons
}

func exactLeafQueryTokenPrepared(leafForms [3]string, queryGroups []preparedQueryToken) (string, bool) {
	if leafForms[0] == "" && leafForms[1] == "" && leafForms[2] == "" {
		return "", false
	}
	for _, q := range queryGroups {
		if searchTokenFormsOverlap(leafForms, q.term.forms) {
			return q.raw, true
		}
	}
	return "", false
}

func hasSupportingQueryTokenPrepared(lookupFields func(preparedTerm) fieldMask, queryGroups []preparedQueryToken, leafToken string) bool {
	for _, q := range queryGroups {
		if sameSearchStem(q.raw, leafToken) {
			continue
		}
		if lookupFields(q.term)&(fieldPath|fieldSummary|fieldUsage) != 0 {
			return true
		}
	}
	return false
}

func resolveQueryCanonicalBoost(queryTokens []string) canonicalBoostRule {
	if target, reason, ok := scopedCanonicalIntent(queryTokens); ok {
		return canonicalBoostRule{target: target, reason: reason}
	}
	if releaseDashboardIntent(queryTokens) {
		return canonicalBoostRule{target: "asc status", reason: "canonical:release-status"}
	}
	var matching []canonicalIntentRule
	if statusQueryIntent(queryTokens) && !mutationQueryIntent(queryTokens) {
		if tokenContains(queryTokens, "phased") && tokenContains(queryTokens, "release") {
			matching = append(matching, canonicalIntentRule{command: "asc versions phased-release view", reason: "canonical:phased-release-status"})
		}
		if tokenContains(queryTokens, "beta") && tokenContains(queryTokens, "review") {
			matching = append(matching, canonicalIntentRule{command: "asc builds beta-app-review-submission view", reason: "canonical:beta-review-status"})
		}
	}
	if tokenContains(queryTokens, "upload") && tokenContains(queryTokens, "build") {
		return canonicalBoostRule{rules: matching}
	}
	for _, rule := range canonicalIntentRules {
		if tokenContainsAny(queryTokens, rule.actions) && tokenContainsAny(queryTokens, rule.subjects) {
			matching = append(matching, rule)
		}
	}
	return canonicalBoostRule{rules: matching}
}

func (c canonicalBoostRule) match(command string) (int, string) {
	if c.target != "" {
		if command == c.target {
			return canonicalIntentBoost, c.reason
		}
		return 0, ""
	}
	for _, rule := range c.rules {
		if command == rule.command {
			return canonicalIntentBoost, rule.reason
		}
	}
	return 0, ""
}

// deleteFillerTokens are the words around the thing to delete that leave its
// meaning unchanged.
var deleteFillerTokens = []string{"delete", "remove", "a", "an", "my", "the", "from", "app", "appstore", "store", "connect", "version"}

// deleteIntent matches a request to delete an app or a language of its App
// Store version. Any other word names something else to delete, such as a
// subscription localization.
func deleteIntent(queryTokens []string) (string, string, bool) {
	if !tokenContainsAny(queryTokens, []string{"delete", "remove"}) {
		return "", "", false
	}
	subject := ""
	for _, token := range queryTokens {
		switch token {
		case "language", "languages", "locale", "locales", "localization", "localizations":
			subject = token
		default:
			if !slices.Contains(deleteFillerTokens, token) {
				return "", "", false
			}
		}
	}
	switch {
	case subject != "":
		return "asc build-localizations delete", "canonical:localization-delete", true
	case tokenContainsAny(queryTokens, []string{"store", "appstore"}) && !slices.Contains(queryTokens, "connect"):
		// Leaving the App Store keeps the App Store Connect record.
		return "asc pricing availability remove-from-sale", "canonical:app-remove-from-sale", true
	case slices.Contains(queryTokens, "app") && !slices.Contains(queryTokens, "version"):
		return "asc web apps delete", "canonical:app-delete", true
	}
	return "", "", false
}

func scopedCanonicalIntent(queryTokens []string) (string, string, bool) {
	if target, reason, ok := storeProductCreateIntent(queryTokens); ok {
		return target, reason, true
	}
	if target, reason, ok := deleteIntent(queryTokens); ok {
		return target, reason, true
	}
	if tokenContains(queryTokens, "review") && tokenContains(queryTokens, "attachment") {
		if tokenContainsAny(queryTokens, []string{"delete", "remove"}) {
			return "asc review attachments-delete", "canonical:review-attachment-delete", true
		}
		if tokenContains(queryTokens, "list") {
			return "asc review attachments-list", "canonical:review-attachment-list", true
		}
		if tokenContains(queryTokens, "get") {
			return "asc review attachments-get", "canonical:review-attachment-get", true
		}
		if tokenContains(queryTokens, "upload") {
			return "asc review attachments-upload", "canonical:review-attachment-upload", true
		}
	}
	// App Review takes a walkthrough video as a review attachment.
	if (tokenContains(queryTokens, "walkthrough") || tokenContains(queryTokens, "review") && tokenContains(queryTokens, "recording")) &&
		!tokenContainsAny(queryTokens, []string{"delete", "remove", "list", "get", "view"}) {
		return "asc review attachments-upload", "canonical:review-attachment-upload", true
	}
	// "App Review Information" is App Store Connect's name for a version's review details.
	if tokenContains(queryTokens, "review") && tokenContainsAny(queryTokens, []string{"information", "info"}) && !testFlightContext(queryTokens) &&
		!tokenContainsAny(queryTokens, []string{"clip", "subscription", "iap", "purchase", "screenshot", "cancel", "status", "submit", "submission"}) {
		switch {
		case tokenContains(queryTokens, "create"):
			return "asc review details-create", "canonical:review-details-create", true
		case tokenContainsAny(queryTokens, []string{"update", "edit", "change"}):
			return "asc review details-update", "canonical:review-details-update", true
		default:
			return "asc review details-get", "canonical:review-details-get", true
		}
	}
	if tokenContains(queryTokens, "cancel") && tokenContainsAny(queryTokens, []string{"submission", "submit"}) {
		if !testFlightScopedQuery(queryTokens) {
			return "asc submit cancel", "canonical:submission-cancel", true
		}
		// App Store Connect exposes no TestFlight review submission
		// cancellation, so a beta-scoped request must stay on the TestFlight
		// review submission surface instead of the App Store submit lifecycle.
		if target, reason, ok := testFlightReviewSubmissionIntent(queryTokens); ok {
			return target, reason, true
		}
	}
	if tokenContains(queryTokens, "telemetry") {
		if compoundTokenContains(queryTokens, "reset-id") {
			return "asc telemetry reset-id", "canonical:telemetry-reset-id", true
		}
		if tokenContains(queryTokens, "disable") {
			return "asc telemetry disable", "canonical:telemetry-disable", true
		}
		if tokenContains(queryTokens, "enable") {
			return "asc telemetry enable", "canonical:telemetry-enable", true
		}
	}
	if tokenContains(queryTokens, "notarization") {
		if tokenContains(queryTokens, "submit") {
			return "asc notarization submit", "canonical:notarization-submit", true
		}
		if tokenContains(queryTokens, "log") {
			return "asc notarization log", "canonical:notarization-log", true
		}
		if tokenContains(queryTokens, "list") {
			return "asc notarization list", "canonical:notarization-list", true
		}
	}
	if tokenContains(queryTokens, "agreement") {
		if tokenContains(queryTokens, "accept") {
			return "asc web agreements accept", "canonical:agreement-accept", true
		}
		// TestFlight beta license agreements live under
		// "asc testflight agreements", so a TestFlight-scoped download must
		// not claim the Developer Program agreement leaf.
		if tokenContains(queryTokens, "download") && !testFlightContext(queryTokens) {
			return "asc web agreements download", "canonical:agreement-download", true
		}
	}
	if target, reason, ok := scopedAuthActionIntent(queryTokens); ok {
		return target, reason, true
	}
	if tokenContains(queryTokens, "xcode") && tokenContains(queryTokens, "cloud") {
		if tokenContains(queryTokens, "duplicate") && tokenContains(queryTokens, "workflow") {
			return "asc xcode-cloud workflows duplicate", "canonical:xcode-cloud-workflow-duplicate", true
		}
		// "run" doubles as the build-run resource noun, so an explicit read
		// action must win over the trigger verb.
		if tokenContainsAny(queryTokens, []string{"list", "view", "download"}) {
			return "", "", false
		}
		if tokenContains(queryTokens, "doctor") {
			return "asc xcode-cloud doctor", "canonical:xcode-cloud-doctor", true
		}
		if tokenContainsAny(queryTokens, []string{"run", "trigger"}) {
			return "asc xcode-cloud run", "canonical:xcode-cloud-run", true
		}
	}
	if !statusQueryIntent(queryTokens) || mutationQueryIntent(queryTokens) {
		return "", "", false
	}
	if tokenContains(queryTokens, "notarization") {
		return "asc notarization status", "canonical:notarization-status", true
	}
	if tokenContains(queryTokens, "telemetry") {
		return "asc telemetry status", "canonical:telemetry-status", true
	}
	if tokenContains(queryTokens, "auth") {
		if tokenContains(queryTokens, "storekit") {
			return "asc storekit auth status", "canonical:storekit-auth-status", true
		}
		if tokenContains(queryTokens, "ads") {
			return "asc ads auth status", "canonical:ads-auth-status", true
		}
		if tokenContains(queryTokens, "web") {
			return "asc web auth status", "canonical:web-auth-status", true
		}
		return "asc auth status", "canonical:auth-status", true
	}
	if tokenContains(queryTokens, "account") {
		return "asc account status", "canonical:account-status", true
	}
	if tokenContains(queryTokens, "agreement") {
		return "asc web agreements status", "canonical:agreement-status", true
	}
	if tokenContains(queryTokens, "system") {
		return "asc system-status", "canonical:system-status", true
	}
	if tokenContains(queryTokens, "metadata") {
		if leaf, ok := mostSpecificNamedLeaf(queryTokens, metadataStatusSiblingLeaves); ok {
			return "asc metadata " + leaf, "canonical:metadata-" + namedLeafReason(leaf), true
		}
		return "asc metadata status", "canonical:metadata-status", true
	}
	if tokenContains(queryTokens, "analytics") && tokenContainsAny(queryTokens, []string{"overview", "dashboard"}) {
		if leaf, ok := mostSpecificNamedLeaf(queryTokens, analyticsDashboardLeaves); ok {
			return "asc web analytics " + leaf, "canonical:analytics-" + namedLeafReason(leaf), true
		}
		return "asc web analytics overview", "canonical:analytics-overview", true
	}
	if tokenContains(queryTokens, "xcode") && tokenContains(queryTokens, "cloud") {
		return "asc xcode-cloud status", "canonical:xcode-cloud-status", true
	}
	if tokenContains(queryTokens, "app") && tokenContains(queryTokens, "clip") && tokenContains(queryTokens, "domain") {
		if tokenContains(queryTokens, "cache") {
			return "asc app-clips domain-status cache", "canonical:app-clip-domain-cache-status", true
		}
		if tokenContains(queryTokens, "debug") {
			return "asc app-clips domain-status debug", "canonical:app-clip-domain-debug-status", true
		}
		return "asc app-clips domain-status", "canonical:app-clip-domain-status", true
	}
	if target, reason, ok := testFlightReviewSubmissionIntent(queryTokens); ok {
		return target, reason, true
	}
	if tokenContainsAny(queryTokens, []string{"testflight", "beta"}) && tokenContains(queryTokens, "review") &&
		tokenContains(queryTokens, "app") && tokenContains(queryTokens, "view") {
		return "asc testflight review app view", "canonical:testflight-review-app-view", true
	}
	if tokenContains(queryTokens, "testflight") && tokenContains(queryTokens, "review") {
		if !tokenContains(queryTokens, "build") && !explicitReleaseDashboardIntent(queryTokens) {
			return "asc testflight review view", "canonical:testflight-review-status", true
		}
	}
	return "", "", false
}

func storeProductCreateIntent(queryTokens []string) (string, string, bool) {
	if !exactTokenContains(queryTokens, "create") {
		return "", "", false
	}
	// Only unqualified parent subjects get this boost. Any additional word
	// keeps child-resource requests on the existing lexical ranking path.
	subjectWords := 0
	for _, token := range queryTokens {
		switch token {
		case "create", "a", "an", "the", "new":
		default:
			subjectWords++
		}
	}
	switch {
	case subjectWords == 1 && exactTokenContains(queryTokens, "subscription"):
		return "asc subscriptions create", "canonical:subscription-create", true
	case subjectWords == 2 && exactTokenContains(queryTokens, "subscription") && exactTokenContains(queryTokens, "group"):
		return "asc subscriptions groups create", "canonical:subscription-group-create", true
	case subjectWords == 1 && exactTokenContains(queryTokens, "iap"),
		subjectWords == 2 && exactTokenContains(queryTokens, "in-app") && exactTokenContains(queryTokens, "purchase"),
		subjectWords == 3 && exactTokenContains(queryTokens, "in") && exactTokenContains(queryTokens, "app") && exactTokenContains(queryTokens, "purchase"):
		return "asc iap create", "canonical:iap-create", true
	}
	return "", "", false
}

func scopedAuthActionIntent(queryTokens []string) (string, string, bool) {
	if !tokenContains(queryTokens, "auth") {
		return "", "", false
	}

	for _, scope := range authActionScopes {
		if scope.queryToken != "" && !tokenContains(queryTokens, scope.queryToken) {
			continue
		}
		for _, action := range scope.actions {
			if !compoundTokenContains(queryTokens, action) {
				continue
			}
			leaf := action
			if action == "export" {
				leaf = "export-to-config"
			}
			return scope.commandPrefix + " " + leaf, scope.reasonPrefix + "-" + leaf, true
		}
		return "", "", false
	}

	return "", "", false
}

// testFlightReviewSubmissionIntent resolves a TestFlight review submission
// query to its executable leaf. It is shared by the status route and by the
// cancellation route, which has no TestFlight counterpart of its own.
func testFlightReviewSubmissionIntent(queryTokens []string) (string, string, bool) {
	if !testFlightContext(queryTokens) ||
		!tokenContains(queryTokens, "review") || !tokenContains(queryTokens, "submission") {
		return "", "", false
	}
	if tokenContains(queryTokens, "list") {
		return "asc testflight review submissions list", "canonical:testflight-review-submissions-list", true
	}
	if tokenContains(queryTokens, "build") {
		return "asc testflight review submissions build", "canonical:testflight-review-submission-build", true
	}
	return "asc testflight review submissions view", "canonical:testflight-review-submission-status", true
}

// testFlightScopedQuery reports whether the query names the TestFlight surface
// without also naming the App Store review surface, so a cross-surface query
// keeps its App Store route.
func testFlightScopedQuery(queryTokens []string) bool {
	return testFlightContext(queryTokens) &&
		!appStoreContext(queryTokens) &&
		!crossSurfaceAppReviewQuery(queryTokens)
}

// crossSurfaceAppReviewQuery reports whether App Review wording unambiguously
// names the App Store review surface as a second surface. A bare "TestFlight
// App Review" query is TestFlight terminology and stays scoped; conjunction
// wording such as "TestFlight and App Review" explicitly names both surfaces.
func crossSurfaceAppReviewQuery(queryTokens []string) bool {
	for i, token := range queryTokens {
		if token != "and" {
			continue
		}
		left, right := queryTokens[:i], queryTokens[i+1:]
		if (testFlightContext(left) && appReviewContext(right)) ||
			(testFlightContext(right) && appReviewContext(left)) {
			return true
		}
	}
	return false
}

func testFlightContext(queryTokens []string) bool {
	return tokenContainsAny(queryTokens, []string{"testflight", "beta"})
}

func appStoreContext(queryTokens []string) bool {
	return tokenContainsAny(queryTokens, []string{"appstore", "store"})
}

// appReviewContext recognizes App Review wording for aggregate cross-surface
// status queries. It stays separate from appStoreContext because "beta app
// review" is TestFlight terminology and must not change cancellation routing.
func appReviewContext(queryTokens []string) bool {
	return tokenContains(queryTokens, "app") && tokenContainsAny(queryTokens, []string{"review", "submission"})
}

// mostSpecificNamedLeaf returns the named leaf whose every word appears in the
// query and that names the most words, so a nested leaf such as
// "keywords plan" wins over the flat sibling "plan" and a compound leaf such as
// "product-pages" matches the split wording a natural-language query produces.
func mostSpecificNamedLeaf(queryTokens, leaves []string) (string, bool) {
	best := ""
	bestSpecificity := 0
	for _, leaf := range leaves {
		if !namedLeafMatches(queryTokens, leaf) {
			continue
		}
		if specificity := namedLeafSpecificity(leaf); specificity > bestSpecificity {
			best = leaf
			bestSpecificity = specificity
		}
	}
	return best, best != ""
}

func namedLeafMatches(queryTokens []string, leaf string) bool {
	for _, segment := range strings.Fields(leaf) {
		if !compoundTokenContains(queryTokens, segment) {
			return false
		}
	}
	return true
}

func namedLeafSpecificity(leaf string) int {
	return len(strings.FieldsFunc(leaf, func(r rune) bool {
		return r == ' ' || r == '-'
	}))
}

func namedLeafReason(leaf string) string {
	return strings.ReplaceAll(leaf, " ", "-")
}

func releaseDashboardIntent(queryTokens []string) bool {
	if !statusQueryIntent(queryTokens) || unambiguousMutationQueryIntent(queryTokens) {
		return false
	}

	hasCrossSurfaceContext := testFlightContext(queryTokens) &&
		(appStoreContext(queryTokens) || appReviewContext(queryTokens))
	hasExplicitDashboardContext := explicitReleaseDashboardIntent(queryTokens)
	hasScopedReleaseContext := tokenContains(queryTokens, "phased") ||
		(tokenContains(queryTokens, "beta") && tokenContains(queryTokens, "review"))
	if hasScopedReleaseContext && (!hasExplicitDashboardContext || !hasCrossSurfaceContext) {
		return false
	}
	if hasExplicitDashboardContext {
		return true
	}
	return hasCrossSurfaceContext
}

func explicitReleaseDashboardIntent(queryTokens []string) bool {
	return tokenContainsAny(queryTokens, []string{"pipeline", "dashboard", "overview"}) &&
		(tokenContains(queryTokens, "release") ||
			(testFlightContext(queryTokens) &&
				(appStoreContext(queryTokens) || appReviewContext(queryTokens))))
}

func statusQueryIntent(queryTokens []string) bool {
	return tokenContainsAny(queryTokens, []string{"check", "verify", "monitor", "watch", "status", "pipeline", "dashboard", "overview"})
}

func mutationQueryIntent(queryTokens []string) bool {
	return tokenContains(queryTokens, "upload") || unambiguousMutationQueryIntent(queryTokens)
}

func unambiguousMutationQueryIntent(queryTokens []string) bool {
	return tokenContainsAny(queryTokens, []string{
		"create", "update", "edit", "delete", "remove", "set", "pause", "resume",
		"start", "stop", "cancel", "complete", "submit", "publish", "distribute", "enable", "disable",
	})
}

// compoundTokenContains reports whether the query names a hyphenated command
// leaf either as a single compound token, such as "reset-id", or as the
// separate words a natural-language query produces, such as "reset ... id".
func compoundTokenContains(queryTokens []string, term string) bool {
	if tokenContains(queryTokens, term) {
		return true
	}
	parts := strings.Split(term, "-")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if !tokenContains(queryTokens, part) {
			return false
		}
	}
	return true
}

func tokenContainsAny(tokens, terms []string) bool {
	for _, term := range terms {
		if tokenContains(tokens, term) {
			return true
		}
	}
	return false
}

func aliasesFor(token string) []string {
	switch token {
	case "ship", "shipping":
		return []string{"publish", "submit", "release"}
	case "submission", "submissions":
		return []string{"submit", "review", "appstore"}
	case "review":
		return []string{"submit", "submission", "appstore"}
	case "beta":
		return []string{"testflight"}
	case "tester", "testers", "user", "users":
		return []string{"tester", "testers", "beta-testers", "testflight"}
	case "external":
		return []string{"testflight", "beta", "tester", "testers", "group", "groups"}
	case "cert", "certs":
		return []string{"certificate", "certificates"}
	case "provisioning":
		return []string{"profiles", "profile"}
	case "ipa", "binary":
		return []string{"build", "upload", "uploads"}
	case "appstore", "store":
		return []string{"appstore", "app", "review", "publish"}
	default:
		return nil
	}
}

func commandFlags(cmd *ffcli.Command) []string {
	if cmd.FlagSet == nil {
		return nil
	}
	flags := make([]string, 0)
	visitCommandFlagText(cmd, func(text string) { flags = append(flags, text) })
	return flags
}

func visitCommandFlagText(cmd *ffcli.Command, visit func(string)) {
	if cmd.FlagSet == nil {
		return
	}
	cmd.FlagSet.VisitAll(func(f *flag.Flag) {
		if f == nil || shared.IsFlagAlias(f) {
			return
		}
		visit(f.Name)
		if strings.TrimSpace(f.Usage) != "" {
			visit(f.Usage)
		}
	})
}

func extractExamples(longHelp string) []string {
	if longHelp == "" {
		return nil
	}
	examples := make([]string, 0)
	var section exampleSection
	for line := range strings.SplitSeq(longHelp, "\n") {
		line = strings.TrimSpace(line)
		if section.includes(line) {
			examples = append(examples, line)
		}
		if section.done {
			break
		}
	}
	return examples
}

type exampleSection struct {
	inExamples bool
	hasExample bool
	done       bool
}

func (s *exampleSection) includes(line string) bool {
	if s.done {
		return false
	}
	if strings.EqualFold(line, "Examples:") {
		s.inExamples = true
		return false
	}
	if !s.inExamples {
		return false
	}
	if line == "" {
		s.done = s.hasExample
	}
	if strings.HasPrefix(line, "asc ") {
		s.hasExample = true
		return true
	}
	return false
}

func searchRows(results []SearchResult) [][]string {
	rows := make([][]string, 0, len(results))
	for _, result := range results {
		rows = append(rows, []string{
			fmt.Sprintf("%d", result.Score),
			result.Command,
			result.Summary,
			summarizeMatches(result.Matched),
		})
	}
	return rows
}

func summarizeMatches(matches []string) string {
	const maxMatches = 6
	if len(matches) <= maxMatches {
		return strings.Join(matches, ", ")
	}
	return strings.Join(matches[:maxMatches], ", ") + fmt.Sprintf(", +%d more", len(matches)-maxMatches)
}

func normalizeQuery(query string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
}

func lowercaseForTokenScan(text string) string {
	hasUpper := false
	for i := 0; i < len(text); i++ {
		b := text[i]
		if b >= 0x80 {
			return strings.ToLower(text)
		}
		if b >= 'A' && b <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return text
	}
	buf := make([]byte, len(text))
	for i := 0; i < len(text); i++ {
		b := text[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		buf[i] = b
	}
	return string(buf)
}

func isTokenStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func isFoldableTokenByte(b byte) bool {
	return isTokenStartByte(b) || (b >= 'A' && b <= 'Z')
}

func scanUniqueTokens(out []string, text string, seen map[string]struct{}) []string {
	if text == "" {
		return out
	}
	lower := lowercaseForTokenScan(text)
	for i := 0; i < len(lower); {
		if !isTokenStartByte(lower[i]) {
			i++
			continue
		}
		start := i
		i++
		for i < len(lower) && (isTokenStartByte(lower[i]) || lower[i] == '-') {
			i++
		}
		tok := lower[start:i]
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return out
}

func uniqueTokensWithMap(text string, seen map[string]struct{}) []string {
	clear(seen)
	out := scanUniqueTokens(nil, text, seen)
	if len(out) == 0 {
		return nil
	}
	return out
}

func appendUniqueTokens(dst []string, seen map[string]struct{}, texts ...string) []string {
	clear(seen)
	for _, text := range texts {
		dst = scanUniqueTokens(dst, text, seen)
	}
	if len(dst) == 0 {
		return nil
	}
	return dst
}

func mergeUniqueStrings(seen map[string]struct{}, groups ...[]string) []string {
	clear(seen)
	total := 0
	for _, g := range groups {
		total += len(g)
	}
	if total == 0 {
		return nil
	}
	out := make([]string, 0, total)
	for _, g := range groups {
		for _, v := range g {
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func uniqueTokens(text string) []string {
	if text == "" {
		return nil
	}
	seen := make(map[string]struct{}, 16)
	out := scanUniqueTokens(nil, text, seen)
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeLowerTrim(s string) string {
	trimmed := strings.TrimSpace(s)
	return lowercaseForTokenScan(trimmed)
}

func prepareTerm(raw string) preparedTerm {
	norm := normalizeLowerTrim(raw)
	if norm == "" {
		return preparedTerm{}
	}
	return preparedTerm{
		raw:       norm,
		forms:     searchTokenFormsNormalized(norm),
		hasHyphen: strings.IndexByte(norm, '-') >= 0,
	}
}

func searchTokenFormsNormalized(token string) [3]string {
	forms := [3]string{token}
	if len(token) > 4 && strings.HasSuffix(token, "ies") {
		forms[1] = token[:len(token)-3] + "y"
	} else {
		if len(token) > 3 && strings.HasSuffix(token, "es") {
			forms[1] = token[:len(token)-2]
		}
		if len(token) > 3 && strings.HasSuffix(token, "s") &&
			!strings.HasSuffix(token, "ss") &&
			!strings.HasSuffix(token, "us") &&
			!strings.HasSuffix(token, "is") {
			forms[2] = token[:len(token)-1]
		}
	}
	return forms
}

func (doc *commandDoc) ensurePrepared() {
	if doc.prepared != nil {
		return
	}
	scratch := make(map[string]struct{}, len(doc.AllTokens))
	doc.prepared = buildPreparedDocIndex(doc, scratch)
}

func addTokensToPrepared(p *preparedDocIndex, tokens []string, bit fieldMask, isPath, normalized bool) {
	for _, rawTok := range tokens {
		tok := rawTok
		if !normalized {
			tok = normalizeLowerTrim(rawTok)
			if tok == "" {
				continue
			}
		}
		p.raw[tok] |= bit
		if isPath {
			for _, f := range searchTokenFormsNormalized(tok) {
				if f != "" {
					p.stems[f] |= fieldPathExact
				}
			}
		}
		if strings.IndexByte(tok, '-') < 0 {
			for _, f := range searchTokenFormsNormalized(tok) {
				if f != "" {
					p.stems[f] |= bit
				}
			}
			continue
		}
		rest := tok
		for {
			idx := strings.IndexByte(rest, '-')
			part := rest
			if idx >= 0 {
				part = rest[:idx]
			}
			if part != "" {
				for _, f := range searchTokenFormsNormalized(part) {
					if f != "" {
						p.stems[f] |= bit
					}
				}
			}
			if idx < 0 {
				break
			}
			rest = rest[idx+1:]
		}
	}
}

func buildPreparedDocIndex(doc *commandDoc, scratch map[string]struct{}) *preparedDocIndex {
	commandNoASC := strings.TrimPrefix(doc.Command, "asc ")
	var leafForms [3]string
	lastSpace := strings.LastIndexByte(commandNoASC, ' ')
	leaf := commandNoASC
	if lastSpace >= 0 {
		leaf = commandNoASC[lastSpace+1:]
	}
	if leaf != "" {
		leafForms = searchTokenForms(leaf)
	}
	approx := len(doc.AllTokens)
	if approx < len(doc.PathTokens)+len(doc.TextTokens)+len(doc.FlagTokens) {
		approx = len(doc.PathTokens) + len(doc.TextTokens) + len(doc.FlagTokens)
	}
	p := &preparedDocIndex{
		raw:          make(map[string]fieldMask, approx),
		stems:        make(map[string]fieldMask, approx*2),
		commandNoASC: commandNoASC,
		leafForms:    leafForms,
	}
	norm := doc.normalized
	addTokensToPrepared(p, doc.PathTokens, fieldPath, true, norm)
	addTokensToPrepared(p, doc.SummaryTokens, fieldSummary, false, norm)
	addTokensToPrepared(p, doc.UsageTokens, fieldUsage, false, norm)
	addTokensToPrepared(p, doc.FlagTokens, fieldFlag, false, norm)
	addTokensToPrepared(p, doc.ExampleTokens, fieldExample, false, norm)
	addTokensToPrepared(p, doc.HelpTokens, fieldHelp, false, norm)

	if norm {
		p.allNormalized = doc.AllTokens
	} else {
		clear(scratch)
		allNorm := make([]string, 0, len(doc.AllTokens))
		for _, rawTok := range doc.AllTokens {
			tok := normalizeLowerTrim(rawTok)
			if tok == "" {
				continue
			}
			if _, ok := scratch[tok]; ok {
				continue
			}
			scratch[tok] = struct{}{}
			allNorm = append(allNorm, tok)
		}
		p.allNormalized = allNorm
	}
	return p
}

func (p *preparedDocIndex) lookupFields(term preparedTerm) fieldMask {
	if term.raw == "" {
		return 0
	}
	mask := p.raw[term.raw]
	if !term.hasHyphen {
		for _, f := range term.forms {
			if f != "" {
				mask |= p.stems[f]
			}
		}
	} else {
		var pathMask fieldMask
		for _, f := range term.forms {
			if f != "" {
				pathMask |= p.stems[f]
			}
		}
		mask |= pathMask & fieldPathExact
	}
	return mask
}

type fuzzyMatch struct {
	token string
	score int
	dist  int
}

func (m fuzzyMatch) betterThan(other fuzzyMatch) bool {
	if other.token == "" {
		return true
	}
	if m.score != other.score {
		return m.score < other.score
	}
	if m.dist != other.dist {
		return m.dist < other.dist
	}
	return m.token < other.token
}

type vocabMatch struct {
	fuzzyMatch
	docs []int
}

func buildVocabDocs(docs []commandDoc) map[string][]int {
	vocabDocs := make(map[string][]int, len(docs)*4)
	for docIdx := range docs {
		doc := &docs[docIdx]
		doc.ensurePrepared()
		for _, normTok := range doc.prepared.allNormalized {
			vocabDocs[normTok] = append(vocabDocs[normTok], docIdx)
		}
	}
	return vocabDocs
}

func computeCorpusFuzzyMatches(docs []commandDoc, vocabDocs map[string][]int, fuzzyTerms map[string]struct{}) map[string]map[int]string {
	if len(fuzzyTerms) == 0 || len(docs) == 0 {
		return nil
	}
	if vocabDocs == nil {
		vocabDocs = buildVocabDocs(docs)
	}

	out := make(map[string]map[int]string, len(fuzzyTerms))
	for term := range fuzzyTerms {
		matches := make([]vocabMatch, 0, 32)
		for tok, docIDs := range vocabDocs {
			if score, dist, ok := suggest.ScoreNormalizedCandidate(term, tok); ok {
				matches = append(matches, vocabMatch{
					fuzzyMatch: fuzzyMatch{token: tok, score: score, dist: dist},
					docs:       docIDs,
				})
			}
		}
		if len(matches) == 0 {
			continue
		}
		sort.Slice(matches, func(i, j int) bool {
			return matches[i].betterThan(matches[j].fuzzyMatch)
		})
		perDoc := make(map[int]string, len(docs)/4)
		for _, m := range matches {
			for _, docIdx := range m.docs {
				if _, exists := perDoc[docIdx]; !exists {
					perDoc[docIdx] = m.token
				}
			}
		}
		out[term] = perDoc
	}
	return out
}

func tokenContains(tokens []string, term string) bool {
	for _, token := range tokens {
		if searchTokensMatch(token, term) {
			return true
		}
	}
	return false
}

func exactTokenContains(tokens []string, term string) bool {
	termForms := searchTokenForms(strings.ToLower(strings.TrimSpace(term)))
	for _, token := range tokens {
		if searchTokenFormsOverlap(searchTokenForms(strings.ToLower(strings.TrimSpace(token))), termForms) {
			return true
		}
	}
	return false
}

func searchTokensMatch(token, term string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	term = strings.ToLower(strings.TrimSpace(term))
	if token == "" || term == "" {
		return false
	}
	if token == term {
		return true
	}

	termForms := searchTokenForms(term)
	for tokenPart := range strings.SplitSeq(token, "-") {
		if searchTokenFormsOverlap(searchTokenForms(tokenPart), termForms) {
			return true
		}
	}
	return false
}

func sameSearchStem(left, right string) bool {
	left = strings.ToLower(strings.TrimSpace(left))
	right = strings.ToLower(strings.TrimSpace(right))
	return left != "" && right != "" && searchTokenFormsOverlap(searchTokenForms(left), searchTokenForms(right))
}

func searchTokenForms(token string) [3]string {
	forms := [3]string{token}
	if len(token) > 4 && strings.HasSuffix(token, "ies") {
		forms[1] = strings.TrimSuffix(token, "ies") + "y"
	} else {
		if len(token) > 3 && strings.HasSuffix(token, "es") {
			forms[1] = strings.TrimSuffix(token, "es")
		}
		if len(token) > 3 && strings.HasSuffix(token, "s") &&
			!strings.HasSuffix(token, "ss") &&
			!strings.HasSuffix(token, "us") &&
			!strings.HasSuffix(token, "is") {
			forms[2] = strings.TrimSuffix(token, "s")
		}
	}
	// Preserve normalization after suffix checks, including for direct callers.
	for i := range forms {
		forms[i] = strings.ToLower(strings.TrimSpace(forms[i]))
	}
	return forms
}

func searchTokenFormsOverlap(left, right [3]string) bool {
	for _, leftForm := range left {
		if leftForm == "" {
			continue
		}
		for _, rightForm := range right {
			if leftForm == rightForm {
				return true
			}
		}
	}
	return false
}
