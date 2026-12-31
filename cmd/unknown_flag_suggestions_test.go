package cmd

import (
	"flag"
	"strings"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

// TestUnknownFlagSuggestionsResolveOnTargetCommand walks the whole command tree
// and asserts that every suggestion for every synonym key, and for a set of
// generic typos, names a flag the target command actually defines.
func TestUnknownFlagSuggestionsResolveOnTargetCommand(t *testing.T) {
	root := RootCommand("1.0.0")
	inputs := make([]string, 0, len(flagSynonyms)+8)
	for key := range flagSynonyms {
		inputs = append(inputs, key)
	}
	inputs = append(inputs, "ap", "appp", "versn", "grup", "buildid", "outpt", "idd", "ipaa")

	walkCommandTree(root, func(path string, command *ffcli.Command) {
		if command.FlagSet == nil {
			return
		}
		for _, input := range inputs {
			suggestions := unknownFlagSuggestions(command.FlagSet, "--"+input, unknownFlagSuggestionOptions{allowSelectorFallback: true})
			if len(suggestions) > maxUnknownFlagSuggestions {
				t.Fatalf("%s --%s returned %d suggestions, want at most %d", path, input, len(suggestions), maxUnknownFlagSuggestions)
			}
			seen := make(map[string]struct{}, len(suggestions))
			for _, suggestion := range suggestions {
				if suggestion == input {
					t.Fatalf("%s --%s suggested itself", path, input)
				}
				if _, repeated := seen[suggestion]; repeated {
					t.Fatalf("%s --%s repeated suggestion --%s", path, input, suggestion)
				}
				seen[suggestion] = struct{}{}
				if command.FlagSet.Lookup(suggestion) == nil {
					t.Fatalf("%s --%s suggested undefined flag --%s", path, input, suggestion)
				}
			}
		}
	})
}

// TestFlagSynonymTargetsExistSomewhere guards the curated table against typos:
// every synonym target must be a real flag on at least one command, and no key
// may map to itself.
func TestFlagSynonymTargetsExistSomewhere(t *testing.T) {
	root := RootCommand("1.0.0")
	defined := make(map[string]struct{})
	walkCommandTree(root, func(_ string, command *ffcli.Command) {
		if command.FlagSet == nil {
			return
		}
		command.FlagSet.VisitAll(func(item *flag.Flag) {
			defined[item.Name] = struct{}{}
		})
	})

	for key, targets := range flagSynonyms {
		if len(targets) == 0 {
			t.Fatalf("synonym %q has no targets", key)
		}
		for _, target := range targets {
			if target == key {
				t.Fatalf("synonym %q maps to itself", key)
			}
			if _, ok := defined[target]; !ok {
				t.Fatalf("synonym %q target --%s is not defined by any command", key, target)
			}
		}
	}
}

// TestRun_UnknownFlagSuggestionsPreserveTelemetryParameter keeps the usage exit
// code and the failure parameter unchanged: the unknown flag token still
// reaches the event context, and the telemetry allowlist still reduces it to a
// known flag name with no value attached.
func TestRun_UnknownFlagSuggestionsPreserveTelemetryParameter(t *testing.T) {
	tests := []struct {
		name          string
		args          []string
		wantContext   string
		wantParameter string
	}{
		{
			name:          "allowlisted name",
			args:          []string{"review", "submissions-get", "--app", "SECRET_VALUE"},
			wantContext:   "--app",
			wantParameter: "--app",
		},
		{
			name:          "unrecognized name is dropped",
			args:          []string{"builds", "groups", "list", "--totally-made-up=SECRET_VALUE"},
			wantContext:   "--totally-made-up=SECRET_VALUE",
			wantParameter: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			original := emitTelemetry
			t.Cleanup(func() { emitTelemetry = original })
			var calls int
			var gotExit int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				calls++
				gotExit = exitCode
				gotContext = eventContext
			}

			_, _ = captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if calls != 1 || gotExit != ExitUsage {
				t.Fatalf("telemetry calls = %d exit = %d, want 1 and %d", calls, gotExit, ExitUsage)
			}
			if gotContext.ErrorKind != telemetry.ErrorKindUnknownFlag ||
				gotContext.FailureStage != telemetry.FailureStageParse ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError {
				t.Fatalf("unexpected telemetry context: %+v", gotContext)
			}
			if gotContext.FailureParameter != test.wantContext {
				t.Fatalf("context failure parameter = %q, want %q", gotContext.FailureParameter, test.wantContext)
			}

			event, ok := telemetry.BuildEventWithContext("asc builds list", "1.0.0", 0, ExitUsage, gotContext)
			if !ok {
				t.Fatal("BuildEventWithContext() returned no event")
			}
			switch {
			case test.wantParameter == "":
				if event.FailureParameter != nil {
					t.Fatalf("failure parameter = %q, want nil", *event.FailureParameter)
				}
			case event.FailureParameter == nil || *event.FailureParameter != test.wantParameter:
				t.Fatalf("failure parameter = %v, want %q", event.FailureParameter, test.wantParameter)
			}
			if event.FailureParameter != nil && strings.Contains(*event.FailureParameter, "SECRET_VALUE") {
				t.Fatalf("failure parameter leaked a value: %q", *event.FailureParameter)
			}
		})
	}
}

