package storekit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

var externalPurchaseReportStatuses = []string{"LINE_ITEM", "NO_LINE_ITEM", "UNRECOGNIZED_TOKEN", "DUPLICATE_TOKEN"}

func externalPurchaseCommand(d *shared.Deps) *ffcli.Command {
	return groupCommand(d, "external-purchase", "Send and read External Purchase Server API reports.",
		`Report external purchase tokens and their transactions with Apple's External
Purchase Server API. Requests use the same In-App Purchase API key and
--environment as other storekit commands; use sandbox only for sandbox tokens.

Examples:
  asc storekit external-purchase send-report --file ./report.json --environment production --confirm
  asc storekit external-purchase view-report --request-id 11111111-2222-4333-8444-555555555555 --environment production`,
		externalPurchaseSendReportCommand(d),
		externalPurchaseViewReportCommand(d),
	)
}

func externalPurchaseSendReportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit external-purchase send-report", flag.ExitOnError)
	file := fs.String("file", "", "Path to an ExternalPurchaseReport JSON object")
	flags := bindServerWriteFlags(d, fs)
	return documentedLeafCommand(d, "send-report", "asc storekit external-purchase send-report --file PATH --environment ENV --confirm [flags]", "Send an external purchase report for one token.",
		`Send an ExternalPurchaseReport for one external purchase token. The file
holds Apple's report object: requestIdentifier (a new UUID per report),
externalPurchaseId, status (LINE_ITEM, NO_LINE_ITEM, UNRECOGNIZED_TOKEN, or
DUPLICATE_TOKEN), and lineItems for LINE_ITEM reports only. The CLI checks
those fields and sends the object unchanged.

If Apple rejects the report, fix the listed errors and resend the full report
with the same requestIdentifier. Requires --confirm.

Examples:
  asc storekit external-purchase send-report --file ./report.json --environment production --confirm
  asc storekit external-purchase send-report --file ./sandbox-report.json --environment sandbox --confirm`, fs, func(ctx context.Context, args []string) error {
			var report json.RawMessage
			if err := flags.validate(d, func() (err error) {
				if report, err = readExternalPurchaseReport(*file); err != nil {
					return d.UsageError(err.Error())
				}
				return nil
			}, requiredFlag{"--file", *file}); err != nil {
				return err
			}
			raw, err := serverRequest(ctx, d, fs.Name(), flags.common, func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return c.SendExternalPurchaseReport(ctx, report)
			})
			if err != nil {
				return err
			}
			return printServerResponse(d, raw, serverReadFlags{common: flags.common, output: flags.output}, externalPurchaseSendTable)
		})
}

func externalPurchaseViewReportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit external-purchase view-report", flag.ExitOnError)
	id := fs.String("request-id", "", "requestIdentifier UUID of a report Apple accepted")
	flags := bindServerReadFlags(d, fs, false)
	return documentedLeafCommand(d, "view-report", "asc storekit external-purchase view-report --request-id UUID --environment ENV [flags]", "Get an external purchase report Apple accepted.",
		`Get a report that Apple accepted, by the requestIdentifier you sent it with.

Examples:
  asc storekit external-purchase view-report --request-id 11111111-2222-4333-8444-555555555555 --environment production`, fs, func(ctx context.Context, args []string) error {
			if err := validateServerRead(d, flags, requiredFlag{"--request-id", *id}); err != nil {
				return err
			}
			requestID, err := parseUUIDFlag(d, "--request-id", *id)
			if err != nil {
				return err
			}
			raw, err := serverRequest(ctx, d, fs.Name(), flags.common, func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return c.GetExternalPurchaseReport(ctx, requestID)
			})
			if err != nil {
				return err
			}
			return printServerResponse(d, raw, flags, externalPurchaseReportTable)
		})
}

func readExternalPurchaseReport(path string) (json.RawMessage, error) {
	file, err := os.Open(strings.TrimSpace(path))
	if err != nil {
		return nil, fmt.Errorf("--file: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("--file must contain a valid JSON object: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("--file must contain exactly one JSON object")
	}
	var report struct {
		RequestIdentifier  string           `json:"requestIdentifier"`
		ExternalPurchaseID string           `json:"externalPurchaseId"`
		Status             string           `json:"status"`
		LineItems          *json.RawMessage `json:"lineItems"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("--file must contain a valid ExternalPurchaseReport object: %w", err)
	}
	if _, err := uuid.Parse(report.RequestIdentifier); err != nil || len(report.RequestIdentifier) != 36 {
		return nil, fmt.Errorf("--file: requestIdentifier must be a UUID")
	}
	if strings.TrimSpace(report.ExternalPurchaseID) == "" {
		return nil, fmt.Errorf("--file: externalPurchaseId is required")
	}
	if !slices.Contains(externalPurchaseReportStatuses, report.Status) {
		return nil, fmt.Errorf("--file: status must be one of: %s", strings.Join(externalPurchaseReportStatuses, ", "))
	}
	if report.Status == "LINE_ITEM" {
		var items []json.RawMessage
		if report.LineItems == nil || json.Unmarshal(*report.LineItems, &items) != nil || len(items) == 0 {
			return nil, fmt.Errorf("--file: LINE_ITEM reports require a non-empty lineItems array")
		}
	} else if report.LineItems != nil && !bytes.Equal(bytes.TrimSpace(*report.LineItems), []byte("null")) {
		return nil, fmt.Errorf("--file: lineItems is allowed only with status LINE_ITEM")
	}
	return raw, nil
}

func externalPurchaseSendTable(raw json.RawMessage) ([]string, [][]string, error) {
	var response struct {
		RequestIdentifier string `json:"requestIdentifier"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, nil, fmt.Errorf("decode StoreKit response: %w", err)
	}
	return []string{"Request Identifier"}, [][]string{{response.RequestIdentifier}}, nil
}

func externalPurchaseReportTable(raw json.RawMessage) ([]string, [][]string, error) {
	var response struct {
		Report struct {
			RequestIdentifier  string            `json:"requestIdentifier"`
			ExternalPurchaseID string            `json:"externalPurchaseId"`
			Status             string            `json:"status"`
			LineItems          []json.RawMessage `json:"lineItems"`
		} `json:"report"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, nil, fmt.Errorf("decode StoreKit response: %w", err)
	}
	report := response.Report
	return []string{"Request Identifier", "External Purchase ID", "Status", "Line Items"},
		[][]string{{report.RequestIdentifier, report.ExternalPurchaseID, report.Status, strconv.Itoa(len(report.LineItems))}}, nil
}
