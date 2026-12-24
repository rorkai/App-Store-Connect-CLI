package cmdtest

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// TestProfilesCreateNameTakenHintNamesTheNextStep pins the hint for the 409
// POST /v1/profiles returns when any profile in the account, an INVALID one
// included, already holds the name. Apple's detail asks to remove duplicate
// profiles; the hint says how to find the one holding the name instead.
func TestProfilesCreateNameTakenHintNamesTheNextStep(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const body = `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"There is a problem with the request entity","detail":"Multiple profiles found with the name 'App Store'.  Please remove the duplicate profiles and try again."}]}`
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.POST("/v1/profiles"), asctest.JSON(http.StatusConflict, body))
	reg.Register(asctest.POST("/v1/profiles"), asctest.JSON(http.StatusConflict, body))
	const name = "App Store $HOME"
	args := []string{"profiles", "create", "--name", name, "--profile-type", "IOS_APP_STORE", "--bundle", "BUNDLE1234", "--certificate", "CERT1234", "--output", "json"}

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
	if code != cmd.ExitConflict || stdout != "" {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	want := "Error: profiles create: failed to create: There is a problem with the request entity: Multiple profiles found with the name 'App Store'.  Please remove the duplicate profiles and try again.\n" +
		`Hint: Profile names are unique across the team, INVALID profiles included. Find the profile that holds this name with asc profiles list --name ` + shared.ShellQuoteFlagValueOr(name, "NAME") + `, then use it, delete it with asc profiles delete --id PROFILE_ID --confirm, or rerun with a different --name.` + "\n"
	if stderr != want {
		t.Fatalf("stderr = %q\nwant     %q", stderr, want)
	}

	stdout, stderr, code = runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, args...)...)
	if code != cmd.ExitConflict || len(reg.Requests()) != 2 {
		t.Fatalf("JSON exit %d, stderr %q, requests %v", code, stderr, reg.Requests())
	}
	checkCatalogCommandHint(t, stdout, stderr, code, http.StatusConflict, "asc profiles list --name NAME", []string{"App Store"})
}
