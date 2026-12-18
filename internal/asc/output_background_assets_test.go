package asc

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestBackgroundAssetsRows_IncludesUsedBytes(t *testing.T) {
	usedBytes := int64(2048)
	resp := &BackgroundAssetsResponse{
		Data: []Resource[BackgroundAssetAttributes]{
			{
				ID: "asset-1",
				Attributes: BackgroundAssetAttributes{
					AssetPackIdentifier: "com.example.assetpack",
					Archived:            false,
					UsedBytes:           &usedBytes,
					CreatedDate:         "2026-03-11T00:00:00Z",
				},
			},
		},
	}

	headers, rows := backgroundAssetsRows(resp)
	if len(headers) != 5 {
		t.Fatalf("expected 5 headers, got %d (%v)", len(headers), headers)
	}
	if headers[3] != "Used Bytes" {
		t.Fatalf("expected Used Bytes header, got %q", headers[3])
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if len(rows[0]) != 5 {
		t.Fatalf("expected 5 columns, got %d (%v)", len(rows[0]), rows[0])
	}
	if rows[0][3] != "2048" {
		t.Fatalf("expected used bytes column 2048, got %q", rows[0][3])
	}
}

func TestBackgroundAssetVersionsRowsShowIncludedReleaseStates(t *testing.T) {
	version := func(id string, relationships string) Resource[BackgroundAssetVersionAttributes] {
		return Resource[BackgroundAssetVersionAttributes]{
			ID:            id,
			Attributes:    BackgroundAssetVersionAttributes{Version: "1", State: "COMPLETE", Platforms: []Platform{PlatformVisionOS}, CreatedDate: "2026-12-16T23:02:44Z"},
			Relationships: json.RawMessage(relationships),
		}
	}
	base := []string{"ID", "Version", "Locale", "State", "Platforms", "Created Date"}

	tests := []struct {
		name        string
		data        []Resource[BackgroundAssetVersionAttributes]
		included    string
		wantHeaders []string
		wantRows    [][]string
	}{
		{
			name:        "no included releases keeps the version columns",
			data:        []Resource[BackgroundAssetVersionAttributes]{version("version-1", "")},
			wantHeaders: base,
			wantRows:    [][]string{{"version-1", "1", "", "COMPLETE", "VISION_OS", "2026-12-16T23:02:44Z"}},
		},
		{
			name: "each included release type adds its state column",
			data: []Resource[BackgroundAssetVersionAttributes]{
				version("version-1", `{"internalBetaRelease":{"data":{"type":"backgroundAssetVersionInternalBetaReleases","id":"internal-1"}},"externalBetaRelease":{"data":{"type":"backgroundAssetVersionExternalBetaReleases","id":"external-1"}},"appStoreRelease":{"data":{"type":"backgroundAssetVersionAppStoreReleases","id":"store-1"}}}`),
				version("version-2", `{"externalBetaRelease":{"data":null}}`),
			},
			included: `[{"type":"backgroundAssetVersionAppStoreReleases","id":"store-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}},` +
				`{"type":"backgroundAssetVersionExternalBetaReleases","id":"external-1","attributes":{"state":"READY_FOR_BETA_SUBMISSION"}},` +
				`{"type":"backgroundAssetVersionInternalBetaReleases","id":"internal-1","attributes":{"state":"READY_FOR_TESTING"}}]`,
			wantHeaders: append(append([]string{}, base...), "Internal Beta", "External Beta", "App Store"),
			wantRows: [][]string{
				{"version-1", "1", "", "COMPLETE", "VISION_OS", "2026-12-16T23:02:44Z", "READY_FOR_TESTING", "READY_FOR_BETA_SUBMISSION", "PREPARE_FOR_SUBMISSION"},
				{"version-2", "1", "", "COMPLETE", "VISION_OS", "2026-12-16T23:02:44Z", "", "", ""},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resp := &BackgroundAssetVersionsResponse{Data: test.data}
			if test.included != "" {
				resp.Included = json.RawMessage(test.included)
			}
			headers, rows := backgroundAssetVersionsRows(resp)
			if !reflect.DeepEqual(headers, test.wantHeaders) {
				t.Fatalf("headers = %q, want %q", headers, test.wantHeaders)
			}
			if !reflect.DeepEqual(rows, test.wantRows) {
				t.Fatalf("rows = %q, want %q", rows, test.wantRows)
			}
		})
	}
}

func TestBackgroundAssetExternalBetaSubmissionResultUsesRegisteredRenderers(t *testing.T) {
	result := &BackgroundAssetExternalBetaSubmissionResult{
		VersionID:             "version-1",
		ExternalBetaReleaseID: "external-1",
		SubmissionID:          "submission-1",
		PreviousState:         "READY_FOR_BETA_SUBMISSION",
		State:                 "WAITING_FOR_REVIEW",
		Status:                "submitted",
	}
	ensureOutputRegistryPopulated()
	if !isRegistryTypeRegistered(typeForPtr[BackgroundAssetExternalBetaSubmissionResult]()) {
		t.Fatal("BackgroundAssetExternalBetaSubmissionResult is not registered with the output renderer")
	}
	for name, render := range map[string]func(any) error{"table": PrintTable, "markdown": PrintMarkdown} {
		output := captureStdout(t, func() error { return render(result) })
		for _, want := range []string{"version-1", "external-1", "submission-1", "READY_FOR_BETA_SUBMISSION", "WAITING_FOR_REVIEW", "submitted"} {
			if !strings.Contains(output, want) {
				t.Fatalf("%s output missing %q: %q", name, want, output)
			}
		}
	}
}
