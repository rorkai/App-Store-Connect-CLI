package shared

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// ResolvedPriceRow represents the currently effective price for a territory.
type ResolvedPriceRow struct {
	Territory     string `json:"territory"`
	PlanType      string `json:"planType,omitempty"`
	PriceID       string `json:"priceId"`
	PricePointID  string `json:"pricePointId"`
	CustomerPrice string `json:"customerPrice,omitempty"`
	Currency      string `json:"currency,omitempty"`
	Proceeds      string `json:"proceeds,omitempty"`
	ProceedsYear2 string `json:"proceedsYear2,omitempty"`
	StartDate     string `json:"startDate,omitempty"`
	EndDate       string `json:"endDate,omitempty"`
	Manual        *bool  `json:"manual,omitempty"`
	Preserved     *bool  `json:"preserved,omitempty"`
}

// ResolvedPricesResult is the command-local response envelope for --resolved pricing.
type ResolvedPricesResult struct {
	Prices []ResolvedPriceRow `json:"prices"`
	// Unreadable lists the IDs of current prices that are left out of Prices.
	Unreadable []string `json:"-"`
	// Scheduled counts the prices that start after the resolved date, and
	// FirstScheduled is the earliest of their start dates.
	Scheduled      int    `json:"-"`
	FirstScheduled string `json:"-"`
}

// AddScheduled records a price that starts on startDate, after the resolved date.
func (r *ResolvedPricesResult) AddScheduled(startDate string) {
	r.Scheduled++
	if startDate = strings.TrimSpace(startDate); r.FirstScheduled == "" || startDate < r.FirstScheduled {
		r.FirstScheduled = startDate
	}
}

// UnreadablePricesError names prices in an App Store Connect response whose
// territory, price point or amount could not be read.
type UnreadablePricesError struct{ IDs []string }

func (e *UnreadablePricesError) Error() string {
	const maxNamed = 5
	quoted := make([]string, 0, maxNamed)
	for _, id := range e.IDs[:min(len(e.IDs), maxNamed)] {
		quoted = append(quoted, fmt.Sprintf("%q", id))
	}
	message := "could not read price " + strings.Join(quoted, ", ")
	if more := len(e.IDs) - maxNamed; more > 0 {
		message += fmt.Sprintf(" and %d more", more)
	}
	return message
}

// SortResolvedPrices orders prices deterministically for stable output.
func SortResolvedPrices(rows []ResolvedPriceRow) {
	sort.Slice(rows, func(i, j int) bool {
		left := rows[i]
		right := rows[j]
		if left.Territory != right.Territory {
			return left.Territory < right.Territory
		}
		if left.PlanType != right.PlanType {
			return left.PlanType < right.PlanType
		}
		if left.StartDate != right.StartDate {
			return left.StartDate < right.StartDate
		}
		if left.PriceID != right.PriceID {
			return left.PriceID < right.PriceID
		}
		return left.PricePointID < right.PricePointID
	})
}

func printResolvedPricesTo(out, errOut io.Writer, result *ResolvedPricesResult, format string, pretty bool) error {
	if result != nil && len(result.Unreadable) > 0 {
		fmt.Fprintf(errOut, "Warning: %v; the list may be incomplete\n", &UnreadablePricesError{IDs: result.Unreadable})
	}
	return printOutputWithRenderersTo(
		out,
		errOut,
		result,
		format,
		pretty,
		func() error { return printResolvedPricesTable(out, result, false) },
		func() error { return printResolvedPricesTable(out, result, true) },
	)
}

func printResolvedPricesTable(w io.Writer, result *ResolvedPricesResult, markdown bool) error {
	if result == nil {
		return fmt.Errorf("resolved prices result is nil")
	}

	rows := make([]ResolvedPriceRow, len(result.Prices))
	copy(rows, result.Prices)
	SortResolvedPrices(rows)

	headers := []string{
		"Territory",
		"Plan Type",
		"Price ID",
		"Price Point ID",
		"Customer Price",
		"Currency",
		"Proceeds",
		"Proceeds Y2",
		"Start Date",
		"End Date",
		"Manual",
		"Preserved",
	}

	values := make([][]string, 0, len(rows))
	for _, row := range rows {
		values = append(values, []string{
			row.Territory,
			row.PlanType,
			row.PriceID,
			row.PricePointID,
			row.CustomerPrice,
			row.Currency,
			row.Proceeds,
			row.ProceedsYear2,
			row.StartDate,
			row.EndDate,
			optionalBoolString(row.Manual),
			optionalBoolString(row.Preserved),
		})
	}

	if markdown {
		asc.RenderMarkdownTo(w, headers, values)
		return nil
	}

	asc.RenderTableTo(w, headers, values)
	return nil
}

func optionalBoolString(value *bool) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%t", *value))
}
