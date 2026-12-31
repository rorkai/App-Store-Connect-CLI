package appleads

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestPaginateAllPlatformGeoUsesPageSizeAndAggregates(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("geo", "search")
	if !ok {
		t.Fatal("missing geo search endpoint")
	}
	requests := []url.Values{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests = append(requests, req.URL.Query())
		switch req.URL.Query().Get("offset") {
		case "5":
			_, _ = w.Write([]byte(`{"result":[{"id":"geo-6"},{"id":"geo-7"}],"pagination":{"totalCount":9,"offset":5,"pageSize":2}}`))
		case "7":
			_, _ = w.Write([]byte(`{"result":[{"id":"geo-8"},{"id":"geo-9"}],"pagination":{"totalCount":9,"offset":7,"pageSize":2}}`))
		default:
			t.Errorf("unexpected offset %q", req.URL.Query().Get("offset"))
			http.Error(w, "unexpected offset", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	raw, err := client.PaginateAll(context.Background(), spec, nil, url.Values{"supplySource": {"APPSTORE"}, "query": {"San Francisco"}}, 5, 2, nil)
	if err != nil {
		t.Fatalf("PaginateAll() error: %v", err)
	}
	var got platformPaginatedEnvelope
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if len(got.Result) != 4 {
		t.Fatalf("result count = %d, want 4", len(got.Result))
	}
	if got.Pagination.TotalCount == nil || *got.Pagination.TotalCount != 9 {
		t.Fatalf("totalCount = %v, want 9", got.Pagination.TotalCount)
	}
	if got.Pagination.Offset != 5 || got.Pagination.PageSize != 2 {
		t.Fatalf("pagination = %+v, want offset 5 pageSize 2", got.Pagination)
	}
	if len(requests) != 2 {
		t.Fatalf("request count = %d, want 2", len(requests))
	}
	for index, wantOffset := range []string{"5", "7"} {
		if got := requests[index].Get("offset"); got != wantOffset {
			t.Errorf("request[%d] offset = %q, want %q", index, got, wantOffset)
		}
		if got := requests[index].Get("pageSize"); got != "2" {
			t.Errorf("request[%d] pageSize = %q, want 2", index, got)
		}
		if _, present := requests[index]["limit"]; present {
			t.Errorf("request[%d] unexpectedly set legacy limit: %v", index, requests[index])
		}
	}
}

func TestPaginateAllPlatformRefusesARepeatedPage(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("geo", "search")
	if !ok {
		t.Fatal("missing geo search endpoint")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("offset") == "4" {
			_, _ = w.Write([]byte(`{"result":[{"id":"geo-5"},{"id":"geo-6"}],"pagination":{"totalCount":6,"offset":4,"pageSize":2}}`))
			return
		}
		_, _ = w.Write([]byte(`{"result":[{"id":"geo-1"},{"id":"geo-2"}],"pagination":{"totalCount":6,"offset":0,"pageSize":2}}`))
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := client.PaginateAll(context.Background(), spec, nil, nil, 0, 2, nil); err == nil || !strings.Contains(err.Error(), "page at offset 2 repeats results") {
		t.Fatalf("PaginateAll() = %s, error %v; want the repeated page refused", raw, err)
	}
}

func TestPaginateAllPlatformGeoStopsOnEmptyPageWithoutTotalCount(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("geo", "search")
	if !ok {
		t.Fatal("missing geo search endpoint")
	}
	offsets := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		offset := req.URL.Query().Get("offset")
		offsets = append(offsets, offset)
		switch offset {
		case "0":
			_, _ = w.Write([]byte(`{"result":[{"id":"geo-1"},{"id":"geo-2"}],"pagination":{"offset":0,"pageSize":2}}`))
		case "2":
			_, _ = w.Write([]byte(`{"result":[],"pagination":{"offset":2,"pageSize":2}}`))
		default:
			t.Errorf("unexpected offset %q", offset)
			http.Error(w, "unexpected offset", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	raw, err := client.PaginateAll(context.Background(), spec, nil, url.Values{"supplySource": {"APPSTORE"}}, 0, 2, nil)
	if err != nil {
		t.Fatalf("PaginateAll() error: %v", err)
	}
	var got platformPaginatedEnvelope
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if len(got.Result) != 2 {
		t.Fatalf("result count = %d, want 2", len(got.Result))
	}
	if got.Pagination.TotalCount != nil {
		t.Fatalf("totalCount = %v, want omitted", got.Pagination.TotalCount)
	}
	if !reflect.DeepEqual(offsets, []string{"0", "2"}) {
		t.Fatalf("offsets = %v, want [0 2]", offsets)
	}
}

func TestPaginateAllPlatformGETCapsUnboundedPages(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("geo", "search")
	if !ok {
		t.Fatal("missing geo search endpoint")
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		_, _ = w.Write([]byte(`{"result":[{"id":"geo"}],"pagination":{"offset":` + req.URL.Query().Get("offset") + `,"pageSize":1}}`))
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	_, err = client.PaginateAll(context.Background(), spec, nil, url.Values{"supplySource": {"APPSTORE"}}, 0, 1, nil)
	if err == nil {
		t.Fatal("PaginateAll() unexpectedly succeeded for an unbounded result")
	}
	if got, want := requests, MaxPlatformPaginationPages; got != want {
		t.Fatalf("request count = %d, want %d", got, want)
	}
	for _, want := range []string{"1000-page safety limit", "narrow your query", "--offset"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestPaginateAllPlatformGETStopsWhenContextCanceled(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("geo", "search")
	if !ok {
		t.Fatal("missing geo search endpoint")
	}
	requests := 0
	ctx, cancel := context.WithCancel(context.Background())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		if requests != 1 {
			t.Errorf("request count = %d, want cancellation before a second request", requests)
		}
		_, _ = w.Write([]byte(`{"result":[{"id":"geo"}],"pagination":{"offset":0,"pageSize":1}}`))
		cancel()
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	_, err = client.PaginateAll(ctx, spec, nil, url.Values{"supplySource": {"APPSTORE"}}, 0, 1, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PaginateAll() error = %v, want context.Canceled", err)
	}
	if requests != 1 {
		t.Fatalf("request count = %d, want 1", requests)
	}
}

func TestPaginateAllPlatformChangeHistoryMergesNestedChanges(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("change-history", "view")
	if !ok {
		t.Fatal("missing change-history view endpoint")
	}
	var requests []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests = append(requests, req.URL.Query())
		switch req.URL.Query().Get("offset") {
		case "0":
			_, _ = w.Write([]byte(`{"dataType":"ChangeDetail","pagination":{"totalCount":3,"offset":0,"pageSize":2},"result":[{"detailId":"Campaign.1.txn","details":[{"transactionId":"txn","changes":[{"field":"name"},{"field":"status"}]}]}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"dataType":"ChangeDetail","pagination":{"totalCount":3,"offset":2,"pageSize":2},"result":[{"detailId":"Campaign.1.txn","details":[{"transactionId":"txn","changes":[{"field":"dailyBudget"}]}]}]}`))
		default:
			t.Fatalf("unexpected offset %q", req.URL.Query().Get("offset"))
		}
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	raw, err := client.PaginateAll(context.Background(), spec, map[string]string{"detailId": "Campaign.1.txn"}, nil, 0, 2, nil)
	if err != nil {
		t.Fatalf("PaginateAll() error: %v", err)
	}
	var got struct {
		DataType   string             `json:"dataType"`
		Pagination platformPageDetail `json:"pagination"`
		Result     []struct {
			DetailID string `json:"detailId"`
			Details  []struct {
				TransactionID string            `json:"transactionId"`
				Changes       []json.RawMessage `json:"changes"`
			} `json:"details"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if got.DataType != "ChangeDetail" || len(got.Result) != 1 || len(got.Result[0].Details) != 1 || len(got.Result[0].Details[0].Changes) != 3 {
		t.Fatalf("aggregated response = %+v", got)
	}
	if got.Pagination.TotalCount == nil || *got.Pagination.TotalCount != 3 || got.Pagination.Offset != 0 || got.Pagination.PageSize != 2 {
		t.Fatalf("pagination = %+v", got.Pagination)
	}
	if len(requests) != 2 {
		t.Fatalf("request count = %d, want 2", len(requests))
	}
	for index, wantOffset := range []string{"0", "2"} {
		if got := requests[index].Get("offset"); got != wantOffset {
			t.Errorf("request[%d] offset = %q, want %q", index, got, wantOffset)
		}
		if got := requests[index].Get("limit"); got != "2" {
			t.Errorf("request[%d] limit = %q, want 2", index, got)
		}
	}
}

func TestPaginateAllPlatformChangeHistoryRejectsNullResponse(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("change-history", "view")
	if !ok {
		t.Fatal("missing change-history view endpoint")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("null"))
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	if raw, err := client.PaginateAll(context.Background(), spec, map[string]string{"detailId": "Campaign.1.txn"}, nil, 0, 1, nil); err == nil || !strings.Contains(err.Error(), "response is null") {
		t.Fatalf("PaginateAll() = %s, error %v, want the null response refused", raw, err)
	}
}

func TestPaginateAllPlatformChangeHistoryKeepsDistinctDetailIDsSeparate(t *testing.T) {
	spec, ok := PlatformEndpointByCommandPath("change-history", "view")
	if !ok {
		t.Fatal("missing change-history view endpoint")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Query().Get("offset") {
		case "0":
			_, _ = w.Write([]byte(`{"dataType":"ChangeDetail","pagination":{"totalCount":3,"offset":0,"pageSize":1},"result":[{"detailId":"Campaign.1.txn","details":[{"transactionId":"txn-1","changes":[{"field":"name"}]}]}]}`))
		case "1":
			_, _ = w.Write([]byte(`{"dataType":"ChangeDetail","pagination":{"totalCount":3,"offset":1,"pageSize":1},"result":[{"detailId":"Campaign.2.txn","details":[{"transactionId":"txn-2","changes":[{"field":"status"}]}]}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"dataType":"ChangeDetail","pagination":{"totalCount":3,"offset":2,"pageSize":1},"result":[{"detailId":"Campaign.1.txn","details":[{"transactionId":"txn-1","changes":[{"field":"dailyBudget"}]}]}]}`))
		default:
			t.Fatalf("unexpected offset %q", req.URL.Query().Get("offset"))
		}
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	raw, err := client.PaginateAll(context.Background(), spec, map[string]string{"detailId": "Campaign.1.txn"}, nil, 0, 1, nil)
	if err != nil {
		t.Fatalf("PaginateAll() error: %v", err)
	}
	var got struct {
		Result []struct {
			DetailID string `json:"detailId"`
			Details  []struct {
				Changes []json.RawMessage `json:"changes"`
			} `json:"details"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if len(got.Result) != 2 {
		t.Fatalf("result count = %d, want 2: %+v", len(got.Result), got.Result)
	}
	if got.Result[0].DetailID != "Campaign.1.txn" || len(got.Result[0].Details[0].Changes) != 2 {
		t.Fatalf("result[0] = %+v, want Campaign.1.txn with 2 merged changes", got.Result[0])
	}
	if got.Result[1].DetailID != "Campaign.2.txn" || len(got.Result[1].Details[0].Changes) != 1 {
		t.Fatalf("result[1] = %+v, want Campaign.2.txn with 1 change", got.Result[1])
	}
}

func TestPaginateAllPlatformKeepsEmptyResultArray(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":[],"pagination":{"totalCount":0,"offset":0,"pageSize":20}}`))
	}))
	defer server.Close()
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "account"}, WithPlatformBaseURL(server.URL+"/v1/"))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	for _, test := range []struct {
		path   []string
		params map[string]string
		query  url.Values
	}{
		{path: []string{"geo", "search"}, query: url.Values{"supplySource": {"APPSTORE"}}},
		{path: []string{"change-history", "view"}, params: map[string]string{"detailId": "Campaign.1.txn"}},
	} {
		t.Run(test.path[0], func(t *testing.T) {
			spec, ok := PlatformEndpointByCommandPath(test.path...)
			if !ok {
				t.Fatalf("missing endpoint %v", test.path)
			}
			raw, err := client.PaginateAll(context.Background(), spec, test.params, test.query, 0, 20, nil)
			if err != nil {
				t.Fatalf("PaginateAll() error: %v", err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("Unmarshal() error: %v", err)
			}
			if string(got["result"]) != "[]" {
				t.Fatalf("result = %s, want []", got["result"])
			}
		})
	}
}
