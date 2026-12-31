package bundleids

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestReconcileUnknownEntitlementIsUsage(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	path := writeEntitlements(t, map[string]any{"com.example.unknown": true})
	cmd := capabilityReconcileCommand(d, "plan", false)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--bundle", "BUNDLE", "--entitlements", path, "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	err := cmd.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unknown entitlement key") {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveCapabilityBundleIDAcceptsDottedResourceID(t *testing.T) {
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/bundleIds/id.with.dot" {
			t.Fatalf("unexpected %s %s", req.Method, req.URL.String())
		}
		return reconcileJSON(http.StatusOK, `{"data":{"type":"bundleIds","id":"id.with.dot","attributes":{"identifier":"com.example.app"}}}`)
	})
	id, err := shared.ResolveBundleIDResource(context.Background(), client, "id.with.dot", "--bundle")
	if err != nil || id != "id.with.dot" {
		t.Fatalf("id=%q error=%v, want dotted resource ID", id, err)
	}
}

func TestResolveCapabilityBundleIDAcceptsIdentifierWithoutDot(t *testing.T) {
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/example":
			return reconcileJSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds" && req.URL.Query().Get("filter[identifier]") == "example":
			return reconcileJSON(http.StatusOK, `{"data":[{"type":"bundleIds","id":"opaque-id","attributes":{"identifier":"example"}}]}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.String())
			return nil
		}
	})
	id, err := shared.ResolveBundleIDResource(context.Background(), client, "example", "--bundle")
	if err != nil || id != "opaque-id" {
		t.Fatalf("id=%q error=%v, want resolved resource ID", id, err)
	}
}

func TestResolveCapabilityBundleIDSelectsExactIdentifierAmongExtensions(t *testing.T) {
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/com.acme.app":
			return reconcileJSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds":
			return reconcileJSON(http.StatusOK, `{"data":[
				{"type":"bundleIds","id":"id-widget","attributes":{"identifier":"com.acme.app.widget"}},
				{"type":"bundleIds","id":"id-app","attributes":{"identifier":"com.acme.app"}},
				{"type":"bundleIds","id":"id-clip","attributes":{"identifier":"com.acme.app.clip"}}
			],"links":{}}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.String())
			return nil
		}
	})
	id, err := shared.ResolveBundleIDResource(context.Background(), client, "com.acme.app", "--bundle")
	if err != nil || id != "id-app" {
		t.Fatalf("id=%q error=%v, want the exact com.acme.app resource", id, err)
	}
}

func TestResolveCapabilityBundleIDDoesNotMaskLookupError(t *testing.T) {
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/bundleIds/example" {
			t.Fatalf("unexpected %s %s", req.Method, req.URL.String())
		}
		return reconcileJSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN"}]}`)
	})
	_, err := shared.ResolveBundleIDResource(context.Background(), client, "example", "--bundle")
	if err == nil || !strings.Contains(err.Error(), "FORBIDDEN") {
		t.Fatalf("error=%v, want original forbidden error", err)
	}
}

