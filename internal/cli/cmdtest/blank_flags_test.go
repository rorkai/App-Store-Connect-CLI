package cmdtest

import (
	"context"
	"flag"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var reviewContactFlags = []string{"contact-email", "contact-first-name", "contact-last-name", "contact-phone", "demo-account-name", "demo-account-password", "notes"}

// blankFlagExceptions are all flags that take an empty value on purpose, apart
// from --next, output formats and the filters of commands that list.
var blankFlagExceptions = map[string][]string{
	"asc app-clips default-experiences localizations update": {"subtitle"},
	"asc app-clips invocations localizations update":         {"title"},
	"asc app-clips invocations update":                       {"url"},
	"asc apps info edit":                                     {"description", "keywords", "marketing-url", "promotional-text", "support-url", "whats-new"},
	"asc game-center leaderboard-sets members set":           {"leaderboard-ids"},
	"asc game-center leaderboard-sets v2 members set":        {"leaderboard-ids"},
	"asc iap versions localizations update":                  {"description", "name"},
	"asc localizations download":                             {"locale"},
	"asc localizations update":                               {"description", "keywords", "marketing-url", "name", "privacy-choices-url", "privacy-policy-text", "privacy-policy-url", "promotional-text", "subtitle", "support-url", "whats-new"},
	"asc marketplace search-details update":                  {"catalog-url"},
	"asc marketplace webhooks update":                        {"secret"},
	"asc nominations create":                                 {"notes"},
	"asc nominations update":                                 {"description", "notes"},
	"asc review details-create":                              reviewContactFlags,
	"asc review details-update":                              reviewContactFlags,
	"asc screenshots review-generate":                        {"raw-dir"},
	"asc subscriptions groups versions localizations update": {"custom-app-name", "name"},
	"asc subscriptions pricing plan-availability set":        {"territories"},
	"asc subscriptions versions localizations create":        {"description"},
	"asc subscriptions versions localizations update":        {"description", "name"},
	"asc testflight app-localizations update":                {"description", "feedback-email", "marketing-url", "privacy-policy-url", "tv-os-privacy-policy"},
	"asc testflight review edit":                             reviewContactFlags,
	"asc web apps create":                                    {"password"},
	"asc web xcode-cloud env-vars set":                       {"value"},
	"asc web xcode-cloud env-vars shared set":                {"value"},
	"asc xcode-cloud workflows duplicate":                    {"description"},
}

// A new flag is refused when it is given without a value unless it is added
// here, so an unset shell variable never runs a command as if the flag had been
// left out.
func TestEveryCommandRefusesBlankFlags(t *testing.T) {
	d, _, stderr := newTestDeps(t, stubClient(t, asctest.NewRegistry(t)))
	exceptions := map[string][]string{}
	var walk func(path string, parents []*ffcli.Command, command *ffcli.Command)
	walk = func(path string, parents []*ffcli.Command, command *ffcli.Command) {
		for _, sub := range command.Subcommands {
			walk(path+" "+sub.Name, append(slices.Clone(parents), command), sub)
		}
		if command.FlagSet == nil || command.Exec == nil {
			return
		}
		var flags []*flag.Flag
		command.FlagSet.VisitAll(func(f *flag.Flag) {
			if !shared.IsBoolFlagValue(f) && !shared.IsFlagAlias(f) {
				flags = append(flags, f)
			}
		})
		lists := command.Name == "list" || strings.HasSuffix(command.Name, "-list") || command.Name == "count" || command.Name == "view" ||
			slices.ContainsFunc(command.Subcommands, func(sub *ffcli.Command) bool { return sub.Name == "list" })
		// The first blank flag in lexical order is the one reported.
		for _, f := range slices.Backward(flags) {
			blank := ""
			if _, ok := f.Value.(*shared.OnceCSVValue); ok {
				blank = ","
			}
			if command.FlagSet.Set(f.Name, blank) != nil {
				continue // refused while parsing
			}
			if shared.BlankFlagAllowed(command, f) {
				if !lists && f.Name != "next" && f.Name != "output" && !strings.HasSuffix(f.Name, "format") {
					exceptions[path] = append([]string{f.Name}, exceptions[path]...)
				}
				continue
			}
			if len(parents) == 0 {
				continue // checked through the subcommands
			}
			stderr.Reset()
			err := command.Exec(context.Background(), nil)
			if want := "Error: --" + f.Name + " must not be empty\n"; err == nil || stderr.String() != want {
				t.Fatalf("%s: err=%v stderr=%q, want %q", path, err, stderr.String(), want)
			}
		}
	}
	walk("asc", nil, cmd.RootCommandWithDeps("test", d))
	if !maps.EqualFunc(exceptions, blankFlagExceptions, slices.Equal) {
		t.Fatalf("flags that take an empty value = %v, want %v", exceptions, blankFlagExceptions)
	}
}

// An unset shell variable must not widen what a command reads or changes.
func TestBlankFlagsThatNarrowAWriteAreRefused(t *testing.T) {
	for _, test := range []struct {
		flag string
		args []string
	}{
		{"--review-dir", []string{"metadata", "apply", "--app", "123456789", "--version", "1.0", "--dir", "metadata", "--review-dir", "", "--confirm"}},
		{"--locale", []string{"localizations", "upload", "--version", "ver-1", "--path", "localizations", "--locale", ","}},
		{"--locale", []string{"app-setup", "localizations", "upload", "--version", "ver-1", "--path", "localizations", "--locale", ""}},
		{"--platform", []string{"apps", "info", "edit", "--app", "123456789", "--platform", " ", "--locale", "en-US", "--description", "New"}},
		{"--version-id", []string{"apps", "info", "edit", "--app", "123456789", "--version-id", "", "--locale", "en-US", "--description", "New"}},
		{"--response-state", []string{"reviews", "respond-batch", "--app", "123456789", "--file", "replies.json", "--response-state", "", "--confirm"}},
		{"--locale", []string{"screenshots", "upload", "--app", "123456789", "--version", "1.0", "--path", "screenshots", "--device-type", "IPHONE_65", "--locale", "", "--replace", "--confirm"}},
		{"--version-localization", []string{"screenshots", "upload", "--app", "123456789", "--version", "1.0", "--path", "screenshots", "--device-type", "IPHONE_65", "--version-localization", " ", "--replace", "--confirm"}},
		{"--locale", []string{"screenshots", "review-approve", "--output-dir", "review", "--id", "home", "--locale", ""}},
		{"--device", []string{"screenshots", "review-approve", "--output-dir", "review", "--all-ready", "--device", ""}},
		{"--exclude-fields", []string{"versions", "create", "--app", "123456789", "--version", "2.0", "--copy-metadata-from", "1.0", "--exclude-fields", ""}},
		{"--copy-fields", []string{"release", "stage", "--app", "123456789", "--version", "2.0", "--build-id", "build-1", "--copy-metadata-from", "1.0", "--copy-fields", "", "--confirm"}},
		{"--group", []string{"testflight", "config", "export", "--app", "123456789", "--output", "testflight.yaml", "--group", ""}},
		{"--tester", []string{"testflight", "config", "export", "--app", "123456789", "--output", "testflight.yaml", "--include-testers", "--tester", ","}},
		{"--version", []string{"builds", "update", "--app", "123456789", "--latest", "--version", "", "--uses-non-exempt-encryption", "false"}},
		{"--version", []string{"builds", "expire", "--app", "123456789", "--latest", "--version", "", "--confirm"}},
		{"--version", []string{"builds", "expire", "--app", "123456789", "--build-number", "42", "--platform", "IOS", "--version", "", "--confirm"}},
		{"--platform", []string{"builds", "add-groups", "--app", "123456789", "--latest", "--platform", "", "--group", "group-1"}},
		{"--version", []string{"builds", "remove-groups", "--app", "123456789", "--latest", "--version", "", "--group", "group-1", "--confirm"}},
		{"--version", []string{"builds", "individual-testers", "add", "--app", "123456789", "--latest", "--version", "", "--tester", "tester-1"}},
		{"--version", []string{"builds", "individual-testers", "remove", "--app", "123456789", "--latest", "--version", "", "--tester", "tester-1", "--confirm"}},
		{"--version", []string{"builds", "test-notes", "create", "--app", "123456789", "--latest", "--version", "", "--locale", "en-US", "--whats-new", "Notes"}},
		{"--version", []string{"builds", "test-notes", "update", "--app", "123456789", "--latest", "--version", "", "--locale", "en-US", "--whats-new", "Notes"}},
		{"--platform", []string{"builds", "test-notes", "delete", "--app", "123456789", "--latest", "--platform", " ", "--locale", "en-US", "--confirm"}},
		{"--start-date", []string{"pricing", "schedule", "create", "--app", "123456789", "--base-territory", "USA", "--price-point", "PP_USA", "--start-date", ""}},
		{"--eligibilities", []string{"iap", "offer-codes", "create", "--iap-id", "9000000001", "--name", "GIFT", "--prices", "USA:FREE", "--eligibilities", ""}},
		{"--release-type", []string{"versions", "create", "--app", "123456789", "--version", "2.0", "--release-type", ""}},
		{"--secret", []string{"webhooks", "update", "--webhook-id", "WH", "--name", "CI", "--secret", ""}},
		{"--group-id", []string{"game-center", "achievements", "create", "--app", "123456789", "--group-id", "", "--reference-name", "Win", "--vendor-id", "com.example.win", "--points", "10"}},
		{"--include", []string{"metadata", "push", "--app", "123456789", "--version", "1.0", "--dir", "m", "--include", "", "--allow-deletes", "--confirm"}},
		{"--environment", []string{"storekit", "retention-messaging", "endpoint", "delete", "--environment", "", "--confirm"}},
		{"--ad-account", []string{"ads", "ad-accounts", "update", "--ad-account", "", "--file", "rename.json"}},
		{"--install-dir", []string{"profiles", "local", "clean", "--expired", "--install-dir", "", "--confirm"}},
		{"--subscription-id", []string{"subscriptions", "pricing", "summary", "--app", "123456789", "--subscription-id", ""}},
		{"--platform", []string{"screenshots", "list", "--app", "123456789", "--version", "1.2", "--platform", ""}},
		{"--report", []string{"--report", "", "--report-file", "", "schema", "--list"}},
		{"--profile", []string{"--profile", "", "builds", "expire", "--build-id", "build-1", "--confirm"}},
	} {
		t.Run(strings.Join(test.args[:3], " ")+" "+test.flag, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args...)
			if code != cmd.ExitUsage || stdout != "" || !strings.Contains(stderr, test.flag+" must not be empty") {
				t.Fatalf("code=%d stdout=%q stderr=%q, want a refusal naming %s", code, stdout, stderr, test.flag)
			}
		})
	}
}

