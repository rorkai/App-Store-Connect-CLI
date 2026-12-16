package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestSearchCommandsStreamingFields(t *testing.T) {
	commands := []*ffcli.Command{
		{
			Name:        "cities",
			ShortHelp:   "Search Keywords",
			LongHelp:    "eXAMPLES:\n\n  asc cities --İndex files\n\neXAMPLES:\n  asc cities --not-an-example",
			Subcommands: []*ffcli.Command{{Name: "beta--reports"}},
		},
		{Name: "tools", ShortHelp: "Dork\x11Cork"},
	}
	for _, tc := range []struct {
		query, command string
		score          int
		matched        []string
	}{
		{"index", "asc cities", 28, []string{"query:index", "example:index", "help:index"}},
		{"not-an-example", "asc cities", 10, []string{"query:not-an-example", "help:not-an-example"}},
		{"keywords", "asc cities", 35, []string{"query:keywords", "summary:keywords"}},
		{"city beta--report", "asc cities beta--reports", 185, []string{"query:city", "command:city", "usage:city", "query:beta--report", "command:beta--report", "command-leaf:beta--report"}},
		{"bork", "asc tools", 8, []string{"query:bork", "fuzzy:cork"}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			got := SearchCommands(commands, tc.query, 1)
			if len(got.Results) != 1 {
				t.Fatalf("want one result, got %+v", got.Results)
			}
			result := got.Results[0]
			if result.Command != tc.command || result.Score != tc.score || !slices.Equal(result.Matched, tc.matched) {
				t.Fatalf("got %+v, want command %q score %d matches %v", result, tc.command, tc.score, tc.matched)
			}
			if result.Command == "asc cities" && !slices.Equal(result.Examples, []string{"asc cities --İndex files"}) {
				t.Fatalf("unexpected examples %q", result.Examples)
			}
		})
	}
}

func TestParseInterspersedSearchFlagsPreservesErrorPrecedence(t *testing.T) {
	t.Run("escaped profile query", func(t *testing.T) {
		fs := flag.NewFlagSet("search", flag.ContinueOnError)
		fs.Int("limit", defaultLimit, "")
		args := []string{"--profile", "staging"}

		got, err := parseInterspersedSearchFlags(fs, args)
		if err != nil || !slices.Equal(got, args) {
			t.Fatalf("parseInterspersedSearchFlags() = %q, %v, want escaped query unchanged", got, err)
		}
	})

	t.Run("earlier invalid value", func(t *testing.T) {
		fs := flag.NewFlagSet("search", flag.ContinueOnError)
		fs.Int("limit", defaultLimit, "")

		_, err := parseInterspersedSearchFlags(fs, []string{
			"query", "--limit", "nope", "--profile", "staging",
		})
		if err == nil || !strings.Contains(err.Error(), `invalid value "nope" for --limit`) {
			t.Fatalf("parseInterspersedSearchFlags() error = %v, want the invalid-limit error", err)
		}
	})

	t.Run("misplaced root profile", func(t *testing.T) {
		fs := flag.NewFlagSet("search", flag.ContinueOnError)
		fs.Int("limit", defaultLimit, "")

		_, err := parseInterspersedSearchFlags(fs, []string{"query", "--profile", "staging"})
		if err == nil || err.Error() != "`--profile` must appear before positional arguments" {
			t.Fatalf("parseInterspersedSearchFlags() error = %v, want the profile-placement error", err)
		}
	})
}

func TestScoreCommandDocSkipsSelfReferentialAliases(t *testing.T) {
	docs := []commandDoc{{
		Command:    "asc foo",
		PathTokens: []string{"tester"},
	}}

	results := scoreCommandDocsWithVocab(docs, nil, "tester")

	if len(results) != 1 || results[0].result.Score != 60 {
		t.Fatalf("expected direct path-token score 60, got %#v", results)
	}
	if slices.Contains(results[0].result.Matched, "alias:tester") {
		t.Fatalf("expected self alias to be skipped, got matches %v", results[0].result.Matched)
	}
}

