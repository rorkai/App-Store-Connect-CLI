package cmdtest

import (
	"encoding/json"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestCreativePlacementCreate(t *testing.T) {
	for _, kind := range []string{"PRODUCT_PAGE_HEADER_ASSET", "APP_STORE_SEARCH_RESULTS_ASSET"} {
		t.Run(kind, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			for range 3 {
				reg.Register(placementCreateRequest(kind), asctest.JSON(201, `{"data":{"id":"placement","type":"appAssetLibraryPlacements","attributes":{"state":"ACTIVE","future":null}}}`))
			}
			stdout, stderr, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", kind)
			var receipt map[string]any
			if err != nil || stderr != "" || json.Unmarshal([]byte(stdout), &receipt) != nil {
				t.Fatalf("failed %s %s %v", stdout, stderr, err)
			}
			if receipt["id"] != "placement" || receipt["created"] != true || receipt["state"] != "ACTIVE" || receipt["localizationId"] != "loc" || receipt["imageId"] != "image" || receipt["placementType"] != kind || receipt["placementGroup"] != "DEFAULT_PROFILE" {
				t.Fatalf("receipt=%v", receipt)
			}
			for _, output := range []string{"table", "markdown"} {
				stdout, stderr, err = runCreativePlacementsFor(t, reg, "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", kind, "--output", output)
				if err != nil || stderr != "" || !strings.Contains(stdout, kind) || !strings.Contains(stdout, "ACTIVE") {
					t.Fatalf("human receipt=%s %s %v", stdout, stderr, err)
				}
			}
			if got, want := len(reg.Requests()), 3; got != want {
				t.Fatalf("requests=%d, want %d successful create requests", got, want)
			}
		})
	}
}

func placementCreateRequest(kind string) asctest.Matcher {
	return asctest.POST("/v1/appAssetLibraryPlacements").JSONBody(`{"data":{"attributes":{"placementGroup":"DEFAULT_PROFILE","placementType":"` + kind + `"},"relationships":{"appStoreVersionLocalization":{"data":{"id":"loc","type":"appStoreVersionLocalizations"}},"image":{"data":{"id":"image","type":"appAssetLibraryImages"}}},"type":"appAssetLibraryPlacements"}}`)
}

