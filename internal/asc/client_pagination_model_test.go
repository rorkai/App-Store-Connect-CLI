package asc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"testing"
)

// paginationModelNodes bounds the exhaustive link-graph check: every graph in
// which each of the nodes links to no page or to any node, including itself.
const paginationModelNodes = 4

// paginationModelSpellings are equivalent spellings of one continuation that
// App Store Connect may return: relative, same-host absolute, and reordered.
var paginationModelSpellings = []func(node int) string{
	func(node int) string { return fmt.Sprintf("/v1/apps/app-1/builds?cursor=%d&limit=200", node) },
	func(node int) string {
		return fmt.Sprintf("https://api.appstoreconnect.apple.com/v1/apps/app-1/builds?cursor=%d&limit=200", node)
	},
	func(node int) string { return fmt.Sprintf("/v1/apps/app-1/builds?limit=200&cursor=%d", node) },
}

type paginationModelGraph struct {
	next     []int // -1 ends pagination
	spelling int
}

func (g paginationModelGraph) page(node int) *BuildsResponse {
	page := &BuildsResponse{
		Data:     []Resource[BuildAttributes]{{Type: ResourceTypeBuilds, ID: fmt.Sprintf("build-%d", node)}},
		Included: json.RawMessage(fmt.Sprintf(`[{"type":"apps","id":"shared"},{"type":"apps","id":"app-%d"}]`, node)),
	}
	if target := g.next[node]; target >= 0 {
		page.Links.Next = paginationModelSpellings[(g.spelling+node)%len(paginationModelSpellings)](target)
	}
	return page
}

// expectedWalk is the specification: starting from page 0, follow next links,
// fetch each continuation at most once, and stop with a repeated-URL error the
// first time a continuation would be fetched again.
func (g paginationModelGraph) expectedWalk() (nodes []int, repeated bool) {
	nodes = []int{0}
	fetched := map[int]bool{}
	for current := 0; g.next[current] >= 0; {
		target := g.next[current]
		if fetched[target] {
			return nodes, true
		}
		fetched[target] = true
		nodes = append(nodes, target)
		current = target
	}
	return nodes, false
}

func allPaginationModelGraphs() []paginationModelGraph {
	var graphs []paginationModelGraph
	next := make([]int, paginationModelNodes)
	var build func(int)
	build = func(position int) {
		if position == len(next) {
			for spelling := range paginationModelSpellings {
				graphs = append(graphs, paginationModelGraph{next: slices.Clone(next), spelling: spelling})
			}
			return
		}
		for target := -1; target < paginationModelNodes; target++ {
			next[position] = target
			build(position + 1)
		}
	}
	build(0)
	return graphs
}

// paginationModelFetcher serves graph pages by cursor and fails the test, rather
// than hanging, if the paginator fetches more pages than the graph has nodes.
func paginationModelFetcher(g paginationModelGraph, fetched *[]int) PaginateFunc {
	return func(_ context.Context, nextURL string) (PaginatedResponse, error) {
		parsed, err := url.Parse(nextURL)
		if err != nil {
			return nil, err
		}
		node, err := strconv.Atoi(parsed.Query().Get("cursor"))
		if err != nil {
			return nil, err
		}
		*fetched = append(*fetched, node)
		if len(*fetched) > paginationModelNodes {
			return nil, fmt.Errorf("paginator fetched %v for graph %v without terminating", *fetched, g.next)
		}
		return g.page(node), nil
	}
}

func buildIDs(nodes []int) []string {
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, fmt.Sprintf("build-%d", node))
	}
	return ids
}

func TestPaginateAllFollowsEveryLinkGraphExactlyOnce(t *testing.T) {
	for _, g := range allPaginationModelGraphs() {
		wantNodes, wantRepeated := g.expectedWalk()
		var fetched []int
		result, err := PaginateAll(context.Background(), g.page(0), paginationModelFetcher(g, &fetched))

		if wantRepeated != errors.Is(err, ErrRepeatedPaginationURL) || (!wantRepeated && err != nil) {
			t.Fatalf("graph %v spelling %d: error = %v, want repeated=%t", g.next, g.spelling, err, wantRepeated)
		}
		if !slices.Equal(fetched, wantNodes[1:]) {
			t.Fatalf("graph %v spelling %d: fetched %v, want %v", g.next, g.spelling, fetched, wantNodes[1:])
		}
		builds, ok := result.(*BuildsResponse)
		if !ok {
			t.Fatalf("graph %v spelling %d: result = %T, want *BuildsResponse", g.next, g.spelling, result)
		}
		gotIDs := make([]string, 0, len(builds.Data))
		for _, build := range builds.Data {
			gotIDs = append(gotIDs, build.ID)
		}
		if !slices.Equal(gotIDs, buildIDs(wantNodes)) {
			t.Fatalf("graph %v spelling %d: data %v, want %v", g.next, g.spelling, gotIDs, buildIDs(wantNodes))
		}

		wantIncluded := []string{"shared"}
		for _, node := range wantNodes {
			if id := fmt.Sprintf("app-%d", node); !slices.Contains(wantIncluded, id) {
				wantIncluded = append(wantIncluded, id)
			}
		}
		var included []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(builds.Included, &included); err != nil {
			t.Fatalf("graph %v spelling %d: decode included: %v", g.next, g.spelling, err)
		}
		gotIncluded := make([]string, 0, len(included))
		for _, item := range included {
			gotIncluded = append(gotIncluded, item.ID)
		}
		if !slices.Equal(gotIncluded, wantIncluded) {
			t.Fatalf("graph %v spelling %d: included %v, want %v", g.next, g.spelling, gotIncluded, wantIncluded)
		}
		if !wantRepeated && builds.Links.Next != "" {
			t.Fatalf("graph %v spelling %d: aggregated links.next = %q, want empty", g.next, g.spelling, builds.Links.Next)
		}
	}
}

func TestPaginateEachFollowsEveryLinkGraphExactlyOnce(t *testing.T) {
	for _, g := range allPaginationModelGraphs() {
		wantNodes, wantRepeated := g.expectedWalk()
		var fetched []int
		var consumed []string
		err := PaginateEach(context.Background(), g.page(0), paginationModelFetcher(g, &fetched), func(page PaginatedResponse) error {
			consumed = append(consumed, page.(*BuildsResponse).Data[0].ID)
			return nil
		})

		if wantRepeated != errors.Is(err, ErrRepeatedPaginationURL) || (!wantRepeated && err != nil) {
			t.Fatalf("graph %v spelling %d: error = %v, want repeated=%t", g.next, g.spelling, err, wantRepeated)
		}
		if !slices.Equal(fetched, wantNodes[1:]) {
			t.Fatalf("graph %v spelling %d: fetched %v, want %v", g.next, g.spelling, fetched, wantNodes[1:])
		}
		if !slices.Equal(consumed, buildIDs(wantNodes)) {
			t.Fatalf("graph %v spelling %d: consumed %v, want %v", g.next, g.spelling, consumed, buildIDs(wantNodes))
		}
	}
}
