package asc

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Cells must show what Apple reported and stay blank for what it left out.
func TestTableCellsMatchReportedValues(t *testing.T) {
	for _, test := range []struct {
		name   string
		target any
		body   string
		want   [][]string
	}{
		{
			"failed video next to a complete asset", &AppPreviewsResponse{},
			`{"data":[{"id":"p-1","attributes":{"fileName":"a.mov","fileSize":4,"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"FAILED"}}}]}`,
			[][]string{{"p-1", "a.mov", "4", "", "FAILED"}},
		},
		{
			"failed video in a preview set", &AppPreviewListResult{},
			`{"sets":[{"set":{"id":"set-1"},"previews":[{"id":"p-1","attributes":{"fileName":"a.mov","fileSize":4,"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"FAILED"}}}]}]}`,
			[][]string{{"set-1", "", "p-1", "a.mov", "4", "", "FAILED"}},
		},
		{
			"beta group fields", &BetaGroupsResponse{},
			`{"data":[{"id":"bare"},{"id":"sparse","attributes":{"name":"Team"}},{"id":"full","attributes":{"name":"Team","isInternalGroup":false,"publicLinkEnabled":true}}]}`,
			[][]string{{"bare", "", "", "", ""}, {"sparse", "Team", "", "", ""}, {"full", "Team", "false", "true", ""}},
		},
		{
			"review submission items", &ReviewSubmissionsResponse{},
			`{"data":[{"id":"links","relationships":{"items":{"links":{}}}},{"id":"total","relationships":{"items":{"data":[{"type":"reviewSubmissionItems","id":"i-1"}],"meta":{"paging":{"total":2,"limit":1}}}}},{"id":"none","relationships":{"items":{"data":[]}}}]}`,
			[][]string{{"links", "", "", "", "", ""}, {"total", "", "", "", "", "2"}, {"none", "", "", "", "", "0"}},
		},
		{
			"review without a rating", &ReviewsResponse{},
			`{"data":[{"id":"r-1","attributes":{"title":"Slow"}}]}`,
			[][]string{{"", "", "", "Slow"}},
		},
		{
			"screenshot sizes", &AppScreenshotsResponse{},
			`{"data":[{"id":"bare"},{"id":"sparse","attributes":{"fileName":"a.png"}},{"id":"zero","attributes":{"fileName":"a.png","fileSize":0}}]}`,
			[][]string{{"bare", "", "", ""}, {"sparse", "a.png", "", ""}, {"zero", "a.png", "0", ""}},
		},
		{
			"complete phased release without a day", &AppStoreVersionPhasedReleaseResponse{},
			`{"data":{"id":"r-1","attributes":{"phasedReleaseState":"COMPLETE","currentDayNumber":null}}}`,
			[][]string{{"r-1", "COMPLETE", "", "", "", ""}},
		},
		{
			"phased release on day zero", &AppStoreVersionPhasedReleaseResponse{},
			`{"data":{"id":"r-1","attributes":{"phasedReleaseState":"INACTIVE","currentDayNumber":0,"totalPauseDuration":0}}}`,
			[][]string{{"r-1", "INACTIVE", "", "0", "[----------] 0/7", "0"}},
		},
		{"unset linkage", &RetentionMessageLinkageResponse{}, `{"data":null}`, nil},
		{
			"build that did not expire", &BuildExpireAllResult{},
			`{"builds":[{"id":"b-1"}],"failures":[{"id":"b-2","error":"forbidden"}]}`,
			[][]string{{"b-1", "", "", "0", "expired"}, {"b-2", "forbidden"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(test.body), test.target); err != nil {
				t.Fatal(err)
			}
			var got [][]string
			if err := renderByRegistry(test.target, func(_ []string, rows [][]string) { got = append(got, rows...) }); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("rows = %q, want %q", got, test.want)
			}
		})
	}
}
