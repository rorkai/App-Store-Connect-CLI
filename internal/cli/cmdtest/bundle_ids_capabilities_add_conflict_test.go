package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestBundleIDsCapabilitiesAddConflictHintNamesTheNextStep pins the hint for
// each 409 Apple returns on POST /v1/bundleIdCapabilities that is not an
// existence conflict. Apple's bodies were captured live against the disposable
// app's bundle ID on 2026-11-23 (the Expected-one-of list is abbreviated). The
// call keeps failing with exit 5; only the hint is new.
func TestBundleIDsCapabilitiesAddConflictHintNamesTheNextStep(t *testing.T) {
	const notInEnum = `{"errors":[{"id":"3283fe9f-de32-491a-a500-d62d50a71869","status":"409","code":"ENTITY_ERROR.ATTRIBUTE.TYPE","title":"An attribute in the provided entity has the wrong type","detail":"'%s' is not a valid value for the attribute 'capabilityType'. Expected one of: 'ICLOUD', 'APP_GROUPS', 'APPLE_ID_AUTH'","source":{"pointer":"/data/attributes/capabilityType"}}]}`
	const wrongType = "Error: bundle-ids capabilities add: failed to create: An attribute in the provided entity has the wrong type: '%s' is not a valid value for the attribute 'capabilityType'. Expected one of: 'ICLOUD', 'APP_GROUPS', 'APPLE_ID_AUTH'\n"
	const signInSettings = `'[{"key":"APPLE_ID_AUTH_APP_CONSENT","options":[{"key":"PRIMARY_APP_CONSENT","enabled":true}]}]'`

	tests := []struct {
		name       string
		bundle     string
		capability string
		body       string
		want       string
		wantJSON   string
	}{
		{
			name:       "type the API cannot enable",
			wantJSON:   "asc web bundle-ids capabilities enable --bundle-id",
			bundle:     "BUNDLE1234",
			capability: "FAMILY_CONTROLS",
			body:       fmt.Sprintf(notInEnum, "FAMILY_CONTROLS"),
			want: fmt.Sprintf(wrongType, "FAMILY_CONTROLS") +
				`Hint: The App Store Connect API does not accept FAMILY_CONTROLS (Apple lists the capability types it accepts above), and retrying with other flags or --if-exists does not change that. If asc web bundle-ids capabilities list --bundle-id "BUNDLE1234" shows it, enable it through a web session with asc web bundle-ids capabilities enable --bundle-id "BUNDLE1234" --capability FAMILY_CONTROLS --confirm, or in the Apple Developer portal (Certificates, Identifiers & Profiles > Identifiers). Then regenerate the provisioning profiles that use the App ID.` + "\n",
		},
		{
			name:       "misspelling of a type the API accepts",
			wantJSON:   "--capability HEALTHKIT",
			bundle:     "BUNDLE1234",
			capability: "HEALTH_KIT",
			body:       fmt.Sprintf(notInEnum, "HEALTH_KIT"),
			want: fmt.Sprintf(wrongType, "HEALTH_KIT") +
				`Hint: HEALTH_KIT is not a capability type the App Store Connect API recognizes; the closest one it accepts is HEALTHKIT: asc bundle-ids capabilities add --bundle "BUNDLE1234" --capability HEALTHKIT` + "\n",
		},
		{
			name:       "longer name that starts with a type the API accepts",
			wantJSON:   "asc web bundle-ids capabilities enable --bundle-id",
			bundle:     "BUNDLE1234",
			capability: "HEALTHKIT_RECALIBRATE_ESTIMATES",
			body:       fmt.Sprintf(notInEnum, "HEALTHKIT_RECALIBRATE_ESTIMATES"),
			want: fmt.Sprintf(wrongType, "HEALTHKIT_RECALIBRATE_ESTIMATES") +
				`Hint: The App Store Connect API does not accept HEALTHKIT_RECALIBRATE_ESTIMATES (Apple lists the capability types it accepts above), and retrying with other flags or --if-exists does not change that. If asc web bundle-ids capabilities list --bundle-id "BUNDLE1234" shows it, enable it through a web session with asc web bundle-ids capabilities enable --bundle-id "BUNDLE1234" --capability HEALTHKIT_RECALIBRATE_ESTIMATES --confirm, or in the Apple Developer portal (Certificates, Identifiers & Profiles > Identifiers). Then regenerate the provisioning profiles that use the App ID.` + "\n",
		},
		{
			name:       "longer lower-case hyphenated name that starts with a type the API accepts",
			wantJSON:   "asc web bundle-ids capabilities enable --bundle-id",
			bundle:     "BUNDLE1234",
			capability: "healthkit-recalibrate-estimates",
			body:       fmt.Sprintf(notInEnum, "healthkit-recalibrate-estimates"),
			want: fmt.Sprintf(wrongType, "healthkit-recalibrate-estimates") +
				`Hint: The App Store Connect API does not accept HEALTHKIT-RECALIBRATE-ESTIMATES (Apple lists the capability types it accepts above), and retrying with other flags or --if-exists does not change that. If asc web bundle-ids capabilities list --bundle-id "BUNDLE1234" shows it, enable it through a web session with asc web bundle-ids capabilities enable --bundle-id "BUNDLE1234" --capability HEALTHKIT-RECALIBRATE-ESTIMATES --confirm, or in the Apple Developer portal (Certificates, Identifiers & Profiles > Identifiers). Then regenerate the provisioning profiles that use the App ID.` + "\n",
		},
		{
			name:       "longer hyphenated name that starts with a two-word type the API accepts",
			wantJSON:   "asc web bundle-ids capabilities enable --bundle-id",
			bundle:     "BUNDLE1234",
			capability: "APPLE-PAY-LATER",
			body:       fmt.Sprintf(notInEnum, "APPLE-PAY-LATER"),
			want: fmt.Sprintf(wrongType, "APPLE-PAY-LATER") +
				`Hint: The App Store Connect API does not accept APPLE-PAY-LATER (Apple lists the capability types it accepts above), and retrying with other flags or --if-exists does not change that. If asc web bundle-ids capabilities list --bundle-id "BUNDLE1234" shows it, enable it through a web session with asc web bundle-ids capabilities enable --bundle-id "BUNDLE1234" --capability APPLE-PAY-LATER --confirm, or in the Apple Developer portal (Certificates, Identifiers & Profiles > Identifiers). Then regenerate the provisioning profiles that use the App ID.` + "\n",
		},
		{
			name:       "type rejection reported after another errors entry",
			wantJSON:   "--capability GAME_CENTER",
			bundle:     "BUNDLE1234",
			capability: "GAMECENTER",
			body:       `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"There is a problem with the request entity","detail":"The request entity is invalid"},{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.TYPE","title":"An attribute in the provided entity has the wrong type","detail":"'GAMECENTER' is not a valid value for the attribute 'capabilityType'. Expected one of: 'ICLOUD', 'GAME_CENTER'"}]}`,
			want: "Error: bundle-ids capabilities add: failed to create: There is a problem with the request entity: The request entity is invalid\n\nAdditional errors:\n  - 'GAMECENTER' is not a valid value for the attribute 'capabilityType'. Expected one of: 'ICLOUD', 'GAME_CENTER'\n" +
				`Hint: GAMECENTER is not a capability type the App Store Connect API recognizes; the closest one it accepts is GAME_CENTER: asc bundle-ids capabilities add --bundle "BUNDLE1234" --capability GAME_CENTER` + "\n",
		},
		{
			name:       "Developer Portal-only type with a web command",
			wantJSON:   "asc web bundle-ids capabilities enable --bundle-id",
			bundle:     "BUNDLE1234",
			capability: "PRIVATE_CLOUD_COMPUTE",
			body:       fmt.Sprintf(notInEnum, "PRIVATE_CLOUD_COMPUTE"),
			want: fmt.Sprintf(wrongType, "PRIVATE_CLOUD_COMPUTE") +
				`Hint: PRIVATE_CLOUD_COMPUTE is a Developer Portal-only capability. Enable it through a web session with asc web bundle-ids capabilities enable --bundle-id "BUNDLE1234" --capability PRIVATE_CLOUD_COMPUTE --confirm` + "\n",
		},
		{
			name:       "Sign in with Apple without a configuration",
			wantJSON:   "--settings",
			bundle:     "BUNDLE1234",
			capability: "APPLE_ID_AUTH",
			body:       `{"errors":[{"id":"0fe8d6cb-e96a-40d8-ba4b-77634026ca30","status":"409","code":"ENTITY_ERROR","title":"There is a problem with the request entity","detail":"Please select at least one configuration for Sign In with Apple."}]}`,
			want: "Error: bundle-ids capabilities add: failed to create: There is a problem with the request entity: Please select at least one configuration for Sign In with Apple.\n" +
				`Hint: Sign in with Apple needs a configuration. To enable it as a primary App ID: asc bundle-ids capabilities add --bundle "BUNDLE1234" --capability APPLE_ID_AUTH --settings ` + signInSettings + "\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			for range 2 {
				reg.Register(asctest.GET("/v1/bundleIds/"+test.bundle), asctest.JSON(http.StatusOK, `{"data":{"type":"bundleIds","id":"`+test.bundle+`","attributes":{"identifier":"com.example.app","platform":"IOS"}}}`))
				reg.Register(asctest.POST("/v1/bundleIdCapabilities"), asctest.JSON(http.StatusConflict, test.body))
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "bundle-ids", "capabilities", "add",
				"--bundle", test.bundle, "--capability", test.capability, "--output", "json")

			if code != cmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.want {
				t.Fatalf("stderr = %q\nwant     %q", stderr, test.want)
			}
			stdout, stderr, code = runWithDeps(t, stubClient(t, reg), "--error-format", "json", "bundle-ids", "capabilities", "add",
				"--bundle", test.bundle, "--capability", test.capability, "--output", "json")
			if code != cmd.ExitConflict || len(reg.Requests()) != 4 {
				t.Fatalf("JSON exit %d, stderr %q, requests %v", code, stderr, reg.Requests())
			}
			checkCatalogCommandHint(t, stdout, stderr, code, http.StatusConflict, test.wantJSON,
				[]string{test.bundle, "not a valid value for the attribute", "3283fe9f"})
		})
	}
}

