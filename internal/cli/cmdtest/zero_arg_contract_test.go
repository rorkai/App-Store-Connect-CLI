package cmdtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
)

// zeroArgExcluded lists command paths (and every command under them) that the
// zero-flag sweep does not run, because running them with no flags could touch
// the host outside the test's temporary HOME and working directory: credential
// stores, child processes, browsers, listeners, or files outside the sandbox.
var zeroArgExcluded = map[string]string{
	"auth":                           "credential store and keychain",
	"web auth":                       "web session store",
	"ads auth":                       "Apple Ads credential store",
	"storekit auth":                  "StoreKit credential store",
	"cloudkit auth":                  "CloudKit credential store",
	"cloudkit console":               "CloudKit console sign-in",
	"doctor":                         "inspects host keychain and configuration",
	"init":                           "scaffolds files",
	"docs init":                      "scaffolds files",
	"metadata init":                  "scaffolds files",
	"install-skills":                 "installs agent skills on the host",
	"completion":                     "prints shell integration",
	"profiles local":                 "installed provisioning profiles",
	"release-notes generate":         "runs git",
	"apps wall submit":               "runs gh",
	"snitch flush":                   "sends queued reports",
	"webhooks serve":                 "opens a listener",
	"storekit notifications listen":  "opens a listener",
	"publish":                        "can run xcodebuild",
	"workflow run":                   "runs workflow steps",
	"xcode":                          "runs Xcode tools",
	"distribute":                     "runs device and signing tools",
	"notarization package":           "runs packaging tools",
	"notarization staple":            "runs stapler",
	"signing":                        "keychain, git, and codesign",
	"versions phased-release guard":  "runs a check command",
	"telemetry enable":               "writes telemetry state",
	"telemetry disable":              "writes telemetry state",
	"telemetry reset-id":             "writes telemetry state",
	"screenshots run":                "drives simulators",
	"screenshots matrix":             "drives simulators",
	"screenshots capture":            "drives simulators",
	"screenshots validate-plan":      "drives simulator tooling",
	"screenshots frame":              "runs framing tools",
	"screenshots list-frame-devices": "runs framing tools",
	"screenshots review-generate":    "writes review pages",
	"screenshots review-open":        "opens a browser",
	"screenshots review-approve":     "writes review state",
}

// zeroArgRequests lists the commands that legitimately run with no flags and
// call an API. Each sends only the requests listed, all reads unless noted.
// Every other command run with no flags must send no request at all.
var zeroArgRequests = map[string][]string{
	"account status":                        {"GET /v1/apps"},
	"system-status":                         {"GET /support/systemstatus/data/developer/system_status_en_US.js"},
	"apps list":                             {"GET /v1/apps"},
	"apps published":                        {"GET /v1/apps"},
	"apps registry pull":                    {"GET /v1/apps"},
	"age-rating audit":                      {"GET /v1/apps"},
	"marketplace webhooks list":             {"GET /v1/marketplaceWebhooks"},
	"alternative-distribution domains list": {"GET /v1/alternativeDistributionDomains"},
	"alternative-distribution keys list":    {"GET /v1/alternativeDistributionKeys"},
	"bundle-ids list":                       {"GET /v1/bundleIds"},
	"merchant-ids list":                     {"GET /v1/merchantIds"},
	"certificates list":                     {"GET /v1/certificates"},
	"certificates developer-id-check":       {"GET /v1/certificates"},
	"pass-type-ids list":                    {"GET /v1/passTypeIds"},
	"profiles list":                         {"GET /v1/profiles"},
	"users list":                            {"GET /v1/users"},
	"users invites list":                    {"GET /v1/userInvitations"},
	"devices list":                          {"GET /v1/devices"},
	"testflight agreements list":            {"GET /v1/betaLicenseAgreements"},
	"testflight recruitment options":        {"GET /v1/betaRecruitmentCriterionOptions"},
	"pricing territories list":              {"GET /v1/territories"},
	"asset-library specs":                   {"GET /v1/appAssetLibraryRefData"},
	"sandbox list":                          {"GET /v2/sandboxTesters"},
	"xcode-cloud products list":             {"GET /v1/ciProducts"},
	"xcode-cloud scm providers list":        {"GET /v1/scmProviders"},
	"xcode-cloud scm repositories list":     {"GET /v1/scmRepositories"},
	"xcode-cloud macos-versions list":       {"GET /v1/ciMacOsVersions"},
	"xcode-cloud xcode-versions list":       {"GET /v1/ciXcodeVersions"},
	"categories list":                       {"GET /v1/appCategories"},
	"notarization list":                     {"GET /notary/v2/submissions"},
	"nominations list":                      {"GET /v1/nominations"},
	"game-center matchmaking queues list":   {"GET /v1/gameCenterMatchmakingQueues"},
	"game-center matchmaking rule-sets list": {
		"GET /v1/gameCenterMatchmakingRuleSets",
	},
	// Known gap: writes with no input; requiring --reference-name needs a deprecation path.
	"game-center groups create": {"POST /v1/gameCenterGroups"},
}

