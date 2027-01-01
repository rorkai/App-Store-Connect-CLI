package cmd

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

type aliasInvocationResult struct {
	stdout    string
	stderr    string
	exit      int
	requests  []string
	telemetry telemetry.EventContext
}

type flagAliasCase struct {
	command, alias string
	// canonical is the flag the alias stands for, or for --build the flag a
	// build ID and the flag a build number resolve to, joined by "|".
	canonical string
}

const (
	aliasBuildID       = "8e2f6a3c-41b7-4c55-9a0d-2f1c7b6e9d40"
	aliasOtherBuildID  = "1A2B3C4D-5E6F-4A7B-8C9D-0E1F2A3B4C5D"
	aliasBuildResource = `{"data":{"type":"builds","id":"8e2f6a3c-41b7-4c55-9a0d-2f1c7b6e9d40","attributes":{"version":"42","processingState":"VALID"}}}`
)

// flagAliases lists every accepted alias: removing one is a visible change,
// so the test fails until it is taken out of this table too.
var flagAliases = []flagAliasCase{
	{"age-rating edit", "app-info", "app-info-id"},
	{"age-rating view", "app-info", "app-info-id"},
	{"analytics download", "dir", "output-dir"},
	{"analytics sales", "output-file", "output"},
	{"analytics sales", "output-path", "output"},
	{"finance reports", "output-file", "output"},
	{"screenshots sizes", "device-type", "display-type"},
	{"xcode-cloud build-runs view", "run-id", "id"},
	{"finance reports", "output-path", "output"},
	{"api", "data", "body"},
	{"api", "url-params", "query"},
	{"app-events delete", "id", "event-id"},
	{"app-events localizations delete", "id", "localization-id"},
	{"app-events localizations update", "id", "localization-id"},
	{"app-events localizations view", "id", "localization-id"},
	{"app-events screenshots delete", "id", "screenshot-id"},
	{"app-events screenshots view", "id", "screenshot-id"},
	{"app-events update", "id", "event-id"},
	{"app-events video-clips delete", "id", "clip-id"},
	{"app-events video-clips set-poster-frame", "id", "clip-id"},
	{"app-events video-clips view", "id", "clip-id"},
	{"app-events view", "id", "event-id"},
	{"apps app-encryption-declarations list", "build", "build-id"},
	{"apps info relationships primary-category", "app-info", "info-id"},
	{"apps info relationships primary-category", "app-info-id", "info-id"},
	{"apps info relationships primary-category", "id", "info-id"},
	{"apps info relationships primary-subcategory-one", "app-info", "info-id"},
	{"apps info relationships primary-subcategory-one", "app-info-id", "info-id"},
	{"apps info relationships primary-subcategory-one", "id", "info-id"},
	{"apps info relationships primary-subcategory-two", "app-info", "info-id"},
	{"apps info relationships primary-subcategory-two", "app-info-id", "info-id"},
	{"apps info relationships primary-subcategory-two", "id", "info-id"},
	{"apps info relationships secondary-category", "app-info", "info-id"},
	{"apps info relationships secondary-category", "app-info-id", "info-id"},
	{"apps info relationships secondary-category", "id", "info-id"},
	{"apps info relationships secondary-subcategory-one", "app-info", "info-id"},
	{"apps info relationships secondary-subcategory-one", "app-info-id", "info-id"},
	{"apps info relationships secondary-subcategory-one", "id", "info-id"},
	{"apps info relationships secondary-subcategory-two", "app-info", "info-id"},
	{"apps info relationships secondary-subcategory-two", "app-info-id", "info-id"},
	{"apps info relationships secondary-subcategory-two", "id", "info-id"},
	{"apps info relationships view", "app-info", "info-id"},
	{"apps info relationships view", "app-info-id", "info-id"},
	{"apps info relationships view", "id", "info-id"},
	{"apps info territory-age-ratings list", "app-info", "info-id"},
	{"apps info territory-age-ratings list", "app-info-id", "info-id"},
	{"apps info territory-age-ratings list", "id", "info-id"},
	{"apps info view", "app-id", "app"},
	{"apps info view", "app-info", "info-id"},
	{"apps info view", "app-info-id", "info-id"},
	{"apps info view", "id", "info-id"},
	{"apps public descriptions", "id", "app"},
	{"apps public prices", "id", "app"},
	{"apps public view", "id", "app"},
	{"apps view", "app", "id"},
	{"apps view", "app-id", "id"},
	{"asset-library images rename", "reference-name", "name"},
	{"asset-library videos rename", "reference-name", "name"},
	{"build-bundles list", "build", "build-id"},
	{"build-localizations create", "build", "build-id"},
	{"build-localizations list", "build", "build-id"},
	{"builds add-groups", "build", "build-id|build-number"},
	{"builds add-groups", "group-id", "group"},
	{"builds app view", "build", "build-id|build-number"},
	{"builds app view", "id", "build-id"},
	{"builds app-encryption-declaration view", "build", "build-id|build-number"},
	{"builds app-encryption-declaration view", "id", "build-id"},
	{"builds beta-app-review-submission view", "build", "build-id|build-number"},
	{"builds beta-app-review-submission view", "id", "build-id"},
	{"builds build-beta-detail view", "build", "build-id|build-number"},
	{"builds build-beta-detail view", "id", "build-id"},
	{"builds count", "group-id", "group"},
	{"builds dsyms", "build", "build-id|build-number"},
	{"builds expire", "build", "build-id|build-number"},
	{"builds groups list", "build", "build-id"},
	{"builds groups list", "id", "build-id"},
	{"builds icons list", "build", "build-id|build-number"},
	{"builds icons list", "id", "build-id"},
	{"builds individual-testers add", "build", "build-id|build-number"},
	{"builds individual-testers list", "build", "build-id|build-number"},
	{"builds individual-testers remove", "build", "build-id|build-number"},
	{"builds info", "build", "build-id|build-number"},
	{"builds info", "id", "build-id"},
	{"builds links view", "build", "build-id|build-number"},
	{"builds list", "app-id", "app"},
	{"builds list", "group-id", "group"},
	{"builds metrics beta-usages", "build", "build-id|build-number"},
	{"builds pre-release-version view", "build", "build-id|build-number"},
	{"builds pre-release-version view", "id", "build-id"},
	{"builds remove-groups", "build", "build-id|build-number"},
	{"builds test-notes create", "build", "build-id|build-number"},
	{"builds test-notes delete", "build", "build-id|build-number"},
	{"builds test-notes delete", "id", "localization-id"},
	{"builds test-notes list", "build", "build-id|build-number"},
	{"builds test-notes update", "build", "build-id|build-number"},
	{"builds test-notes update", "id", "localization-id"},
	{"builds test-notes view", "build", "build-id|build-number"},
	{"builds test-notes view", "id", "localization-id"},
	{"builds update", "build", "build-id|build-number"},
	{"builds update", "id", "build-id"},
	{"builds wait", "build", "build-id|build-number"},
	{"builds wait", "newest", "latest"},
	{"bundle-ids capabilities list", "bundle-id", "bundle"},
	{"bundle-ids capabilities list", "id", "bundle"},
	{"encryption declarations assign-builds", "build", "build-id"},
	{"encryption declarations list", "build", "build-id"},
	{"iap pricing availabilities available-territories", "availability", "id"},
	{"iap promoted-purchases create", "iap-id", "product-id"},
	{"iap update", "iap-id", "id"},
	{"iap versions images create", "id", "version-id"},
	{"iap versions images list", "id", "version-id"},
	{"iap versions localizations update", "id", "localization-id"},
	{"iap versions view", "id", "version-id"},
	{"iap view", "iap-id", "id"},
	{"ipa-info", "ipa", "path"},
	{"localizations create", "app-id", "app"},
	{"localizations create", "version-id", "version"},
	{"localizations delete", "app-id", "app"},
	{"localizations delete", "app-info-id", "app-info"},
	{"localizations delete", "localization-id", "id"},
	{"localizations delete", "version-id", "version"},
	{"localizations download", "app-id", "app"},
	{"localizations download", "app-info-id", "app-info"},
	{"localizations download", "version-id", "version"},
	{"localizations list", "app-id", "app"},
	{"localizations list", "app-info-id", "app-info"},
	{"localizations list", "version-id", "version"},
	{"localizations supported-locales", "version-id", "version"},
	{"localizations update", "app-id", "app"},
	{"localizations update", "app-info-id", "app-info"},
	{"localizations update", "localization-id", "id"},
	{"localizations update", "version-id", "version"},
	{"localizations upload", "app-id", "app"},
	{"localizations upload", "app-info-id", "app-info"},
	{"localizations upload", "version-id", "version"},
	{"metadata pull", "version-id", "version"},
	{"performance diagnostics list", "build", "build-id|build-number"},
	{"performance download", "build", "build-id"},
	{"performance metrics view", "build", "build-id"},
	{"pricing availability create", "app-id", "app"},
	{"pricing availability platforms", "app-id", "app"},
	{"pricing availability territory-availabilities", "app-id", "app"},
	{"pricing current", "app-id", "app"},
	{"pricing ppp", "app-id", "app"},
	{"pricing price-points", "app-id", "app"},
	{"pricing schedule automatic-prices", "app-id", "app"},
	{"pricing schedule edit", "app-id", "app"},
	{"pricing schedule manual-prices", "app-id", "app"},
	{"pricing schedule view", "app-id", "app"},
	{"pricing tiers", "app-id", "app"},
	{"product-pages custom-pages localizations list", "version-id", "custom-page-version-id"},
	{"profiles download", "output-path", "output"},
	{"publish testflight", "build", "build-id|build-number"},
	{"release stage", "build", "build-id"},
	{"review items list", "submission-id", "submission"},
	{"review items-list", "submission-id", "submission"},
	{"review submissions-cancel", "review-submission-id", "id"},
	{"review submissions-cancel", "submission", "id"},
	{"review submissions-cancel", "submission-id", "id"},
	{"review submissions-get", "review-submission-id", "id"},
	{"review submissions-get", "submission", "id"},
	{"review submissions-get", "submission-id", "id"},
	{"review submissions-items-ids", "review-submission-id", "id"},
	{"review submissions-items-ids", "submission", "id"},
	{"review submissions-items-ids", "submission-id", "id"},
	{"review submissions-submit", "review-submission-id", "id"},
	{"review submissions-submit", "submission", "id"},
	{"review submissions-submit", "submission-id", "id"},
	{"review submissions-update", "review-submission-id", "id"},
	{"review submissions-update", "submission", "id"},
	{"review submissions-update", "submission-id", "id"},
	{"review submit", "build", "build-id|build-number"},
	{"screenshots list", "localization-id", "version-localization"},
	{"screenshots validate", "display-type", "device-type"},
	{"subscriptions delete", "subscription-id", "id"},
	{"subscriptions groups delete", "group", "id"},
	{"subscriptions groups delete", "group-id", "id"},
	{"subscriptions groups delete", "subscription-group", "id"},
	{"subscriptions groups delete", "subscription-group-id", "id"},
	{"subscriptions groups update", "group", "id"},
	{"subscriptions groups update", "group-id", "id"},
	{"subscriptions groups update", "subscription-group", "id"},
	{"subscriptions groups update", "subscription-group-id", "id"},
	{"subscriptions groups view", "group", "id"},
	{"subscriptions groups view", "group-id", "id"},
	{"subscriptions groups view", "subscription-group", "id"},
	{"subscriptions groups view", "subscription-group-id", "id"},
	{"subscriptions groups versions view", "id", "version-id"},
	{"subscriptions list", "group", "group-id"},
	{"subscriptions list", "subscription-group", "group-id"},
	{"subscriptions list", "subscription-group-id", "group-id"},
	{"subscriptions list", "version-limit", "versions-limit"},
	{"subscriptions offers introductory delete", "offer-id", "id"},
	{"subscriptions offers introductory update", "offer-id", "id"},
	{"subscriptions offers introductory view", "offer-id", "id"},
	{"subscriptions offers retention prices links", "retention-offer-id", "id"},
	{"subscriptions offers retention prices list", "retention-offer-id", "id"},
	{"subscriptions pricing prices list", "id", "subscription-id"},
	{"subscriptions pricing prices list", "territories", "territory"},
	{"subscriptions promoted-purchases create", "subscription-id", "product-id"},
	{"subscriptions review screenshots delete", "id", "screenshot-id"},
	{"subscriptions update", "subscription-id", "id"},
	{"subscriptions versions list", "image-limit", "images-limit"},
	{"subscriptions versions list", "localization-limit", "localizations-limit"},
	{"subscriptions versions localizations create", "display-name", "name"},
	{"subscriptions versions view", "image-limit", "images-limit"},
	{"subscriptions versions view", "localization-limit", "localizations-limit"},
	{"subscriptions versions view", "version-id", "id"},
	{"subscriptions view", "subscription-id", "id"},
	{"subscriptions view", "version-limit", "versions-limit"},
	{"testflight config export", "build", "build-id"},
	{"testflight crashes list", "build", "build-id"},
	{"testflight crashes view", "id", "submission-id"},
	{"testflight distribution view", "build", "build-id"},
	{"testflight feedback list", "build", "build-id"},
	{"testflight groups add-testers", "group-id", "group"},
	{"testflight groups builds list", "group", "group-id"},
	{"testflight groups builds list", "id", "group-id"},
	{"testflight groups remove-testers", "group-id", "group"},
	{"testflight groups testers list", "group", "group-id"},
	{"testflight groups testers list", "id", "group-id"},
	{"testflight groups view", "group-id", "id"},
	{"testflight notifications send", "build", "build-id"},
	{"testflight review submissions list", "app-id", "app"},
	{"testflight review submissions list", "build", "build-id"},
	{"testflight review submit", "build", "build-id"},
	{"testflight testers add-builds", "build", "build-id"},
	{"testflight testers export", "build", "build-id"},
	{"testflight testers list", "build", "build-id"},
	{"testflight testers remove-builds", "build", "build-id"},
	{"validate testflight", "build", "build-id"},
	{"versions attach-build", "build", "build-id|build-number"},
	{"versions list", "app-id", "app"},
	{"versions list", "version-fields", "fields"},
	{"versions update", "id", "version-id"},
	{"versions view", "id", "version-id"},
	{"video-previews list", "localization-id", "version-localization"},
	{"xcode-cloud status", "id", "run-id"},
}

