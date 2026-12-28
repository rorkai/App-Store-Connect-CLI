package cmdtest

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestAccountStatusJSON(t *testing.T) {
	for _, tc := range []struct {
		name        string
		brokerURL   string
		brokerToken string
		want        []string
		reject      []string
	}{
		{
			name: "own web session",
			want: []string{"asc web agreements status", "asc web business agreements list"},
		},
		{
			// Whether a broker lends the agreement pages is the broker's
			// policy, so the check gives the hand-off for a broker that does
			// not and the commands for one that does, without claiming either.
			name:        "lent web session",
			brokerURL:   "https://broker.example.com",
			brokerToken: "broker-token",
			want:        []string{"may not lend", "Account Holder", "https://appstoreconnect.apple.com/business", "https://developer.apple.com/account", "Program License Agreement", "`asc web agreements status`", "`asc web business agreements list`"},
			reject:      []string{"can't read"},
		},
		{
			// A half-set broker config fails every web command, so the check
			// names both variables instead of a broker policy.
			name:        "broker token without a URL",
			brokerToken: "broker-token",
			want:        []string{"incomplete", "ASC_WEB_BROKER_URL", "ASC_WEB_BROKER_TOKEN"},
			reject:      []string{"broker-token", "Account Holder", "may not lend"},
		},
		{
			name:      "broker URL without a token",
			brokerURL: "https://broker.example.com",
			want:      []string{"incomplete", "ASC_WEB_BROKER_URL", "ASC_WEB_BROKER_TOKEN"},
			reject:    []string{"Account Holder", "may not lend"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agreementsMessage := runAccountStatusAgreementsCheck(t, tc.brokerURL, tc.brokerToken)
			for _, want := range tc.want {
				if !strings.Contains(agreementsMessage, want) {
					t.Fatalf("expected agreements check to name %q, got %q", want, agreementsMessage)
				}
			}
			for _, reject := range tc.reject {
				if strings.Contains(agreementsMessage, reject) {
					t.Fatalf("expected agreements check not to name %q, got %q", reject, agreementsMessage)
				}
			}
		})
	}
}

func runAccountStatusAgreementsCheck(t *testing.T, brokerURL, brokerToken string) string {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_WEB_BROKER_URL", brokerURL)
	t.Setenv("ASC_WEB_BROKER_TOKEN", brokerToken)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "limit=1"), asctest.JSON(http.StatusOK, `{
			"data":[
				{"type":"apps","id":"app-1","attributes":{"name":"My App","bundleId":"com.example.myapp","sku":"sku"}}
			],
			"links":{"next":""}
		}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "account", "status")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}

	summary, ok := payload["summary"].(map[string]any)
	if !ok {
		t.Fatalf("expected summary object, got %T", payload["summary"])
	}
	if summary["health"] == "" {
		t.Fatalf("expected summary.health, got %v", summary)
	}

	checks, ok := payload["checks"].([]any)
	if !ok || len(checks) == 0 {
		t.Fatalf("expected checks array, got %T %v", payload["checks"], payload["checks"])
	}

	foundAPICheck := false
	agreementsMessage := ""
	for _, item := range checks {
		check, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if check["name"] == "api_access" {
			foundAPICheck = true
		}
		if check["name"] == "agreements" {
			agreementsMessage, _ = check["message"].(string)
		}
	}
	if !foundAPICheck {
		t.Fatalf("expected api_access check in %v", checks)
	}
	return agreementsMessage
}

func TestAccountStatusForbidden(t *testing.T) {
	const agreement = `{"errors":[{"status":"403","code":"FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED","title":"A required agreement is missing or has expired","detail":"This request requires an in-effect agreement that has not been signed or has expired."}]}`
	tests := []struct {
		name        string
		appID       string
		request     asctest.Matcher
		body        string
		wantStatus  string
		wantHealth  string
		wantMessage string
	}{
		{"role", "", asctest.GET("/v1/apps", "limit=1"), `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"permission denied"}]}`, "warn", "yellow", ""},
		{"agreement", "", asctest.GET("/v1/apps", "limit=1"), agreement, "fail", "red", "An Account Holder must accept it"},
		{"agreement with an app", "123", asctest.GET("/v1/apps/123"), agreement, "fail", "red", "An Account Holder must accept it"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", test.appID)

			reg := asctest.NewRegistry(t)
			reg.Register(test.request, asctest.JSON(http.StatusForbidden, test.body))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "account", "status")
			if err != nil || stderr != "" {
				t.Fatalf("run error: %v, stderr %q", err, stderr)
			}
			var payload struct {
				Summary struct {
					Health     string `json:"health"`
					NextAction string `json:"nextAction"`
				} `json:"summary"`
				Checks []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"checks"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
			}
			var apiStatus string
			for _, check := range payload.Checks {
				if check.Name == "api_access" {
					apiStatus = check.Status
				}
			}
			if apiStatus != test.wantStatus {
				t.Errorf("api_access status = %q, want %q", apiStatus, test.wantStatus)
			}
			if payload.Summary.Health != test.wantHealth || !strings.Contains(payload.Summary.NextAction, test.wantMessage) {
				t.Errorf("summary = %+v, want %s and %q", payload.Summary, test.wantHealth, test.wantMessage)
			}
		})
	}
}

func TestAccountStatusTableOutput(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "limit=1"), asctest.JSON(http.StatusOK, `{
			"data":[
				{"type":"apps","id":"app-1","attributes":{"name":"My App","bundleId":"com.example.myapp","sku":"sku"}}
			],
			"links":{"next":""}
		}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "account", "status", "--output", "table")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, "SUMMARY") || !strings.Contains(stdout, "CHECKS") {
		t.Fatalf("expected summary/checks sections in table output, got %q", stdout)
	}
}