func TestCommandPathScorePrefersWholeSegmentsOverHyphenatedComponents(t *testing.T) {
	tests := []struct {
		name string
		doc  commandDoc
		term string
		want int
	}{
		{
			name: "whole path segment",
			doc:  commandDoc{Command: "asc web apps create", PathTokens: []string{"web", "apps", "create"}},
			term: "app",
			want: exactPathTokenScore,
		},
		{
			name: "hyphenated component",
			doc:  commandDoc{Command: "asc app-events create", PathTokens: []string{"app-events", "create"}},
			term: "app",
			want: compoundPathTokenScore,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			doc := test.doc
			doc.ensurePrepared()
			got, _ := scorePreparedTerm(&doc, prepareTerm(test.term), "query:"+test.term, "")
			if got != test.want {
				t.Fatalf("scorePreparedTerm(%q, %q) = %d, want %d", test.doc.Command, test.term, got, test.want)
			}
		})
	}
}

func TestExactLeafQueryTokenMatchesWholeLeafOnly(t *testing.T) {
	queryGroups := []preparedQueryToken{
		{raw: "build", term: prepareTerm("build")},
		{raw: "status", term: prepareTerm("status")},
	}
	if token, ok := exactLeafQueryTokenPrepared(searchTokenForms("status"), queryGroups); !ok || token != "status" {
		t.Fatalf("exactLeafQueryTokenPrepared() = %q, %t, want status, true", token, ok)
	}
	if token, ok := exactLeafQueryTokenPrepared(searchTokenForms("domain-status"), queryGroups); ok {
		t.Fatalf("exactLeafQueryTokenPrepared() = %q, true, want compound leaf not to match", token)
	}
}

func TestScoreTermDoesNotStackExactCommandAndPathTokenScores(t *testing.T) {
	doc := commandDoc{
		Command:    "asc search",
		PathTokens: []string{"search"},
	}
	doc.ensurePrepared()

	score, matched := scorePreparedTerm(&doc, prepareTerm("search"), "query:search", "")

	if score != 120 {
		t.Fatalf("expected exact command score only, got %d with matches %v", score, matched)
	}
}

func TestScoreTermDoesNotStackExactCommandWithSelfReferentialHelpText(t *testing.T) {
	doc := commandDoc{
		Command:       "asc search",
		Summary:       "Search asc commands and examples.",
		Usage:         "asc search [flags] <query>",
		Examples:      []string{`asc search "external testers"`},
		PathTokens:    []string{"search"},
		SummaryTokens: []string{"search"},
		UsageTokens:   []string{"search"},
		ExampleTokens: []string{"search"},
		HelpTokens:    []string{"search"},
		FlagTokens:    []string{"search"},
	}
	doc.ensurePrepared()

	score, matched := scorePreparedTerm(&doc, prepareTerm("search"), "query:search", "")

	if score != 120 {
		t.Fatalf("expected exact command score only, got %d with matches %v", score, matched)
	}

	for _, unexpected := range []string{"summary:search", "usage:search", "flag:search", "example:search", "help:search"} {
		if slices.Contains(matched, unexpected) {
			t.Fatalf("expected exact command match to skip %q, got matches %v", unexpected, matched)
		}
	}
}

func TestScoreCommandDocsIgnoresLeadingASCToken(t *testing.T) {
	docs := []commandDoc{
		{
			Command:    "asc builds upload",
			Summary:    "Upload a build.",
			Usage:      "asc builds upload [flags]",
			PathTokens: []string{"builds", "upload"},
			AllTokens:  []string{"builds", "upload"},
		},
		{
			Command:    "asc apps list",
			Summary:    "List apps.",
			Usage:      "asc apps list [flags]",
			PathTokens: []string{"apps", "list"},
			AllTokens:  []string{"apps", "list"},
		},
	}

	results := scoreCommandDocsWithVocab(docs, nil, "asc build upload")

	if len(results) != 1 {
		t.Fatalf("expected only the build upload result, got %#v", results)
	}
	if results[0].result.Command != "asc builds upload" {
		t.Fatalf("expected build upload result, got %#v", results[0].result)
	}
	if slices.Contains(results[0].result.Matched, "command:asc") {
		t.Fatalf("expected leading asc token to be ignored, got matches %v", results[0].result.Matched)
	}
}

func TestTokenContainsDoesNotMatchSubstringInsideToken(t *testing.T) {
	if tokenContains([]string{"relationships"}, "ship") {
		t.Fatal("expected ship not to match relationships")
	}
	if tokenContains([]string{"real"}, "zzzz-not-real") {
		t.Fatal("expected a hyphenated query not to match one of its components")
	}
}

