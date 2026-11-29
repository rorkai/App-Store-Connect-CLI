package cmdtest

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSavedPlanJSONRecoveryBeforeWrites(t *testing.T) {
	dir := t.TempDir()
	privatePath := filepath.Join(dir, "private-plan.json")
	manifest := catalogFile(t, `{"inAppPurchases":[{"productId":"fixture.product","name":"Fixture","type":"CONSUMABLE"}]}`)
	for _, tc := range []struct {
		name string
		args []string
		hint string
	}{
		{
			"catalog plan",
			[]string{"catalog", "apply", "--app", "123456789", "--file", manifest, "--plan", privatePath},
			"asc catalog plan --app APP_ID --file MANIFEST --out NEW_PLAN",
		},
		{
			"metadata plan",
			[]string{"metadata", "status", "--review-dir", dir},
			"asc metadata plan --app APP_ID --version VERSION --dir METADATA_DIR --review-dir REVIEW_DIR",
		},
		{
			"signing plan",
			[]string{"signing", "reconcile", "apply", "--plan", privatePath, "--confirm"},
			"asc signing reconcile plan --archive-path ARCHIVE --devices-file DEVICES_FILE",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			out, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, tc.args...)...)
			checkSavedPlanJSONRecovery(t, out, stderr, code, tc.hint, dir)
			if len(reg.Requests()) != 0 {
				t.Fatalf("plan refusal made requests: %v", reg.Requests())
			}
		})
	}
}

func checkSavedPlanJSONRecovery(t *testing.T, out, stderr string, code int, want, private string) {
	t.Helper()
	var response struct {
		Error struct {
			Type string `json:"type"`
			Hint string `json:"hint"`
		} `json:"error"`
	}
	if code != cmd.ExitUsage || out != "" {
		t.Fatalf("expected an empty usage refusal, got exit %d, stdout %q and stderr %q", code, out, stderr)
	}
	if err := json.Unmarshal([]byte(stderr), &response); err != nil {
		t.Fatalf("decode JSON error: %v, stderr: %s", err, stderr)
	}
	if response.Error.Type != "usage_error" || !strings.Contains(response.Error.Hint, want) || strings.Contains(stderr, private) {
		t.Fatalf("expected safe plan recovery %q, got %s", want, stderr)
	}
}