// A list reads the same page with a blank filter as without it, whichever of
// its filters is blank.
func TestBlankListFiltersFilterNothing(t *testing.T) {
	for _, test := range []struct {
		filters, args []string
		path, query   string
	}{
		{[]string{"bundle-id", "name", "sku"}, []string{"apps", "list"}, "/v1/apps", ""},
		{[]string{"identifier", "name", "platform", "seed-id"}, []string{"bundle-ids", "list"}, "/v1/bundleIds", ""},
		{[]string{"id", "name", "platform", "udid"}, []string{"devices", "list"}, "/v1/devices", ""},
		{[]string{"build-number", "platform", "version"}, []string{"builds", "list", "--app", "123456789"}, "/v1/builds", "filter[app]=123456789&include=preReleaseVersion"},
		{[]string{"build-id", "email", "group"}, []string{"testflight", "testers", "list", "--app", "123456789"}, "/v1/betaTesters", "filter[apps]=123456789"},
		{[]string{"max-price", "territory"}, []string{"iap", "pricing", "price-points", "list", "--iap-id", "9000000001"}, "/v2/inAppPurchases/9000000001/pricePoints", ""},
	} {
		args := test.args
		for _, name := range test.filters {
			args = append(args, "--"+name, "")
		}
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET(test.path, test.query), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":""}}`))
		if _, stderr, code := runWithDeps(t, stubClient(t, reg), args...); code != cmd.ExitSuccess {
			t.Errorf("%s: code=%d stderr=%q", args, code, stderr)
		}
	}
}

