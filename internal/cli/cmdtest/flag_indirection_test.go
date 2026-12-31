package cmdtest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestFlagIndirectionPreservesRootFlagsAndSearchTerminator(t *testing.T) {
	resetCmdtestState()
	setCmdtestHome(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_TEST_LIMIT", "1")
	t.Setenv("ASC_TEST_MISSING_PROFILE", "")
	t.Setenv("ASC_TEST_MISSING_QUERY", "")
	stdout, stderr, code := runWithDeps(t, nil,
		"--read-only", "search", "--profile", "@env:ASC_TEST_MISSING_PROFILE",
		"--limit", "@env:ASC_TEST_LIMIT", "--output", "json",
		"--", "--limit", "@env:ASC_TEST_MISSING_QUERY",
	)
	if code != cmd.ExitSuccess || stderr != "" {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var response searchResponse
	if err := json.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatal(err)
	}
	if response.Query != "--limit @env:ASC_TEST_MISSING_QUERY" {
		t.Fatalf("search query = %q, want literal tokens after --", response.Query)
	}
}

func installIndirectionTransport(t *testing.T) *asctest.Registry {
	t.Helper()
	setupLocUpdateAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	return reg
}

func requestBodies(reg *asctest.Registry) []string {
	var bodies []string
	for _, req := range reg.Requests() {
		bodies = append(bodies, string(req.Body))
	}
	return bodies
}

func TestFlagIndirectionFileValueReachesRequestBody(t *testing.T) {
	notesPath := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notesPath, []byte("Line one\nLine two\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	reg := installIndirectionTransport(t)
	reg.Register(asctest.PATCH("/v1/appStoreVersionLocalizations/loc-1").JSONBody(`{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"whatsNew":"Line one\nLine two"}}}`),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`))

	stdout, stderr := captureOutput(t, func() {
		code := cmd.Run([]string{"localizations", "update", "--id", "loc-1", "--whats-new", "@file:" + notesPath}, "1.2.3")
		if code != cmd.ExitSuccess {
			t.Fatalf("exit code = %d, want %d", code, cmd.ExitSuccess)
		}
	})
	bodies := requestBodies(reg)
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	if len(bodies) != 1 {
		t.Fatalf("request count = %d, want 1", len(bodies))
	}
	if !strings.Contains(bodies[0], `"whatsNew":"Line one\nLine two"`) {
		t.Fatalf("patch body = %s, want file contents with one trailing newline trimmed", bodies[0])
	}
	if strings.Contains(bodies[0], "@file:") {
		t.Fatalf("patch body still carries the indirection token: %s", bodies[0])
	}
	if !strings.Contains(stdout, `"id":"loc-1"`) {
		t.Fatalf("stdout = %q, want updated localization", stdout)
	}
}

func TestFlagIndirectionEnvValueReachesRequestBody(t *testing.T) {
	t.Setenv("ASC_TEST_WEBHOOK_SECRET", "hunter2-from-env")
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.POST("/v1/webhooks").JSONBody(`{"data":{"type":"webhooks","attributes":{"enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"],"name":"Build Updates","secret":"hunter2-from-env","url":"https://example.com/webhook"},"relationships":{"app":{"data":{"type":"apps","id":"APP_ID"}}}}}`),
		asctest.JSON(http.StatusOK, `{"data":{"type":"webhooks","id":"wh-1","attributes":{"name":"Build Updates","url":"https://example.com/webhook","enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"webhooks", "create",
		"--app", "APP_ID",
		"--name", "Build Updates",
		"--url", "https://example.com/webhook",
		"--secret", "@env:ASC_TEST_WEBHOOK_SECRET",
		"--events", "BUILD_UPLOAD_STATE_UPDATED",
		"--enabled", "true",
	)
	if code != cmd.ExitSuccess {
		t.Fatalf("exit code = %d, want %d", code, cmd.ExitSuccess)
	}
	bodies := requestBodies(reg)
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	if len(bodies) != 1 {
		t.Fatalf("request count = %d, want 1", len(bodies))
	}
	if !strings.Contains(bodies[0], `"secret":"hunter2-from-env"`) {
		t.Fatalf("post body = %s, want resolved secret", bodies[0])
	}
	if !strings.Contains(stdout, `"id":"wh-1"`) {
		t.Fatalf("stdout = %q, want created webhook", stdout)
	}
}

func TestFlagIndirectionDoubleAtEscapesLiteralValue(t *testing.T) {
	reg := installIndirectionTransport(t)
	reg.Register(asctest.PATCH("/v1/appStoreVersionLocalizations/loc-1").JSONBody(`{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"whatsNew":"@env:NOT_A_VARIABLE"}}}`),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`))

	_, stderr := captureOutput(t, func() {
		code := cmd.Run([]string{"localizations", "update", "--id", "loc-1", "--whats-new", "@@env:NOT_A_VARIABLE"}, "1.2.3")
		if code != cmd.ExitSuccess {
			t.Fatalf("exit code = %d, want %d", code, cmd.ExitSuccess)
		}
	})
	bodies := requestBodies(reg)
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	if len(bodies) != 1 || !strings.Contains(bodies[0], `"whatsNew":"@env:NOT_A_VARIABLE"`) {
		t.Fatalf("bodies = %q, want literal @env:NOT_A_VARIABLE", bodies)
	}
}

func TestFlagIndirectionErrorsAreUsageErrorsBeforeAnyRequest(t *testing.T) {
	os.Unsetenv("ASC_TEST_INDIRECT_UNSET")
	t.Setenv("ASC_TEST_INDIRECT_EMPTY", "")
	missingPath := filepath.Join(t.TempDir(), "missing.txt")

	tests := []struct {
		name string
		args []string
		want string
		deps bool // the command is built on shared.Deps: run it through RunWithDeps
	}{
		{
			name: "unset environment variable",
			args: []string{"webhooks", "create", "--app", "APP_ID", "--name", "n", "--url", "https://example.com", "--secret", "@env:ASC_TEST_INDIRECT_UNSET", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--enabled", "true"},
			want: "Error: --secret: environment variable ASC_TEST_INDIRECT_UNSET is not set\n",
			deps: true,
		},
		{
			name: "empty environment variable",
			args: []string{"webhooks", "create", "--app", "APP_ID", "--secret=@env:ASC_TEST_INDIRECT_EMPTY"},
			want: "Error: --secret: environment variable ASC_TEST_INDIRECT_EMPTY is empty\n",
			deps: true,
		},
		{
			name: "missing file",
			args: []string{"localizations", "update", "--id", "loc-1", "--whats-new", "@file:" + missingPath},
			want: "Error: --whats-new: cannot read file " + missingPath + ": file does not exist\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr string
			var code int
			var reg *asctest.Registry
			if test.deps {
				reg = asctest.NewRegistry(t)
				stdout, stderr, code = runWithDeps(t, stubClient(t, reg), test.args...)
			} else {
				reg = installIndirectionTransport(t)
				stdout, stderr = captureOutput(t, func() {
					code = cmd.Run(test.args, "1.2.3")
				})
			}
			if code != cmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitUsage, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.want {
				t.Fatalf("stderr = %q, want %q", stderr, test.want)
			}
			if bodies := requestBodies(reg); len(bodies) != 0 {
				t.Fatalf("requests = %q, want none", bodies)
			}
		})
	}
}

func TestFlagIndirectionSkipsOutputAndProfileFlags(t *testing.T) {
	t.Setenv("ASC_TEST_OUTPUT_FORMAT", "json")
	stdout, stderr := captureOutput(t, func() {
		if code := cmd.Run([]string{"apps", "list", "--output", "@env:ASC_TEST_OUTPUT_FORMAT"}, "1.2.3"); code != cmd.ExitUsage {
			t.Fatalf("exit code = %d, want %d", code, cmd.ExitUsage)
		}
	})
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	want := `Error: --output must be one of: json, table, markdown (got "@env:ASC_TEST_OUTPUT_FORMAT")` + "\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

// A command printed after a failure is run again as it stands, so it must not
// expand an indirect value or lose the escape of a literal one.
func TestPrintedCommandsRepeatTypedFlagValues(t *testing.T) {
	const (
		contents   = "Contents of the notes"
		processing = `"attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"PROCESSING"}}`
	)
	setupAuth(t)
	setupStoreKitAuth(t)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_TEST_NOTES", contents)
	t.Setenv("ASC_TEST_NOTES ", contents)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
	t.Chdir(t.TempDir())
	if err := os.WriteFile("notes.txt", []byte(contents+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeBuildUploadReconciliationIPA(t, "app.ipa")
	schema := writeCloudKitSchema(t, cloudKitProductionCKDB)
	var cloudKitRequests []cloudKitSchemaRequest
	cloudKit := cloudKitSchemaFake(t, &cloudKitRequests, cloudKitSchemaApple)

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/teams/TEAM123/") {
			return cloudKit.RoundTrip(req)
		}
		if resp, err, ok := respondToPublishAppLookup(t, req); ok {
			return resp, err
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/apps/app-1/betaGroups":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`)
		case "POST /v1/buildUploads":
			return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"The provided entity includes an attribute with a value that has already been used"}]}`)
		case "GET /v1/apps/app-1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"buildUploads","id":"upload-1",`+processing+`}],"links":{}}`)
		case "GET /v1/buildUploads/upload-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1",`+processing+`}}`)
		case "POST /v1/appStoreVersionLocalizations", "POST /v2/inAppPurchaseLocalizations":
			return jsonResponse(http.StatusConflict, localizationDuplicate409)
		case "GET /v1/inAppPurchaseVersions/ver-1/localizations":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"inAppPurchaseLocalizations","id":"loc-en","attributes":{"locale":"en-US","name":"Gems"}}],"links":{}}`)
		case "POST /inApps/v1/messaging/performanceTest":
			return jsonResponse(http.StatusOK, `{"config":{"totalRequests":1},"requestId":"request-1"}`)
		case "POST /groups/v1/transactions/123/seats":
			return jsonResponse(http.StatusInternalServerError, `{}`)
		case "GET /inApps/v1/messaging/performanceTest/result/request-1":
			return jsonResponse(http.StatusUnauthorized, "")
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL)
			return jsonResponse(http.StatusInternalServerError, `{}`)
		}
	})
	installDefaultTransport(t, transport)

	for _, command := range []struct {
		name string
		flag string
		args []string
		// printed is how often the failure prints the flag.
		printed int
	}{
		{"publish testflight", "--test-notes", []string{"publish", "testflight", "--app", "app-1", "--ipa", "app.ipa", "--group", "External", "--locale", "en-US"}, 1},
		{"storekit groups seats claim", "--request-id", []string{"storekit", "groups", "seats", "claim", "--original-transaction-id", "123", "--environment", "sandbox", "--confirm"}, 1},
		{"localizations create", "--description", []string{"localizations", "create", "--version", "ver-1", "--locale", "en-US"}, 1},
		{"iap versions localizations create", "--description", []string{"iap", "versions", "localizations", "create", "--version-id", "ver-1", "--locale", "en-US", "--name", "Gems"}, 2},
		{"storekit performance start", "--bundle-id", []string{"storekit", "retention-messaging", "performance", "start", "--original-transaction-id", "2000000000000000", "--environment", "sandbox", "--wait"}, 1},
		{"auth token", "--name", []string{"auth", "token"}, 1},
		{"cloudkit schema import", "--container", []string{"cloudkit", "schema", "import", "--team-id", "TEAM123", "--file", schema}, 1},
	} {
		for _, typed := range []string{"@file:notes.txt", "@env:ASC_TEST_NOTES", "@env:ASC_TEST_NOTES ", "@@env:ASC_TEST_NOTES"} {
			t.Run(command.name+" "+typed, func(t *testing.T) {
				_, stderr, code := runWithDeps(t, stubClient(t, transport), append(command.args[:len(command.args):len(command.args)], command.flag, typed)...)
				if code == cmd.ExitSuccess {
					t.Fatal("expected the command to fail")
				}
				quoted, ok := shared.ShellQuote(typed)
				if !ok {
					t.Fatalf("cannot quote %q", typed)
				}
				if got := strings.Count(stderr, command.flag+" "+quoted); got != command.printed || strings.Contains(stderr, contents) {
					t.Fatalf("stderr = %q, want %q %d times and no resolved value", stderr, command.flag+" "+quoted, command.printed)
				}
			})
		}
	}
}
