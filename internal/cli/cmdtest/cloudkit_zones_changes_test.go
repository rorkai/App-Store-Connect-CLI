package cmdtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func TestCloudKitZonesChangesFollowsTheChangeToken(t *testing.T) {
	setupCloudKitUserToken(t)
	fake := &ckUserFake{respond: func(c ckCall, n int) (int, string) {
		if c.method != http.MethodPost || c.path != ckUserDBPath+"PRIVATE/changes" {
			t.Errorf("request %s %s, want POST %sPRIVATE/changes", c.method, c.path, ckUserDBPath)
		}
		if n == 0 {
			if c.body != `{"resultsLimit":1}` {
				t.Errorf("first page body = %s, want no change token", c.body)
			}
			return http.StatusOK, `{"changeToken":"T1","moreComing":true,"zones":[{"type":"deleted","zoneName":"Old"}]}`
		}
		if c.body != `{"changeToken":"T1","resultsLimit":1}` {
			t.Errorf("second page body = %s, want change token T1", c.body)
		}
		return http.StatusOK, `{"changeToken":"T2","moreComing":false,"zones":[{"type":"existing","zoneName":"Notes","zone":{"atomic":false,"canonicalName":"_Notes:_owner:REGULAR_CUSTOM_ZONE","isDefaultZone":false,"ownerRecordName":"_owner","zoneName":"Notes","zoneType":"REGULAR_CUSTOM_ZONE"}}]}`
	}}
	stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "zones", "changes", "--limit", "1", "--paginate")...)
	if code != rootcmd.ExitSuccess || len(fake.calls) != 2 {
		t.Fatalf("exit %d, calls %+v, stderr %q", code, fake.calls, stderr)
	}
	var got struct {
		ChangeToken string `json:"changeToken"`
		Zones       []struct {
			Type     string `json:"type"`
			ZoneName string `json:"zoneName"`
		} `json:"zones"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", stdout, err)
	}
	if got.ChangeToken != "T2" || len(got.Zones) != 2 || got.Zones[0].ZoneName != "Old" || got.Zones[1].Type != "existing" {
		t.Fatalf("output = %+v, want both pages and the last token T2", got)
	}

	_, stderr, code = runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "zones", "changes", "--database", "public")...)
	if code != rootcmd.ExitUsage || !strings.Contains(stderr, "--database must be private or shared") {
		t.Fatalf("public database: exit %d, stderr %q", code, stderr)
	}
}