// "A,$UNSET,C" must not replace what is there with A and C alone.
func TestReplacementListsWithAnEmptyEntryAreRefused(t *testing.T) {
	for _, test := range []struct {
		flag, value string
		args        []string
	}{
		{"--leaderboard-ids", "A,,C", []string{"game-center", "leaderboard-sets", "members", "set", "--set-id", "S", "--confirm"}},
		{"--leaderboard-ids", ",C", []string{"game-center", "leaderboard-sets", "members", "set", "--set-id", "S", "--confirm"}},
		{"--territories", "NOR,,DEU", []string{"subscriptions", "pricing", "availability", "edit", "--subscription-id", "8000000001"}},
		{"--exclude-territories", "CHN,,USA", []string{"pricing", "availability", "edit", "--app", "123456789", "--all-territories", "--available", "true"}},
		{"--market-settings", "APP_STORE, ", []string{"subscriptions", "update", "--subscription-id", "8000000001"}},
		{"--events", "BUILD_UPLOAD_STATE_UPDATED,", []string{"webhooks", "ensure", "--app", "123456789", "--url", "https://example.com", "--confirm"}},
		{"--prices", "PP_USA,,PP_DEU", []string{"iap", "pricing", "schedules", "create", "--iap-id", "9000000001", "--base-territory", "USA"}},
	} {
		stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), append(test.args, test.flag, test.value)...)
		if code != cmd.ExitUsage || stdout != "" || !strings.Contains(stderr, test.flag+" has an empty entry") {
			t.Fatalf("%s %q: code=%d stdout=%q stderr=%q, want a refusal", test.flag, test.value, code, stdout, stderr)
		}
	}
}

// Commands that read flags after their positional arguments parse them after
// the shared check has run.
func TestBlankFlagAfterAPositionalArgumentIsRefused(t *testing.T) {
	assertUsageExit(t, []string{"schema", "apps", "--method", ""}, "--method must not be empty")
	_, stderr, _ := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "--error-format", "json", "schema", "apps", "--method", "")
	if !strings.Contains(stderr, `"invalid_input"`) || !strings.Contains(stderr, "Check the value of --method") {
		t.Fatalf("stderr = %q, want invalid_input on --method", stderr)
	}
}

func TestBlankReportFileIsRefusedBeforeTheCommandRuns(t *testing.T) {
	assertUsageExit(t, []string{"--report", "junit", "--report-file", " ", "schema", "--list"}, "--report-file is required")
}