func TestTokenContainsMatchesSingularPluralAndHyphenatedComponents(t *testing.T) {
	tests := []struct {
		name   string
		tokens []string
		term   string
	}{
		{name: "singular query", tokens: []string{"builds"}, term: "build"},
		{name: "plural query", tokens: []string{"build"}, term: "builds"},
		{name: "ies plural", tokens: []string{"categories"}, term: "category"},
		{name: "es plural", tokens: []string{"classes"}, term: "class"},
		{name: "singular ending s", tokens: []string{"statuses"}, term: "status"},
		{name: "hyphenated component", tokens: []string{"app-store-releases"}, term: "app"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if !tokenContains(test.tokens, test.term) {
				t.Fatalf("expected %q to match tokens %v", test.term, test.tokens)
			}
		})
	}
}

func TestScopedAuthActionIntentPrefersEverySupportedActionOverStatus(t *testing.T) {
	tests := []struct {
		name     string
		query    []string
		expected string
	}{
		{name: "auth init", query: []string{"auth", "init", "status"}, expected: "asc auth init"},
		{name: "auth login", query: []string{"auth", "login", "status"}, expected: "asc auth login"},
		{name: "auth export-to-config", query: []string{"auth", "export-to-config", "status"}, expected: "asc auth export-to-config"},
		{name: "auth export alias", query: []string{"auth", "export", "status"}, expected: "asc auth export-to-config"},
		{name: "auth switch", query: []string{"auth", "switch", "status"}, expected: "asc auth switch"},
		{name: "auth logout", query: []string{"auth", "logout", "status"}, expected: "asc auth logout"},
		{name: "auth doctor", query: []string{"auth", "doctor", "status"}, expected: "asc auth doctor"},
		{name: "auth issuer-id", query: []string{"auth", "issuer-id", "status"}, expected: "asc auth issuer-id"},
		{name: "auth issuer id split", query: []string{"auth", "issuer", "id", "status"}, expected: "asc auth issuer-id"},
		{name: "auth token", query: []string{"auth", "token", "status"}, expected: "asc auth token"},
		{name: "StoreKit login", query: []string{"storekit", "auth", "login", "status"}, expected: "asc storekit auth login"},
		{name: "StoreKit switch", query: []string{"storekit", "auth", "switch", "status"}, expected: "asc storekit auth switch"},
		{name: "StoreKit doctor", query: []string{"storekit", "auth", "doctor", "status"}, expected: "asc storekit auth doctor"},
		{name: "StoreKit logout", query: []string{"storekit", "auth", "logout", "status"}, expected: "asc storekit auth logout"},
		{name: "Ads login", query: []string{"ads", "auth", "login", "status"}, expected: "asc ads auth login"},
		{name: "Ads discover", query: []string{"ads", "auth", "discover", "status"}, expected: "asc ads auth discover"},
		{name: "Ads switch", query: []string{"ads", "auth", "switch", "status"}, expected: "asc ads auth switch"},
		{name: "Ads token", query: []string{"ads", "auth", "token", "status"}, expected: "asc ads auth token"},
		{name: "Ads doctor", query: []string{"ads", "auth", "doctor", "status"}, expected: "asc ads auth doctor"},
		{name: "Ads logout", query: []string{"ads", "auth", "logout", "status"}, expected: "asc ads auth logout"},
		{name: "web login", query: []string{"web", "auth", "login", "status"}, expected: "asc web auth login"},
		{name: "web capabilities", query: []string{"web", "auth", "capabilities", "status"}, expected: "asc web auth capabilities"},
		{name: "web logout", query: []string{"web", "auth", "logout", "status"}, expected: "asc web auth logout"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			target, _, ok := scopedAuthActionIntent(test.query)
			if !ok {
				t.Fatal("expected an auth action intent")
			}
			if target != test.expected {
				t.Fatalf("scopedAuthActionIntent() = %q, want %q", target, test.expected)
			}
		})
	}
}