func walkCommandTree(command *ffcli.Command, visit func(path string, command *ffcli.Command)) {
	var walk func(path string, node *ffcli.Command)
	walk = func(path string, node *ffcli.Command) {
		if node == nil {
			return
		}
		current := strings.TrimSpace(path + " " + node.Name)
		visit(current, node)
		for _, sub := range node.Subcommands {
			walk(current, sub)
		}
	}
	walk("", command)
}

// TestUnknownFlagSuggestionRankingTiers pins the tier order on a synthetic flag
// set: a curated synonym outranks a nearer name, the nearest name answers a
// typo, and the identifier-selector fallback only fires when nothing else did.
func TestUnknownFlagSuggestionRankingTiers(t *testing.T) {
	tests := []struct {
		name     string
		flags    func(*flag.FlagSet)
		unknown  string
		fallback bool
		want     []string
	}{
		{
			name: "synonym outranks nearer name",
			flags: func(fs *flag.FlagSet) {
				fs.String("group-id", "", "Beta group ID")
				fs.String("groups", "", "Comma-separated group names")
			},
			unknown: "--group",
			want:    []string{"group-id", "groups"},
		},
		{
			name: "in-app-purchase-id is the IAP selector",
			flags: func(fs *flag.FlagSet) {
				fs.String("iap-id", "", "In-app purchase ID, product ID, or exact current name")
				fs.String("file", "", "Path to screenshot file")
			},
			unknown: "--in-app-purchase-id",
			want:    []string{"iap-id"},
		},
		{
			name: "submission is the submission ID beside other required flags",
			flags: func(fs *flag.FlagSet) {
				fs.String("id", "", "Review submission ID (required)")
				fs.Bool("confirm", false, "Confirm cancellation (required)")
			},
			unknown:  "--submission",
			fallback: true,
			want:     []string{"id"},
		},
		{
			name: "language is the locale filter",
			flags: func(fs *flag.FlagSet) {
				fs.String("locale", "", "Filter by locale(s), comma-separated")
				fs.String("limit", "", "Maximum results per page")
			},
			unknown: "--language",
			want:    []string{"locale"},
		},
		{
			name: "all fetches every page",
			flags: func(fs *flag.FlagSet) {
				fs.Bool("paginate", false, "Automatically fetch all pages")
				fs.String("app", "", "App Store Connect app ID")
			},
			unknown: "--all",
			want:    []string{"paginate"},
		},
		{
			name: "typo resolves to the nearest name",
			flags: func(fs *flag.FlagSet) {
				fs.String("app", "", "App Store Connect app ID")
				fs.String("output", "", "Output format")
			},
			unknown: "--ap",
			want:    []string{"app"},
		},
		{
			name: "selector fallback answers an invented identifier",
			flags: func(fs *flag.FlagSet) {
				fs.String("build-id", "", "Build ID whose groups should be listed")
				fs.String("output", "", "Output format")
			},
			unknown:  "--build-ids",
			fallback: true,
			want:     []string{"build-id"},
		},
		{
			name: "a flag for another resource's ID is no answer",
			flags: func(fs *flag.FlagSet) {
				fs.String("id", "", "Subscription grace period ID")
				fs.String("app-info", "", "App info ID")
				fs.String("apple-id", "", "Apple Account email used to scope a user-owned session cache")
			},
			unknown:  "--app",
			fallback: true,
			want:     nil,
		},
		{
			name: "the resource named in the help text is the answer",
			flags: func(fs *flag.FlagSet) {
				fs.String("id", "", "User ID")
			},
			unknown:  "--user-id",
			fallback: true,
			want:     []string{"id"},
		},
		{
			name: "a misspelled ID flag still finds its flag",
			flags: func(fs *flag.FlagSet) {
				fs.String("version-id", "", "App Store version ID")
				fs.String("app", "", "App Store Connect app ID")
			},
			unknown:  "--versio-id",
			fallback: true,
			want:     []string{"version-id"},
		},
		{
			name: "a promoted purchase is not an in-app purchase",
			flags: func(fs *flag.FlagSet) {
				fs.String("promoted-purchase-id", "", "Promoted purchase ID")
			},
			unknown:  "--iap",
			fallback: true,
			want:     nil,
		},
		{
			name: "a misspelled sparse-field flag finds only sparse-field flags",
			flags: func(fs *flag.FlagSet) {
				fs.String("app", "", "App Store Connect app ID")
				fs.String("app-fields", "", "Sparse fields for included apps")
			},
			unknown: "--app-feilds",
			want:    []string{"app-fields"},
		},
		{
			name: "a sparse-field flag without its hyphen finds its flag",
			flags: func(fs *flag.FlagSet) {
				fs.String("profile-fields", "", "Sparse fields for included profiles")
			},
			unknown: "--profilefields",
			want:    []string{"profile-fields"},
		},
		{
			name: "sparse-field flags answer only sparse-field spellings",
			flags: func(fs *flag.FlagSet) {
				fs.String("app", "", "App Store Connect app ID")
				fs.String("territory-fields", "", "Sparse fields for included territories")
			},
			unknown: "--territory",
			want:    nil,
		},
		{
			name: "selector fallback stays out of the way of a real match",
			flags: func(fs *flag.FlagSet) {
				fs.String("app-store-version-id", "", "App Store version ID")
				fs.String("id", "", "Submission ID")
			},
			unknown:  "--version-id",
			fallback: true,
			want:     []string{"app-store-version-id"},
		},
		{
			name: "selector fallback skips sparse-field and paging flags",
			flags: func(fs *flag.FlagSet) {
				fs.String("fields", "", "Sparse fields for subscriptions")
				fs.String("version-fields", "", "Sparse fields for included subscriptionVersions")
				fs.String("next", "", "Fetch next page using a links.next URL")
				fs.Int("limit", 0, "Maximum results per page (1-200)")
			},
			unknown:  "--app",
			fallback: true,
			want:     nil,
		},
		{
			name: "a path-valued output flag answers an unknown path flag",
			flags: func(fs *flag.FlagSet) {
				fs.String("output", "", "Output CSV file path (required)")
			},
			unknown: "--path",
			want:    []string{"output"},
		},
		{
			name: "a path-first output flag answers an unknown path flag",
			flags: func(fs *flag.FlagSet) {
				fs.String("output", "", "Path for the newly re-signed IPA (required)")
				fs.String("ipa", "", "Path to the IPA to re-sign (required)")
			},
			unknown: "--path",
			want:    []string{"ipa", "output"},
		},
		{
			name: "an artifact-agnostic path flag does not answer --ipa",
			flags: func(fs *flag.FlagSet) {
				fs.String("path", "", "Path to the metadata directory (required)")
			},
			unknown: "--ipa",
			want:    nil,
		},
		{
			name: "a format-only output flag is not a path destination",
			flags: func(fs *flag.FlagSet) {
				fs.String("output", "", "Output format: json, table, markdown (default: json)")
				fs.String("platform", "", "Filter by platform")
			},
			unknown: "--path",
			want:    nil,
		},
		{
			name: "a format-only output flag answers an unknown format flag",
			flags: func(fs *flag.FlagSet) {
				fs.String("output", "", "Output format: json, table, markdown (default: json)")
				fs.String("platform", "", "Filter by platform")
			},
			unknown: "--format",
			want:    []string{"output"},
		},
		{
			name: "a path-valued output flag does not answer an unknown format flag",
			flags: func(fs *flag.FlagSet) {
				fs.String("output", "", "Output CSV file path (required)")
			},
			unknown: "--format",
			want:    nil,
		},
		{
			name: "selector fallback stays silent when another input is required",
			flags: func(fs *flag.FlagSet) {
				fs.String("org", "", "Apple Ads organization ID (or ASC_ADS_ORG_ID env)")
				fs.String("ad-group", "", "ad group (required)")
				fs.String("campaign", "", "campaign (required)")
			},
			unknown:  "--id",
			fallback: true,
			want:     nil,
		},
		{
			name: "identifier spelling skips sparse-field flags",
			flags: func(fs *flag.FlagSet) {
				fs.String("bundle-id-fields", "", "Sparse fields for included bundleIds")
				fs.String("id", "", "Profile ID (required)")
			},
			unknown:  "--bundle-id",
			fallback: true,
			want:     nil,
		},
		{
			name: "an identifier inside a filename template is not a selector",
			flags: func(fs *flag.FlagSet) {
				fs.String("template", "", "Name pattern such as AuthKey_<KEY_ID>.p8")
			},
			unknown:  "--app",
			fallback: true,
			want:     nil,
		},
		{
			name: "app maps to an id flag that takes an app ID",
			flags: func(fs *flag.FlagSet) {
				fs.String("id", "", "App Store Connect app ID")
			},
			unknown: "--app",
			want:    []string{"id"},
		},
		{
			name: "app does not map to an id flag that takes another resource",
			flags: func(fs *flag.FlagSet) {
				fs.String("id", "", "Screenshot ID to download")
				fs.String("version-localization", "", "App Store version localization ID (download all screenshots)")
			},
			unknown:  "--app",
			fallback: true,
			want:     nil,
		},
		{
			name: "app-store-version-id maps to a version flag that takes a version ID",
			flags: func(fs *flag.FlagSet) {
				fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
				fs.String("version", "", "App Store version ID, or a version string such as 1.2.3 with --app")
			},
			unknown:  "--app-store-version-id",
			fallback: true,
			want:     []string{"version"},
		},
		{
			name: "a format-only output flag is not a near name for an unknown output directory",
			flags: func(fs *flag.FlagSet) {
				fs.String("dir", "", "Output root directory (required)")
				fs.String("output", "", "Output format: json, table, markdown (default: json)")
			},
			unknown: "--output-dir",
			want:    []string{"dir"},
		},
		{
			name: "output maps to a format flag that selects the output format",
			flags: func(fs *flag.FlagSet) {
				fs.String("format", "", "Summary output format: json (default), table, markdown")
				fs.String("input", "", "Input CSV file path (required)")
			},
			unknown: "--output",
			want:    []string{"format"},
		},
		{
			name: "a territory filter is not answered with the resource selector",
			flags: func(fs *flag.FlagSet) {
				fs.String("id", "", "Promotional offer ID")
			},
			unknown:  "--territory",
			fallback: true,
			want:     nil,
		},
		{
			name: "deprecated flags are never suggested",
			flags: func(fs *flag.FlagSet) {
				fs.String("group-id", "", "Deprecated: use --id")
			},
			unknown: "--group",
			want:    nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags := flag.NewFlagSet("asc test", flag.ContinueOnError)
			test.flags(flags)
			got := unknownFlagSuggestions(flags, test.unknown, unknownFlagSuggestionOptions{
				allowSelectorFallback: test.fallback,
			})
			if strings.Join(got, ",") != strings.Join(test.want, ",") {
				t.Fatalf("suggestions = %v, want %v", got, test.want)
			}
		})
	}
}