// TestFlagAliasesBehaveAsTheirCanonicalFlag checks that flagAliases is exactly
// the set of aliases bound with shared.BindFlagAlias, then runs each against
// its canonical flag: the two spellings must print, exit, request and record
// telemetry identically, the alias must stay out of help, and both spellings
// with different values must be a usage error naming both, unless the flag is
// repeatable.
func TestFlagAliasesBehaveAsTheirCanonicalFlag(t *testing.T) {
	var bound []flagAliasCase
	walkCommandTree(RootCommand("1.0.0"), func(path string, command *ffcli.Command) {
		if command.FlagSet == nil {
			return
		}
		command.FlagSet.VisitAll(func(item *flag.Flag) {
			if _, _, implied := shared.FlagAliasImpliedValue(item); implied {
				return
			}
			canonical, ok := shared.FlagAliasTarget(item, aliasBuildID)
			if !ok {
				return
			}
			if byNumber, _ := shared.FlagAliasTarget(item, "42"); byNumber != canonical {
				canonical += "|" + byNumber
			}
			bound = append(bound, flagAliasCase{command: strings.TrimPrefix(path, "asc "), alias: item.Name, canonical: canonical})
		})
	})
	byKey := func(a, b flagAliasCase) int {
		return strings.Compare(a.command+" --"+a.alias, b.command+" --"+b.alias)
	}
	want := slices.SortedFunc(slices.Values(flagAliases), byKey)
	if got := slices.SortedFunc(slices.Values(bound), byKey); !slices.Equal(got, want) {
		t.Fatalf("bound aliases differ from flagAliases:\nbound: %v\nwant:  %v", got, want)
	}

	for _, test := range flagAliases {
		targets := strings.Split(test.canonical, "|")
		for _, target := range targets {
			value1, value2 := "value-1", "value-2"
			if len(targets) > 1 {
				value1, value2 = "42", "43"
				if target == "build-id" {
					value1, value2 = aliasBuildID, aliasOtherBuildID
				}
			}
			alias := struct {
				path            []string
				name, canonical string
			}{strings.Fields(test.command), test.alias, target}
			t.Run(strings.Join(alias.path, " ")+" --"+alias.name+" as --"+target, func(t *testing.T) {
				testFlagAliasAgainstCanonical(t, alias.path, alias.name, alias.canonical, value1, value2)
			})
		}
	}
}

