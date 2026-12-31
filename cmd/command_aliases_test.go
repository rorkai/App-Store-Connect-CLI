package cmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
)

// TestResolveCommandAliasesRewritesOnlyUnknownReadVerbs pins where a guessed
// read verb resolves: `get`, `show` or `info` to the group's `view`, and `get` or
// `view` to a group's `info` leaf when it has no `view`. Everything a real subcommand or a
// leaf's own arguments already claim is left as written.
func TestResolveCommandAliasesRewritesOnlyUnknownReadVerbs(t *testing.T) {
	tests := []struct {
		name string
		args string
		want string
	}{
		{name: "get on a group with view", args: "versions get --version-id V", want: "versions view --version-id V"},
		{name: "nested group", args: "builds build-beta-detail get --build-id B", want: "builds build-beta-detail view --build-id B"},
		{name: "root flag before the command", args: "--profile p apps get --id 1", want: "--profile p apps view --id 1"},
		{name: "get on a group whose read leaf is info", args: "builds get --build-id B", want: "builds info --build-id B"},
		{name: "view on a group whose read leaf is info", args: "builds view --build-id B", want: "builds info --build-id B"},
		{name: "info on a group with view", args: "versions info --version-id V", want: "versions view --version-id V"},
		{name: "info after a real subgroup", args: "review submissions info --id S", want: "review submissions-get --id S"},
		{name: "real info leaf is not rewritten", args: "builds info --build-id B", want: "builds info --build-id B"},
		{name: "real info group is not rewritten", args: "apps info list --app A", want: "apps info list --app A"},
		{name: "show on a group with view", args: "iap show --id I", want: "iap view --id I"},
		{name: "show after a real subgroup", args: "review submissions show --id S", want: "review submissions-get --id S"},
		{name: "info that is a group is not a read leaf", args: "app-setup get --app 1", want: "app-setup get --app 1"},
		{name: "group with neither view nor info", args: "review submissions frobnicate --id S", want: "review submissions frobnicate --id S"},
		{name: "real subcommand", args: "versions list --app 1", want: "versions list --app 1"},
		{name: "a leaf's positional is not a command", args: "api GET /v1/apps/get", want: "api GET /v1/apps/get"},
		{name: "after an unknown flag", args: "versions --bogus get", want: "versions --bogus get"},
		{name: "after the terminator", args: "versions -- get", want: "versions -- get"},
		{name: "API resource name at the root", args: "app-infos list --app 1", want: "apps info list --app 1"},
		{name: "API resource name of a nested group at the root", args: "bundle-id-capabilities list --bundle B", want: "bundle-ids capabilities list --bundle B"},
		{name: "path alias then read verb", args: "app-info get --app 1", want: "apps info view --app 1"},
		{name: "nested path alias moves across groups", args: "apps versions list --app 1", want: "versions list --app 1"},
		{name: "path alias after a root flag", args: "--profile p testflight builds list --app 1", want: "--profile p builds list --app 1"},
		{name: "path alias within its group", args: "testflight beta-groups list --app 1", want: "testflight groups list --app 1"},
		{name: "path alias to a group's own child", args: "versions localizations list --version-id V", want: "localizations list --version-id V"},
		{name: "removed v1 group to its v2 replacement", args: "subscriptions localizations list --subscription-id S", want: "subscriptions versions localizations list --subscription-id S"},
		{name: "subscription offer-codes one level up", args: "subscriptions offer-codes list --subscription-id S", want: "subscriptions offers offer-codes list --subscription-id S"},
		{name: "split hyphenated verb", args: "review details create --version-id V", want: "review details-create --version-id V"},
		{name: "split hyphenated read verb", args: "review details view --version-id V", want: "review details-get --version-id V"},
		{name: "split hyphenated list verb", args: "review attachments ls --review-detail X", want: "review attachments-list --review-detail X"},
		{name: "verb after a real subgroup", args: "review submissions get --id S", want: "review submissions-get --id S"},
		{name: "verb after a real subgroup that has it", args: "review submissions list --app A", want: "review submissions list --app A"},
		{name: "verb split before its noun", args: "builds beta-groups add --build-id B --group G", want: "builds add-groups --build-id B --group G"},
		{name: "group given its view's flags", args: "apps info --app A --output json", want: "apps info view --app A --output json"},
		{name: "prerelease version given its view's build selector", args: "builds pre-release-version --build-id B --output json", want: "builds pre-release-version view --build-id B --output json"},
		{name: "beta review given its view's build selector", args: "builds beta-app-review-submission --build-id=B", want: "builds beta-app-review-submission view --build-id=B"},
		{name: "build beta detail given its view's build alias", args: "builds build-beta-detail --build B", want: "builds build-beta-detail view --build B"},
		{name: "build groups given its list's build alias", args: "builds groups --build=B", want: "builds groups list --build=B"},
		{name: "build relationship given an unsupported flag", args: "builds pre-release-version --build-id B --bogus X", want: "builds pre-release-version --build-id B --bogus X"},
		{name: "relationships group given its view's flags", args: "apps info relationships --app A --output json", want: "apps info relationships view --app A --output json"},
		{name: "app-setup availability given its view's flags", args: "app-setup availability --app A", want: "app-setup availability view --app A"},
		{name: "collection group given its list's flags", args: "versions --app A --output json", want: "versions list --app A --output json"},
		{name: "group without a curated leaf", args: "subscriptions --app A", want: "subscriptions --app A"},
		{name: "group given a flag view lacks", args: "apps info --app A --bogus X", want: "apps info --app A --bogus X"},
		{name: "group given flags and a positional", args: "apps info --app A extra", want: "apps info --app A extra"},
		{name: "no hyphenated leaf", args: "review details frobnicate", want: "review details frobnicate"},
		{name: "ls on a group with list", args: "builds ls --app A", want: "builds list --app A"},
		{name: "API resource name in camel case", args: "builds betaGroups list --build-id B", want: "builds groups list --build-id B"},
		{name: "group-scoped add to the build-scoped verb", args: "testflight groups builds add --group-id G --build-id B", want: "builds add-groups --group-id G --build-id B"},
		{name: "short name of a nested offer group", args: "subscriptions intro-offers list --subscription-id S", want: "subscriptions offers introductory list --subscription-id S"},
		{name: "long name of a nested offer group", args: "subscriptions introductory-offers list --subscription-id S", want: "subscriptions offers introductory list --subscription-id S"},
		{name: "subscription prices one level up", args: "subscriptions prices list --subscription-id S", want: "subscriptions pricing prices list --subscription-id S"},
		{name: "subscription availability one level up", args: "subscriptions availability view --subscription-id S", want: "subscriptions pricing availability view --subscription-id S"},
		{name: "subscription review-screenshots one level up", args: "subscriptions review-screenshots view --subscription-id S", want: "subscriptions review screenshots view --subscription-id S"},
		{name: "subscription review-screenshots list chains to view", args: "subscriptions review-screenshots list --subscription-id S", want: "subscriptions review screenshots view --subscription-id S"},
		{name: "subscription group localizations to v2 path", args: "subscriptions groups localizations list --group-id G", want: "subscriptions groups versions localizations list --group-id G"},
		{name: "iap availability one level up", args: "iap availability view --iap-id I", want: "iap pricing availability view --iap-id I"},
		{name: "iap localizations to v2 path", args: "iap localizations list --iap-id I", want: "iap versions localizations list --iap-id I"},
		{name: "iap review-screenshots list to view", args: "iap review-screenshots list --iap-id I", want: "iap review-screenshots view --iap-id I"},
		{name: "pricing availability territories to territory-availabilities", args: "pricing availability territories --app A", want: "pricing availability territory-availabilities --app A"},
		{name: "app availability under apps", args: "apps availability view --app A", want: "pricing availability view --app A"},
		{name: "API resource name for build uploads", args: "build-uploads list --app A", want: "builds uploads list --app A"},
		{name: "group builds given its list's flags", args: "testflight groups builds --group G", want: "testflight groups builds list --group G"},
		{name: "group testers given its list's flags", args: "testflight groups testers --group G", want: "testflight groups testers list --group G"},
		{name: "beta-groups testers given its list's flags", args: "testflight beta-groups testers --group G", want: "testflight groups testers list --group G"},
		{name: "iap pricing price-points given its list's flags", args: "iap pricing price-points --iap-id I", want: "iap pricing price-points list --iap-id I"},
		{name: "xcode-cloud issues given its list's flags", args: "xcode-cloud issues --run-id R", want: "xcode-cloud issues list --run-id R"},
		{name: "xcode-cloud issues given view's id stays unrouted", args: "xcode-cloud issues --id I", want: "xcode-cloud issues --id I"},
		{name: "xcode-cloud artifacts given its list's flags", args: "xcode-cloud artifacts --action-id A", want: "xcode-cloud artifacts list --action-id A"},
		{name: "xcode-cloud artifacts given view's id stays unrouted", args: "xcode-cloud artifacts --id I", want: "xcode-cloud artifacts --id I"},
		{name: "ads acls given output flag", args: "ads acls --output json", want: "ads acls list --output json"},
		{name: "retention messages subscriptions given message-id", args: "subscriptions retention-messages subscriptions --message-id M", want: "subscriptions retention-messages subscriptions list --message-id M"},
		{name: "retention offer prices given retention-offer-id", args: "subscriptions offers retention prices --retention-offer-id O", want: "subscriptions offers retention prices list --retention-offer-id O"},
		{name: "pricing territories given output flag", args: "pricing territories --output json", want: "pricing territories list --output json"},
		{name: "achievement localization image given id", args: "game-center achievements localizations image --id L", want: "game-center achievements localizations image view --id L"},
		{name: "testflight testers groups given tester-id", args: "testflight testers groups --tester-id T", want: "testflight testers groups list --tester-id T"},
		{name: "testflight testers builds given tester-id", args: "testflight testers builds --tester-id T", want: "testflight testers builds list --tester-id T"},
		{name: "xcode-cloud test-results given action-id", args: "xcode-cloud test-results --action-id A", want: "xcode-cloud test-results list --action-id A"},
		{name: "xcode-cloud test-results given view's id stays unrouted", args: "xcode-cloud test-results --id I", want: "xcode-cloud test-results --id I"},
		{name: "subscription app-store-screenshot given subscription-id", args: "subscriptions review app-store-screenshot --subscription-id S", want: "subscriptions review app-store-screenshot view --subscription-id S"},
		{name: "help names the command", args: "help builds list", want: "builds list --help"},
		{name: "screenshot set help", args: "screenshots sets --help", want: "localizations screenshot-sets --help"},
		{name: "attachment help", args: "review attachments -h", want: "review attachments-list -h"},
		{name: "age rating help", args: "help age-rating set", want: "age-rating edit --help"},
		{name: "age rating write stays unknown", args: "age-rating set --all-none", want: "age-rating set --all-none"},
		{name: "help as a value", args: "age-rating set --app --help", want: "age-rating set --app --help"},
		{name: "no screenshot set delete alias", args: "screenshots sets delete --id S --confirm", want: "screenshots sets delete --id S --confirm"},
		{name: "bare help", args: "help", want: "--help"},
		{name: "help after a terminator stays a positional", args: "help builds -- x", want: "builds --help -- x"},
		{name: "help never becomes a flag value", args: "help versions update --version-id V --copyright", want: "versions update --version-id V --help --copyright"},
		{name: "help with a terminator as a flag value", args: "help versions update --version-id -- --copyright", want: "versions update --version-id -- --help --copyright"},
		{name: "help stays out of a payload", args: "help snitch --dry-run title", want: "snitch --dry-run title --help"},
		{name: "help stays out of a command to run", args: "help signing run tool --unknown", want: "signing run --help tool --unknown"},
		{name: "help keeps validating flags", args: "help builds list --bogus", want: "builds list --bogus --help"},
		{name: "help keeps an unknown command", args: "help reviewsubmissions list --app A", want: "reviewsubmissions list --app A --help"},
	}
	root := RootCommand("1.0.0")
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args, help := resolveCommandAliases(root, strings.Fields(test.args), false)
			if help {
				args = insertHelpFlag(root, args)
			}
			got := strings.Join(args, " ")
			if got != test.want {
				t.Fatalf("resolveCommandAliases(%q) = %q, want %q", test.args, got, test.want)
			}
		})
	}
}

