package cmdtest

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// A rerun of iap versions localizations create meets a 409 for a locale the
// version already has. The command keeps failing and names the update command
// with the existing localization's ID and the requested values quoted so the
// shell passes them through unexpanded.
func TestIAPVersionLocalizationsCreateConflictNamesTheUpdateCommand(t *testing.T) {
	const conflictBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"The provided entity includes an attribute with a value that has already been used","detail":"Apple conflict detail."}]}`
	const localizations = `{"data":[{"type":"inAppPurchaseLocalizations","id":"loc-fr","attributes":{"locale":"fr-FR","name":"Pack"}},{"type":"inAppPurchaseLocalizations","id":"loc-en","attributes":{"locale":"en-US","name":"Old"}}]}`

	tests := []struct {
		name        string
		gemName     string
		description string
		wantUpdate  string
		wantRerun   string
	}{
		{
			name:        "plain name",
			gemName:     "Gem Pack",
			description: "100 gems",
			wantUpdate:  "--name 'Gem Pack' --description '100 gems'",
			wantRerun:   "--description '100 gems' --locale en-US --name 'Gem Pack' --version-id ver-1",
		},
		{
			name:        "name with shell expansions",
			gemName:     "Gem $HOME `id`",
			description: "100 gems",
			wantUpdate:  "--name 'Gem $HOME `id`' --description '100 gems'",
			wantRerun:   "--description '100 gems' --locale en-US --name 'Gem $HOME `id`' --version-id ver-1",
		},
		{
			name:        "description variable with only spaces",
			gemName:     "Gem Pack",
			description: "@env:ASC_TEST_DESCRIPTION",
			wantUpdate:  "--name 'Gem Pack'",
			wantRerun:   "--description '@env:ASC_TEST_DESCRIPTION' --locale en-US --name 'Gem Pack' --version-id ver-1",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := []string{"iap", "versions", "localizations", "create", "--version-id", "ver-1", "--locale", "en-US", "--name", test.gemName, "--description", test.description}
			t.Setenv("ASC_TEST_DESCRIPTION", "  ")
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			for range 3 {
				reg.Register(asctest.POST("/v2/inAppPurchaseLocalizations"), asctest.JSON(http.StatusConflict, conflictBody))
				reg.Register(asctest.GET("/v1/inAppPurchaseVersions/ver-1/localizations", "limit=200"), asctest.JSON(http.StatusOK, localizations))
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)

			if code != cmd.ExitConflict || stdout != "" {
				t.Fatalf("exit code = %d, stdout = %q, want %d and empty (stderr %q)", code, stdout, cmd.ExitConflict, stderr)
			}
			want := "Hint: Version ver-1 already has localization loc-en for en-US. Change it with `asc iap versions localizations update --localization-id loc-en " + test.wantUpdate + "`. To keep it unchanged and exit 0, rerun with `asc iap versions localizations create " + test.wantRerun + " --if-exists skip`.\n"
			if !strings.Contains(stderr, "Apple conflict detail.") || !strings.HasSuffix(stderr, want) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want Apple's detail and to end with the one hint %q", stderr, want)
			}

			out, machineErr, machineCode := runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, args...)...)
			if machineCode != cmd.ExitConflict {
				t.Fatalf("JSON exit code = %d, want %d", machineCode, cmd.ExitConflict)
			}
			checkCatalogCommandHint(t, out, machineErr, cmd.ExitConflict, http.StatusConflict,
				"asc iap versions localizations update --localization-id LOCALIZATION_ID", []string{"ver-1", "loc-en", test.gemName})
			if !strings.Contains(machineErr, "--if-exists skip") {
				t.Fatalf("JSON stderr = %q, want the hint to name --if-exists skip", machineErr)
			}

			_, _, runErr := runRootWithDeps(t, stubClient(t, reg), args...)
			diagnostic, ok := shared.DiagnosticFromError(runErr)
			if !errors.Is(runErr, asc.ErrConflict) || !ok || diagnostic.Code != shared.DiagnosticResourceConflict || diagnostic.Parameter != "--locale" {
				t.Fatalf("run error = %v, diagnostic = %+v (ok=%t), want a resource_conflict on --locale", runErr, diagnostic, ok)
			}
		})
	}
}

// A locale the version already has does not make update the way out once the
// version has left its editable state: update meets the same rejection. The
// rerun that keeps the locale unchanged is still offered when Apple also
// reports the duplicate.
func TestIAPVersionLocalizationsCreateOnUnmodifiableVersionPointsAtANewVersion(t *testing.T) {
	const unmodifiable = `{"status":"409","code":"STATE_ERROR.IAP_VERSION_UNMODIFIABLE","title":"Version unmodifiable","detail":"Apple conflict detail."}`
	const duplicate = `{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"Duplicate","detail":"Apple conflict detail."}`
	tests := []struct {
		name      string
		errors    string
		readBack  bool
		wantRerun bool
	}{
		{name: "unmodifiable only", errors: unmodifiable},
		{name: "duplicate locale on an unmodifiable version", errors: duplicate + "," + unmodifiable, readBack: true, wantRerun: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.POST("/v2/inAppPurchaseLocalizations"), asctest.JSON(http.StatusConflict, `{"errors":[`+test.errors+`]}`))
			if test.readBack {
				reg.Register(asctest.GET("/v1/inAppPurchaseVersions/ver-1/localizations", "limit=200"), asctest.JSON(http.StatusOK,
					`{"data":[{"type":"inAppPurchaseLocalizations","id":"loc-en","attributes":{"locale":"en-US","name":"Old"}}]}`))
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "iap", "versions", "localizations", "create", "--version-id", "ver-1", "--locale", "en-US", "--name", "Gem Pack")

			if code != cmd.ExitConflict || stdout != "" {
				t.Fatalf("exit code = %d, stdout = %q, want %d and empty (stderr %q)", code, stdout, cmd.ExitConflict, stderr)
			}
			if !strings.Contains(stderr, "asc iap versions create --iap-id IAP_ID") || strings.Contains(stderr, "localizations update") || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want one hint with the new-version next step and no update command", stderr)
			}
			if strings.Contains(stderr, "--if-exists skip") != test.wantRerun {
				t.Fatalf("stderr = %q, want --if-exists skip rerun advice: %t", stderr, test.wantRerun)
			}
		})
	}
}