// testFlagAliasAgainstCanonical runs one alias against the flag that value1
// and value2 resolve it to.
func testFlagAliasAgainstCanonical(t *testing.T, path []string, aliasName, canonicalName, value1, value2 string) {
	t.Helper()
	alias := struct {
		path            []string
		name, canonical string
	}{path, aliasName, canonicalName}
	invoke := func(args ...string) aliasInvocationResult {
		return runAliasInvocation(t, append(slices.Clone(alias.path), args...))
	}

	canonical := invoke("--"+alias.canonical, value1)
	aliased := invoke("--"+alias.name, value1)
	if !reflect.DeepEqual(aliased, canonical) {
		t.Fatalf("--%s ran differently from --%s:\nalias:     %+v\ncanonical: %+v", alias.name, alias.canonical, aliased, canonical)
	}
	if shared.IsRepeatableFlag(commandFlagSet(t, RootCommand("1.0.0"), strings.Join(alias.path, " ")).Lookup(alias.canonical)) {
		// Every value of a repeatable flag counts, under either spelling.
		mixed := invoke("--"+alias.name, value1, "--"+alias.canonical, value2)
		if twice := invoke("--"+alias.canonical, value1, "--"+alias.canonical, value2); !reflect.DeepEqual(mixed, twice) {
			t.Fatalf("--%s and --%s ran differently from --%s twice:\nmixed: %+v\ntwice: %+v", alias.name, alias.canonical, alias.canonical, mixed, twice)
		}
		return
	}
	if both := invoke("--"+alias.name, value1, "--"+alias.canonical, value1); !reflect.DeepEqual(both, canonical) {
		t.Fatalf("--%s and --%s with one value ran differently from --%s:\nboth:      %+v\ncanonical: %+v", alias.name, alias.canonical, alias.canonical, both, canonical)
	}

	conflict := invoke("--"+alias.name, value1, "--"+alias.canonical, value2)
	wantStderr := fmt.Sprintf("Error: `--%s` and `--%s` are the same flag; pass one value\n", alias.name, alias.canonical)
	if conflict.exit != ExitUsage || conflict.stderr != wantStderr || conflict.stdout != "" || len(conflict.requests) != 0 {
		t.Fatalf("conflicting values = %+v, want exit %d and stderr %q", conflict, ExitUsage, wantStderr)
	}
	if conflict.telemetry.ErrorKind != telemetry.ErrorKindInvalidValue || conflict.telemetry.FailureParameter != "--"+alias.canonical {
		t.Fatalf("conflicting values telemetry = %+v", conflict.telemetry)
	}

	if spaced := invoke("--"+alias.name, value1, "--"+alias.canonical, " "+value1); spaced.exit != ExitUsage || len(spaced.requests) != 0 {
		t.Fatalf("values differing only in whitespace = %+v, want a conflict (exit %d)", spaced, ExitUsage)
	}
	lastWins := invoke("--"+alias.canonical, value1, "--"+alias.canonical, value2, "--"+alias.name, value1)
	wantStderr = fmt.Sprintf("Error: `--%s` and `--%s` are the same flag; pass one value\n", alias.canonical, alias.name)
	if lastWins.exit != ExitUsage || lastWins.stderr != wantStderr || len(lastWins.requests) != 0 {
		t.Fatalf("alias matching an overridden canonical value = %+v, want exit %d and stderr %q", lastWins, ExitUsage, wantStderr)
	}
	repeated := invoke("--"+alias.name, value1, "--"+alias.name, value2)
	if agreeing := invoke("--"+alias.name, value1, "--"+alias.name, value2, "--"+alias.canonical, value2); !reflect.DeepEqual(agreeing, repeated) {
		t.Fatalf("canonical matching the last alias value ran differently from the alias alone:\nboth:  %+v\nalias: %+v", agreeing, repeated)
	}

	help := invoke("--help")
	if regexp.MustCompile(`(?m)^\s+--` + regexp.QuoteMeta(alias.name) + `\s`).MatchString(help.stdout) {
		t.Fatalf("help lists --%s:\n%s", alias.name, help.stdout)
	}
}

