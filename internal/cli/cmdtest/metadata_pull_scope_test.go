package cmdtest

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestMetadataPullDefaultVersionRefusesForeignContinuationBeforeContentReads(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	outputDir := filepath.Join(t.TempDir(), "metadata")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", editableVersionStateQuery, "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION","createdDate":"2026-02-01T00:00:00Z"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/other/appStoreVersions?cursor=foreign"}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "pull", "--app", "123456789", "--dir", outputDir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if runErr == nil {
		t.Fatal("expected foreign version continuation to fail closed")
	}
	if rootcmd.ExitCodeFromError(runErr) != rootcmd.ExitError {
		t.Fatalf("exit code = %d, want generic error; err=%v", rootcmd.ExitCodeFromError(runErr), runErr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty before metadata reads or writes", stdout)
	}
	if requests := reg.Requests(); len(requests) != 1 || requests[0].URL.Path != "/v1/apps/123456789/appStoreVersions" {
		t.Fatalf("requests=%v, want only the selected-app version collection page", requests)
	}
	if _, err := os.Stat(outputDir); !os.IsNotExist(err) {
		t.Fatalf("selection failure created output path %q: %v", outputDir, err)
	}
}

func TestMetadataPullPreviewOnlyRefusesForeignLocaleContinuation(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	outputDir := filepath.Join(t.TempDir(), "metadata")

	const versionsPath = "/v1/apps/123456789/appStoreVersions"
	const localizationsPath = "/v1/appStoreVersions/version-1/appStoreVersionLocalizations"
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET(versionsPath, "filter[versionString]=1.2.3", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{}}`))
	reg.Register(asctest.GET(localizationsPath, "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":"https://api.appstoreconnect.apple.com/v1/appStoreVersions/other/appStoreVersionLocalizations?cursor=synthetic"}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", outputDir, "--include", "previews", "--output", "json")
	if code != rootcmd.ExitError || stdout != "" || !strings.Contains(stderr, "rejected scoped pagination URL path") {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want scoped locale refusal", code, stdout, stderr)
	}
	requests := reg.Requests()
	if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[0].URL.Path != versionsPath || requests[1].Method != http.MethodGet || requests[1].URL.Path != localizationsPath {
		t.Fatalf("requests=%v, want only the selected version and first locale page", requests)
	}
	if _, err := os.Stat(outputDir); !os.IsNotExist(err) {
		t.Fatalf("scope refusal created output path %q: %v", outputDir, err)
	}
}

// A new version has a localization without texts. Pull writes no version file
// for it and says so, and validate accepts that directory as push does.
func TestMetadataPullAndValidateVersionWithoutTexts(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	dir := t.TempDir()
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.0", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS"}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/apps/123456789/appInfos"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`))
	reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"info-1","attributes":{"locale":"en-US","name":"App Name"}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}],"links":{}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "metadata", "pull", "--app", "123456789", "--version", "1.0", "--dir", dir, "--output", "json")
	want := "Note: version 1.0 has no texts yet, so no version file was written; add them in " + filepath.Join(dir, "version", "1.0", "en-US.json") + ".\n"
	if err != nil || stderr != want || !strings.Contains(stdout, `"fileCount":1`) {
		t.Fatalf("pull err=%v stderr=%q stdout=%s", err, stderr, stdout)
	}

	stdout, stderr, err = runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "metadata", "validate", "--dir", dir, "--version", "1.0", "--output", "json")
	if err != nil || stderr != "Note: "+dir+" has no version directory, so no version texts were checked.\n" || !strings.Contains(stdout, `"valid":true`) {
		t.Fatalf("validate err=%v stderr=%q stdout=%s", err, stderr, stdout)
	}
	if _, stderr, err = runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "metadata", "validate", "--dir", dir, "--version", "1.0/IOS"); err == nil || !strings.Contains(stderr, `invalid version "1.0/IOS"`) {
		t.Fatalf("validate with a malformed version: err=%v stderr=%q", err, stderr)
	}
}