var snakeCaseKey = regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)

// zeroArgRecorder records every request and answers it with Apple's not-found
// error document, so no request leaves the process.
type zeroArgRecorder struct {
	mu   sync.Mutex
	reqs []string
}

func (r *zeroArgRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req.Method+" "+req.URL.Path)
	r.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"not found"}]}`)),
		Request:    req,
	}, nil
}

func (r *zeroArgRecorder) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reqs)
}

func zeroArgExclusion(path string) (string, bool) {
	for prefix := range zeroArgExcluded {
		if path == prefix || strings.HasPrefix(path, prefix+" ") {
			return prefix, true
		}
	}
	return "", false
}

// TestLeafCommandsWithoutFlagsKeepTheStreamContract runs every leaf command
// with no flags of its own, with --error-format json and, when the command has
// one, --output json. A failing run must print nothing on stdout and exactly
// one version 1 JSON error on stderr; a usage failure must send no request;
// and no command may call an API unless listed in zeroArgRequests.
func TestLeafCommandsWithoutFlagsKeepTheStreamContract(t *testing.T) {
	var leaves []*ffcli.Command
	var paths []string
	var walk func(cmd *ffcli.Command, path string)
	walk = func(cmd *ffcli.Command, path string) {
		full := strings.TrimSpace(path + " " + cmd.Name)
		if len(cmd.Subcommands) == 0 {
			leaves = append(leaves, cmd)
			paths = append(paths, full)
		}
		for _, sub := range cmd.Subcommands {
			walk(sub, full)
		}
	}
	for _, cmd := range registry.NewCatalog("test").All() {
		walk(cmd, "")
	}

	usedExclusions := map[string]bool{}
	ran, executed, usageFailures := 0, 0, 0
	sawRequest := map[string]bool{}
	for i, leaf := range leaves {
		path := paths[i]
		if prefix, ok := zeroArgExclusion(path); ok {
			usedExclusions[prefix] = true
			continue
		}
		ran++
		t.Run(path, func(t *testing.T) {
			executed++
			code, stdout, stderr, reqs := runLeafWithoutFlags(t, path, leaf.FlagSet != nil && leaf.FlagSet.Lookup("output") != nil)
			if len(reqs) > 0 {
				sawRequest[path] = true
			}
			if code == rootcmd.ExitUsage {
				usageFailures++
			}

			want, allowed := zeroArgRequests[path]
			switch {
			case code == rootcmd.ExitUsage && len(reqs) > 0:
				t.Errorf("usage failure sent requests %v; validate flags before calling the API", reqs)
			case !allowed && len(reqs) > 0:
				t.Errorf("run with no flags sent %v; require the flags it needs before calling the API", reqs)
			case allowed && len(reqs) > 0 && !slices.Equal(reqs, want):
				t.Errorf("requests = %v, want %v", reqs, want)
			}

			if code != rootcmd.ExitSuccess {
				// Stricter than error-handling.mdx's partial receipt on purpose: no flags means no work to report.
				if stdout != "" {
					t.Errorf("exit %d printed on stdout: %q", code, stdout)
				}
				assertSingleJSONErrorEnvelope(t, code, stderr)
				return
			}
			if leaf.FlagSet != nil && leaf.FlagSet.Lookup("output") != nil && strings.TrimSpace(stdout) != "" {
				assertSingleJSONValue(t, "stdout", stdout)
			}
		})
	}

	if executed < ran {
		return // -run selected a subset; the list checks need every command.
	}
	for prefix := range zeroArgExcluded {
		if !usedExclusions[prefix] {
			t.Errorf("exclusion %q matches no command; remove it", prefix)
		}
	}
	for path := range zeroArgRequests {
		if !sawRequest[path] {
			t.Errorf("%q sent no request; remove it from zeroArgRequests or check that requests reach the recorder", path)
		}
	}
	if ran < 1000 || usageFailures < 1000 {
		t.Fatalf("ran %d commands with %d usage failures; the sweep is not exercising the command tree", ran, usageFailures)
	}
}

func runLeafWithoutFlags(t *testing.T, path string, hasOutput bool) (int, string, string, []string) {
	t.Helper()

	for _, kv := range os.Environ() {
		if key, _, _ := strings.Cut(kv, "="); strings.HasPrefix(key, "ASC_") {
			t.Setenv(key, "")
		}
	}
	setupAuth(t)
	home := setCmdtestHome(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(home, "config.json"))
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_TELEMETRY_DISABLED", "1")
	t.Chdir(t.TempDir())

	recorder := &zeroArgRecorder{}
	installDefaultTransport(t, recorder)

	args := append([]string{"--error-format", "json"}, strings.Fields(path)...)
	if hasOutput {
		args = append(args, "--output", "json")
	}
	var code int
	stdout, stderr := captureOutput(t, func() {
		depsOut, depsErr, exit := runWithHTTPTransport(t, stubClient(t, recorder), recorder, args...)
		code = exit
		fmt.Fprint(os.Stdout, depsOut)
		fmt.Fprint(os.Stderr, depsErr)
	})
	return code, stdout, stderr, recorder.requests()
}

func assertSingleJSONValue(t *testing.T, stream, text string) json.RawMessage {
	t.Helper()

	decoder := json.NewDecoder(strings.NewReader(text))
	var value json.RawMessage
	if err := decoder.Decode(&value); err != nil {
		t.Errorf("%s is not JSON: %v\n%s", stream, err, text)
		return nil
	}
	if _, err := decoder.Token(); err != io.EOF {
		t.Errorf("%s holds more than one JSON value:\n%s", stream, text)
		return nil
	}
	return value
}

func assertSingleJSONErrorEnvelope(t *testing.T, code int, stderr string) {
	t.Helper()

	raw := assertSingleJSONValue(t, "stderr", stderr)
	if raw == nil {
		return
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Errorf("stderr is not a JSON object: %s", stderr)
		return
	}
	var version int
	_ = json.Unmarshal(envelope["schema_version"], &version)
	var failure map[string]any
	_ = json.Unmarshal(envelope["error"], &failure)
	if len(envelope) != 2 || version != 1 || failure == nil {
		t.Errorf("stderr is not the version 1 error envelope: %s", stderr)
		return
	}
	for key := range failure {
		if !snakeCaseKey.MatchString(key) {
			t.Errorf("error key %q is not snake_case: %s", key, stderr)
		}
	}
	if exit, _ := failure["exit_code"].(float64); int(exit) != code {
		t.Errorf("error exit_code = %v, process exit = %d", failure["exit_code"], code)
	}
	for _, key := range []string{"type", "message"} {
		if value, _ := failure[key].(string); value == "" {
			t.Errorf("error %s is empty: %s", key, stderr)
		}
	}
}
