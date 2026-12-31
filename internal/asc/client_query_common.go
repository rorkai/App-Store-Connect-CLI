package asc

import "net/url"

type listQuery struct {
	limit   int
	nextURL string
}

func buildListQuery(query *listQuery) string {
	values := url.Values{}
	addLimit(values, query.limit)
	return values.Encode()
}

// ViewOption sets the query of a read of one resource by ID.
type ViewOption func(*viewQuery)

type viewQuery struct {
	include []string
}

// WithViewInclude sets include.
func WithViewInclude(include []string) ViewOption {
	return func(q *viewQuery) {
		q.include = normalizeList(include)
	}
}

func buildViewQuery(query *viewQuery) string {
	values := url.Values{}
	addCSV(values, "include", query.include)
	return values.Encode()
}