// TestRunResolvesGuessedCommands runs guessed commands end to end: each must
// reach the canonical command, including one in another top-level command,
// which the lazily built root has to materialize after the rewrite.
func TestRunResolvesGuessedCommands(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantCode  int
		wantFirst string
		wantUsage string
	}{
		{name: "get runs view", args: []string{"builds", "build-beta-detail", "get"}, wantCode: ExitUsage, wantFirst: "Error: --build-id or --app is required (or set ASC_APP_ID)"},
		{name: "path alias into another top-level command", args: []string{"testflight", "builds", "list"}, wantCode: ExitUsage, wantFirst: "Error: --app is required (or set ASC_APP_ID)"},
		{name: "path alias then get", args: []string{"app-info", "get"}, wantCode: ExitUsage, wantFirst: "Error: --app or --info-id is required (or set ASC_APP_ID)"},
		{name: "alias after a spaced root boolean", args: []string{"--debug", "false", "apps", "get"}, wantCode: ExitUsage, wantFirst: "Error: --id is required"},
		{name: "spaced boolean after an alias", args: []string{"builds", "build-beta-detail", "get", "--pretty", "false"}, wantCode: ExitUsage, wantFirst: "Error: --build-id or --app is required (or set ASC_APP_ID)"},
		{name: "group flags with a spaced boolean", args: []string{"builds", "--paginate", "true"}, wantCode: ExitUsage, wantFirst: "Error: --app is required (or set ASC_APP_ID)"},
		{name: "help inside an aliased path never runs the command", args: []string{"subscriptions", "--help", "introductory-offers", "delete", "--id", "OFFER_ID"}, wantCode: ExitSuccess, wantFirst: "DESCRIPTION", wantUsage: "asc subscriptions <subcommand>"},
		{name: "empty argument inside an aliased path never runs the command", args: []string{"subscriptions", "", "introductory-offers", "delete", "--id", "OFFER_ID"}, wantCode: ExitUsage, wantFirst: "Error: unknown command `asc subscriptions introductory-offers`; remove the empty argument \"\" before `introductory-offers`"},
		{name: "help names a leaf", args: []string{"help", "builds", "list"}, wantCode: ExitSuccess, wantFirst: "DESCRIPTION", wantUsage: "asc builds list [flags]"},
		{name: "help follows aliases across top-level commands", args: []string{"help", "testflight", "groups", "builds", "add"}, wantCode: ExitSuccess, wantFirst: "DESCRIPTION", wantUsage: "asc builds add-groups"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			var code int
			stdout, stderr := captureCommandOutput(t, func() {
				code = Run(test.args, "1.0.0")
			})
			if code != test.wantCode {
				t.Fatalf("Run() exit code = %d, want %d; stderr %q", code, test.wantCode, stderr)
			}
			output := stderr
			if test.wantCode == ExitSuccess {
				output = stdout
				if !strings.Contains(stdout, test.wantUsage) {
					t.Fatalf("stdout = %q, want %q help", stdout, test.wantUsage)
				}
			}
			if first, _, _ := strings.Cut(output, "\n"); first != test.wantFirst {
				t.Fatalf("first line = %q, want %q", first, test.wantFirst)
			}
		})
	}
}

