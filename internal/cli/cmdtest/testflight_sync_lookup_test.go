package cmdtest

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestTestFlightConfigExportResolvesAppByBundleID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	outputPath := filepath.Join(t.TempDir(), "sync.yaml")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.sync", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"app-sync","attributes":{"bundleId":"com.example.sync"}}]}`))
	reg.Register(asctest.GET("/v1/apps/app-sync/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))
	reg.Register(asctest.GET("/v1/apps/app-sync"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-sync","attributes":{"name":"Sync Demo","bundleId":"com.example.sync"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "config", "export", "--app", "com.example.sync", "--output", outputPath)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"app":"Sync Demo"`) {
		t.Fatalf("expected summary to contain app name, got %q", stdout)
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("expected sync output file, got error: %v", err)
	}
	if !strings.Contains(string(data), "id: app-sync") {
		t.Fatalf("expected sync yaml to contain app id, got %q", string(data))
	}
}

func TestTestFlightConfigExportLookupNotFoundByName(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	outputPath := filepath.Join(t.TempDir(), "sync.yaml")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=Missing App", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps", "filter[name]=Missing App", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))

	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "config", "export", "--app", "Missing App", "--output", outputPath)

	if runErr == nil {
		t.Fatal("expected lookup not found error, got nil")
	}
	if !strings.Contains(runErr.Error(), `app "Missing App" not found`) {
		t.Fatalf("expected not found lookup error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on lookup failure, got %q", stdout)
	}
	if _, err := os.Stat(outputPath); err == nil {
		t.Fatalf("expected no output file on lookup failure, but file exists: %s", outputPath)
	}
}

func TestTestFlightConfigExportLookupAmbiguousName(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	outputPath := filepath.Join(t.TempDir(), "sync.yaml")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=Ambiguous App", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps", "filter[name]=Ambiguous App", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"app-1","attributes":{"name":"Ambiguous App"}},{"type":"apps","id":"app-2","attributes":{"name":"Ambiguous App"}}]}`))

	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "config", "export", "--app", "Ambiguous App", "--output", outputPath)

	if runErr == nil {
		t.Fatal("expected ambiguous lookup error, got nil")
	}
	if !strings.Contains(runErr.Error(), `2 apps match "Ambiguous App"; pass --app with one of:`) {
		t.Fatalf("expected ambiguous name error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on lookup failure, got %q", stdout)
	}
	if _, err := os.Stat(outputPath); err == nil {
		t.Fatalf("expected no output file on lookup failure, but file exists: %s", outputPath)
	}
}

func TestTestFlightConfigExportStaysInsideTheWorkingDirectory(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("real", 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"inside": "real", "reports": outside} {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks are unavailable: %v", err)
		}
	}
	kept := filepath.Join(outside, "testers.yaml")
	if err := os.WriteFile(kept, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	args := []string{"testflight", "config", "export", "--app", "1001", "--output"}
	if _, _, err := runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), append(args, "reports/testers.yaml")...); err == nil {
		t.Error("export through a symlink that leaves the working directory succeeded")
	}
	if data, err := os.ReadFile(kept); err != nil || string(data) != "keep" {
		t.Fatalf("file outside the working directory = %q err=%v", data, err)
	}

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/1001/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/1001"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"1001","attributes":{"name":"Demo"}}}`))
	if _, stderr, err := runRootWithDeps(t, stubClient(t, reg), append(args, "inside/new/testers.yaml")...); err != nil {
		t.Fatalf("stderr=%s err=%v", stderr, err)
	}
	if _, err := os.Stat("real/new/testers.yaml"); err != nil {
		t.Fatal(err)
	}
}