// TestCreativePlacementCreateIfExistsSkipReturnsExistingPlacement covers a
// rerun whose media already fills the slot: Apple answers 409, and --if-exists
// skip reads the parent's placements back and reports the existing placement.
func TestCreativePlacementCreateIfExistsSkipReturnsExistingPlacement(t *testing.T) {
	tests := []struct {
		name, parentFlag, parentType, relationship, placementType, read string
		readQuery                                                       []string
		readBody                                                        string
	}{
		{
			name: "version localization", parentFlag: "--version-localization-id", parentType: "appStoreVersionLocalizations", relationship: "appStoreVersionLocalization", placementType: "PRODUCT_PAGE_HEADER_ASSET",
			read:      "/v1/appStoreVersionLocalizations/loc/placements",
			readQuery: []string{"filter[image]=image", "filter[placementGroup]=DEFAULT_PROFILE", "filter[placementType]=PRODUCT_PAGE_HEADER_ASSET", "include=image", "limit=200"},
			readBody:  `{"data":[{"type":"appAssetLibraryPlacements","id":"placement-existing","attributes":{"placementType":"PRODUCT_PAGE_HEADER_ASSET","placementGroup":"DEFAULT_PROFILE","state":"ACTIVE"},"relationships":{"image":{"data":{"type":"appAssetLibraryImages","id":"image"}}}}]}`,
		},
		{
			name: "retention message version", parentFlag: "--retention-message-version-id", parentType: "retentionMessageVersions", relationship: "retentionMessageVersion", placementType: "RETENTION_MESSAGE_ASSET",
			read:      "/v1/retentionMessageVersions/loc/placement",
			readQuery: []string{"include=image"},
			readBody:  `{"data":{"type":"appAssetLibraryPlacements","id":"placement-existing","attributes":{"placementType":"RETENTION_MESSAGE_ASSET","placementGroup":"DEFAULT_PROFILE","state":"ACTIVE"},"relationships":{"image":{"data":{"type":"appAssetLibraryImages","id":"image"}}}}}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.POST("/v1/appAssetLibraryPlacements").JSONBody(`{"data":{"attributes":{"placementGroup":"DEFAULT_PROFILE","placementType":"`+test.placementType+`"},"relationships":{"`+test.relationship+`":{"data":{"id":"loc","type":"`+test.parentType+`"}},"image":{"data":{"id":"image","type":"appAssetLibraryImages"}}},"type":"appAssetLibraryPlacements"}}`),
				asctest.JSON(409, placementGroupFull409))
			reg.Register(asctest.GET(test.read, test.readQuery...), asctest.JSON(200, test.readBody))

			stdout, stderr, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "create", test.parentFlag, "loc", "--image-id", "image", "--placement-type", test.placementType, "--if-exists", "skip")
			if err != nil {
				t.Fatalf("error = %v, stderr = %q", err, stderr)
			}
			var receipt map[string]any
			if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
				t.Fatalf("stdout = %q: %v", stdout, err)
			}
			if receipt["id"] != "placement-existing" || receipt["created"] != false || receipt["state"] != "ACTIVE" {
				t.Fatalf("receipt = %v, want the existing placement with created=false", receipt)
			}
			want := "placements create: image image is already placed as " + test.placementType + " in DEFAULT_PROFILE on loc as placement-existing; left unchanged (--if-exists skip)\n"
			if stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestCreativePlacementCreateRefusesFalseSuccess(t *testing.T) {
	reg := asctest.NewRegistry(t)
	for _, response := range []struct {
		status int
		body   string
	}{
		{403, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Denied"}]}`},
		{201, `{"data":{}}`},
	} {
		reg.Register(placementCreateRequest("PRODUCT_PAGE_HEADER_ASSET"), asctest.JSON(response.status, response.body))
		stdout, _, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET")
		if err == nil || stdout != "" {
			t.Fatalf("false create success status=%d output=%s error=%v", response.status, stdout, err)
		}
	}
}

