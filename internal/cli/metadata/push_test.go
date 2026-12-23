package metadata

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestHandleMetadataExistingConflictUpdatesAfterRequestScopedMatchTimeout(t *testing.T) {
	updated := false
	outcome := handleMetadataExistingConflict(context.Background(), metadataTestDeps(), metadataCreateConflict{
		options: metadataIfExistsOptions{mode: "update", prefix: "metadata push"},
		scope:   versionDirName,
		locale:  "ja",
		version: "1.2.3",
		lookup:  func(context.Context) (string, bool, error) { return "existing", true, nil },
		update: func(context.Context, string) (string, error) {
			updated = true
			return "existing", nil
		},
		readback: func(context.Context) (string, bool, error) {
			return "", false, context.DeadlineExceeded
		},
	}, "existing")

	if outcome.err != nil || !outcome.handled {
		t.Fatalf("outcome = %+v, want a handled successful update", outcome)
	}
	if !updated {
		t.Fatal("expected PATCH update to proceed after the optional request-scoped timeout")
	}
	if outcome.action.Action != "update" || outcome.action.Status != metadataActionStatusSucceeded || !outcome.action.AlreadyExists {
		t.Fatalf("action = %+v, want successful update of an existing localization", outcome.action)
	}
}

func TestHandleMetadataExistingConflictUpdatesReplacementLocalizationID(t *testing.T) {
	patchedID := ""
	outcome := handleMetadataExistingConflict(context.Background(), metadataTestDeps(), metadataCreateConflict{
		options: metadataIfExistsOptions{mode: "update", prefix: "metadata push"},
		scope:   versionDirName,
		locale:  "ja",
		version: "1.2.3",
		update: func(_ context.Context, id string) (string, error) {
			patchedID = id
			return id, nil
		},
		readback: func(context.Context) (string, bool, error) {
			return "replacement", false, nil
		},
	}, "stale")

	if outcome.err != nil || !outcome.handled {
		t.Fatalf("outcome = %+v, want a handled successful update", outcome)
	}
	if patchedID != "replacement" {
		t.Fatalf("PATCH localization ID = %q, want refreshed replacement ID", patchedID)
	}
}

func TestExecutePushPrefixesLocalMetadataReadErrors(t *testing.T) {
	for _, commandName := range []string{"push", "apply"} {
		t.Run(commandName, func(t *testing.T) {
			dir := t.TempDir()
			appInfoPath := filepath.Join(dir, appInfoDirName)
			if err := os.WriteFile(appInfoPath, []byte("not a directory"), 0o644); err != nil {
				t.Fatalf("write app-info file: %v", err)
			}

			_, err := ExecutePushWith(context.Background(), metadataTestDeps(), PushExecutionOptions{
				CommandName: commandName,
				AppID:       "123456789",
				Version:     "1.2.3",
				Dir:         dir,
			})
			if err == nil {
				t.Fatal("expected local metadata read failure")
			}

			want := "metadata " + commandName + ": failed to read " + appInfoPath
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %q in error, got %v", want, err)
			}
		})
	}
}

func TestExecutePushRootDirHintNamesTheCallersDirFlag(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "en-US.json"), []byte(`{"name":"App"}`), 0o600); err != nil {
		t.Fatalf("write flat metadata file: %v", err)
	}

	_, err := ExecutePushWith(context.Background(), metadataTestDeps(), PushExecutionOptions{
		AppID:   "123456789",
		Version: "1.2.3",
		Dir:     dir,
		DirFlag: "--metadata-dir",
	})
	diag, _ := shared.DiagnosticFromError(err)
	hint := shared.JSONRecoveryHint(err)
	if diag.Parameter != "--metadata-dir" || !strings.Contains(hint, "under --metadata-dir") || strings.Contains(hint, "under --dir") {
		t.Fatalf("parameter = %q, hint = %q, want both to name --metadata-dir", diag.Parameter, hint)
	}
}

