package shared

import (
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestNextAppStoreVersionFrom(t *testing.T) {
	version := func(id, versionString, state string) asc.Resource[asc.AppStoreVersionAttributes] {
		return asc.Resource[asc.AppStoreVersionAttributes]{ID: id, Attributes: asc.AppStoreVersionAttributes{VersionString: versionString, AppVersionState: state}}
	}
	tests := []struct {
		name        string
		bump        string
		versions    []asc.Resource[asc.AppStoreVersionAttributes]
		wantHighest string
		wantNext    string
		wantID      string
	}{
		{
			name:        "numeric ordering puts 1.10 above 1.9",
			bump:        VersionBumpPatch,
			versions:    []asc.Resource[asc.AppStoreVersionAttributes]{version("a", "1.10", "READY_FOR_DISTRIBUTION"), version("b", "1.9.5", "REPLACED_WITH_NEW_VERSION")},
			wantHighest: "1.10",
			wantNext:    "1.10.1",
		},
		{
			name:        "three-part patch beats two-part base",
			bump:        VersionBumpMinor,
			versions:    []asc.Resource[asc.AppStoreVersionAttributes]{version("a", "2.0", "REPLACED_WITH_NEW_VERSION"), version("b", "2.0.1", "READY_FOR_DISTRIBUTION")},
			wantHighest: "2.0.1",
			wantNext:    "2.1.0",
		},
		{
			name:        "major bump keeps a two-part shape",
			bump:        VersionBumpMajor,
			versions:    []asc.Resource[asc.AppStoreVersionAttributes]{version("a", "3.4", "READY_FOR_DISTRIBUTION")},
			wantHighest: "3.4",
			wantNext:    "4.0",
		},
		{
			name:        "unreleased version is reported instead of a new one",
			bump:        VersionBumpPatch,
			versions:    []asc.Resource[asc.AppStoreVersionAttributes]{version("live", "1.2", "READY_FOR_DISTRIBUTION"), version("draft", "1.3", "PREPARE_FOR_SUBMISSION")},
			wantHighest: "1.3",
			wantNext:    "1.3",
			wantID:      "draft",
		},
		{
			name:     "no versions starts at 1.0.0",
			bump:     VersionBumpPatch,
			wantNext: "1.0.0",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := nextAppStoreVersionFrom("app", "IOS", test.bump, test.versions)
			if err != nil {
				t.Fatalf("nextAppStoreVersionFrom: %v", err)
			}
			highest := ""
			if result.CurrentHighest != nil {
				highest = *result.CurrentHighest
			}
			if highest != test.wantHighest || result.NextVersion != test.wantNext || result.Existing != (test.wantID != "") || result.ExistingVersionID != test.wantID {
				t.Fatalf("got highest=%q next=%q existing=%t id=%q, want highest=%q next=%q id=%q", highest, result.NextVersion, result.Existing, result.ExistingVersionID, test.wantHighest, test.wantNext, test.wantID)
			}
		})
	}
}