func TestCreativePlacementWriteUsageBeforeAuth(t *testing.T) {
	for _, args := range [][]string{
		{"create"},
		{"create", "--version-localization-id", "loc", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
		{"create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "APP_SCREENSHOT"},
		{"create", "--version-localization-id", "../loc", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
		{"delete", "--id", "placement"},
		{"delete", "--confirm"},
		{"delete", "--id", "../placement", "--confirm"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			stdout, stderr, err := runCreativePlacementsFor(t, asctest.NewRegistry(t), append([]string{"asset-library", "placements"}, args...)...)
			if !isUsageClassError(err) || stdout != "" || stderr == "" {
				t.Fatalf("expected usage before auth: %s %s %v", stdout, stderr, err)
			}
		})
	}
}

// Read filter support does not establish creation support, so the wider list
// filter must not widen create or swap.
func TestCreativePlacementWritesRejectFilterOnlyTypes(t *testing.T) {
	for _, tc := range []struct{ parent, operation, kind string }{
		{"--version-localization-id", "create", "SEARCH_RESULTS_ADS_ASSET"},
		{"--event-localization-id", "create", "PRODUCT_PAGE_HEADER_ASSET"},
		{"--custom-page-localization-id", "create", "IMESSAGE_APP_SCREENSHOT"},
		{"--treatment-localization-id", "swap", "IMESSAGE_APP_SCREENSHOT"},
		{"--retention-message-version-id", "create", "PRODUCT_PAGE_HEADER_ASSET"},
	} {
		t.Run(tc.parent+" "+tc.operation, func(t *testing.T) {
			args := []string{"asset-library", "placements", tc.operation, tc.parent, "loc", "--image-id", "image", "--placement-type", tc.kind}
			stdout, stderr, err := runCreativePlacementsFor(t, asctest.NewRegistry(t), args...)
			if !isUsageClassError(err) || stdout != "" || !strings.Contains(stderr, "--placement-type must be one of") {
				t.Fatalf("expected placement type usage error: %s %s %v", stdout, stderr, err)
			}
		})
	}
}

func TestCreativePlacementWriteDiagnosticsBeforeClient(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		code      shared.DiagnosticCode
		parameter string
		message   string
	}{
		{
			name:    "missing parent",
			args:    []string{"create", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			code:    shared.DiagnosticRequiredInputMissing,
			message: "supply exactly one of --version-localization-id, --custom-page-localization-id, --event-localization-id, --treatment-localization-id, --retention-message-version-id",
		},
		{
			name:    "two parents",
			args:    []string{"create", "--version-localization-id", "loc", "--custom-page-localization-id", "page", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			code:    shared.DiagnosticConflictingInput,
			message: "supply exactly one of --version-localization-id,",
		},
		{
			name:      "retention requires image",
			args:      []string{"create", "--retention-message-version-id", "version", "--video-id", "video", "--placement-type", "RETENTION_MESSAGE_ASSET"},
			code:      shared.DiagnosticRequiredInputMissing,
			parameter: "--image-id",
			message:   "RETENTION_MESSAGE_ASSET requires --image-id",
		},
		{
			name:      "invalid localization",
			args:      []string{"create", "--version-localization-id", "../loc", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			code:      shared.DiagnosticInvalidInput,
			parameter: "--version-localization-id",
			message:   "--version-localization-id requires a resource ID",
		},
		{
			name:    "missing media",
			args:    []string{"create", "--version-localization-id", "loc", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			code:    shared.DiagnosticRequiredInputMissing,
			message: "supply exactly one of --image-id or --video-id",
		},
		{
			name:    "conflicting media",
			args:    []string{"create", "--version-localization-id", "loc", "--image-id", "image", "--video-id", "video", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			code:    shared.DiagnosticConflictingInput,
			message: "supply exactly one of --image-id or --video-id",
		},
		{
			name:      "invalid media",
			args:      []string{"create", "--version-localization-id", "loc", "--image-id", "../image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			code:      shared.DiagnosticInvalidInput,
			parameter: "--image-id",
			message:   "media ID must be a resource ID",
		},
		{
			name:      "missing placement type",
			args:      []string{"create", "--version-localization-id", "loc", "--image-id", "image"},
			code:      shared.DiagnosticRequiredInputMissing,
			parameter: "--placement-type",
			message:   "--placement-type must be one of",
		},
		{
			name:      "invalid placement type",
			args:      []string{"create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "NOT_A_PLACEMENT"},
			code:      shared.DiagnosticInvalidInput,
			parameter: "--placement-type",
			message:   "--placement-type must be one of",
		},
		{
			name:      "preview requires video",
			args:      []string{"create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "APP_PREVIEW", "--placement-group", "IPHONE_DUO_PROFILE"},
			code:      shared.DiagnosticRequiredInputMissing,
			parameter: "--video-id",
			message:   "APP_PREVIEW requires --video-id",
		},
		{
			name:      "screenshot requires image",
			args:      []string{"create", "--version-localization-id", "loc", "--video-id", "video", "--placement-type", "APP_SCREENSHOT", "--placement-group", "IPHONE_DUO_PROFILE"},
			code:      shared.DiagnosticRequiredInputMissing,
			parameter: "--image-id",
			message:   "screenshots require --image-id",
		},
		{
			name:      "missing native group",
			args:      []string{"create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "APP_SCREENSHOT"},
			code:      shared.DiagnosticRequiredInputMissing,
			parameter: "--placement-group",
			message:   "asc asset-library specs --placement-type APP_SCREENSHOT",
		},
		{
			name:      "invalid native group",
			args:      []string{"create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "APP_SCREENSHOT", "--placement-group", "DEFAULT_PROFILE"},
			code:      shared.DiagnosticInvalidInput,
			parameter: "--placement-group",
			message:   "screenshots/previews require a device --placement-group",
		},
		{
			name:      "invalid creative group",
			args:      []string{"create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--placement-group", "IPHONE_DUO_PROFILE"},
			code:      shared.DiagnosticInvalidInput,
			parameter: "--placement-group",
			message:   "creative assets require DEFAULT_PROFILE",
		},
		{
			name:      "invalid swap selector",
			args:      []string{"swap", "--version-localization-id", "loc", "--placement-id", "../old", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--confirm"},
			code:      shared.DiagnosticInvalidInput,
			parameter: "--placement-id",
			message:   "--placement-id requires a resource ID",
		},
		{
			name:    "list missing parent",
			args:    []string{"list"},
			code:    shared.DiagnosticRequiredInputMissing,
			message: "supply exactly one of --version-localization-id,",
		},
		{
			name:    "list two parents",
			args:    []string{"list", "--version-localization-id", "loc", "--custom-page-localization-id", "page"},
			code:    shared.DiagnosticConflictingInput,
			message: "supply exactly one of --version-localization-id,",
		},
		{
			name:    "list two assets",
			args:    []string{"list", "--image-id", "image", "--video-id", "video"},
			code:    shared.DiagnosticConflictingInput,
			message: "supply at most one of --image-id or --video-id",
		},
		{
			name:      "list retention with asset",
			args:      []string{"list", "--retention-message-version-id", "version", "--image-id", "image"},
			code:      shared.DiagnosticConflictingInput,
			parameter: "--image-id",
			message:   "--image-id cannot be combined with --retention-message-version-id",
		},
		{
			name:      "list invalid asset token",
			args:      []string{"list", "--version-localization-id", "loc", "--image-id", "image,,other"},
			code:      shared.DiagnosticInvalidInput,
			parameter: "--image-id",
			message:   "--image-id contains an empty or unsupported token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			stdout, stderr, err := runCreativePlacementsFor(t, reg, append([]string{"asset-library", "placements"}, tc.args...)...)
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitUsage {
				t.Fatalf("exit code=%d, want %d; err=%v", got, rootcmd.ExitUsage, err)
			}
			if stdout != "" || !strings.Contains(stderr, tc.message) {
				t.Fatalf("stdout=%q stderr=%q, want message containing %q", stdout, stderr, tc.message)
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok || diagnostic.Code != tc.code || diagnostic.Parameter != tc.parameter {
				t.Fatalf("diagnostic=%+v found=%t, want code=%q parameter=%q", diagnostic, ok, tc.code, tc.parameter)
			}
			if got := len(reg.Requests()); got != 0 {
				t.Fatalf("requests=%d, want zero before client creation", got)
			}
			if tc.name == "missing native group" {
				setupAuth(t)
				specs := asctest.NewRegistry(t)
				specs.Register(asctest.GET("/v1/appAssetLibraryRefData", "filter[placementTypes]=APP_SCREENSHOT"), asctest.JSON(200, `{"data":[]}`))
				if stdout, stderr, err := runAssetLibrary(t, stubClient(t, specs), "asset-library", "specs", "--placement-type", "APP_SCREENSHOT"); err != nil || stderr != "" || stdout == "" || len(specs.Requests()) != 1 {
					t.Fatalf("suggested specs command failed: stdout=%q stderr=%q err=%v requests=%d", stdout, stderr, err, len(specs.Requests()))
				}
			}
		})
	}
}

func TestCreativePlacementDeleteReceiptAndFailure(t *testing.T) {
	reg := asctest.NewRegistry(t)
	for range 3 {
		reg.Register(asctest.DELETE("/v1/appAssetLibraryPlacements/placement"), asctest.JSON(204, ""))
	}
	reg.Register(asctest.DELETE("/v1/appAssetLibraryPlacements/placement"),
		asctest.JSON(403, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Denied"}]}`))
	for _, output := range []string{"json", "table", "markdown"} {
		stdout, stderr, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "delete", "--id", "placement", "--confirm", "--output", output)
		if err != nil || stderr != "" || !strings.Contains(stdout, "placement") {
			t.Fatalf("output=%s %s %v", stdout, stderr, err)
		}
		if output == "json" {
			var receipt map[string]any
			if json.Unmarshal([]byte(stdout), &receipt) != nil || receipt["deleted"] != true {
				t.Fatalf("receipt=%s", stdout)
			}
		}
	}
	stdout, _, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "delete", "--id", "placement", "--confirm")
	if err == nil || stdout != "" {
		t.Fatalf("false success %s %v", stdout, err)
	}
}