// An alias of a flag that never resolves @env:/@file: keeps that flag's rule:
// the token stays a literal value under either spelling.
func TestFlagAliasKeepsCanonicalIndirectionExclusion(t *testing.T) {
	t.Setenv("ALIAS_TEST_UNSET", "")
	args := []string{"profiles", "download", "--id", "PROFILE_ID"}
	aliased := runAliasInvocation(t, append(slices.Clone(args), "--output-path", "@env:ALIAS_TEST_UNSET"))
	canonical := runAliasInvocation(t, append(slices.Clone(args), "--output", "@env:ALIAS_TEST_UNSET"))
	if !reflect.DeepEqual(aliased, canonical) {
		t.Fatalf("--output-path @env:… ran differently from --output @env:…:\nalias:     %+v\ncanonical: %+v", aliased, canonical)
	}
}

// TestBuildAliasReadsItsValueByShape runs --build on a read, a write and a
// wait command: a UUID must behave exactly as --build-id and any other value
// exactly as --build-number, and a second flag the value conflicts with exits 2.
func TestBuildAliasReadsItsValueByShape(t *testing.T) {
	appSelector := []string{"--app", "123456789", "--platform", "IOS"}
	tests := []struct {
		command  []string
		byID     []string
		byNumber []string
	}{
		{command: []string{"builds", "info"}, byNumber: appSelector},
		{command: []string{"builds", "expire"}, byID: []string{"--confirm"}, byNumber: append(slices.Clone(appSelector), "--confirm")},
		{command: []string{"builds", "wait"}, byNumber: appSelector},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.command, " "), func(t *testing.T) {
			invoke := func(base []string, args ...string) aliasInvocationResult {
				return runAliasInvocation(t, append(append(slices.Clone(test.command), base...), args...))
			}
			same := func(name string, got, want aliasInvocationResult) {
				t.Helper()
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s ran differently:\n--build: %+v\nwant:    %+v", name, got, want)
				}
				if len(want.requests) == 0 {
					t.Fatalf("%s sent no request, so the comparison proves nothing: %+v", name, want)
				}
			}
			same("--build <uuid>", invoke(test.byID, "--build", aliasBuildID), invoke(test.byID, "--build-id", aliasBuildID))
			same("--build 42", invoke(test.byNumber, "--build", "42"), invoke(test.byNumber, "--build-number", "42"))
			same("--build 1.2.3", invoke(test.byNumber, "--build", "1.2.3"), invoke(test.byNumber, "--build-number", "1.2.3"))
			selfLink := "https://api.appstoreconnect.apple.com/v1/builds/" + aliasBuildID
			same("--build <self-link>", invoke(test.byID, "--build", selfLink), invoke(test.byID, "--build-id", selfLink))
			t.Setenv("ALIAS_TEST_BUILD_ID", aliasBuildID)
			same("--build @env:<uuid>", invoke(test.byID, "--build", "@env:ALIAS_TEST_BUILD_ID"), invoke(test.byID, "--build-id", aliasBuildID))

			for _, conflict := range [][]string{
				{"--build", aliasBuildID, "--build-id", aliasOtherBuildID},
				{"--build", "42", "--build-number", "43"},
			} {
				if got := invoke(test.byNumber, conflict...); got.exit != ExitUsage || len(got.requests) != 0 {
					t.Fatalf("%v = %+v, want exit %d before any request", conflict, got, ExitUsage)
				}
			}
			mixed := invoke(test.byNumber, "--build", aliasBuildID, "--build-number", "42")
			if want := invoke(test.byNumber, "--build-id", aliasBuildID, "--build-number", "42"); !reflect.DeepEqual(mixed, want) || mixed.exit != ExitUsage {
				t.Fatalf("--build <uuid> --build-number 42 = %+v, want what --build-id <uuid> --build-number 42 gives (exit %d): %+v", mixed, ExitUsage, want)
			}
		})
	}
}