// TestRemovedFlagGuidanceSuggestionsFollowTheRule keeps the removed-alias
// message authoritative: a rule that names a replacement prints no competing
// suggestion, and a note-only rule - which names nothing to type instead - gets
// the generic suggestions after its message.
func TestRemovedFlagGuidanceSuggestionsFollowTheRule(t *testing.T) {
	flags := flag.NewFlagSet("asc test", flag.ContinueOnError)
	flags.String("build-id", "", "Build ID")
	flags.String("build-number", "", "CFBundleVersion")

	if got := removedFlagGuidanceSuggestions(
		removedFlagRule{flag: "build", replacement: "`--build-id`"},
		flags,
		"--build",
	); got != nil {
		t.Fatalf("replacement rule suggestions = %v, want none", got)
	}

	got := removedFlagGuidanceSuggestions(
		removedFlagRule{flag: "build", note: "builds are selected by identifier"},
		flags,
		"--build",
	)
	if strings.Join(got, ",") != "build-id,build-number" {
		t.Fatalf("note-only rule suggestions = %v, want [build-id build-number]", got)
	}

	excluded := removedFlagGuidanceSuggestions(
		removedFlagRule{flag: "build", note: "use `--build-id` only through `asc builds wait --build-id`"},
		flags,
		"--build",
	)
	if strings.Join(excluded, ",") != "build-number" {
		t.Fatalf("suggestions = %v, want only [build-number]", excluded)
	}
}

