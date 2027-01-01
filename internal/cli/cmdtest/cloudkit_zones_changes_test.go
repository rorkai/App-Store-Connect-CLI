package cmdtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// A feed that Apple says goes on, without a new token, must not pass as complete.
func TestCloudKitChangesPaginateFailsWithoutANewToken(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		// tokens are the change tokens of the answers, in order.
		tokens []string
	}{
		{name: "records repeat the sync token", args: []string{"cloudkit", "records", "changes", "--zone", "Notes"}, tokens: []string{"T1"}},
		{name: "records without a token", args: []string{"cloudkit", "records", "changes", "--zone", "Notes"}, tokens: []string{""}},
		{name: "zones cycle", args: []string{"cloudkit", "zones", "changes"}, tokens: []string{"T2", "T3", "T2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitUserToken(t)
			fake := &ckUserFake{respond: func(_ ckCall, n int) (int, string) {
				if n >= len(tc.tokens) {
					t.Errorf("unexpected request %d", n+1)
					return http.StatusOK, `{"moreComing":false}`
				}
				return http.StatusOK, `{"changeToken":"` + tc.tokens[n] + `","moreComing":true}`
			}}
			stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs(append(tc.args, "--sync-token", "T1", "--paginate")...)...)
			if code != rootcmd.ExitError || stdout != "" || !strings.Contains(stderr, "more changes") {
				t.Fatalf("exit %d, stdout %q, stderr %q; want an error instead of a partial result", code, stdout, stderr)
			}
		})
	}
}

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