func runAliasInvocation(t *testing.T, args []string) aliasInvocationResult {
	t.Helper()
	resetReportFlags(t)
	t.Setenv("ASC_APP_ID", "")
	t.Chdir(t.TempDir())

	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		mu.Lock()
		requests = append(requests, req.Method+" "+req.URL.RequestURI()+" "+string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch version := req.URL.Query().Get("filter[version]"); {
		case req.URL.Path == "/v1/builds/"+aliasBuildID:
			fmt.Fprint(w, aliasBuildResource)
		case strings.HasSuffix(req.URL.Path, "/builds") && version != "":
			fmt.Fprintf(w, `{"data":[{"type":"builds","id":%q,"attributes":{"version":%q,"processingState":"VALID"}}],"links":{}}`, aliasBuildID, version)
		default:
			fmt.Fprint(w, `{"data":[]}`)
		}
	}))
	defer server.Close()

	client := newHTTPStatusTestClient(t, server.URL)
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }
	d.ClientWithTimeout = func(time.Duration) (*asc.Client, error) { return client, nil }

	original := emitTelemetry
	t.Cleanup(func() { emitTelemetry = original })
	var result aliasInvocationResult
	emitTelemetry = func(_, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
		result.telemetry = eventContext
	}

	result.stdout, result.stderr = captureCommandOutput(t, func() {
		result.exit = RunWithDeps(args, "1.0.0", d)
	})
	mu.Lock()
	result.requests = requests
	mu.Unlock()
	return result
}

