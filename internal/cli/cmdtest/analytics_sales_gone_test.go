package cmdtest

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestAnalyticsSalesGoneNamesRetentionWindowsInJSON(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const detail = "Report is no longer available. Daily reports are available for 365 days, weekly reports for 52 weeks, monthly reports for 12 months, and yearly reports indefinitely."
	reg := asctest.NewRegistry(t)
	reg.Register(
		asctest.GET("/v1/salesReports", "filter[vendorNumber]=12345678", "filter[reportType]=SALES", "filter[reportSubType]=SUMMARY", "filter[frequency]=DAILY", "filter[reportDate]=2023-01-01", "filter[version]=1_0"),
		asctest.JSON(http.StatusGone, `{"errors":[{"status":"410","code":"GONE","title":"The requested resource is no longer available","detail":"`+detail+`"}]}`),
	)

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"--error-format", "json", "analytics", "sales",
		"--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2023-01-01",
		"--output", filepath.Join(t.TempDir(), "gone.tsv.gz"),
	)

	if code != 20 {
		t.Fatalf("exit code = %d, want 20 (stderr %q)", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	var got struct {
		Error struct {
			Type       string `json:"type"`
			Hint       string `json:"hint"`
			HTTPStatus int    `json:"http_status"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &got); err != nil {
		t.Fatalf("parse JSON error %q: %v", stderr, err)
	}
	if got.Error.HTTPStatus != http.StatusGone {
		t.Fatalf("http_status = %d, want 410", got.Error.HTTPStatus)
	}
	for _, want := range []string{"365 days", "52 weeks", "12 months", "--date"} {
		if !strings.Contains(got.Error.Hint, want) {
			t.Fatalf("hint %q does not mention %q", got.Error.Hint, want)
		}
	}
	if strings.Contains(got.Error.Hint, "before repeating any write") {
		t.Fatalf("hint %q is the generic write hint", got.Error.Hint)
	}
}
