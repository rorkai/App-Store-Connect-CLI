package appleads

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

type platformPageDetail struct {
	TotalCount *int `json:"totalCount,omitempty"`
	Offset     int  `json:"offset"`
	PageSize   int  `json:"pageSize"`
}

type platformPaginatedEnvelope struct {
	Result     []json.RawMessage  `json:"result"`
	Pagination platformPageDetail `json:"pagination"`
}

// MaxPlatformPaginationPages bounds how many pages any Apple Ads paginator
// fetches for a single logical query. Servers that keep returning full pages
// without a total count would otherwise loop forever.
const MaxPlatformPaginationPages = 1000

// PaginateAll fetches all pages for an offset-paginated endpoint.
func (c *Client) PaginateAll(ctx context.Context, spec EndpointSpec, pathParams map[string]string, query url.Values, startOffset, pageSize int, body json.RawMessage) (RawResponse, error) {
	if spec.Name == "platform-get-change-history-detail" {
		return c.paginatePlatformChangeHistoryDetail(ctx, spec, pathParams, query, startOffset, pageSize, body)
	}
	return c.paginatePlatformGET(ctx, spec, pathParams, query, startOffset, pageSize, body)
}

func (c *Client) paginatePlatformChangeHistoryDetail(ctx context.Context, spec EndpointSpec, pathParams map[string]string, query url.Values, startOffset, pageSize int, body json.RawMessage) (RawResponse, error) {
	if spec.Method != "GET" || len(body) != 0 {
		return nil, fmt.Errorf("platform API v1 change-history pagination requires a bodyless GET endpoint")
	}
	if pageSize <= 0 {
		pageSize = 100
	}
	offset := max(0, startOffset)
	var output map[string]json.RawMessage
	acc := newChangeHistoryAccumulator()
	var total *int
	for pages := 0; ; pages++ {
		if pages >= MaxPlatformPaginationPages {
			return nil, fmt.Errorf("platform API v1 pagination exceeded the %d-page safety limit; narrow your query or use --offset to continue from a smaller result set", MaxPlatformPaginationPages)
		}
		pageQuery := cloneValues(query)
		pageQuery.Set("limit", strconv.Itoa(pageSize))
		pageQuery.Set("offset", strconv.Itoa(offset))
		raw, err := c.Do(ctx, spec, pathParams, pageQuery, body)
		if err != nil {
			return nil, err
		}
		var page platformPaginatedEnvelope
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("parse paginated change-history response: %w", err)
		}
		if output == nil {
			var document map[string]json.RawMessage
			if err := json.Unmarshal(raw, &document); err != nil {
				return nil, fmt.Errorf("parse paginated change-history response: %w", err)
			}
			if document == nil {
				return nil, fmt.Errorf("parse paginated change-history response: expected JSON object")
			}
			output = document
		}
		changesOnPage, err := acc.addPage(page.Result)
		if err != nil {
			return nil, err
		}
		if page.Pagination.TotalCount != nil {
			value := *page.Pagination.TotalCount
			total = &value
		}
		if changesOnPage == 0 {
			break
		}
		step := page.Pagination.PageSize
		if step <= 0 {
			step = changesOnPage
		}
		nextOffset := page.Pagination.Offset + step
		if total != nil && nextOffset >= *total {
			break
		}
		if total == nil && changesOnPage < step {
			break
		}
		if nextOffset <= offset {
			nextOffset = offset + changesOnPage
		}
		offset = nextOffset
	}
	resultJSON, err := acc.marshalResults()
	if err != nil {
		return nil, err
	}
	paginationJSON, err := json.Marshal(platformPageDetail{
		TotalCount: total,
		Offset:     max(0, startOffset),
		PageSize:   pageSize,
	})
	if err != nil {
		return nil, err
	}
	output["result"] = resultJSON
	output["pagination"] = paginationJSON
	data, err := json.Marshal(output)
	if err != nil {
		return nil, err
	}
	return RawResponse(data), nil
}

type aggregatedChangeHistoryResult struct {
	fields  map[string]json.RawMessage
	details []*aggregatedChangeHistoryDetail
}

type aggregatedChangeHistoryDetail struct {
	fields  map[string]json.RawMessage
	changes []json.RawMessage
}

type changeHistoryAccumulator struct {
	results    []*aggregatedChangeHistoryResult
	byDetailID map[string]int
}

func newChangeHistoryAccumulator() *changeHistoryAccumulator {
	return &changeHistoryAccumulator{
		results:    []*aggregatedChangeHistoryResult{},
		byDetailID: make(map[string]int),
	}
}