// TestBundleIDsCapabilitiesBundleIdentifier covers --bundle given as the
// bundle identifier on list and add: an exact match resolves to its resource
// ID, several exact matches refuse before any write, and no match is a typed
// not-found that names the lookup.
func TestBundleIDsCapabilitiesBundleIdentifier(t *testing.T) {
	const (
		identifier404 = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'bundleIds' with id 'com.example.app'"}]}`
		extension     = `{"type":"bundleIds","id":"EXT1234567","attributes":{"identifier":"com.example.app.widget","platform":"IOS"}}`
		iosBundle     = `{"type":"bundleIds","id":"IOS1234567","attributes":{"identifier":"com.example.app","platform":"IOS"}}`
		macBundle     = `{"type":"bundleIds","id":"MAC1234567","attributes":{"identifier":"com.example.app","platform":"MAC_OS"}}`
		capability    = `{"type":"bundleIdCapabilities","id":"IOS1234567_ICLOUD","attributes":{"capabilityType":"ICLOUD"}}`
	)
	tests := []struct {
		name       string
		args       []string
		matches    string
		register   func(*asctest.Registry)
		wantCode   int
		wantStdout string
		wantStderr string
		wantJSON   string
	}{
		{
			name:    "list resolves the identifier",
			args:    []string{"list"},
			matches: extension + "," + iosBundle,
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/bundleIds/IOS1234567/bundleIdCapabilities"), asctest.JSON(http.StatusOK, `{"data":[`+capability+`],"links":{}}`))
			},
			wantCode:   cmd.ExitSuccess,
			wantStdout: `"id":"IOS1234567_ICLOUD"`,
		},
		{
			name:    "add resolves the identifier",
			args:    []string{"add", "--capability", "ICLOUD"},
			matches: extension + "," + iosBundle,
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/bundleIdCapabilities").JSONBody(`{"data":{"type":"bundleIdCapabilities","attributes":{"capabilityType":"ICLOUD"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"IOS1234567"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":`+capability+`}`))
			},
			wantCode:   cmd.ExitSuccess,
			wantStdout: `"id":"IOS1234567_ICLOUD"`,
		},
		{
			name:    "add sends the API name for application groups",
			args:    []string{"add", "--capability", "application_groups"},
			matches: iosBundle,
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/bundleIdCapabilities").JSONBody(`{"data":{"type":"bundleIdCapabilities","attributes":{"capabilityType":"APP_GROUPS"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"IOS1234567"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"bundleIdCapabilities","id":"IOS1234567_APP_GROUPS"}}`))
			},
			wantCode:   cmd.ExitSuccess,
			wantStdout: `"id":"IOS1234567_APP_GROUPS"`,
		},
		{
			name:    "add sends the API name and a configuration for Sign in with Apple",
			args:    []string{"add", "--capability", "SIGN_IN_WITH_APPLE"},
			matches: iosBundle,
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/bundleIdCapabilities").JSONBody(`{"data":{"type":"bundleIdCapabilities","attributes":{"capabilityType":"APPLE_ID_AUTH","settings":[{"key":"APPLE_ID_AUTH_APP_CONSENT","options":[{"key":"PRIMARY_APP_CONSENT","enabled":true}]}]},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"IOS1234567"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"bundleIdCapabilities","id":"IOS1234567_APPLE_ID_AUTH"}}`))
			},
			wantCode:   cmd.ExitSuccess,
			wantStdout: `"id":"IOS1234567_APPLE_ID_AUTH"`,
		},
		{
			name:    "add keeps empty settings given for Sign in with Apple",
			args:    []string{"add", "--capability", "SIGN_IN_WITH_APPLE", "--settings", "[]"},
			matches: iosBundle,
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/bundleIdCapabilities").JSONBody(`{"data":{"type":"bundleIdCapabilities","attributes":{"capabilityType":"APPLE_ID_AUTH"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"IOS1234567"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"bundleIdCapabilities","id":"IOS1234567_APPLE_ID_AUTH"}}`))
			},
			wantCode:   cmd.ExitSuccess,
			wantStdout: `"id":"IOS1234567_APPLE_ID_AUTH"`,
		},
		{
			name:       "add refuses an identifier several bundle IDs share",
			args:       []string{"add", "--capability", "ICLOUD"},
			matches:    iosBundle + "," + macBundle,
			wantCode:   cmd.ExitError,
			wantStderr: "Error: bundle-ids capabilities add: 2 bundle IDs match \"com.example.app\"; pass --bundle with one of:\n  IOS1234567  com.example.app  IOS\n  MAC1234567  com.example.app  MAC_OS\n",
		},
		{
			name:    "add names the resource ID in the web commands",
			args:    []string{"add", "--capability", "FAMILY_CONTROLS"},
			matches: iosBundle,
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/bundleIdCapabilities"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.TYPE","title":"An attribute in the provided entity has the wrong type","detail":"'FAMILY_CONTROLS' is not a valid value for the attribute 'capabilityType'. Expected one of: 'ICLOUD'"}]}`))
			},
			wantCode:   cmd.ExitConflict,
			wantStderr: `If asc web bundle-ids capabilities list --bundle-id "IOS1234567" shows it, enable it through a web session with asc web bundle-ids capabilities enable --bundle-id "IOS1234567" --capability FAMILY_CONTROLS --confirm, or in the Apple Developer portal (Certificates, Identifiers & Profiles > Identifiers). Then regenerate the provisioning profiles that use the App ID.` + "\n",
		},
		{
			name:       "list names the lookup when no bundle ID matches",
			args:       []string{"list"},
			matches:    extension,
			wantCode:   cmd.ExitNotFound,
			wantStderr: `Hint: No bundle ID has the resource ID or identifier "com.example.app". List them with asc bundle-ids list --paginate, then rerun with --bundle set to a data[].id or attributes.identifier.` + "\n",
			wantJSON:   "asc bundle-ids list --paginate",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/bundleIds/com.example.app"), asctest.JSON(http.StatusNotFound, identifier404))
			reg.Register(asctest.GET("/v1/bundleIds", "filter[identifier]=com.example.app", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+test.matches+`],"links":{}}`))
			if test.register != nil {
				test.register(reg)
			}

			args := append([]string{"bundle-ids", "capabilities"}, test.args...)
			args = append(args, "--bundle", "com.example.app", "--output", "json")
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != test.wantCode || !strings.Contains(stdout, test.wantStdout) || !strings.HasSuffix(stderr, test.wantStderr) {
				t.Fatalf("exit %d stdout %q stderr %q, want exit %d stdout containing %q stderr ending %q", code, stdout, stderr, test.wantCode, test.wantStdout, test.wantStderr)
			}
			if test.wantJSON == "" {
				return
			}
			reg.Register(asctest.GET("/v1/bundleIds/com.example.app"), asctest.JSON(http.StatusNotFound, identifier404))
			reg.Register(asctest.GET("/v1/bundleIds", "filter[identifier]=com.example.app", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+test.matches+`],"links":{}}`))
			stdout, stderr, code = runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, args...)...)
			checkCatalogCommandHint(t, stdout, stderr, code, 0, test.wantJSON, []string{"com.example.app"})
		})
	}
}

