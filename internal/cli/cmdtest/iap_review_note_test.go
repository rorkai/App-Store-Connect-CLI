package cmdtest

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestIAPReviewNoteRequestAttributes(t *testing.T) {
	const note = "Unlock with the demo account in the review notes."

	createArgs := []string{"--app", "app-1", "--type", "CONSUMABLE", "--product-id", "com.example.pro"}
	createAttrs := map[string]any{
		"name":              "Pro",
		"productId":         "com.example.pro",
		"inAppPurchaseType": "CONSUMABLE",
	}
	withNote := func(attrs map[string]any) map[string]any {
		merged := map[string]any{"reviewNote": note}
		for key, value := range attrs {
			merged[key] = value
		}
		return merged
	}

	tests := []struct {
		name      string
		args      []string
		wantPath  string
		wantAttrs map[string]any
	}{
		{
			name:      "create sends note",
			args:      append(append([]string{"iap", "create", "--ref-name", "Pro"}, createArgs...), "--review-note", note),
			wantPath:  "/v2/inAppPurchases",
			wantAttrs: withNote(createAttrs),
		},
		{
			name:      "create omits note without flag",
			args:      append([]string{"iap", "create", "--ref-name", "Pro"}, createArgs...),
			wantPath:  "/v2/inAppPurchases",
			wantAttrs: createAttrs,
		},
		{
			name:      "update accepts note as sole flag",
			args:      []string{"iap", "update", "--id", "iap-1", "--review-note", note},
			wantPath:  "/v2/inAppPurchases/iap-1",
			wantAttrs: map[string]any{"reviewNote": note},
		},
		{
			name:      "update omits note without flag",
			args:      []string{"iap", "update", "--id", "iap-1", "--ref-name", "Pro"},
			wantPath:  "/v2/inAppPurchases/iap-1",
			wantAttrs: map[string]any{"name": "Pro"},
		},
		{
			name:      "setup sends note",
			args:      append(append([]string{"iap", "setup", "--no-verify", "--reference-name", "Pro"}, createArgs...), "--review-note", note),
			wantPath:  "/v2/inAppPurchases",
			wantAttrs: withNote(createAttrs),
		},
		{
			name:      "setup omits note without flag",
			args:      append([]string{"iap", "setup", "--no-verify", "--reference-name", "Pro"}, createArgs...),
			wantPath:  "/v2/inAppPurchases",
			wantAttrs: createAttrs,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			attrs, err := json.Marshal(test.wantAttrs)
			if err != nil {
				t.Fatalf("marshal attributes: %v", err)
			}
			matcher := asctest.POST(test.wantPath).JSONBody(`{"data":{"type":"inAppPurchases","attributes":` + string(attrs) + `,"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`)
			if test.wantPath != "/v2/inAppPurchases" {
				matcher = asctest.PATCH(test.wantPath).JSONBody(`{"data":{"type":"inAppPurchases","id":"iap-1","attributes":` + string(attrs) + `}}`)
			}
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(matcher, asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro"}}}`))
			if test.args[1] == "setup" {
				reg.Register(asctest.GET("/v1/apps/app-1/inAppPurchasesV2", "filter[productId]=com.example.pro", "fields[inAppPurchases]=name,productId,inAppPurchaseType,familySharable,reviewNote", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
				reg.Register(asctest.GET("/v2/inAppPurchases/iap-1/versions", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
				reg.Register(asctest.POST("/v1/inAppPurchaseVersions"), asctest.JSON(http.StatusCreated, `{"data":{"type":"inAppPurchaseVersions","id":"ver-1","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}}`))
			}

			if _, _, err := runCommand(t, test.args); err != nil {
				t.Fatalf("run error: %v", err)
			}
		})
	}
}

func TestProductReviewNoteOverByteLimitIsRefusedBeforeRequests(t *testing.T) {
	// 2,001 characters and 4,002 bytes: App Store Connect counts bytes here.
	note := strings.Repeat("é", 2001)
	product := []string{"--reference-name", "Pro", "--product-id", "com.example.pro", "--review-note", note}
	for _, args := range [][]string{
		{"iap", "create", "--app", "123456789", "--type", "CONSUMABLE", "--ref-name", "Pro", "--product-id", "com.example.pro", "--review-note", note},
		{"iap", "update", "--id", "9000000003", "--review-note", note},
		append([]string{"iap", "setup", "--app", "123456789", "--type", "CONSUMABLE"}, product...),
		append([]string{"subscriptions", "create", "--group-id", "123"}, product...),
		{"subscriptions", "update", "--id", "8000000001", "--review-note", note},
		append([]string{"subscriptions", "setup", "--group-id", "123", "--subscription-period", "ONE_MONTH"}, product...),
		{"catalog", "plan", "--app", "123456789", "--file", catalogFile(t, `{"inAppPurchases":[{"name":"Pro","productId":"com.example.pro","type":"CONSUMABLE","reviewNote":"`+note+`"}]}`)},
	} {
		t.Run(args[0]+" "+args[1], func(t *testing.T) {
			_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), args...)
			if code != cmd.ExitUsage || !strings.Contains(stderr, "4002 bytes") {
				t.Fatalf("exit=%d stderr=%q, want exit 2 naming 4002 bytes", code, stderr)
			}
		})
	}
}