// TestCommandPathAliasesResolveToRealCommands guards the path-alias table: each
// key sits on a real group without shadowing one of its subcommands, and each
// target is a real command.
func TestCommandPathAliasesResolveToRealCommands(t *testing.T) {
	root := RootCommand("1.0.0")
	for group, aliases := range commandPathAliases {
		groupCommand := resolveCommandPath(root, strings.Fields(strings.TrimPrefix(group, "asc")))
		if groupCommand == nil {
			t.Fatalf("path alias group %q does not resolve", group)
		}
		for token, target := range aliases {
			if findDirectSubcommand(groupCommand, token) != nil {
				t.Fatalf("%s %s shadows a real subcommand", group, token)
			}
			if resolveCommandPath(root, target) == nil {
				t.Fatalf("%s %s targets %q, which does not resolve", group, token, target)
			}
		}
	}
}

// TestReadVerbAliasesNeverShadowRealSubcommands walks the whole tree: wherever
// a group has a real child named like a read verb alias (`apps info`, `builds
// info`, `versions view`), that child still runs, and nothing is rewritten.
func TestReadVerbAliasesNeverShadowRealSubcommands(t *testing.T) {
	root := RootCommand("1.0.0")
	checked := 0
	var walk func(command *ffcli.Command, path []string)
	walk = func(command *ffcli.Command, path []string) {
		for _, sub := range command.Subcommands {
			if sub == nil {
				continue
			}
			subPath := append(slices.Clone(path), sub.Name)
			if _, ok := readVerbAliases[sub.Name]; ok {
				args := append(slices.Clone(subPath), "--help")
				if got, _ := resolveCommandAliases(root, args, false); !slices.Equal(got, args) {
					t.Errorf("asc %s rewritten to %q", strings.Join(args, " "), got)
				}
				checked++
			}
			walk(sub, subPath)
		}
	}
	walk(root, nil)
	if checked == 0 {
		t.Fatal("no real subcommand is named like a read verb alias")
	}
}
