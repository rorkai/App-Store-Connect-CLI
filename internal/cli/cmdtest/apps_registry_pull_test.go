package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestAppsRegistryPullDryRunMergesAndPreservesLocalFields(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	dir := t.TempDir()
	registryPath := filepath.Join(dir, "app_registry.json")
	initialRegistry := `{
  "schema": 9007199254740993,
  "apps": [
    {
      "key": "existing-key",
      "name": "Old Name",
      "asc_app_id": "app-1",
      "team": {"owner": "mobile"},
      "bundle_id": "old.bundle",
      "platform": "IOS",
      "primary_locale": "en-US",
      "repo_path": "/tmp/existing",
      "ga4_property_id": "123",
      "aliases": ["old", "alias"]
    },
    {
      "key": "local-only",
      "name": "Local Only",
      "asc_app_id": "local-1",
      "bundle_id": "local.bundle",
      "platform": "TV_OS",
      "primary_locale": "en-US",
      "repo_path": null,
      "ga4_property_id": null,
      "aliases": []
    }
  ]
}`
	if err := os.WriteFile(registryPath, []byte(initialRegistry), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(appsRegistryListRequest(), asctest.JSON(http.StatusOK, `{"data":[`+
		`{"type":"apps","id":"app-2","attributes":{"name":"New App!","bundleId":"com.example.new","sku":"NEW","primaryLocale":"en-GB"}},`+
		`{"type":"apps","id":"app-1","attributes":{"name":"Fresh Name","bundleId":"com.example.fresh","sku":"FRESH","primaryLocale":"en-US"}}`+
		`],"links":{"next":""}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
			"--dry-run",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if got, err := os.ReadFile(registryPath); err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	} else if strings.TrimSpace(string(got)) != strings.TrimSpace(initialRegistry) {
		t.Fatalf("dry-run changed registry file:\n%s", string(got))
	}

	var result struct {
		DryRun    bool `json:"dryRun"`
		Total     int  `json:"total"`
		Created   int  `json:"created"`
		Updated   int  `json:"updated"`
		Unchanged int  `json:"unchanged"`
		Preserved int  `json:"preserved"`
		Pruned    int  `json:"pruned"`
		Registry  struct {
			Schema json.Number      `json:"schema"`
			Apps   []map[string]any `json:"apps"`
		} `json:"registry"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output %q: %v", stdout, err)
	}
	if !result.DryRun || result.Total != 3 || result.Created != 1 || result.Updated != 1 || result.Unchanged != 0 || result.Preserved != 1 || result.Pruned != 0 {
		t.Fatalf("unexpected summary: %+v", result)
	}

	byID := registryAppsByID(t, result.Registry.Apps)
	existing := byID["app-1"]
	if existing["key"] != "existing-key" || existing["platform"] != "IOS" || existing["repo_path"] != "/tmp/existing" || existing["ga4_property_id"] != "123" {
		t.Fatalf("local fields were not preserved: %#v", existing)
	}
	team, _ := existing["team"].(map[string]any)
	if team["owner"] != "mobile" || result.Registry.Schema != "9007199254740993" {
		t.Fatalf("fields the registry does not know were dropped: %s", stdout)
	}
	if existing["name"] != "Fresh Name" || existing["bundle_id"] != "com.example.fresh" {
		t.Fatalf("ASC fields were not updated: %#v", existing)
	}
	if byID["app-2"]["key"] != "new-app" {
		t.Fatalf("expected generated key new-app, got %#v", byID["app-2"]["key"])
	}
	if _, ok := byID["local-1"]; !ok {
		t.Fatalf("expected local-only app to be preserved, got %#v", byID)
	}
}

func TestAppsRegistryPullWritesRegistryFile(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	registryPath := filepath.Join(t.TempDir(), "nested", "app-registry.json")
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(appsRegistryListRequest(), asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"app-1","attributes":{"name":"Write Me","bundleId":"com.example.write","sku":"WRITE","primaryLocale":"en-US"}}],"links":{"next":""}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output %q: %v", stdout, err)
	}
	if _, ok := result["registry"]; ok {
		t.Fatalf("expected registry payload to be omitted for non-dry-run output: %#v", result["registry"])
	}

	data, err := os.ReadFile(registryPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	var registry struct {
		Apps []map[string]any `json:"apps"`
	}
	if err := json.Unmarshal(data, &registry); err != nil {
		t.Fatalf("failed to parse written registry %q: %v", string(data), err)
	}
	if len(registry.Apps) != 1 {
		t.Fatalf("expected one app, got %#v", registry.Apps)
	}
	app := registry.Apps[0]
	if app["key"] != "write-me" || app["asc_app_id"] != "app-1" || app["bundle_id"] != "com.example.write" {
		t.Fatalf("unexpected written app: %#v", app)
	}
	if app["platform"] != nil || app["repo_path"] != nil || app["ga4_property_id"] != nil {
		t.Fatalf("expected unknown local fields to be null, got %#v", app)
	}
}

// The registry can be edited while the apps are fetched. The pull must not
// write its older copy over that edit.
func TestAppsRegistryPullKeepsEditMadeDuringTheFetch(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	registryPath := filepath.Join(t.TempDir(), "app-registry.json")
	save := func(repoPath string) {
		if err := os.WriteFile(registryPath, []byte(`{"apps":[{"key":"focus","asc_app_id":"app-1","repo_path":"`+repoPath+`"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save("old/path")
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(appsRegistryListRequest(), func(req *http.Request) (*http.Response, error) {
		save("new/path")
		return asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"app-1","attributes":{"name":"Focus","bundleId":"com.example.focus","sku":"FOCUS","primaryLocale":"en-US"}}],"links":{"next":""}}`)(req)
	})

	if _, _, err := runCommand(t, []string{"apps", "registry", "pull", "--path", registryPath, "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(registryPath)
	if err != nil || !strings.Contains(string(data), "new/path") || !strings.Contains(string(data), "com.example.focus") {
		t.Fatalf("registry = %s (%v), want the edit and the fetched app", data, err)
	}
}

func TestAppsRegistryPullWriteFailsWhenPathIsDirectory(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	registryPath := t.TempDir()
	asctest.NewRegistry(t).Install()

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil || !strings.Contains(runErr.Error(), "is not a regular file") {
		t.Fatalf("expected directory-path write error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestAppsRegistryPullRefusesSymlinkedRegistryDirectory(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	workDir := t.TempDir()
	outsideDir := t.TempDir()
	if err := os.Symlink(outsideDir, filepath.Join(workDir, ".asc")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Chdir(workDir)

	reg := asctest.NewRegistry(t)
	reg.Install()

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"apps", "registry", "pull", "--output", "json"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil || !strings.Contains(runErr.Error(), "refusing to follow symlink") {
		t.Fatalf("expected symlinked registry directory to be refused, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if callCount := len(reg.Requests()); callCount != 0 {
		t.Fatalf("expected no network calls before the registry path is refused, got %d", callCount)
	}
	entries, err := os.ReadDir(outsideDir)
	if err != nil {
		t.Fatalf("ReadDir() error: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected nothing written through the symlink, found %v", entries)
	}
}

func TestAppsRegistryPullPrunesMissingWhenRequested(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	registryPath := filepath.Join(t.TempDir(), "app_registry.json")
	if err := os.WriteFile(registryPath, []byte(`{"apps":[{"key":"gone","name":"Gone","asc_app_id":"gone-1","bundle_id":"gone.bundle","platform":null,"primary_locale":"en-US","repo_path":null,"ga4_property_id":null,"aliases":[]}]}`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(appsRegistryListRequest(), asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
			"--prune-missing",
			"--dry-run",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var result struct {
		Total    int `json:"total"`
		Pruned   int `json:"pruned"`
		Registry struct {
			Apps []map[string]any `json:"apps"`
		} `json:"registry"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output %q: %v", stdout, err)
	}
	if result.Total != 0 || result.Pruned != 1 || len(result.Registry.Apps) != 0 {
		t.Fatalf("unexpected prune result: %+v", result)
	}
}

func TestAppsRegistryPullPrunesMissingWhenConfirmed(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	registryPath := filepath.Join(t.TempDir(), "app_registry.json")
	if err := os.WriteFile(registryPath, []byte(`{"apps":[{"key":"gone","name":"Gone","asc_app_id":"gone-1","bundle_id":"gone.bundle","platform":null,"primary_locale":"en-US","repo_path":null,"ga4_property_id":null,"aliases":[]}]}`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(appsRegistryListRequest(), asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
			"--prune-missing",
			"--confirm",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var result struct {
		Total    int             `json:"total"`
		Pruned   int             `json:"pruned"`
		Registry json.RawMessage `json:"registry"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output %q: %v", stdout, err)
	}
	if result.Total != 0 || result.Pruned != 1 || result.Registry != nil {
		t.Fatalf("unexpected prune result: %+v", result)
	}

	data, err := os.ReadFile(registryPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	var registry struct {
		Apps []map[string]any `json:"apps"`
	}
	if err := json.Unmarshal(data, &registry); err != nil {
		t.Fatalf("failed to parse registry %q: %v", string(data), err)
	}
	if len(registry.Apps) != 0 {
		t.Fatalf("expected registry to be pruned, got %#v", registry.Apps)
	}
}

func TestAppsRegistryPullPruneMissingRequiresConfirmBeforeNetwork(t *testing.T) {
	registryPath := filepath.Join(t.TempDir(), "app_registry.json")
	initialRegistry := `{"apps":[{"key":"gone","name":"Gone","asc_app_id":"gone-1","bundle_id":"gone.bundle","platform":null,"primary_locale":"en-US","repo_path":null,"ga4_property_id":null,"aliases":[]}]}`
	if err := os.WriteFile(registryPath, []byte(initialRegistry), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
			"--prune-missing",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected help error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--confirm is required with --prune-missing unless --dry-run is set") {
		t.Fatalf("expected confirm error, got %q", stderr)
	}
	if callCount := len(reg.Requests()); callCount != 0 {
		t.Fatalf("expected no network calls before confirm error, got %d", callCount)
	}
	if got, err := os.ReadFile(registryPath); err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	} else if string(got) != initialRegistry {
		t.Fatalf("expected registry to remain unchanged, got %q", string(got))
	}
}

func TestAppsRegistryPullRejectsInvalidRegistryJSON(t *testing.T) {
	registryPath := filepath.Join(t.TempDir(), "app_registry.json")
	if err := os.WriteFile(registryPath, []byte(`{"apps":[`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	if errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected runtime error, got ErrHelp")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(runErr.Error(), "invalid registry JSON") {
		t.Fatalf("expected invalid JSON error, got %v", runErr)
	}
}

func TestAppsRegistryPullRejectsDuplicateExistingEntries(t *testing.T) {
	entry := func(key, appID, bundleID string) string {
		return `{"key":"` + key + `","name":"` + key + `","asc_app_id":"` + appID + `","bundle_id":"` + bundleID + `","platform":null,"primary_locale":"en-US","repo_path":null,"ga4_property_id":null,"aliases":[]}`
	}
	tests := []struct {
		name    string
		apps    []string
		wantErr string
	}{
		{
			name:    "asc app id",
			apps:    []string{entry("first", "app-1", "one.bundle"), entry("second", "app-1", "two.bundle")},
			wantErr: `duplicate asc_app_id "app-1"`,
		},
		{
			name:    "key",
			apps:    []string{entry("same", "app-1", "one.bundle"), entry("same", "app-2", "two.bundle")},
			wantErr: `duplicate key "same"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			registryPath := filepath.Join(t.TempDir(), "app_registry.json")
			if err := os.WriteFile(registryPath, []byte(`{"apps":[`+strings.Join(test.apps, ",")+`]}`), 0o600); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(appsRegistryListRequest(), asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{
					"apps", "registry", "pull",
					"--path", registryPath,
					"--dry-run",
				}); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})

			if runErr == nil || !strings.Contains(runErr.Error(), test.wantErr) {
				t.Fatalf("expected %s error, got %v", test.wantErr, runErr)
			}
			if stdout != "" || stderr != "" {
				t.Fatalf("expected empty output, got stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}

func TestAppsRegistryPullRejectsDuplicateASCResponseIDs(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(appsRegistryListRequest(), asctest.JSON(http.StatusOK, `{"data":[`+
		`{"type":"apps","id":"app-1","attributes":{"name":"One","bundleId":"one.bundle","sku":"ONE","primaryLocale":"en-US"}},`+
		`{"type":"apps","id":"app-1","attributes":{"name":"Two","bundleId":"two.bundle","sku":"TWO","primaryLocale":"en-US"}}`+
		`],"links":{"next":""}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", filepath.Join(t.TempDir(), "registry.json"),
			"--dry-run",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil || !strings.Contains(runErr.Error(), `duplicate app id "app-1"`) {
		t.Fatalf("expected duplicate app id error, got %v", runErr)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("expected empty output, got stdout=%q stderr=%q", stdout, stderr)
	}
}

func TestAppsRegistryPullInvalidOutputDoesNotWriteRegistry(t *testing.T) {
	registryPath := filepath.Join(t.TempDir(), "app_registry.json")
	initialRegistry := `{"apps":[]}`
	if err := os.WriteFile(registryPath, []byte(initialRegistry), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", registryPath,
			"--output", "pull",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if !isUsageClassError(runErr) {
		t.Fatalf("expected help error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, `(got "pull")`) {
		t.Fatalf("expected unsupported output error, got %q", stderr)
	}
	if callCount := len(reg.Requests()); callCount != 0 {
		t.Fatalf("expected no network calls before output validation error, got %d", callCount)
	}
	if got, err := os.ReadFile(registryPath); err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	} else if string(got) != initialRegistry {
		t.Fatalf("expected registry to remain unchanged, got %q", string(got))
	}
}

func TestAppsRegistryPullInvalidFlagExitCode(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name: "pretty with table output",
			args: []string{
				"apps", "registry", "pull",
				"--path", filepath.Join(t.TempDir(), "registry.json"),
				"--dry-run",
				"--output", "table",
				"--pretty",
			},
			wantErr: "--pretty is only valid with JSON output",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExit(t, test.args, test.wantErr)
		})
	}
}

func TestAppsRegistryPullTableOutput(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(appsRegistryListRequest(), asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"apps", "registry", "pull",
			"--path", filepath.Join(t.TempDir(), "registry.json"),
			"--dry-run",
			"--output", "table",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, "Path") || !strings.Contains(stdout, "Dry Run") {
		t.Fatalf("expected table output, got %q", stdout)
	}
}

func registryAppsByID(t *testing.T, apps []map[string]any) map[string]map[string]any {
	t.Helper()

	byID := make(map[string]map[string]any, len(apps))
	for _, app := range apps {
		id, ok := app["asc_app_id"].(string)
		if !ok || id == "" {
			t.Fatalf("app missing asc_app_id: %#v", app)
		}
		byID[id] = app
	}
	return byID
}

func appsRegistryListRequest() asctest.Matcher {
	return asctest.GET("/v1/apps", "limit=200", "sort=name")
}
