package search_test

import (
	"reflect"
	"sync"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/search"
)

var (
	searchPropOnce sync.Once
	searchPropCmds []*ffcli.Command
	searchPropIdx  *search.Index
)

func searchPropFixtures() ([]*ffcli.Command, *search.Index) {
	searchPropOnce.Do(func() {
		searchPropCmds = registry.NewCatalog("test").All()
		searchPropIdx = search.BuildIndex(searchPropCmds)
	})
	return searchPropCmds, searchPropIdx
}

func FuzzSearchCommandsMatchesIndex(f *testing.F) {
	f.Add("publish appstore", 10)
	f.Add("builds upload", 5)
	f.Add("İSTANBUL ſearch", 10)
	f.Add("review-info", 0)
	f.Add("subscriptions pricing equalize", 20)
	f.Add("asc --- !!!", 3)
	f.Add("", 10)

	f.Fuzz(func(t *testing.T, query string, rawLimit int) {
		limit := rawLimit % 25
		if limit < 0 {
			limit = -limit
		}
		cmds, idx := searchPropFixtures()
		gotStream := search.SearchCommands(cmds, query, limit)
		gotIndex := idx.Search(query, limit)
		if !reflect.DeepEqual(gotStream, gotIndex) {
			t.Fatalf("SearchCommands(%q, %d) diverged from BuildIndex.Search:\nstream: %+v\nindex:  %+v", query, limit, gotStream, gotIndex)
		}
	})
}
