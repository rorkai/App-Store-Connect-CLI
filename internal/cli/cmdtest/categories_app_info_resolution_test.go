package cmdtest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestCategoriesSetFailsWhenAppInfoIsAmbiguous(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appInfos"), asctest.JSON(http.StatusOK, `{
			"data":[
				{"type":"appInfos","id":"info-review","attributes":{"state":"WAITING_FOR_REVIEW"}},
				{"type":"appInfos","id":"info-rejected","attributes":{"state":"REJECTED"}}
			]
		}`))

	stdout, stderr, runErr := runCommand(t, []string{"categories", "set", "--app", "123456789", "--primary", "GAMES", "--output", "json"})
	if runErr == nil {
		t.Fatal("expected run error, got nil")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	for _, want := range []string{
		`2 app infos match app "123456789"; pass --app-info with one of:`,
		`asc apps info list --app "123456789"`,
		"WAITING_FOR_REVIEW",
		"REJECTED",
	} {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("expected error to contain %q, got %v", want, runErr)
		}
	}
}

func TestCategoriesSetChecksExplicitAppInfoOwnershipBeforeWrite(t *testing.T) {
	for _, test := range []struct {
		name          string
		appInfoID     string
		ownerAppID    string
		wantError     string
		wantMutations int
	}{
		{
			name:          "rejects another app",
			appInfoID:     "info-foreign",
			ownerAppID:    "100000002",
			wantError:     `app info "info-foreign" belongs to app "100000002", not "100000001"`,
			wantMutations: 0,
		},
		{
			name:          "writes matching app",
			appInfoID:     "info-owned",
			ownerAppID:    "100000001",
			wantMutations: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_PROFILE", "")

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/appInfos/"+test.appInfoID, "include=app"), asctest.JSON(http.StatusOK, `{
				"data":{"type":"appInfos","id":"`+test.appInfoID+`","relationships":{"app":{"data":{"type":"apps","id":"`+test.ownerAppID+`"}}}}
			}`))
			if test.wantError == "" {
				reg.Register(asctest.PATCH("/v1/appInfos/"+test.appInfoID).JSONBody(`{"data":{"type":"appInfos","id":"`+test.appInfoID+`","relationships":{"primaryCategory":{"data":{"type":"appCategories","id":"GAMES"}}}}}`), asctest.JSON(http.StatusOK, `{
					"data":{"type":"appInfos","id":"`+test.appInfoID+`"}
				}`))
			}

			stdout, stderr, runErr := runCommand(t, []string{
				"categories", "set", "--app", "100000001", "--app-info", test.appInfoID,
				"--primary", "games", "--output", "json",
			})
			if test.wantError != "" {
				if runErr == nil || !strings.Contains(runErr.Error(), test.wantError) {
					t.Fatalf("expected %q, got %v (stdout=%q stderr=%q)", test.wantError, runErr, stdout, stderr)
				}
			} else if runErr != nil {
				t.Fatalf("matching write failed: %v (stdout=%q stderr=%q)", runErr, stdout, stderr)
			}

			mutations := 0
			for _, request := range reg.Requests() {
				if request.Method != http.MethodGet {
					mutations++
				}
			}
			if mutations != test.wantMutations {
				t.Fatalf("mutation count = %d, want %d; requests=%v", mutations, test.wantMutations, reg.Requests())
			}
		})
	}
}

func TestCategoriesAndAppSetupInfoSetResolveConfiguredAppID(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		withConfig bool
		wantStderr string
	}{
		{name: "categories set uses config app_id", args: []string{"categories", "set"}, withConfig: true, wantStderr: "Error: categories set: --primary is required"},
		{name: "app-setup categories set uses config app_id", args: []string{"app-setup", "categories", "set"}, withConfig: true, wantStderr: "Error: app-setup categories set: --primary is required"},
		{name: "app-setup info set uses config app_id", args: []string{"app-setup", "info", "set"}, withConfig: true, wantStderr: "Error: at least one update flag is required (--bundle-id, --primary-locale, --name, --subtitle, --privacy-policy-url, --privacy-choices-url, --privacy-policy-text, --content-rights)"},
		{name: "categories set without app is a usage error", args: []string{"categories", "set", "--primary", "GAMES"}, wantStderr: "Error: categories set: --app is required (or set ASC_APP_ID)"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			if err := os.Unsetenv("ASC_APP_ID"); err != nil {
				t.Fatalf("unset ASC_APP_ID: %v", err)
			}
			configPath := filepath.Join(t.TempDir(), "config.json")
			if test.withConfig {
				if err := os.WriteFile(configPath, []byte(`{"app_id":"123456789"}`), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}
			t.Setenv("ASC_CONFIG_PATH", configPath)

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(test.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				if err := root.Run(context.Background()); !isUsageClassError(err) {
					t.Fatalf("error = %v, want a usage error", err)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.HasPrefix(stderr, test.wantStderr+"\n") {
				t.Fatalf("stderr = %q, want prefix %q", stderr, test.wantStderr)
			}
		})
	}
}

func TestCategoriesSetConflictNamesSubcategoryParent(t *testing.T) {
	for _, test := range []struct {
		name          string
		args          []string
		category      string
		topLevel      string
		wantHint      string
		wantParameter string
	}{
		{
			name:          "subcategory as primary",
			args:          []string{"--primary", "GAMES_PUZZLE"},
			category:      "GAMES_PUZZLE",
			wantHint:      "GAMES_PUZZLE is a subcategory of GAMES; set --primary to GAMES and --primary-subcategory-one to GAMES_PUZZLE.",
			wantParameter: "--primary",
		},
		{
			name:          "subcategory of the primary as secondary",
			args:          []string{"--primary", "GAMES", "--secondary", "GAMES_BOARD"},
			category:      "GAMES_BOARD",
			topLevel:      "GAMES",
			wantHint:      "GAMES_BOARD is a subcategory of GAMES; set --primary to GAMES and --primary-subcategory-one to GAMES_BOARD.",
			wantParameter: "--secondary",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_PROFILE", "")

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/appInfos/info-1", "include=app"), asctest.JSON(http.StatusOK, `{
				"data":{"type":"appInfos","id":"info-1","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}
			}`))
			reg.Register(asctest.PATCH("/v1/appInfos/info-1"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"The category is not valid for this relationship."}]}`))
			if test.topLevel != "" {
				reg.Register(asctest.GET("/v1/appCategories/"+test.topLevel+"/parent"), asctest.JSON(http.StatusOK, `{"data":null}`))
			}
			reg.Register(asctest.GET("/v1/appCategories/"+test.category+"/parent"), asctest.JSON(http.StatusOK, `{"data":{"type":"appCategories","id":"GAMES"}}`))

			args := append([]string{"categories", "set", "--app", "100000001", "--app-info", "info-1", "--output", "json"}, test.args...)
			_, _, runErr := runCommand(t, args)
			hinted, ok := errors.AsType[*shared.HintedError](runErr)
			if !ok || hinted.Hint != test.wantHint {
				t.Fatalf("hint = %+v (ok=%t), want %q; error %v", hinted, ok, test.wantHint, runErr)
			}
			diagnostic, ok := shared.DiagnosticFromError(runErr)
			if !ok || diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != test.wantParameter {
				t.Fatalf("diagnostic = %+v (ok=%t), want invalid input on %s", diagnostic, ok, test.wantParameter)
			}
			if got := shared.JSONRecoveryHint(runErr); got != "SUBCATEGORY is a subcategory of PARENT; set CATEGORY_INPUT to PARENT and SUBCATEGORY_INPUT to SUBCATEGORY." {
				t.Fatalf("JSON hint = %q", got)
			}
		})
	}
}