func TestScopedCanonicalIntentPrefersMostSpecificNamedLeaf(t *testing.T) {
	tests := []struct {
		name     string
		query    []string
		expected string
	}{
		{name: "metadata flat sibling", query: []string{"metadata", "plan", "status"}, expected: "asc metadata plan"},
		{name: "metadata nested keywords plan", query: []string{"metadata", "keywords", "plan", "status"}, expected: "asc metadata keywords plan"},
		{name: "metadata nested keywords apply", query: []string{"metadata", "keywords", "apply", "status"}, expected: "asc metadata keywords apply"},
		{name: "metadata nested keywords push", query: []string{"metadata", "keywords", "push", "status"}, expected: "asc metadata keywords push"},
		{name: "metadata nested keywords audit", query: []string{"metadata", "keywords", "audit", "status"}, expected: "asc metadata keywords audit"},
		{name: "metadata keywords group", query: []string{"metadata", "keywords", "status"}, expected: "asc metadata keywords"},
		{name: "analytics compound split", query: []string{"product", "pages", "analytics", "dashboard"}, expected: "asc web analytics product-pages"},
		{name: "analytics compound hyphenated", query: []string{"product-pages", "analytics", "dashboard"}, expected: "asc web analytics product-pages"},
		{name: "analytics in app events split", query: []string{"in", "app", "events", "analytics", "dashboard"}, expected: "asc web analytics in-app-events"},
		{name: "analytics app clips split", query: []string{"app", "clips", "analytics", "dashboard"}, expected: "asc web analytics app-clips"},
		{name: "analytics overview fallback", query: []string{"analytics", "overview"}, expected: "asc web analytics overview"},
		{name: "beta cancellation stays on TestFlight", query: []string{"cancel", "beta", "review", "submission", "status"}, expected: "asc testflight review submissions view"},
		{name: "beta app review cancellation stays on TestFlight", query: []string{"cancel", "beta", "app", "review", "submission", "status"}, expected: "asc testflight review submissions view"},
		{name: "cross-surface cancellation stays on App Store", query: []string{"cancel", "testflight", "app", "store", "submission", "status"}, expected: "asc submit cancel"},
		{name: "cross-surface App Review cancellation stays on App Store", query: []string{"cancel", "testflight", "and", "app", "review", "submission", "status"}, expected: "asc submit cancel"},
		{name: "explicit beta and App Review cancellation is cross-surface", query: []string{"cancel", "testflight", "beta", "and", "app", "review", "submission", "status"}, expected: "asc submit cancel"},
		{name: "implicit TestFlight App Review cancellation stays scoped", query: []string{"cancel", "testflight", "app", "review", "submission", "status"}, expected: "asc testflight review submissions view"},
		{name: "status conjunction does not imply cross-surface cancellation", query: []string{"cancel", "testflight", "app", "review", "submission", "and", "status"}, expected: "asc testflight review submissions view"},
		{name: "agreement download", query: []string{"download", "apple", "developer", "agreement", "status"}, expected: "asc web agreements download"},
		{name: "Xcode Cloud workflow duplicate", query: []string{"duplicate", "xcode", "cloud", "workflow", "status"}, expected: "asc xcode-cloud workflows duplicate"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			target, _, ok := scopedCanonicalIntent(test.query)
			if !ok {
				t.Fatalf("expected scoped intent for %v", test.query)
			}
			if target != test.expected {
				t.Fatalf("expected %q, got %q", test.expected, target)
			}
		})
	}
}

func TestScopedCanonicalIntentLeavesAppReviewDashboardForAggregateStatus(t *testing.T) {
	target, _, ok := scopedCanonicalIntent([]string{"testflight", "and", "app", "review", "dashboard"})
	if ok {
		t.Fatalf("expected aggregate dashboard scoring, got scoped target %q", target)
	}
}

func TestScopedCanonicalIntentRequiresWorkflowForXcodeCloudDuplicate(t *testing.T) {
	for _, query := range [][]string{
		{"duplicate", "xcode", "cloud", "artifact"},
		{"duplicate", "xcode", "cloud", "build", "run", "status"},
	} {
		t.Run(strings.Join(query, "-"), func(t *testing.T) {
			target, reason, _ := scopedCanonicalIntent(query)
			if target == "asc xcode-cloud workflows duplicate" || reason == "canonical:xcode-cloud-workflow-duplicate" {
				t.Fatalf("expected non-workflow Xcode Cloud routing, got duplicate target %q", target)
			}
		})
	}
}

func TestScopedCanonicalIntentLeavesTestFlightAgreementDownloadUnscoped(t *testing.T) {
	for _, query := range [][]string{
		{"download", "testflight", "beta", "license", "agreement"},
		{"download", "beta", "license", "agreement"},
	} {
		t.Run(strings.Join(query, "-"), func(t *testing.T) {
			target, reason, _ := scopedCanonicalIntent(query)
			if target == "asc web agreements download" || reason == "canonical:agreement-download" {
				t.Fatalf("expected TestFlight agreement scoring, got scoped target %q", target)
			}
		})
	}
}

