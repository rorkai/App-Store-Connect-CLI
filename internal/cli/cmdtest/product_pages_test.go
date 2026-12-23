package cmdtest

import (
	"context"
	"errors"
	"flag"
	"testing"
)

func TestProductPagesUsageErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	runUsageExitCases(t, []usageExitCase{
		{
			name:    "CustomPagesDeleteRequiresConfirm",
			args:    []string{"product-pages", "custom-pages", "delete", "--custom-page-id", "page-1"},
			wantErr: "--confirm is required",
			deps:    true,
		},
		{
			name:    "ExperimentsCreateRequiresVersionID",
			args:    []string{"product-pages", "experiments", "create", "--name", "Icon Test", "--traffic-proportion", "50"},
			wantErr: "--version-id is required for v1 experiments; for v2 experiments pass --v2 --app APP_ID --platform IOS\n",
			deps:    true,
		},
		{
			name:    "ExperimentsListAppRequiresV2",
			args:    []string{"product-pages", "experiments", "list", "--app", "app-1"},
			wantErr: "--app requires --v2. Run asc product-pages experiments list --v2 --app APP_ID, or",
			deps:    true,
		},
		{
			name:    "ExperimentsCreateAppWithVersionIDRequiresV2",
			args:    []string{"product-pages", "experiments", "create", "--app", "app-1", "--version-id", "ver-1", "--name", "Icon Test", "--traffic-proportion", "50"},
			wantErr: "--app requires --v2. Run asc product-pages experiments create --v2 --app APP_ID --platform IOS --name NAME --traffic-proportion 25, or",
			deps:    true,
		},
		{
			name:    "ExperimentsCreateRequiresAppForV2",
			args:    []string{"product-pages", "experiments", "create", "--v2", "--platform", "IOS", "--name", "Icon Test", "--traffic-proportion", "50"},
			wantErr: "--app is required",
			deps:    true,
		},
		{
			name:    "ExperimentsDeleteRequiresConfirm",
			args:    []string{"product-pages", "experiments", "delete", "--experiment-id", "exp-1"},
			wantErr: "--confirm is required",
			deps:    true,
		},
		{
			name:    "ExperimentsListV2RejectsVersionID",
			args:    []string{"product-pages", "experiments", "list", "--v2", "--app", "app-1", "--version-id", "ver-1"},
			wantErr: "--version-id cannot be used with --v2",
			deps:    true,
		},
		{
			name:    "ExperimentsCreateV2RejectsVersionID",
			args:    []string{"product-pages", "experiments", "create", "--v2", "--app", "app-1", "--platform", "IOS", "--version-id", "ver-1", "--name", "Icon Test", "--traffic-proportion", "50"},
			wantErr: "--version-id cannot be used with --v2; v2 experiments are created by app: asc product-pages experiments create --v2 --app APP_ID --platform IOS --name NAME --traffic-proportion 25",
			deps:    true,
		},
		{
			name:    "ExperimentsCreatePlatformRequiresV2",
			args:    []string{"product-pages", "experiments", "create", "--version-id", "ver-1", "--platform", "IOS", "--name", "Icon Test", "--traffic-proportion", "50"},
			wantErr: "--platform requires --v2; run asc product-pages experiments create --v2 --app APP_ID --platform IOS --name NAME --traffic-proportion 25, or",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsSearchKeywordsListRequiresLocalizationID",
			args:    []string{"product-pages", "custom-pages", "localizations", "search-keywords", "list"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsSearchKeywordsAddRequiresLocalizationID",
			args:    []string{"product-pages", "custom-pages", "localizations", "search-keywords", "add", "--keywords", "kw-1"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsSearchKeywordsAddRequiresKeywords",
			args:    []string{"product-pages", "custom-pages", "localizations", "search-keywords", "add", "--localization-id", "loc-1"},
			wantErr: "--keywords is required",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsSearchKeywordsDeleteRequiresConfirm",
			args:    []string{"product-pages", "custom-pages", "localizations", "search-keywords", "delete", "--localization-id", "loc-1", "--keywords", "kw-1"},
			wantErr: "--confirm is required",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsSearchKeywordsDeleteRequiresKeywords",
			args:    []string{"product-pages", "custom-pages", "localizations", "search-keywords", "delete", "--localization-id", "loc-1", "--confirm"},
			wantErr: "--keywords is required",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsPreviewSetsListRequiresLocalizationID",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "list"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "ExperimentsTreatmentsLocalizationsPreviewSetsListRequiresLocalizationID",
			args:    []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "list"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsPreviewSetsUploadRequiresLocalizationID",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "upload", "--path", "./previews", "--device-type", "IPHONE_65"},
			wantErr: "--localization-id is required",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsPreviewSetsSyncRequiresConfirm",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "sync", "--localization-id", "loc-1", "--path", "./previews", "--device-type", "IPHONE_65"},
			wantErr: "--confirm is required\n",
			deps:    true,
		},
		{
			name:    "CustomPagesLocalizationsScreenshotSetsUploadRequiresLocalizationID",
			args:    []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "upload", "--path", "./screenshots", "--device-type", "IPHONE_65"},
			wantErr: "--localization-id is required",
		},
		{
			name:    "CustomPagesLocalizationsScreenshotSetsSyncRequiresConfirm",
			args:    []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "sync", "--localization-id", "loc-1", "--path", "./screenshots", "--device-type", "IPHONE_65"},
			wantErr: "--confirm is required\n",
			deps:    true,
		},
	})
}

