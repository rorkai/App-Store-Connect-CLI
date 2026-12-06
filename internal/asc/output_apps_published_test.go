package asc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAppsPublishedReportUsesCamelCaseJSONFields(t *testing.T) {
	report := AppsPublishedReport{
		AuditedAppCount:   2,
		PublishedAppCount: 1,
		Apps: []PublishedApp{{
			ID:                      "app-1",
			BundleID:                "com.example.app",
			AvailabilityID:          "availability-1",
			PublishedTerritoryCount: 3,
		}},
		Failures: []PublishedAppFailure{{ID: "app-2", Error: "request failed"}},
	}

	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	for _, want := range []string{"auditedAppCount", "publishedAppCount", "bundleId", "availabilityId", "publishedTerritoryCount", "failures"} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("JSON output missing camelCase field %q: %s", want, encoded)
		}
	}
}