func TestUniqueTokensMatchesRegexReference(t *testing.T) {
	re := regexp.MustCompile(`[a-z0-9][a-z0-9-]*`)
	inputs := []string{
		"",
		"---",
		"asc builds upload --app APP_ID",
		"External-Testers & Beta_Groups v2",
		"FOO--bar 123-abc -leading",
		"Unicode Key İndex naïve test-flag",
	}
	for _, in := range inputs {
		got := uniqueTokens(in)
		raw := re.FindAllString(strings.ToLower(in), -1)
		seen := make(map[string]struct{}, len(raw))
		var want []string
		for _, tok := range raw {
			if _, ok := seen[tok]; ok {
				continue
			}
			seen[tok] = struct{}{}
			want = append(want, tok)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("uniqueTokens(%q) = %#v, want %#v", in, got, want)
		}
	}
}

func TestCanonicalBoostKeepsStatusTargetsAlongsideOtherIntents(t *testing.T) {
	tests := []struct {
		query   []string
		command string
		reason  string
	}{
		{[]string{"check", "phased", "release", "app"}, "asc versions phased-release view", "canonical:phased-release-status"},
		{[]string{"check", "phased", "release", "app"}, "asc publish appstore", "canonical:appstore-publish"},
		{[]string{"status", "beta", "review", "phased", "release"}, "asc versions phased-release view", "canonical:phased-release-status"},
		{[]string{"status", "beta", "review", "phased", "release"}, "asc builds beta-app-review-submission view", "canonical:beta-review-status"},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.query, "-")+"/"+test.command, func(t *testing.T) {
			boost, reason := resolveQueryCanonicalBoost(test.query).match(test.command)
			if boost != canonicalIntentBoost || reason != test.reason {
				t.Fatalf("match(%q) = %d, %q; want %d, %q", test.command, boost, reason, canonicalIntentBoost, test.reason)
			}
		})
	}
}

func TestSearchInterspersedPrettyPromotesTTYDefaultToJSON(t *testing.T) {
	for _, key := range []string{
		"ASC_DEFAULT_OUTPUT",
		"CI",
		"GITHUB_ACTIONS",
		"GITLAB_CI",
		"CIRCLECI",
		"BUILDKITE",
		"BITRISE_IO",
		"TF_BUILD",
		"TRAVIS",
		"APPVEYOR",
		"TEAMCITY_VERSION",
		"JENKINS_URL",
	} {
		t.Setenv(key, "")
	}
	shared.ResetDefaultOutputFormat()
	t.Cleanup(shared.ResetDefaultOutputFormat)

	commands := func() []*ffcli.Command {
		return []*ffcli.Command{
			{
				Name: "builds",
				Subcommands: []*ffcli.Command{
					{
						Name:      "upload",
						ShortHelp: "Upload a build.",
					},
				},
			},
		}
	}

	t.Run("promotes tty default to indented json", func(t *testing.T) {
		var out, errOut bytes.Buffer
		d := &shared.Deps{
			IO: &shared.IO{
				Out:       &out,
				ErrOut:    &errOut,
				StdoutTTY: true,
			},
		}

		cmd := NewSearchCommand(d, commands)
		if err := cmd.ParseAndRun(context.Background(), []string{"upload", "--pretty"}); err != nil {
			t.Fatalf("ParseAndRun() error = %v, stderr = %q", err, errOut.String())
		}

		got := out.String()
		if !strings.Contains(got, "\n  \"") {
			t.Fatalf("expected indented JSON output, got %q", got)
		}
		var resp SearchResponse
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("expected valid JSON output, unmarshal error = %v, output = %q", err, got)
		}
		if resp.Query != "upload" || resp.Count == 0 {
			t.Fatalf("unexpected search response %+v", resp)
		}
	})

	t.Run("rejects explicit table output with pretty", func(t *testing.T) {
		var out, errOut bytes.Buffer
		d := &shared.Deps{
			IO: &shared.IO{
				Out:       &out,
				ErrOut:    &errOut,
				StdoutTTY: true,
			},
		}

		cmd := NewSearchCommand(d, commands)
		err := cmd.ParseAndRun(context.Background(), []string{"upload", "--output", "table", "--pretty"})
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("ParseAndRun() error = %v, want flag.ErrHelp", err)
		}
		if !strings.Contains(errOut.String(), "--pretty is only valid with JSON output") {
			t.Fatalf("expected pretty validation error on stderr, got %q", errOut.String())
		}
	})
}