func TestReadDesiredEntitlementsMapsCapabilities(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	tests := []struct {
		name         string
		entitlements map[string]any
		want         []string
		wantErr      []string
	}{
		{
			name:         "ubiquity containers map to iCloud",
			entitlements: map[string]any{"com.apple.developer.ubiquity-container-identifiers": []string{"TEAMID.iCloud.example"}},
			want:         []string{"ICLOUD"},
		},
		{
			name:         "inter-app audio uses its actual key",
			entitlements: map[string]any{"inter-app-audio": true},
			want:         []string{"INTER_APP_AUDIO"},
		},
		{
			name: "false booleans do not enable capabilities",
			entitlements: map[string]any{
				"com.apple.developer.siri":                                    false,
				"com.apple.developer.homekit":                                 false,
				"com.apple.developer.healthkit":                               true,
				"com.apple.developer.game-center":                             false,
				"com.apple.developer.kernel.increased-memory-limit":           false,
				"com.apple.developer.kernel.increased-debugging-memory-limit": false,
			},
			want: []string{"HEALTHKIT"},
		},
		{
			name:         "false private cloud compute",
			entitlements: map[string]any{"com.apple.developer.private-cloud-compute": false},
		},
		{
			name:         "hallucinated in-app purchase key",
			entitlements: map[string]any{"com.apple.InAppPurchase": true},
			wantErr:      []string{"unknown entitlement key"},
		},
		{
			name: "keys without a capability are ignored",
			entitlements: map[string]any{
				"aps-environment":                                  "development",
				"keychain-access-groups":                           []string{"$(AppIdentifierPrefix)com.example.app"},
				"com.apple.security.app-sandbox":                   true,
				"com.apple.security.files.user-selected.read-only": true,
			},
			want: []string{"PUSH_NOTIFICATIONS", "", "", ""},
		},
		{
			name: "HealthKit and iCloud sub-keys share their capability",
			entitlements: map[string]any{
				"com.apple.developer.healthkit":                     true,
				"com.apple.developer.healthkit.access":              []string{"health-records"},
				"com.apple.developer.healthkit.background-delivery": true,
				"com.apple.developer.icloud-container-environment":  "Production",
				"com.apple.developer.icloud-services":               []string{"CloudKit"},
			},
			want: []string{"HEALTHKIT", "ICLOUD"},
		},
		{
			name:         "value that a separate capability grants",
			entitlements: map[string]any{"com.apple.developer.user-fonts": []string{"app-usage", "font-enumeration"}},
			wantErr:      []string{`unknown value "font-enumeration"`, "asc web bundle-ids capabilities list --bundle-id BUNDLE_RESOURCE_ID", "--ignore-unknown"},
		},
		{
			name: "App Clip keys need no capability",
			entitlements: map[string]any{
				"com.apple.developer.on-demand-install-capable":      true,
				"com.apple.developer.parent-application-identifiers": []string{"$(AppIdentifierPrefix)com.example.app"},
			},
			want: []string{"", ""},
		},
		{
			name:         "portal-only memory limit",
			entitlements: map[string]any{"com.apple.developer.kernel.increased-memory-limit": true},
			want:         []string{""},
		},
		{
			name:         "unknown data protection value",
			entitlements: map[string]any{"com.apple.developer.default-data-protection": "not-a-protection-level"},
			wantErr:      []string{"not-a-protection-level"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			desired, err := readDesiredEntitlements(d, writeEntitlements(t, test.entitlements), false)
			if len(test.wantErr) > 0 {
				for _, want := range test.wantErr {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("error = %v, want %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("read entitlements: %v", err)
			}
			got := make([]string, 0, len(desired))
			for _, entry := range desired {
				got = append(got, entry.spec.Capability)
			}
			if strings.Join(got, ",") != strings.Join(test.want, ",") {
				t.Fatalf("capabilities = %v, want %v", got, test.want)
			}
		})
	}
}

func TestReconcileCloudKitSettingsSurviveMultipleICloudEntitlements(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	path := writeEntitlements(t, map[string]any{
		"com.apple.developer.icloud-container-identifiers":   []string{"iCloud.example"},
		"com.apple.developer.icloud-services":                []string{"CloudKit"},
		"com.apple.developer.ubiquity-container-identifiers": []string{"iCloud.example"},
	})
	desired, err := readDesiredEntitlements(d, path, false)
	if err != nil {
		t.Fatalf("read entitlements: %v", err)
	}
	current := []asc.Resource[asc.BundleIDCapabilityAttributes]{{
		ID: "icloud-1",
		Attributes: asc.BundleIDCapabilityAttributes{
			CapabilityType: "ICLOUD",
			Settings:       []asc.CapabilitySetting{{Key: "ICLOUD_VERSION", Options: []asc.CapabilityOption{{Key: "XCODE_5", Enabled: boolPointer(true)}, {Key: "XCODE_6", Enabled: boolPointer(false)}}}},
		},
	}}
	plan := buildCapabilityReconcilePlan("bundle-1", desired, current, false)
	if len(plan.Actions) != 1 || plan.Actions[0].Action != "update" {
		t.Fatalf("actions = %#v, want one ICLOUD update", plan.Actions)
	}
	settings := plan.Actions[0].Settings
	if len(settings) != 1 || settings[0].Key != "ICLOUD_VERSION" || !capabilityOptionEnabled(settings[0].Options, "XCODE_6") || capabilityOptionEnabled(settings[0].Options, "XCODE_5") {
		t.Fatalf("settings = %#v, want XCODE_6 enabled and XCODE_5 disabled", settings)
	}
}

func TestReconcilePrivateCloudComputePlansUsableWebCommand(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	path := writeEntitlements(t, map[string]any{
		"com.apple.developer.private-cloud-compute": true,
	})
	desired, err := readDesiredEntitlements(d, path, false)
	if err != nil {
		t.Fatalf("read entitlements: %v", err)
	}
	plan := buildCapabilityReconcilePlan("bundle-1", desired, nil, false)
	if len(plan.Actions) != 1 || plan.Actions[0].Action != "needsWebSession" {
		t.Fatalf("actions = %#v, want needsWebSession", plan.Actions)
	}
	command := plan.Actions[0].Command
	for _, part := range []string{"asc web bundle-ids capabilities enable", "--bundle-id bundle-1", "--capability PRIVATE_CLOUD_COMPUTE", "--confirm"} {
		if !strings.Contains(command, part) {
			t.Fatalf("command = %q, missing %q", command, part)
		}
	}
}

func TestReconcileRejectsWrongEntitlementValueKinds(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	for _, tc := range []struct {
		name  string
		key   string
		value any
	}{
		{name: "boolean as string", key: "com.apple.developer.healthkit", value: "yes"},
		{name: "APS environment as boolean", key: "aps-environment", value: false},
		{name: "iCloud services as boolean", key: "com.apple.developer.icloud-services", value: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeEntitlements(t, map[string]any{tc.key: tc.value})
			if _, err := readDesiredEntitlements(d, path, false); err == nil {
				t.Fatalf("expected %q to reject value %#v", tc.key, tc.value)
			}
		})
	}
}

func TestReconcileRejectsSymlinkedEntitlementsParent(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(realDir, "App.entitlements")
	data, err := plist.Marshal(map[string]any{"com.apple.developer.siri": true}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	linkedDir := filepath.Join(dir, "linked")
	if err := os.Symlink(realDir, linkedDir); err != nil {
		t.Skipf("create symlink: %v", err)
	}
	if _, err := readDesiredEntitlements(d, filepath.Join(linkedDir, "App.entitlements"), false); err == nil {
		t.Fatal("expected symlinked parent to be rejected")
	}
}

func TestReconcilePlanDoesNotAcceptConfirm(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	if flag := capabilityReconcileCommand(d, "plan", false).FlagSet.Lookup("confirm"); flag != nil {
		t.Fatal("plan must not advertise an ignored --confirm flag")
	}
	if flag := capabilityReconcileCommand(d, "apply", true).FlagSet.Lookup("confirm"); flag == nil {
		t.Fatal("apply must require --confirm")
	}
}

func TestReconcileApplyAddsAndPreservesPushSettings(t *testing.T) {
	enabled := true
	var posts, patches int
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/bundle-1":
			return reconcileJSON(http.StatusOK, `{"data":{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIdCapabilities"):
			body := `{"data":[{"type":"bundleIdCapabilities","id":"push-1","attributes":{"capabilityType":"PUSH_NOTIFICATIONS","settings":[{"key":"BROADCAST","options":[{"key":"BROADCAST_ENABLED","enabled":true}]}]}}]}`
			return reconcileJSON(http.StatusOK, body)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/bundleIdCapabilities":
			posts++
			payload, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(payload), `"key":"COMPLETE_PROTECTION"`) || strings.Contains(string(payload), "NSFileProtectionComplete") {
				t.Fatalf("add payload = %s", payload)
			}
			return reconcileJSON(http.StatusCreated, `{"data":{"type":"bundleIdCapabilities","id":"dp-1","attributes":{"capabilityType":"DATA_PROTECTION"}}}`)
		case req.Method == http.MethodPatch:
			patches++
			return reconcileJSON(http.StatusOK, `{"data":{"type":"bundleIdCapabilities","id":"push-1","attributes":{}}}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	d, stdoutBuf, _ := newReconcileDeps(func() (*asc.Client, error) { return client, nil })
	path := writeEntitlements(t, map[string]any{
		"aps-environment": "production",
		"com.apple.developer.default-data-protection": "NSFileProtectionComplete",
	})
	cmd := capabilityReconcileCommand(d, "apply", true)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--bundle", "bundle-1", "--entitlements", path, "--confirm", "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := stdoutBuf.String()
	if runErr != nil {
		t.Fatalf("apply: %v\n%s", runErr, stdout)
	}
	if posts != 1 || patches != 0 {
		t.Fatalf("posts=%d patches=%d; push settings must be kept, not replaced", posts, patches)
	}
	if !strings.Contains(stdout, `"action":"keep"`) || !strings.Contains(stdout, `"action":"add"`) {
		t.Fatalf("stdout = %s", stdout)
	}
	_ = enabled
}

func TestReconcilePlanConfiguresSignInWithAppleOnlyWhenAdding(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	desired, err := readDesiredEntitlements(d, writeEntitlements(t, map[string]any{
		"com.apple.developer.applesignin": []string{"Default"},
	}), false)
	if err != nil {
		t.Fatal(err)
	}

	added := buildCapabilityReconcilePlan("com.example.app", desired, nil, false).Actions
	payload, err := json.Marshal(added)
	if err != nil {
		t.Fatal(err)
	}
	want := `"settings":[{"key":"APPLE_ID_AUTH_APP_CONSENT","options":[{"key":"PRIMARY_APP_CONSENT","enabled":true}]}]`
	if len(added) != 1 || added[0].Action != "add" || !strings.Contains(string(payload), want) {
		t.Fatalf("actions = %s, want an add with %s", payload, want)
	}

	// An App ID that is not a primary one must not be turned into one.
	existing := []asc.CapabilitySetting{{Key: "APPLE_ID_AUTH_APP_CONSENT", Options: []asc.CapabilityOption{{Key: "PRIMARY_APP_CONSENT", Enabled: boolPointer(false)}}}}
	kept := buildCapabilityReconcilePlan("com.example.app", desired, []asc.Resource[asc.BundleIDCapabilityAttributes]{{
		ID:         "siwa-1",
		Attributes: asc.BundleIDCapabilityAttributes{CapabilityType: "APPLE_ID_AUTH", Settings: existing},
	}}, false).Actions
	if len(kept) != 1 || kept[0].Action != "keep" || !reflect.DeepEqual(kept[0].Settings, existing) {
		t.Fatalf("actions = %+v, want the existing capability kept as is", kept)
	}
}

func TestReconcileApplyUpdatesProtectionWithoutDroppingAlternatives(t *testing.T) {
	var patches int
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/bundle-1":
			return reconcileJSON(http.StatusOK, `{"data":{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIdCapabilities"):
			return reconcileJSON(http.StatusOK, `{"data":[{"type":"bundleIdCapabilities","id":"dp-1","attributes":{"capabilityType":"DATA_PROTECTION","settings":[{"key":"DATA_PROTECTION_PERMISSION_LEVEL","options":[{"key":"COMPLETE_PROTECTION","enabled":false},{"key":"PROTECTED_UNLESS_OPEN","enabled":true},{"key":"PROTECTED_UNTIL_FIRST_USER_AUTH","enabled":false}]}]}}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/bundleIdCapabilities/dp-1":
			patches++
			var payload struct {
				Data struct {
					Attributes struct {
						Settings []asc.CapabilitySetting `json:"settings"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			options := payload.Data.Attributes.Settings[0].Options
			if len(options) != 3 || !capabilityOptionEnabled(options, "COMPLETE_PROTECTION") || capabilityOptionEnabled(options, "PROTECTED_UNLESS_OPEN") {
				t.Fatalf("PATCH options = %#v", options)
			}
			return reconcileJSON(http.StatusOK, `{"data":{"type":"bundleIdCapabilities","id":"dp-1","attributes":{"capabilityType":"DATA_PROTECTION"}}}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	d, stdoutBuf, _ := newReconcileDeps(func() (*asc.Client, error) { return client, nil })
	path := writeEntitlements(t, map[string]any{"com.apple.developer.default-data-protection": "NSFileProtectionComplete"})
	cmd := capabilityReconcileCommand(d, "apply", true)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--bundle", "bundle-1", "--entitlements", path, "--confirm", "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := stdoutBuf.String()
	if runErr != nil || patches != 1 || !strings.Contains(stdout, `"status":"applied"`) {
		t.Fatalf("error=%v patches=%d stdout=%s", runErr, patches, stdout)
	}
}

func TestEntitlementCapabilitiesUsePublishedTypes(t *testing.T) {
	data, err := os.ReadFile("../../../docs/openapi/latest.json")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(data), `"CapabilityType"`)
	if start < 0 {
		t.Fatal("CapabilityType schema missing")
	}
	section := string(data)[start : start+2500]
	for _, item := range entitlementCapabilityCatalog() {
		if item.Capability == "" {
			continue
		}
		if !strings.Contains(section, `"`+item.Capability+`"`) {
			t.Fatalf("%s is not in the published CapabilityType enum", item.Capability)
		}
	}
}

// TestAPICapabilityTypesMatchPublishedEnum fails when an OpenAPI update adds
// or drops a capability type, so the misspelling hint on capabilities add
// never suggests a type Apple rejects or misses one it accepts.
func TestAPICapabilityTypesMatchPublishedEnum(t *testing.T) {
	data, err := os.ReadFile("../../../docs/openapi/latest.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas struct {
				CapabilityType struct {
					Enum []string `json:"enum"`
				} `json:"CapabilityType"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	published := slices.Sorted(slices.Values(spec.Components.Schemas.CapabilityType.Enum))
	ours := slices.Sorted(slices.Values(apiCapabilityTypes))
	if !slices.Equal(published, ours) {
		t.Fatalf("apiCapabilityTypes = %v, published CapabilityType enum = %v", ours, published)
	}
}

func TestMergeCapabilitySettingsKeepsBroadcast(t *testing.T) {
	enabled := true
	existing := []asc.CapabilitySetting{{Key: "BROADCAST", Options: []asc.CapabilityOption{{Key: "BROADCAST_ENABLED", Enabled: &enabled}}}}
	desired := dataProtectionSettings("NSFileProtectionComplete")
	merged, changed := mergeCapabilitySettings(existing, desired)
	if !changed || !capabilityOptionPresent(merged[0].Options, "BROADCAST_ENABLED") {
		t.Fatalf("merged = %#v changed=%v", merged, changed)
	}
}

func TestMergeCapabilitySettingsConvergesProtectionLevel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []asc.CapabilityOption
		wantKey string
	}{
		{name: "disabled desired option", options: []asc.CapabilityOption{{Key: "COMPLETE_PROTECTION", Enabled: boolPointer(false)}}, wantKey: "COMPLETE_PROTECTION"},
		{name: "different enabled level", options: []asc.CapabilityOption{{Key: "PROTECTED_UNTIL_FIRST_USER_AUTH", Enabled: boolPointer(true)}}, wantKey: "COMPLETE_PROTECTION"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			existing := []asc.CapabilitySetting{
				{Key: "BROADCAST", Options: []asc.CapabilityOption{{Key: "BROADCAST_ENABLED", Enabled: boolPointer(true)}}},
				{Key: "DATA_PROTECTION_PERMISSION_LEVEL", Options: tc.options},
			}
			merged, changed := mergeCapabilitySettings(existing, dataProtectionSettings("NSFileProtectionComplete"))
			if !changed || len(merged) != 2 || !capabilityOptionEnabled(merged[1].Options, tc.wantKey) {
				t.Fatalf("merged = %#v changed=%v", merged, changed)
			}
			if tc.name == "different enabled level" && capabilityOptionEnabled(merged[1].Options, "PROTECTED_UNTIL_FIRST_USER_AUTH") {
				t.Fatalf("old protection level remained enabled: %#v", merged)
			}
			_, changed = mergeCapabilitySettings(merged, dataProtectionSettings("NSFileProtectionComplete"))
			if changed {
				t.Fatalf("second reconciliation should keep: %#v", merged)
			}
			if !capabilityOptionPresent(merged[0].Options, "BROADCAST_ENABLED") {
				t.Fatalf("broadcast setting lost: %#v", merged)
			}
		})
	}
}

func TestMergeCapabilitySettingsKeepsDisabledAlternatives(t *testing.T) {
	existing := []asc.CapabilitySetting{{
		Key: "DATA_PROTECTION_PERMISSION_LEVEL",
		Options: []asc.CapabilityOption{
			{Key: "COMPLETE_PROTECTION", Enabled: boolPointer(true)},
			{Key: "PROTECTED_UNLESS_OPEN", Enabled: boolPointer(false)},
			{Key: "PROTECTED_UNTIL_FIRST_USER_AUTH", Enabled: boolPointer(false)},
		},
	}}
	merged, changed := mergeCapabilitySettings(existing, dataProtectionSettings("NSFileProtectionComplete"))
	if changed || len(merged[0].Options) != 3 {
		t.Fatalf("merged=%#v changed=%v", merged, changed)
	}
}

func TestMergeCapabilitySettingsReadsListedOptionAsOn(t *testing.T) {
	// Apple lists an option that is on without enabled.
	desired := iCloudServicesSettings([]string{"CloudKit"})
	existing := []asc.CapabilitySetting{{Key: "ICLOUD_VERSION", Options: []asc.CapabilityOption{{Key: "XCODE_6"}}}}
	if merged, changed := mergeCapabilitySettings(existing, desired); changed {
		t.Fatalf("option that is already on: merged = %#v changed=%v", merged, changed)
	}
	existing[0].Options[0].Key = "XCODE_5"
	merged, changed := mergeCapabilitySettings(existing, desired)
	if !changed || !capabilityOptionEnabled(merged[0].Options, "XCODE_6") {
		t.Fatalf("different option on: merged = %#v changed=%v", merged, changed)
	}
	if previous := merged[0].Options[0]; previous.Enabled == nil || *previous.Enabled {
		t.Fatalf("previous option was not turned off: %#v", merged)
	}
}

func capabilityOptionEnabled(options []asc.CapabilityOption, key string) bool {
	for _, option := range options {
		if option.Key == key && option.Enabled != nil {
			return *option.Enabled
		}
	}
	return false
}

func TestMergeCapabilitySettingsIgnoresReadOnlyOptionMetadata(t *testing.T) {
	existing := []asc.CapabilitySetting{{
		Key:     "DATA_PROTECTION_PERMISSION_LEVEL",
		Options: []asc.CapabilityOption{{Key: "COMPLETE_PROTECTION", Name: "Complete Protection", Enabled: boolPointer(true)}},
	}}
	merged, changed := mergeCapabilitySettings(existing, dataProtectionSettings("NSFileProtectionComplete"))
	if changed || len(merged) != 1 || merged[0].Options[0].Name != "Complete Protection" {
		t.Fatalf("merged=%#v changed=%v", merged, changed)
	}
}

func TestDataProtectionSettingsUsesASCOptionKeys(t *testing.T) {
	for entitlement, want := range map[string]string{
		"NSFileProtectionComplete":                             "COMPLETE_PROTECTION",
		"NSFileProtectionCompleteUnlessOpen":                   "PROTECTED_UNLESS_OPEN",
		"NSFileProtectionCompleteUntilFirstUserAuthentication": "PROTECTED_UNTIL_FIRST_USER_AUTH",
	} {
		settings := dataProtectionSettings(entitlement)
		if len(settings) != 1 || len(settings[0].Options) != 1 || settings[0].Options[0].Key != want {
			t.Fatalf("%s: settings = %#v, want %s", entitlement, settings, want)
		}
	}
}

func TestReconcileDataProtectionNoneDoesNotAddCapability(t *testing.T) {
	d, _, _ := newReconcileDeps(nil)
	path := writeEntitlements(t, map[string]any{"com.apple.developer.default-data-protection": "NSFileProtectionNone"})
	desired, err := readDesiredEntitlements(d, path, false)
	if err != nil || len(desired) != 0 {
		t.Fatalf("desired=%#v error=%v", desired, err)
	}
	existing := []asc.Resource[asc.BundleIDCapabilityAttributes]{{ID: "dp-1", Attributes: asc.BundleIDCapabilityAttributes{CapabilityType: "DATA_PROTECTION"}}}
	plan := buildCapabilityReconcilePlan("bundle-1", desired, existing, false)
	if len(plan.Actions) != 1 || plan.Actions[0].Action != "unmanaged" {
		t.Fatalf("plan without --allow-remove = %#v", plan)
	}
	plan = buildCapabilityReconcilePlan("bundle-1", desired, existing, true)
	if len(plan.Actions) != 1 || plan.Actions[0].Action != "remove" {
		t.Fatalf("plan with --allow-remove = %#v", plan)
	}
}

func boolPointer(value bool) *bool { return &value }

func TestReconcileApplyPrintsPartialReceiptOnAPIFailure(t *testing.T) {
	var posts int
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/bundle-1":
			return reconcileJSON(http.StatusOK, `{"data":{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIdCapabilities"):
			return reconcileJSON(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/bundleIdCapabilities":
			posts++
			if posts == 1 {
				return reconcileJSON(http.StatusCreated, `{"data":{"type":"bundleIdCapabilities","id":"created-1","attributes":{"capabilityType":"DATA_PROTECTION"}}}`)
			}
			return reconcileJSON(http.StatusInternalServerError, `{"errors":[{"status":"500","title":"test failure"}]}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	d, stdoutBuf, stderrBuf := newReconcileDeps(func() (*asc.Client, error) { return client, nil })
	path := writeEntitlements(t, map[string]any{
		"aps-environment": "production",
		"com.apple.developer.default-data-protection": "NSFileProtectionComplete",
	})
	cmd := capabilityReconcileCommand(d, "apply", true)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--bundle", "bundle-1", "--entitlements", path, "--confirm", "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := stdoutBuf.String()
	if !strings.Contains(stderrBuf.String(), "asc bundle-ids profiles list --id bundle-1 --paginate") {
		t.Fatalf("stderr = %q, want the provisioning profile note after an applied action", stderrBuf.String())
	}
	if runErr == nil || posts != 2 {
		t.Fatalf("error=%v posts=%d stdout=%s", runErr, posts, stdout)
	}
	var reportedErr shared.ReportedError
	if !errors.As(runErr, &reportedErr) {
		t.Fatalf("error type = %T, want reported error after printing receipt", runErr)
	}
	var receipt struct {
		Actions []struct {
			Capability   string `json:"capability"`
			CapabilityID string `json:"capabilityId"`
			Status       string `json:"status"`
			Error        string `json:"error"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("partial receipt is not JSON: %v; stdout=%s", err, stdout)
	}
	if len(receipt.Actions) != 2 || receipt.Actions[0].Status != "applied" || receipt.Actions[0].CapabilityID != "created-1" || receipt.Actions[1].Status != "failed" || receipt.Actions[1].Error == "" {
		t.Fatalf("partial receipt = %+v", receipt)
	}
}

func TestReconcileApplyRefusesWebOnlyCapabilityBeforeWrites(t *testing.T) {
	var writes int
	client := newReconcileClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/bundle-1":
			return reconcileJSON(http.StatusOK, `{"data":{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIdCapabilities"):
			return reconcileJSON(http.StatusOK, `{"data":[]}`)
		default:
			writes++
			return reconcileJSON(http.StatusCreated, `{"data":{"type":"bundleIdCapabilities","id":"created-1","attributes":{"capabilityType":"HEALTHKIT"}}}`)
		}
	})
	d, stdoutBuf, stderrBuf := newReconcileDeps(func() (*asc.Client, error) { return client, nil })
	path := writeEntitlements(t, map[string]any{
		"com.apple.developer.private-cloud-compute": true,
		"com.apple.developer.healthkit":             true,
	})
	cmd := capabilityReconcileCommand(d, "apply", true)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--bundle", "bundle-1", "--entitlements", path, "--confirm", "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := stdoutBuf.String()
	if strings.Contains(stderrBuf.String(), "asc bundle-ids profiles list --id bundle-1 --paginate") {
		t.Fatalf("stderr = %q, want no provisioning profile note when nothing changed", stderrBuf.String())
	}
	var reportedErr shared.ReportedError
	if runErr == nil || !errors.As(runErr, &reportedErr) || writes != 0 {
		t.Fatalf("error=%v writes=%d stdout=%s, want nonzero reported result with no writes", runErr, writes, stdout)
	}
	var receipt struct {
		Actions []struct {
			Action string `json:"action"`
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("receipt JSON: %v; stdout=%s", err, stdout)
	}
	if len(receipt.Actions) != 2 || receipt.Actions[1].Action != "needsWebSession" || receipt.Actions[1].Status != "failed" || receipt.Actions[1].Error == "" {
		t.Fatalf("receipt = %+v, want explicit failed web-only action", receipt.Actions)
	}
}

func TestReconcileApplyMissingConfirmPrintsOnce(t *testing.T) {
	d, _, stderrBuf := newReconcileDeps(nil)
	cmd := capabilityReconcileCommand(d, "apply", true)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--bundle", "bundle-1", "--entitlements", "unused.plist"}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stderr := stderrBuf.String()
	if runErr == nil || strings.Count(stderr, "--confirm is required") != 1 {
		t.Fatalf("error=%v stderr=%q", runErr, stderr)
	}
}

func TestReconcileApplyRejectsInvalidOutputBeforeAPI(t *testing.T) {
	path := writeEntitlements(t, map[string]any{"aps-environment": "production"})
	var clientCalls int
	d, _, _ := newReconcileDeps(func() (*asc.Client, error) {
		clientCalls++
		return nil, io.EOF
	})
	cmd := capabilityReconcileCommand(d, "apply", true)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--bundle", "bundle-1", "--entitlements", path, "--confirm", "--output", "bogus"}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	if runErr == nil || !strings.Contains(runErr.Error(), "--output") || clientCalls != 0 {
		t.Fatalf("error=%v clientCalls=%d", runErr, clientCalls)
	}
}

func writeEntitlements(t *testing.T, values map[string]any) string {
	t.Helper()
	data, err := plist.Marshal(values, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "App.entitlements")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newReconcileClient(t *testing.T, fn func(*http.Request) *http.Response) *asc.Client {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := asc.NewClientWithHTTPClient("KEY", "ISSUER", path, &http.Client{Transport: reconcileTrip(fn)})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

type reconcileTrip func(*http.Request) *http.Response

func (fn reconcileTrip) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req), nil }

func reconcileJSON(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func newReconcileDeps(client func() (*asc.Client, error)) (*shared.Deps, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	return &shared.Deps{Client: client, IO: &shared.IO{Out: &stdout, ErrOut: &stderr}, Timeout: shared.ContextWithTimeout}, &stdout, &stderr
}
