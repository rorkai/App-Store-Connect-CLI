package storekit

import (
	"strconv"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func printOutput(d *shared.Deps, data any, format string, pretty bool, headers []string, rows [][]string) error {
	return d.PrintOutputRows(data, format, pretty, headers, rows)
}

func boolString(value bool) string { return strconv.FormatBool(value) }