func TestRepresentativeMetadataMutationErrorPrefersPositiveHTTPStatusWithinFirstAction(t *testing.T) {
	mutationErr := &asc.RetryableError{Err: errors.New("connection reset")}
	readbackErr := &asc.APIError{StatusCode: 503, Code: "SERVICE_UNAVAILABLE"}
	laterActionErr := &asc.APIError{StatusCode: 404, Code: "NOT_FOUND"}
	firstActionErr := fmt.Errorf("mutation and readback failed: %w", errors.Join(mutationErr, readbackErr))

	got := representativeMetadataMutationError(fmt.Errorf("metadata apply: %w", errors.Join(
		errors.Join(newMetadataMutationActionError(fmt.Errorf("update version localization fr-FR: %w", firstActionErr))),
		errors.Join(newMetadataMutationActionError(fmt.Errorf("update version localization ja: %w", laterActionErr))),
	)))
	if !errors.Is(got, readbackErr) {
		t.Fatalf("representative error = %T %v, want first action HTTP cause %v", got, got, readbackErr)
	}
}

func TestRepresentativeMetadataMutationErrorStaysWithinFirstAction(t *testing.T) {
	firstMutationErr := errors.New("connection reset")
	firstReadbackErr := errors.New("readback timeout")
	laterActionErr := &asc.APIError{StatusCode: 404, Code: "NOT_FOUND"}
	firstActionErr := fmt.Errorf("mutation and readback failed: %w", errors.Join(firstMutationErr, firstReadbackErr))

	got := representativeMetadataMutationError(fmt.Errorf("metadata apply: %w", errors.Join(
		errors.Join(newMetadataMutationActionError(fmt.Errorf("update version localization fr-FR: %w", firstActionErr))),
		errors.Join(newMetadataMutationActionError(fmt.Errorf("update version localization ja: %w", laterActionErr))),
	)))
	if !errors.Is(got, firstMutationErr) {
		t.Fatalf("representative error = %T %v, want first action leaf %v", got, got, firstMutationErr)
	}
}

func TestRepresentativeMetadataMutationErrorKeepsUnreadableWriteResponse(t *testing.T) {
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = metadataFetchRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return metadataFetchJSONResponse("<html>"), nil
	})
	_, err := newMetadataFetchClient(t).UpdateAppInfoLocalizationFields(context.Background(), "loc-1", map[string]string{"name": "App"})

	got := representativeMetadataMutationError(newMetadataMutationActionError(&shared.MutationOutcomeUnknownError{Err: err}))
	if !asc.IsUnreadableSuccessResponse(got) {
		t.Fatalf("representative error = %T %v, want the unreadable write response", got, got)
	}
}

func TestLoadLocalMetadataTreatsDefaultLocaleCaseInsensitively(t *testing.T) {
	dir := t.TempDir()
	version := "1.2.3"

	if err := os.MkdirAll(filepath.Join(dir, appInfoDirName), 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, versionDirName, version), 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, appInfoDirName, "Default.json"), []byte(`{"name":"Default App Name"}`), 0o644); err != nil {
		t.Fatalf("write app-info default file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, versionDirName, version, "DeFaUlT.json"), []byte(`{"description":"Default description"}`), 0o644); err != nil {
		t.Fatalf("write version default file: %v", err)
	}

	bundle, err := loadLocalMetadata(dir, version)
	if err != nil {
		t.Fatalf("loadLocalMetadata() error: %v", err)
	}
	if bundle.defaultAppInfo == nil {
		t.Fatal("expected default app-info localization")
	}
	if bundle.defaultVersion == nil {
		t.Fatal("expected default version localization")
	}
	if bundle.defaultAppInfo.localization.Name != "Default App Name" {
		t.Fatalf("expected default app-info name, got %q", bundle.defaultAppInfo.localization.Name)
	}
	if bundle.defaultVersion.localization.Description != "Default description" {
		t.Fatalf("expected default version description, got %q", bundle.defaultVersion.localization.Description)
	}
	if len(bundle.appInfo) != 0 {
		t.Fatalf("expected no explicit app-info locales, got %+v", bundle.appInfo)
	}
	if len(bundle.version) != 0 {
		t.Fatalf("expected no explicit version locales, got %+v", bundle.version)
	}
}