func TestProductPagesListPaginationUsageErrors(t *testing.T) {
	runExactUsageExitCases(t, []usageExitCase{
		{
			name:    "custom-pages list limit -1",
			args:    []string{"product-pages", "custom-pages", "list", "--app", "APP_ID", "--limit", "-1"},
			wantErr: "product-pages custom-pages list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "custom-pages list limit 201",
			args:    []string{"product-pages", "custom-pages", "list", "--app", "APP_ID", "--limit", "201"},
			wantErr: "product-pages custom-pages list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "custom-pages list invalid next",
			args:    []string{"product-pages", "custom-pages", "list", "--app", "APP_ID", "--next", "not-a-url"},
			wantErr: "product-pages custom-pages list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "custom-pages localizations preview-sets list limit -1",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "list", "--localization-id", "loc-1", "--limit", "-1"},
			wantErr: "product-pages custom-pages localizations preview-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "custom-pages localizations preview-sets list limit 201",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "list", "--localization-id", "loc-1", "--limit", "201"},
			wantErr: "product-pages custom-pages localizations preview-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "custom-pages localizations preview-sets list invalid next",
			args:    []string{"product-pages", "custom-pages", "localizations", "preview-sets", "list", "--localization-id", "loc-1", "--next", "not-a-url"},
			wantErr: "product-pages custom-pages localizations preview-sets list: --next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "custom-pages localizations screenshot-sets list limit -1",
			args:    []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list", "--localization-id", "loc-1", "--limit", "-1"},
			wantErr: "product-pages custom-pages localizations screenshot-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "custom-pages localizations screenshot-sets list limit 201",
			args:    []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list", "--localization-id", "loc-1", "--limit", "201"},
			wantErr: "product-pages custom-pages localizations screenshot-sets list: --limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "custom-pages localizations screenshot-sets list invalid next",
			args:    []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list", "--localization-id", "loc-1", "--next", "not-a-url"},
			wantErr: "product-pages custom-pages localizations screenshot-sets list: --next must be an App Store Connect URL",
			deps:    true,
		},
	})
}

func TestProductPagesScreenshotSetIncludeScreenshotsRequiresFullLocalizationList(t *testing.T) {
	const nextURL = "https://api.appstoreconnect.apple.com/v1/appCustomProductPageLocalizations/loc-1/appScreenshotSets?cursor=next"

	cases := []struct {
		name           string
		path           []string
		localizationID string
		next           string
		wantStderr     string
	}{
		{
			name:       "custom pages requires localization id for expansion",
			path:       []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list"},
			wantStderr: "Error: --localization-id is required",
		},
		{
			name:           "custom pages requires paginate",
			path:           []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list"},
			localizationID: "loc-1",
			wantStderr:     "custom-pages localizations screenshot-sets list: --include-screenshots requires --paginate",
		},
		{
			name:           "custom pages rejects next",
			path:           []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list"},
			localizationID: "loc-1",
			next:           nextURL,
			wantStderr:     "product-pages custom-pages localizations screenshot-sets list: --next cannot be combined with --include-screenshots",
		},
		{
			name:       "treatment requires localization id for expansion",
			path:       []string{"product-pages", "experiments", "treatments", "localizations", "screenshot-sets", "list"},
			wantStderr: "Error: --localization-id is required",
		},
		{
			name:           "treatment requires paginate",
			path:           []string{"product-pages", "experiments", "treatments", "localizations", "screenshot-sets", "list"},
			localizationID: "loc-1",
			wantStderr:     "experiments treatments localizations screenshot-sets list: --include-screenshots requires --paginate",
		},
		{
			name:           "treatment rejects next",
			path:           []string{"product-pages", "experiments", "treatments", "localizations", "screenshot-sets", "list"},
			localizationID: "loc-1",
			next:           nextURL,
			wantStderr:     "product-pages experiments treatments localizations screenshot-sets list: --next cannot be combined with --include-screenshots",
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			args := append(append([]string{}, test.path...), "--include-screenshots")
			if test.localizationID != "" {
				args = append(args, "--localization-id", test.localizationID)
			}
			if test.next != "" {
				args = append(args, "--paginate", "--next", test.next)
			}

			assertUsageExitWithDeps(t, nil, args, test.wantStderr)
		})
	}
}

func TestProductPagesCustomPagesLocalizationsScreenshotSetsUploadRejectsInvalidDeviceType(t *testing.T) {
	root := RootCommand("1.2.3")

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"product-pages", "custom-pages", "localizations", "screenshot-sets", "upload",
			"--localization-id", "loc-1",
			"--path", "./screenshots",
			"--device-type", "not-a-device",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		err := root.Run(context.Background())
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if errors.Is(err, flag.ErrHelp) {
			t.Fatalf("unexpected ErrHelp, got %v", err)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestProductPagesCustomPagesLocalizationsPreviewSetsUploadRejectsInvalidDeviceType(t *testing.T) {
	stdout, stderr, err := runRootWithDeps(t, nil,
		"product-pages", "custom-pages", "localizations", "preview-sets", "upload",
		"--localization-id", "loc-1",
		"--path", "./previews",
		"--device-type", "not-a-device",
	)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if errors.Is(err, flag.ErrHelp) {
		t.Fatalf("unexpected ErrHelp, got %v", err)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}