func (a *changeHistoryAccumulator) addPage(rawResults []json.RawMessage) (int, error) {
	baseLen := len(a.results)
	changesOnPage := 0
	for srcIndex, rawResult := range rawResults {
		resultObj, err := rawObject(rawResult, "change-history result")
		if err != nil {
			return 0, err
		}
		var rawDetails []json.RawMessage
		if err := json.Unmarshal(resultObj["details"], &rawDetails); err != nil {
			return 0, fmt.Errorf("parse change-history details: %w", err)
		}
		var parsedDetails []*aggregatedChangeHistoryDetail
		if rawDetails != nil {
			parsedDetails = make([]*aggregatedChangeHistoryDetail, 0, len(rawDetails))
		}
		for _, rawDetail := range rawDetails {
			detailObj, err := rawObject(rawDetail, "change-history activity detail")
			if err != nil {
				return 0, err
			}
			var rawChanges []json.RawMessage
			if err := json.Unmarshal(detailObj["changes"], &rawChanges); err != nil {
				return 0, fmt.Errorf("parse change-history changes: %w", err)
			}
			changesOnPage += len(rawChanges)
			parsedDetails = append(parsedDetails, &aggregatedChangeHistoryDetail{
				fields:  detailObj,
				changes: rawChanges,
			})
		}

		detailID := rawString(resultObj["detailId"])
		targetIdx := -1
		if detailID != "" {
			if idx, ok := a.byDetailID[detailID]; ok {
				targetIdx = idx
			}
		} else if srcIndex < baseLen {
			targetIdx = srcIndex
		}

		if targetIdx < 0 {
			entry := &aggregatedChangeHistoryResult{
				fields:  resultObj,
				details: parsedDetails,
			}
			if detailID != "" {
				a.byDetailID[detailID] = len(a.results)
			}
			a.results = append(a.results, entry)
			continue
		}

		dst := a.results[targetIdx]
		if dst.details == nil && parsedDetails != nil {
			dst.details = []*aggregatedChangeHistoryDetail{}
		}
		for detailIndex, srcDetail := range parsedDetails {
			if detailIndex >= len(dst.details) {
				dst.details = append(dst.details, srcDetail)
				continue
			}
			dstDetail := dst.details[detailIndex]
			if dstDetail.changes == nil && srcDetail.changes != nil {
				dstDetail.changes = []json.RawMessage{}
			}
			dstDetail.changes = append(dstDetail.changes, srcDetail.changes...)
		}
	}
	return changesOnPage, nil
}

func (a *changeHistoryAccumulator) marshalResults() (json.RawMessage, error) {
	marshaledResults := make([]json.RawMessage, 0, len(a.results))
	for _, res := range a.results {
		var detailsJSON json.RawMessage
		if res.details == nil {
			detailsJSON = json.RawMessage("null")
		} else {
			marshaledDetails := make([]json.RawMessage, 0, len(res.details))
			for _, detail := range res.details {
				changesJSON, err := json.Marshal(detail.changes)
				if err != nil {
					return nil, err
				}
				detail.fields["changes"] = changesJSON
				marshaledDetail, err := json.Marshal(detail.fields)
				if err != nil {
					return nil, err
				}
				marshaledDetails = append(marshaledDetails, marshaledDetail)
			}
			var err error
			detailsJSON, err = json.Marshal(marshaledDetails)
			if err != nil {
				return nil, err
			}
		}
		res.fields["details"] = detailsJSON
		marshaledResult, err := json.Marshal(res.fields)
		if err != nil {
			return nil, err
		}
		marshaledResults = append(marshaledResults, marshaledResult)
	}
	return json.Marshal(marshaledResults)
}

func rawObject(raw json.RawMessage, label string) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, fmt.Errorf("parse %s: %w", label, err)
	}
	if object == nil {
		return nil, fmt.Errorf("parse %s: expected JSON object", label)
	}
	return object, nil
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func (c *Client) paginatePlatformGET(ctx context.Context, spec EndpointSpec, pathParams map[string]string, query url.Values, startOffset, pageSize int, body json.RawMessage) (RawResponse, error) {
	if spec.Method != "GET" || len(body) != 0 {
		return nil, fmt.Errorf("platform API v1 body pagination is not supported by the GET offset paginator")
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	offset := max(0, startOffset)
	pageSizeParam := platformPageSizeParam(spec)
	var aggregated []json.RawMessage
	var total *int
	pages := 0
	for {
		if pages >= MaxPlatformPaginationPages {
			return nil, fmt.Errorf("platform API v1 pagination exceeded the %d-page safety limit; narrow your query or use --offset to continue from a smaller result set", MaxPlatformPaginationPages)
		}
		pages++
		pageQuery := cloneValues(query)
		pageQuery.Set(pageSizeParam, strconv.Itoa(pageSize))
		pageQuery.Set("offset", strconv.Itoa(offset))
		raw, err := c.Do(ctx, spec, pathParams, pageQuery, body)
		if err != nil {
			return nil, err
		}
		var page platformPaginatedEnvelope
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("parse paginated response: %w", err)
		}
		aggregated = append(aggregated, page.Result...)
		if page.Pagination.TotalCount != nil {
			value := *page.Pagination.TotalCount
			total = &value
		}
		if len(page.Result) == 0 {
			break
		}
		step := page.Pagination.PageSize
		if step <= 0 {
			step = len(page.Result)
		}
		nextOffset := page.Pagination.Offset + step
		if total != nil && nextOffset >= *total {
			break
		}
		if total == nil && len(page.Result) < step {
			break
		}
		if nextOffset <= offset {
			nextOffset = offset + len(page.Result)
		}
		offset = nextOffset
	}

	out := platformPaginatedEnvelope{
		Result: aggregated,
		Pagination: platformPageDetail{
			TotalCount: total,
			Offset:     max(0, startOffset),
			PageSize:   pageSize,
		},
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return RawResponse(data), nil
}

// platformPageSizeParam returns the query parameter used to control the page
// size for a Platform API v1 GET endpoint. Most endpoints use limit, while
// geo search follows the service's pageSize spelling.
func platformPageSizeParam(spec EndpointSpec) string {
	for _, param := range spec.QueryParams {
		if param.Name == "pageSize" {
			return "pageSize"
		}
	}
	return "limit"
}

// MaxPageLimit returns the endpoint-specific maximum page size.
func MaxPageLimit(spec EndpointSpec) int {
	for _, param := range spec.QueryParams {
		if param.Name == "limit" && param.Max > 0 {
			return param.Max
		}
	}
	return 0
}

func cloneValues(values url.Values) url.Values {
	cloned := url.Values{}
	for key, items := range values {
		for _, item := range items {
			cloned.Add(key, item)
		}
	}
	return cloned
}