func TestLoadLocalMetadataRejectsVersionPathTraversal(t *testing.T) {
	dir := t.TempDir()

	_, err := loadLocalMetadata(dir, "../../secret")
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected usage error for invalid version, got %v", err)
	}
}

func TestLoadLocalMetadataPointsVersionFolderAtMetadataRoot(t *testing.T) {
	versionDir := filepath.Join(t.TempDir(), versionDirName, "2.4.0")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(`{"description":"Hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := loadLocalMetadata(versionDir, "2.4.0")
	if err == nil || !strings.Contains(err.Error(), "pass the metadata root (the directory containing version/ and app-info/)") {
		t.Fatalf("expected metadata root hint, got %v", err)
	}
}

func TestBuildScopePlanTreatsMissingLocalFieldsAsNoOp(t *testing.T) {
	local := map[string]localPlanFields{
		"en-US": {
			setFields: map[string]string{
				"name": "Local Name",
			},
		},
	}
	remote := map[string]map[string]string{
		"en-US": {
			"name":     "Remote Name",
			"subtitle": "Remote subtitle",
		},
	}

	adds, updates, deletes, calls := buildScopePlan(
		appInfoDirName,
		"",
		appInfoPlanFields,
		local,
		remote,
	)

	if len(adds) != 0 {
		t.Fatalf("expected no adds, got %+v", adds)
	}
	if len(updates) != 1 {
		t.Fatalf("expected one field update, got %+v", updates)
	}
	if len(deletes) != 0 {
		t.Fatalf("expected no field deletes, got %+v", deletes)
	}
	if calls.create != 0 || calls.delete != 0 || calls.update != 1 {
		t.Fatalf("unexpected call counts: %+v", calls)
	}
}

func TestApplyAppInfoChangesIgnoresRemoteOnlyEmptyLocalization(t *testing.T) {
	remote := []asc.Resource[asc.AppInfoLocalizationAttributes]{
		{
			ID: "loc-empty",
			Attributes: asc.AppInfoLocalizationAttributes{
				Locale: "en-US",
			},
		},
	}
	for _, allowDeletes := range []bool{false, true} {
		actions, err := applyAppInfoChanges(context.Background(), metadataTestDeps(), nil, "appinfo-1", map[string]appInfoLocalPatch{}, remote, allowDeletes, metadataIfExistsOptions{})
		if err != nil || len(actions) != 0 {
			t.Fatalf("allowDeletes=%t: expected empty remote locale no-op, actions=%+v err=%v", allowDeletes, actions, err)
		}
	}
}

func TestApplyDefaultFallbackSkipsRemoteLocalesWhenDeletesAllowed(t *testing.T) {
	defaultAppInfo := appInfoLocalPatch{
		localization: AppInfoLocalization{Name: "Default Name"},
		setFields: map[string]string{
			"name": "Default Name",
		},
	}
	appInfo := applyDefaultAppInfoFallback(
		map[string]appInfoLocalPatch{},
		&defaultAppInfo,
		map[string]AppInfoLocalization{
			"fr": {Name: "Remote Name"},
		},
		true,
	)
	if len(appInfo) != 0 {
		t.Fatalf("expected no app-info fallback locales when deletes are allowed, got %+v", appInfo)
	}

	defaultVersion := versionLocalPatch{
		localization: VersionLocalization{Description: "Default Description"},
		setFields: map[string]string{
			"description": "Default Description",
		},
	}
	version := applyDefaultVersionFallback(
		map[string]versionLocalPatch{},
		&defaultVersion,
		map[string]VersionLocalization{
			"fr": {Description: "Remote Description"},
		},
		true,
	)
	if len(version) != 0 {
		t.Fatalf("expected no version fallback locales when deletes are allowed, got %+v", version)
	}
}

func TestReadAppInfoLocalizationPatchTracksExplicitFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "en-US.json")
	if err := os.WriteFile(path, []byte(`{"name":"New Name","subtitle":"New Subtitle"}`), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	patch, err := readAppInfoLocalizationPatchFromFile(path)
	if err != nil {
		t.Fatalf("readAppInfoLocalizationPatchFromFile() error: %v", err)
	}
	if patch.localization.Name != "New Name" {
		t.Fatalf("expected name set, got %+v", patch.localization)
	}
	if patch.localization.Subtitle != "New Subtitle" {
		t.Fatalf("expected subtitle set, got %+v", patch.localization)
	}
}

func TestReadAppInfoLocalizationPatchAcceptsCaseInsensitiveKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "en-US.json")
	if err := os.WriteFile(path, []byte(`{"Name":"New Name","SubTitle":"New Subtitle"}`), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	patch, err := readAppInfoLocalizationPatchFromFile(path)
	if err != nil {
		t.Fatalf("readAppInfoLocalizationPatchFromFile() error: %v", err)
	}
	if patch.localization.Name != "New Name" {
		t.Fatalf("expected name set, got %+v", patch.localization)
	}
	if patch.localization.Subtitle != "New Subtitle" {
		t.Fatalf("expected subtitle set, got %+v", patch.localization)
	}
	if patch.setFields["name"] != "New Name" {
		t.Fatalf("expected canonical field key name in setFields, got %+v", patch.setFields)
	}
	if patch.setFields["subtitle"] != "New Subtitle" {
		t.Fatalf("expected canonical field key subtitle in setFields, got %+v", patch.setFields)
	}
}

func TestReadAppInfoLocalizationPatchRejectsLegacyClearToken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "en-US.json")
	if err := os.WriteFile(path, []byte(`{"name":"New Name","subtitle":"__ASC_DELETE__"}`), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	_, err := readAppInfoLocalizationPatchFromFile(path)
	if err == nil {
		t.Fatal("expected error for legacy clear token")
	}
	if !strings.Contains(err.Error(), "unsupported clear token __ASC_DELETE__") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReadVersionLocalizationPatchAcceptsCaseInsensitiveKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "en-US.json")
	if err := os.WriteFile(path, []byte(`{"Description":"New Description","Whatsnew":"New What's New"}`), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	patch, err := readVersionLocalizationPatchFromFile(path)
	if err != nil {
		t.Fatalf("readVersionLocalizationPatchFromFile() error: %v", err)
	}
	if patch.localization.Description != "New Description" {
		t.Fatalf("expected description set, got %+v", patch.localization)
	}
	if patch.localization.WhatsNew != "New What's New" {
		t.Fatalf("expected whatsNew set, got %+v", patch.localization)
	}
	if patch.setFields["description"] != "New Description" {
		t.Fatalf("expected canonical field key description in setFields, got %+v", patch.setFields)
	}
	if patch.setFields["whatsNew"] != "New What's New" {
		t.Fatalf("expected canonical field key whatsNew in setFields, got %+v", patch.setFields)
	}
}

func TestReadVersionLocalizationPatchRejectsOverLimitKeywordCharacters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ja.json")
	body := `{"keywords":"` + strings.Repeat("語", 101) + `"}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	_, err := readVersionLocalizationPatchFromFile(path)
	if err == nil {
		t.Fatal("expected keyword limit error")
	}
	if !strings.Contains(err.Error(), "keywords are 101 characters; App Store Connect allows at most 100. Remove at least 1 character.") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func loadLocalMetadata(dir, version string) (localMetadataBundle, error) {
	return loadLocalMetadataWithAssets(metadataTestDeps(), dir, "--dir", version, false)
}
