package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestEncryptionAssignBuildsRepeatedBuildIDRejectedBeforeRequest(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"encryption", "declarations", "assign-builds", "--id", "DECL_ID", "--build-id", "BUILD_A", "--build-id", "BUILD_B",
	)
	if code != rootcmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitUsage)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	wantMessage := repeatedCSVFlagMessage("build-id", "BUILD_A", "BUILD_B")
	if !strings.Contains(stderr, wantMessage) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, wantMessage)
	}
	if requestCount := len(reg.Requests()); requestCount != 0 {
		t.Fatalf("repeated --build-id made %d HTTP requests, want 0", requestCount)
	}
}

func TestEncryptionAssignBuildsCSVPreservesDuplicatesAndSkipsEmptyFields(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	for range 2 {
		reg.Register(asctest.PATCH("/v1/builds/BUILD_A/relationships/appEncryptionDeclaration").JSONBody(`{"data":{"type":"appEncryptionDeclarations","id":"DECL_ID"}}`),
			asctest.JSON(http.StatusNoContent, ""))
		reg.Register(asctest.GET("/v1/builds/BUILD_A/appEncryptionDeclaration"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"appEncryptionDeclarations","id":"DECL_ID"}}`))
	}

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"encryption", "declarations", "assign-builds", "--id", "DECL_ID", "--build-id", "BUILD_A,, BUILD_A, ", "--output", "json",
	)
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitSuccess)
	}

	if requestCount := len(reg.Requests()); requestCount != 4 {
		t.Fatalf("HTTP request count = %d, want 4", requestCount)
	}
	if !strings.Contains(stdout, `"buildIds":["BUILD_A","BUILD_A"],"action":"assigned","verified":true`) {
		t.Fatalf("stdout = %q, want duplicate build IDs and a verified receipt", stdout)
	}
	if strings.Contains(stderr, "Warning:") {
		t.Fatalf("stderr = %q, want no read-back warning", stderr)
	}
	if !strings.Contains(stderr, "Successfully assigned 2 build(s) to declaration DECL_ID") {
		t.Fatalf("stderr = %q, want success diagnostic", stderr)
	}
}

func TestEncryptionAssignBuildsExplicitEmptyValueKeepsRequiredValidation(t *testing.T) {
	reg := asctest.NewRegistry(t)

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"encryption", "declarations", "assign-builds", "--id", "DECL_ID", "--build-id", "",
	)
	if code != rootcmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitUsage)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "Error: --build-id is required") {
		t.Fatalf("stderr = %q, want required build-id error", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 0 {
		t.Fatalf("empty --build-id made %d HTTP requests, want 0", requestCount)
	}
}

func TestEncryptionAssignBuildsStopsAtFirstFailureAndNamesAssignedBuilds(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/builds/BUILD_A/relationships/appEncryptionDeclaration").JSONBody(`{"data":{"type":"appEncryptionDeclarations","id":"DECL_ID"}}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.PATCH("/v1/builds/BUILD_B/relationships/appEncryptionDeclaration").JSONBody(`{"data":{"type":"appEncryptionDeclarations","id":"DECL_ID"}}`),
		asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"conflict","detail":"build already has a declaration"}]}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"encryption", "declarations", "assign-builds", "--id", "DECL_ID", "--build-id", "BUILD_A,BUILD_B,BUILD_C", "--output", "json",
	)
	if code == rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, want failure", code)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if want := "failed to assign build BUILD_B after assigning BUILD_A"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
	}
	if requestCount := len(reg.Requests()); requestCount != 2 {
		t.Fatalf("HTTP request count = %d, want 2 (BUILD_C must not be sent)", requestCount)
	}
}

func TestEncryptionAssignBuildsWarnsWhenReadBackShowsNoDeclaration(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	for _, buildID := range []string{"BUILD_A", "BUILD_B"} {
		reg.Register(asctest.PATCH("/v1/builds/"+buildID+"/relationships/appEncryptionDeclaration").JSONBody(`{"data":{"type":"appEncryptionDeclarations","id":"DECL_ID"}}`),
			asctest.JSON(http.StatusNoContent, ""))
	}
	reg.Register(asctest.GET("/v1/builds/BUILD_A/appEncryptionDeclaration"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appEncryptionDeclarations","id":"DECL_ID"}}`))
	reg.Register(asctest.GET("/v1/builds/BUILD_B/appEncryptionDeclaration"),
		asctest.JSON(http.StatusOK, `{"data":null}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"encryption", "declarations", "assign-builds", "--id", "DECL_ID", "--build-id", "BUILD_A,BUILD_B", "--output", "json",
	)
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitSuccess)
	}
	if !strings.Contains(stdout, `"verified":false`) {
		t.Fatalf("stdout = %q, want an unverified receipt", stdout)
	}
	if want := "Warning: App Store Connect does not yet show declaration DECL_ID on build BUILD_B"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
	}
	if strings.Contains(stderr, "on build BUILD_A") {
		t.Fatalf("stderr = %q, want no warning for the verified build", stderr)
	}
}