// TestBundleIDsCapabilityNamesReachTheAPIType covers names that App Store
// Connect answered with a 409 although they mean one of its types, and a type
// that asc does not know, which must still be sent.
func TestBundleIDsCapabilityNamesReachTheAPIType(t *testing.T) {
	for given, sent := range map[string]string{
		"push-notifications":                    "PUSH_NOTIFICATIONS",
		"Associated Domains":                    "ASSOCIATED_DOMAINS",
		"HOTSPOT":                               "HOT_SPOT",
		"IAP":                                   "IN_APP_PURCHASE",
		"com.apple.developer.healthkit":         "HEALTHKIT",
		"com.apple.security.application-groups": "APP_GROUPS",
		"new_type":                              "NEW_TYPE",
	} {
		t.Run(given, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.PATCH("/v1/bundleIdCapabilities/capability-1").JSONBody(`{"data":{"type":"bundleIdCapabilities","id":"capability-1","attributes":{"capabilityType":"`+sent+`"}}}`),
				asctest.JSON(http.StatusOK, `{"data":{"type":"bundleIdCapabilities","id":"capability-1"}}`))
			_, stderr, code := runWithDeps(t, stubClient(t, reg), "bundle-ids", "capabilities", "update", "--id", "capability-1", "--capability", given, "--output", "json")
			if code != cmd.ExitSuccess {
				t.Fatalf("exit %d, stderr %q, want %s sent", code, stderr, sent)
			}
		})
	}
}