// TestConditionalSynonymTargetsExistSomewhere holds the help-text-dependent
// synonyms to the same standard as the plain table: every target is a real flag
// somewhere in the CLI, and it is only offered when its own help text agrees.
func TestConditionalSynonymTargetsExistSomewhere(t *testing.T) {
	root := RootCommand("1.0.0")
	usages := make(map[string][]string)
	walkCommandTree(root, func(_ string, command *ffcli.Command) {
		if command.FlagSet == nil {
			return
		}
		command.FlagSet.VisitAll(func(item *flag.Flag) {
			usages[item.Name] = append(usages[item.Name], item.Usage)
		})
	})

	for key, conditionals := range conditionalSynonyms {
		for _, conditional := range conditionals {
			if conditional.target == key {
				t.Fatalf("conditional synonym %q maps to itself", key)
			}
			seen, ok := usages[conditional.target]
			if !ok {
				t.Fatalf("conditional synonym %q target --%s is not defined by any command", key, conditional.target)
			}
			matched := false
			for _, usage := range seen {
				if conditional.when(usage) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("conditional synonym %q target --%s never satisfies its own condition", key, conditional.target)
			}
		}
	}
}

func TestWriteCallerFlagsHidesSecretValues(t *testing.T) {
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.String("app", "", "")
	flags.String("demo-account-password", "", "")
	flags.String("private-key", "", "")
	var suggestion, safe strings.Builder
	writeCallerFlags(&suggestion, &safe, flags, []string{"--app", "123", "--demo-account-password", "hunter2", "--private-key=PEM"}, nil)
	if got, want := suggestion.String(), " --app 123 --demo-account-password DEMO_ACCOUNT_PASSWORD --private-key PRIVATE_KEY"; got != want {
		t.Fatalf("suggestion = %q, want %q", got, want)
	}
}

