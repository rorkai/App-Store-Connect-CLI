package asc

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestTablesLeaveUnsentAttributesBlank(t *testing.T) {
	screenshots := func(data []byte) ([][]string, error) {
		var resp AppScreenshotsResponse
		err := json.Unmarshal(data, &resp)
		_, rows := appScreenshotsRows(&resp)
		return rows, err
	}
	phasedRelease := func(data []byte) ([][]string, error) {
		var resp AppStoreVersionPhasedReleaseResponse
		err := json.Unmarshal(data, &resp)
		_, rows := appStoreVersionPhasedReleaseRows(&resp)
		return rows, err
	}
	tests := []struct {
		name string
		rows func([]byte) ([][]string, error)
		body string
		want []string
	}{
		{"size not requested", screenshots, `{"data":[{"type":"appScreenshots","id":"1","attributes":{"fileName":"a.png"}}]}`, []string{"1", "a.png", "", ""}},
		{"no attributes", screenshots, `{"data":[{"type":"appScreenshots","id":"1"}]}`, []string{"1", "", "", ""}},
		{"size zero", screenshots, `{"data":[{"type":"appScreenshots","id":"1","attributes":{"fileName":"a.png","fileSize":0}}]}`, []string{"1", "a.png", "0", ""}},
		{"complete release without a day", phasedRelease, `{"data":{"type":"appStoreVersionPhasedReleases","id":"1","attributes":{"phasedReleaseState":"COMPLETE","currentDayNumber":null}}}`, []string{"1", "COMPLETE", "", "", "", ""}},
		{"release on day zero", phasedRelease, `{"data":{"type":"appStoreVersionPhasedReleases","id":"1","attributes":{"phasedReleaseState":"INACTIVE","currentDayNumber":0,"totalPauseDuration":0}}}`, []string{"1", "INACTIVE", "", "0", "[----------] 0/7", "0"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rows, err := test.rows([]byte(test.body))
			if err != nil {
				t.Fatal(err)
			}
			if want := [][]string{test.want}; !reflect.DeepEqual(rows, want) {
				t.Fatalf("rows = %q, want %q", rows, want)
			}
		})
	}
}
