package cmdtest

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestLocalizationsSearchKeywordsValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "localizations search-keywords list missing localization",
			args:    []string{"localizations", "search-keywords", "list"},
			wantErr: "--localization-id is required",
		},
		{
			name:    "localizations search-keywords add missing keywords",
			args:    []string{"localizations", "search-keywords", "add", "--localization-id", "loc-1"},
			wantErr: "--keywords is required",
		},
		{
			name:    "localizations search-keywords delete missing confirm",
			args:    []string{"localizations", "search-keywords", "delete", "--localization-id", "loc-1", "--keywords", "kw1"},
			wantErr: "--confirm is required",
		},
	}

	runValidationTests(t, tests)
}

func TestLocalizationsMediaSetsValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "preview sets list missing localization",
			args:    []string{"localizations", "preview-sets", "list"},
			wantErr: "--localization-id is required",
		},
		{
			name:    "preview sets relationships missing localization",
			args:    []string{"localizations", "preview-sets", "links"},
			wantErr: "--localization-id is required",
		},
		{
			name:    "preview sets get missing id",
			args:    []string{"localizations", "preview-sets", "view"},
			wantErr: "--id is required",
		},
		{
			name:    "screenshot sets relationships missing localization",
			args:    []string{"localizations", "screenshot-sets", "links"},
			wantErr: "--localization-id is required",
		},
		{
			name:    "screenshot sets get missing id",
			args:    []string{"localizations", "screenshot-sets", "view"},
			wantErr: "--id is required",
		},
	}

	runValidationTests(t, tests)
}

func TestVersionsRelationshipsValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "versions links missing type",
			args:    []string{"versions", "links", "--version-id", "id-1"},
			wantErr: "--type is required",
		},
		{
			name:    "versions links missing version id",
			args:    []string{"versions", "links", "--type", "appStoreReviewDetail"},
			wantErr: "--version-id is required",
		},
		{
			name:    "versions links invalid type",
			args:    []string{"versions", "links", "--version-id", "id-1", "--type", "nope"},
			wantErr: `--type "nope" is not a valid relationship type; must be one of`,
		},
		{
			name:    "versions links invalid limit for single",
			args:    []string{"versions", "links", "--version-id", "id-1", "--type", "appStoreReviewDetail", "--limit", "10"},
			wantErr: "--limit, --next, and --paginate are only valid for to-many relationships",
		},
	}

	runValidationTests(t, tests)
}

func TestVersionsRelatedCommandsValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{
			name: "versions experiments v2 list missing version id",
			args: []string{"versions", "experiments-v2", "list"},
		},
		{
			name: "versions customer reviews list missing version id",
			args: []string{"versions", "customer-reviews", "list"},
		},
		{
			name: "versions app clip default experience get missing version id",
			args: []string{"versions", "app-clip-default-experience", "view"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(test.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				err := root.Run(context.Background())
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected ErrHelp, got %v", err)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if stderr == "" {
				t.Fatalf("expected stderr output")
			}
		})
	}
}

func TestCategoriesValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "categories get missing id",
			args:    []string{"categories", "view"},
			wantErr: "--category-id is required",
		},
		{
			name:    "categories parent missing id",
			args:    []string{"categories", "parent"},
			wantErr: "--category-id is required",
		},
		{
			name:    "categories subcategories missing id",
			args:    []string{"categories", "subcategories"},
			wantErr: "--category-id is required",
		},
		{
			name:    "categories subcategories invalid limit",
			args:    []string{"categories", "subcategories", "--category-id", "GAMES", "--limit", "201"},
			wantErr: "--limit must be between 1 and 200",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args, test.wantErr)
		})
	}
}

func TestAppInfoViewByInfoIDReadsAppInfo(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	const body = `{"data":{"type":"appInfos","id":"info-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/appInfos/info-1"}}`
	reg.Register(asctest.GET("/v1/appInfos/info-1"), asctest.JSON(http.StatusOK, body))
	reg.Install()

	out, stderr, err := runCommand(t, []string{"apps", "info", "view", "--id", "info-1", "--output", "json"})
	if err != nil || stderr != "" {
		t.Fatalf("err=%v stdout=%s stderr=%s", err, out, stderr)
	}
	assertJSONDocumentEqual(t, []byte(out), []byte(body))
}

func TestAppInfoIncludeValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "app-info id with version flags",
			args:    []string{"apps", "info", "view", "--info-id", "info-1", "--app", "123", "--version", "1.2.3", "--platform", "IOS"},
			wantErr: "--info-id cannot be used with version localization flags",
		},
		{
			name:    "app-info include missing app",
			args:    []string{"apps", "info", "view", "--include", "ageRatingDeclaration"},
			wantErr: "--app or --info-id is required",
		},
		{
			name:    "app-info include with version flags",
			args:    []string{"apps", "info", "view", "--include", "ageRatingDeclaration", "--app", "123", "--version", "1.2.3", "--platform", "IOS"},
			wantErr: "--include cannot be used with version localization flags",
		},
	}

	runValidationTests(t, tests)
}

func TestAppInfoViewFlagConflictsNameTheFlag(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	for _, test := range []struct {
		args          []string
		wantParameter string
	}{
		{[]string{"apps", "info", "view", "--info-id", "info-1", "--app", "123", "--version", "1.2.3", "--platform", "IOS"}, "--info-id"},
		{[]string{"apps", "info", "view", "--include", "ageRatingDeclaration", "--app", "123", "--version", "1.2.3", "--platform", "IOS"}, "--include"},
	} {
		t.Run(test.wantParameter, func(t *testing.T) {
			_, _, err := runRootWithDeps(t, nil, test.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want usage error", err)
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok || diagnostic.Code != shared.DiagnosticConflictingInput || diagnostic.Parameter != test.wantParameter {
				t.Fatalf("diagnostic = %+v (ok=%v), want conflicting_input for %s", diagnostic, ok, test.wantParameter)
			}
		})
	}
}