func TestFilterSuggestionIgnoresArgsAfterTerminator(t *testing.T) {
	root := RootCommand("1.0.0")
	args := []string{"builds", "list", "--filter[app]=1234567890", "--", "--output", "json", "--filter[version]=7"}
	analysis := analyzeInvocation(root, args)
	suggestion, safeSuggestion, notes, ok := filterSuggestion(analysis, "asc builds list", args)
	if !ok {
		t.Fatal("filterSuggestion() = false, want true")
	}
	if suggestion != "asc builds list --app 1234567890" {
		t.Fatalf("suggestion = %q, want %q", suggestion, "asc builds list --app 1234567890")
	}
	if safeSuggestion != "asc builds list --app APP_ID" {
		t.Fatalf("safeSuggestion = %q, want %q", safeSuggestion, "asc builds list --app APP_ID")
	}
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want empty", notes)
	}
}

// TestRun_FilterExpressionNamesTheMappedFlags covers the REST filter
// spellings callers guess (`--filter[app]=X`, `--filter app:X`,
// `--filter "app=X,version=7"`). The error names the command with the flags
// those keys map to on it, and with values only when every key and value was
// read exactly; otherwise it names the flags with placeholders. A filter whose
// keys map to no flag on the command is left to the usual unknown-flag answer.
// On commands that filter builds, `version` is Apple's build number but asc's
// marketing version, so it never carries a value and the error names both
// flags.
func TestRun_FilterExpressionNamesTheMappedFlags(t *testing.T) {
	const buildVersionNote = "Apple's filter[version] on builds is the build number; for that, use --build-number BUILD_NUMBER."
	tests := []struct {
		args     []string
		command  string
		flag     string
		wantTry  string
		wantNote string
	}{
		{args: []string{"builds", "list", "--filter", "app:1234567890", "--sort", "-uploadedDate"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app 1234567890 --sort -uploadedDate"},
		{args: []string{"builds", "list", "--filter[app]=1234567890", "--output", "json"}, command: "asc builds list", flag: "--filter[app]", wantTry: "asc builds list --app 1234567890 --output json"},
		{args: []string{"builds", "list", "--filter[app]", "1234567890"}, command: "asc builds list", flag: "--filter[app]", wantTry: "asc builds list --app 1234567890"},
		{args: []string{"builds", "list", "--filter", "app", "1234567890"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app 1234567890"},
		{args: []string{"builds", "list", "--filter=app=com.example.app"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app com.example.app"},
		{args: []string{"builds", "list", "--filter[app]=My App"}, command: "asc builds list", flag: "--filter[app]", wantTry: "asc builds list --app 'My App'"},
		{args: []string{"builds", "list", "--filter[APP]=1234567890"}, command: "asc builds list", flag: "--filter[APP]", wantTry: "asc builds list --app 1234567890"},
		{args: []string{"builds", "list", "--filter", "App=1234567890"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app 1234567890"},
		{args: []string{"builds", "list", "--filter", "PROCESSINGSTATE=VALID"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --processing-state VALID"},
		{args: []string{"versions", "list", "--filter[app]=1234567890"}, command: "asc versions list", flag: "--filter[app]", wantTry: "asc versions list --app 1234567890"},
		{args: []string{"builds", "list", "--filter", "app=1234567890,version=7"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app 1234567890 --version VERSION", wantNote: buildVersionNote},
		{args: []string{"builds", "list", "--filter", "filter[app]=1234567890&filter[version]=7"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app 1234567890 --version VERSION", wantNote: buildVersionNote},
		{args: []string{"builds", "count", "--filter", "app=1234567890,version=7"}, command: "asc builds count", flag: "--filter", wantTry: "asc builds count --app 1234567890 --version VERSION", wantNote: buildVersionNote},
		{args: []string{"builds", "list", "--filter", "build-number=7,version=1.0"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --build-number 7 --version VERSION"},
		{args: []string{"builds", "list", "--filter[app]=1234567890", "--filter[processingState]=VALID"}, command: "asc builds list", flag: "--filter[app]", wantTry: "asc builds list --app 1234567890 --processing-state VALID"},
		{args: []string{"builds", "list", "--filter", "processingState:VALID"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --processing-state VALID"},
		{args: []string{"versions", "list", "--filter", "app=1234567890,version=1.0"}, command: "asc versions list", flag: "--filter", wantTry: "asc versions list --app 1234567890 --version 1.0"},
		{args: []string{"versions", "list", "--filter", "app=1234567890,platform=IOS"}, command: "asc versions list", flag: "--filter", wantTry: "asc versions list --app 1234567890 --platform IOS"},
		{args: []string{"versions", "list", "--app", "1234567890", "--filter", "versionString=8.0.18"}, command: "asc versions list", flag: "--filter", wantTry: "asc versions list --app 1234567890 --version 8.0.18"},
		{args: []string{"versions", "list", "--filter", "appStoreState=READY_FOR_SALE"}, command: "asc versions list", flag: "--filter", wantTry: "asc versions list --state READY_FOR_SALE"},
		{args: []string{"builds", "list", "--filter", "app=1234567890", "--paginate", "false"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app 1234567890 --paginate=false"},
		// A command that may write, or a run the caller limited with a root
		// flag, is never spelled out: only the mapped flags are named.
		{args: []string{"review", "submit", "--filter", "app=1234567890", "--version", "1.2.3", "--build-number", "45", "--confirm", "false"}, command: "asc review submit", flag: "--filter", wantTry: "--app 1234567890"},
		{args: []string{"testflight", "groups", "create", "--filter", "app=1234567890", "--name", "Beta"}, command: "asc testflight groups create", flag: "--filter", wantTry: "--app 1234567890"},
		{args: []string{"--read-only", "builds", "list", "--filter", "app=1234567890"}, command: "asc builds list", flag: "--filter", wantTry: "--app 1234567890"},
		{args: []string{"--profile", "staging", "builds", "list", "--filter", "app=1234567890"}, command: "asc builds list", flag: "--filter", wantTry: "--app 1234567890"},
		// A key with no exact flag, a piece without a key, a repeated key, a
		// value holding another expression, or a missing value: no value is
		// guessed, so the mapped flags are named with placeholders.
		{args: []string{"builds", "list", "--filter", "app=1234567890,preReleaseVersion.version=7"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app APP_ID"},
		{args: []string{"builds", "list", "--filter", "app=1234567890,version=7,1.1"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app APP_ID --version VERSION", wantNote: buildVersionNote},
		{args: []string{"builds", "list", "--filter", "app=1234567890,app=987654321"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app APP_ID"},
		{args: []string{"builds", "list", "--filter[app]=1234567890,version=7"}, command: "asc builds list", flag: "--filter[app]", wantTry: "asc builds list --app APP_ID"},
		{args: []string{"builds", "list", "--filter", "app:"}, command: "asc builds list", flag: "--filter", wantTry: "asc builds list --app APP_ID"},
		{args: []string{"builds", "list", "--filter", "exclude-expired=true"}, command: "asc builds list", flag: "--filter"},
		{args: []string{"builds", "list", "--filter", "limit=5"}, command: "asc builds list", flag: "--filter"},
		{args: []string{"builds", "groups", "list", "--filter[app]=1234567890"}, command: "asc builds groups list", flag: "--filter[app]"},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			resetReportFlags(t)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			prefix := "Error: unknown flag `" + test.flag + "` for `" + test.command + "`\n"
			if test.wantTry == "" {
				if !strings.HasPrefix(stderr, prefix) || strings.Contains(stderr, "Try:\n  "+test.command) {
					t.Fatalf("stderr = %q, want the unknown flag without a command line to try", stderr)
				}
				return
			}
			want := prefix + "Try:\n  " + test.wantTry + "\n"
			if test.wantNote != "" {
				want += test.wantNote + "\n"
			}
			want += "For help:\n  " + test.command + " --help\n"
			if stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestUnknownFlagSuggestionsMapsNotesSynonymToWhatsNew(t *testing.T) {
	resetReportFlags(t)
	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"builds", "test-notes", "update", "--build-id", "BUILD_ID", "--locale", "en-US", "--notes", "Fixes"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})
	if stdout != "" || !strings.Contains(stderr, "  --whats-new\n") {
		t.Fatalf("stdout=%q stderr=%q, want --whats-new suggestion", stdout, stderr)
	}
}

func TestRun_UnmappedFilterFlagListsCommandFilterFlags(t *testing.T) {
	const wantBuildsHint = "asc builds list has no --filter flag. Filter directly with: --beta-review-state, --build-number, --exclude-expired, --group, --platform, --processing-state, --version."
	tests := []struct {
		name     string
		args     []string
		wantHint string
	}{
		{
			name:     "builds list dotted OpenAPI filter",
			args:     []string{"builds", "list", "--app", "1234567890", "--filter", "preReleaseVersion.version=1.2.3"},
			wantHint: wantBuildsHint,
		},
		{
			name:     "builds list expired filter",
			args:     []string{"builds", "list", "--app", "1234567890", "--filter", "expired=false"},
			wantHint: wantBuildsHint,
		},
		{
			name:     "builds list value-only filter",
			args:     []string{"builds", "list", "--app", "1234567890", "--filter", "VALID"},
			wantHint: wantBuildsHint,
		},
		{
			name:     "builds list bare filter",
			args:     []string{"builds", "list", "--app", "1234567890", "--filter"},
			wantHint: wantBuildsHint,
		},
		{
			name:     "builds groups list has no filter flags",
			args:     []string{"builds", "groups", "list", "--filter[app]=1234567890"},
			wantHint: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if test.wantHint == "" {
				if strings.Contains(stderr, "Filter directly with:") {
					t.Fatalf("stderr = %q, did not expect filter flags hint", stderr)
				}
				return
			}
			if !strings.Contains(stderr, test.wantHint) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantHint)
			}
		})
	}
}

func TestUnknownFlagSuggestionsMapTerritoriesAndAppInfoID(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    string
		wantAll []string
	}{
		{
			name: "territory availability accepts either availability or app IDs",
			args: []string{"pricing", "availability", "territory-availabilities", "--id", "AVAILABILITY_ID"},
			want: "  --availability\n  --app\n",
		},
		{
			name: "id names the resource and not the signed-in account",
			args: []string{"web", "service-ids", "view", "--id", "SERVICE_ID"},
			want: "Try:\n  --service-id\nFor help:",
		},
		{
			name: "the two-factor phone never answers a resource flag",
			args: []string{"web", "app-groups", "list", "--bundle-id", "com.example.app"},
			want: "for `asc web app-groups list`\nFor help:",
		},
		{
			name: "bundle-id maps to an app flag that takes one",
			args: []string{"builds", "list", "--bundle-id", "com.example.app"},
			want: "Try:\n  --app\nFor help:",
		},
		{
			name:    "territory availability cursor maps to next and paginate",
			args:    []string{"pricing", "availability", "territory-availabilities", "--app", "1234567890", "--cursor", "TOKEN"},
			wantAll: []string{"links.next", "--next", "--paginate"},
		},
		{
			name: "pricing availability create territories maps to territory",
			args: []string{"pricing", "availability", "create", "--app", "1234567890", "--territories", "USA"},
			want: "  --territory\n",
		},
		{
			name: "categories set app-info-id maps to app-info",
			args: []string{"categories", "set", "--app-info-id", "INFO_1"},
			want: "  --app-info\n",
		},
		{
			name: "metadata pull output-dir maps to dir",
			args: []string{"metadata", "pull", "--app", "1234567890", "--version", "1.0", "--output-dir", "./metadata"},
			want: "  --dir\n",
		},
		{
			name: "builds upload timeout names the transfer and wait deadlines",
			args: []string{"builds", "upload", "--app", "1234567890", "--ipa", "app.ipa", "--timeout", "10m"},
			want: "asc builds upload has no --timeout. ASC_UPLOAD_TIMEOUT bounds the file transfer; --wait and --test-notes wait up to 30m, or ASC_TIMEOUT when it is longer. --verify-timeout only watches briefly for post-commit failures. To wait longer for processing, run asc builds wait --app APP_ID --build-number NUMBER --platform PLATFORM --timeout DURATION.\nFor help:",
		},
		{
			name: "page size maps to limit",
			args: []string{"builds", "list", "--app", "1234567890", "--max-results", "5"},
			want: "Try:\n  --limit\n",
		},
		{
			name: "order maps to sort",
			args: []string{"builds", "list", "--app", "1234567890", "--order", "-version"},
			want: "Try:\n  --sort\n",
		},
		{
			name: "build status maps to processing-state",
			args: []string{"builds", "list", "--app", "1234567890", "--status", "VALID"},
			want: "Try:\n  --processing-state\n",
		},
		{
			name: "beta-group maps to the beta group's ID",
			args: []string{"testflight", "groups", "builds", "list", "--beta-group", "Staff"},
			want: "Try:\n  --group-id\n",
		},
		{
			name: "beta-group is not a subscription group",
			args: []string{"subscriptions", "list", "--beta-group", "Staff"},
			want: "for `asc subscriptions list`\nFor help:",
		},
		{
			name: "status is not the state filter that needs --latest",
			args: []string{"builds", "info", "--build-id", "build-1", "--status", "VALID"},
			want: "for `asc builds info`\nFor help:",
		},
		{
			name: "localizations list asc-app-id maps to app",
			args: []string{"localizations", "list", "--type", "app-info", "--asc-app-id", "1234567890"},
			want: "Try:\n  --app\n",
		},
		{
			name: "custom-pages versions list page-id maps to custom-page-id",
			args: []string{"product-pages", "custom-pages", "versions", "list", "--page-id", "PAGE_1"},
			want: "  --custom-page-id\n",
		},
		{
			name: "notarization log output-file maps to file-only path destination",
			args: []string{"notarization", "log", "--id", "SUBMISSION_ID", "--fetch", "--output-file", "./log.json"},
			want: "  --path\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" || (test.want != "" && !strings.Contains(stderr, test.want)) {
				t.Fatalf("stdout=%q stderr=%q, want %q", stdout, stderr, test.want)
			}
			for _, fragment := range test.wantAll {
				if !strings.Contains(stderr, fragment) {
					t.Fatalf("stdout=%q stderr=%q, want %q", stdout, stderr, fragment)
				}
			}
		})
	}
}
