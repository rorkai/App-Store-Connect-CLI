package registry

import (
	"reflect"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/search"
)

func TestSearchCommandsMatchesIndex(t *testing.T) {
	commands := NewCatalog("test").All()
	idx := search.BuildIndex(commands)
	for _, tc := range []struct {
		query string
		limit int
	}{
		{"upload build", 10},
		{"external testers", 10},
		{"cert profiles", 10},
		{"certificates", 1},
		{"certificate", 50},
		{"profiles", 10},
		{"profile", 10},
		{"categories", 10},
		{"category", 10},
		{"apps", 10},
		{"builds upload", 10},
		{"asc builds upload", 10},
		{"  ASC\t  builds\nUPLOAD  ", 10},
		{"build-localizations", 10},
		{"beta-testers", 10},
		{"app-id", 50},
		{"submit app for review", 10},
		{"testflight submit for review", 10},
		{"release status", 10},
		{"auth token", 10},
		{"create subscription offer code", 10},
		{"iap price schedule", 10},
		{"ship", 10},
		{"provisioning", 10},
		{"ipa", 1},
		{"testflght", 50},
		{"subscrption", 50},
		{"certficate", 50},
		{"screensht", 50},
		{"zqxvjk", 10},
		{"", 0},
		{"asc", 10},
		{"privacy", -1},
	} {
		t.Run(tc.query, func(t *testing.T) {
			got, want := search.SearchCommands(commands, tc.query, tc.limit), idx.Search(tc.query, tc.limit)
			if !reflect.DeepEqual(got, want) {
				for i := range min(len(got.Results), len(want.Results)) {
					if !reflect.DeepEqual(got.Results[i], want.Results[i]) {
						t.Fatalf("result %d:\nstreamed %+v\nindexed  %+v", i, got.Results[i], want.Results[i])
					}
				}
				t.Fatalf("streamed query %q, count %d, results nil %t, indexed query %q, count %d, results nil %t",
					got.Query, got.Count, got.Results == nil, want.Query, want.Count, want.Results == nil)
			}
		})
	}
}

// Include document collection and ranking over the real catalog, while excluding
// command factory construction shared by both versions of the ranker.
func BenchmarkSearchCommandsPerformance(b *testing.B) {
	commands := NewCatalog("benchmark").All()
	for _, query := range []string{"upload build", "external testers", "cert profiles"} {
		b.Run(query, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = search.SearchCommands(commands, query, 10)
			}
		})
	}
}