func TestOfferIDAliasResolvesIntroductoryView(t *testing.T) {
	canonical := runAliasInvocation(t, []string{"subscriptions", "offers", "introductory", "view", "--subscription-id", "8000000001", "--id", "offer-1"})
	aliased := runAliasInvocation(t, []string{"subscriptions", "offers", "introductory", "view", "--subscription-id", "8000000001", "--offer-id", "offer-1"})
	if !reflect.DeepEqual(aliased, canonical) {
		t.Fatalf("--offer-id ran differently from --id:\nalias:     %+v\ncanonical: %+v", aliased, canonical)
	}
}

func TestFlagAliasConflictAfterGroupTerminator(t *testing.T) {
	res := runAliasInvocation(t, []string{"testflight", "groups", "--", "remove-testers", "--group", "group-1", "--group-id", "group-2", "--tester", "tester-1", "--confirm"})
	if res.exit != ExitUsage {
		t.Fatalf("expected usage exit %d, got %d (stderr: %s)", ExitUsage, res.exit, res.stderr)
	}
	if !strings.Contains(res.stderr, "`--group` and `--group-id` are the same flag") {
		t.Fatalf("expected conflict error in stderr, got: %s", res.stderr)
	}
	if len(res.requests) != 0 {
		t.Fatalf("expected no HTTP requests on conflict, got %v", res.requests)
	}

	calledIndirect := false
	resolved, err := resolveFlagAliases(RootCommand("1.0.0"), []string{"builds", "--", "info", "--build", "@env:BUILD_ID"}, func(_, _ string) (string, error) {
		calledIndirect = true
		return aliasBuildID, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calledIndirect {
		t.Fatalf("expected indirection resolver not to run after group terminator")
	}
	if !slices.Equal(resolved, []string{"builds", "--", "info", "--build-number", "@env:BUILD_ID"}) {
		t.Fatalf("unexpected resolved args after group terminator: %v", resolved)
	}
}

func TestFlagAliasPreservesTrailingMissingValue(t *testing.T) {
	res := runAliasInvocation(t, []string{"builds", "update", "--app", "123456789", "--latest", "--id=", "--build-id"})
	if res.exit != ExitUsage {
		t.Fatalf("expected usage exit %d, got %d (stderr: %s)", ExitUsage, res.exit, res.stderr)
	}
	if !strings.Contains(res.stderr, "flag needs an argument") {
		t.Fatalf("expected missing argument error in stderr, got: %s", res.stderr)
	}
	if len(res.requests) != 0 {
		t.Fatalf("expected no HTTP requests on missing argument, got %v", res.requests)
	}
}
