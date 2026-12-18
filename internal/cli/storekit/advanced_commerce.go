package storekit

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

var advancedCommerceRefundReasons = []string{"UNINTENDED_PURCHASE", "FULFILLMENT_ISSUE", "UNSATISFIED_WITH_PURCHASE", "LEGAL", "OTHER", "MODIFY_ITEMS_REFUND", "SIMULATE_REFUND_DECLINE"}

func advancedCommerceCommand(d *shared.Deps) *ffcli.Command {
	return groupCommand(d, "advanced-commerce", "Manage Advanced Commerce API subscriptions and refunds.",
		`Manage purchases made through Apple's Advanced Commerce API from your server.

Access requires Apple's approval for the Advanced Commerce API. Requests use
the same In-App Purchase API key and --environment as other storekit commands.

Examples:
  asc storekit advanced-commerce bundle-items --transaction-id 2000000000000001 --environment sandbox
  asc storekit advanced-commerce cancel --transaction-id 2000000000000001 --request-reference-id UUID --environment production --confirm
  asc storekit advanced-commerce revoke --transaction-id 2000000000000001 --refund-type PRORATED --refund-reason FULFILLMENT_ISSUE --refund-risking-preference true --request-reference-id UUID --environment production --confirm
  asc storekit advanced-commerce refund --transaction-id 2000000000000001 --sku GOLD_TIER_1M --refund-type FULL --refund-reason LEGAL --revoke true --request-reference-id UUID --environment production --confirm`,
		advancedCommerceBundleItemsCommand(d),
		advancedCommerceCancelCommand(d),
		advancedCommerceRevokeCommand(d),
		advancedCommerceRefundCommand(d),
	)
}

func advancedCommerceBundleItemsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit advanced-commerce bundle-items", flag.ExitOnError)
	id := fs.String("transaction-id", "", "Transaction ID of the bundle")
	flags := bindServerReadFlags(d, fs, false)
	return documentedLeafCommand(d, "bundle-items", "asc storekit advanced-commerce bundle-items --transaction-id ID --environment ENV [flags]", "Get the items of an Advanced Commerce bundle.",
		`Get the SKUs of a bundle transaction, its bundle items, and whether it can be unbundled.

Examples:
  asc storekit advanced-commerce bundle-items --transaction-id 2000000000000001 --environment sandbox`, fs, func(ctx context.Context, args []string) error {
			if err := validateServerRead(d, flags, requiredFlag{"--transaction-id", *id}); err != nil {
				return err
			}
			raw, err := serverRequest(ctx, d, fs.Name(), flags.common, func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return c.GetAdvancedCommerceBundleItems(ctx, *id)
			})
			if err != nil {
				return err
			}
			return printServerResponse(d, raw, flags, bundleItemsTable)
		})
}

func advancedCommerceCancelCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit advanced-commerce cancel", flag.ExitOnError)
	id := fs.String("transaction-id", "", "Transaction ID of the auto-renewable subscription")
	flags := bindAdvancedCommerceWriteFlags(d, fs)
	return documentedLeafCommand(d, "cancel", "asc storekit advanced-commerce cancel --transaction-id ID --request-reference-id UUID --environment ENV --confirm [flags]", "Turn off automatic renewal of a subscription.",
		`Turn off automatic renewal. The customer keeps access until the end of the
current period; use revoke to end access immediately. Requires --confirm.

`+advancedCommerceRetryHelp+`

Examples:
  asc storekit advanced-commerce cancel --transaction-id 2000000000000001 --request-reference-id 11111111-2222-4333-8444-555555555555 --storefront USA --environment production --confirm`, fs, func(ctx context.Context, args []string) error {
			var request storekitapi.AdvancedCommerceCancelRequest
			if err := flags.validate(d, func() (err error) {
				request.RequestInfo, request.Storefront, err = flags.requestInfo(d)
				return err
			}, requiredFlag{"--transaction-id", *id}); err != nil {
				return err
			}
			return flags.send(ctx, d, fs.Name(), func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return c.CancelAdvancedCommerceSubscription(ctx, *id, request)
			})
		})
}

func advancedCommerceRevokeCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit advanced-commerce revoke", flag.ExitOnError)
	id := fs.String("transaction-id", "", "Transaction ID of the auto-renewable subscription")
	refundType := fs.String("refund-type", "", "Required: FULL or PRORATED")
	reason := fs.String("refund-reason", "", "Required: "+strings.Join(advancedCommerceRefundReasons, ", "))
	var risking shared.OptionalBool
	fs.Var(&risking, "refund-risking-preference", "Required: true to let Apple request consumption data before deciding the refund")
	seats := fs.Int("revoke-seat-quantity", 0, "Unclaimed seats to revoke from a multiseat purchase; omit to revoke the entire subscription")
	flags := bindAdvancedCommerceWriteFlags(d, fs)
	return documentedLeafCommand(d, "revoke", "asc storekit advanced-commerce revoke --transaction-id ID --refund-type TYPE --refund-reason REASON --refund-risking-preference BOOL --request-reference-id UUID --environment ENV --confirm [flags]", "Revoke a subscription immediately with a refund.",
		`End a subscription and all its items immediately with a full or prorated
refund, or revoke unclaimed seats of a multiseat purchase with
--revoke-seat-quantity. Revocation cannot be undone. Requires --confirm.

`+advancedCommerceRetryHelp+`

Examples:
  asc storekit advanced-commerce revoke --transaction-id 2000000000000001 --refund-type FULL --refund-reason FULFILLMENT_ISSUE --refund-risking-preference true --request-reference-id 11111111-2222-4333-8444-555555555555 --environment production --confirm
  asc storekit advanced-commerce revoke --transaction-id 2000000000000001 --refund-type PRORATED --refund-reason OTHER --refund-risking-preference false --revoke-seat-quantity 2 --request-reference-id 11111111-2222-4333-8444-555555555555 --environment sandbox --confirm`, fs, func(ctx context.Context, args []string) error {
			request := storekitapi.AdvancedCommerceRevokeRequest{RefundType: upperFlag(*refundType), RefundReason: upperFlag(*reason)}
			if err := flags.validate(d, func() (err error) {
				if err := validateEnumFlag(d, "--refund-type", request.RefundType, []string{"FULL", "PRORATED"}); err != nil {
					return err
				}
				if err := flags.validateRefundReason(d, request.RefundReason); err != nil {
					return err
				}
				if !risking.IsSet() {
					return d.RequiredFlagError("--refund-risking-preference", "--refund-risking-preference is required")
				}
				request.RefundRiskingPreference = risking.Value()
				if shared.FlagProvided(fs, "revoke-seat-quantity") {
					if *seats < 1 {
						return d.InvalidUsageError("--revoke-seat-quantity must be at least 1")
					}
					if *seats > math.MaxInt32 {
						return d.InvalidUsageError("--revoke-seat-quantity must be at most 2147483647")
					}
					request.RevokeSeatQuantity = seats
				}
				request.RequestInfo, request.Storefront, err = flags.requestInfo(d)
				return err
			}, requiredFlag{"--transaction-id", *id}, requiredFlag{"--refund-type", *refundType}, requiredFlag{"--refund-reason", *reason}); err != nil {
				return err
			}
			return flags.send(ctx, d, fs.Name(), func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return c.RevokeAdvancedCommerceSubscription(ctx, *id, request)
			})
		})
}

func advancedCommerceRefundCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit advanced-commerce refund", flag.ExitOnError)
	id := fs.String("transaction-id", "", "Transaction ID of the one-time charge or subscription transaction")
	sku := fs.String("sku", "", "Required: SKU of the item to refund (max 128 characters)")
	refundType := fs.String("refund-type", "", "Required: FULL, PRORATED, or CUSTOM")
	reason := fs.String("refund-reason", "", "Required: "+strings.Join(advancedCommerceRefundReasons, ", "))
	var revoke, risking shared.OptionalBool
	fs.Var(&revoke, "revoke", "Required: true to also revoke the customer's entitlement to the item")
	fs.Var(&risking, "refund-risking-preference", "Optional: true to let Apple request consumption data before deciding the refund")
	amount := fs.Int64("refund-amount", 0, "Refund amount in milliunits of the currency; required for CUSTOM and allowed only with it")
	currency := fs.String("currency", "", "Optional three-letter ISO 4217 currency code of the refund amount")
	flags := bindAdvancedCommerceWriteFlags(d, fs)
	return documentedLeafCommand(d, "refund", "asc storekit advanced-commerce refund --transaction-id ID --sku SKU --refund-type TYPE --refund-reason REASON --revoke BOOL --request-reference-id UUID --environment ENV --confirm [flags]", "Request a refund for an Advanced Commerce transaction.",
		`Request a refund for a one-time charge or subscription transaction. Apple
decides the outcome. PRORATED applies only to the latest transaction. For a
CUSTOM refund, pass --refund-amount in milliunits (12990 is 12.99). Requires --confirm.

`+advancedCommerceRetryHelp+`

Examples:
  asc storekit advanced-commerce refund --transaction-id 2000000000000001 --sku GOLD_TIER_1M --refund-type FULL --refund-reason UNSATISFIED_WITH_PURCHASE --revoke true --request-reference-id 11111111-2222-4333-8444-555555555555 --environment production --confirm
  asc storekit advanced-commerce refund --transaction-id 2000000000000001 --sku GOLD_TIER_1M --refund-type CUSTOM --refund-amount 4990 --currency USD --refund-reason OTHER --revoke false --request-reference-id 11111111-2222-4333-8444-555555555555 --environment sandbox --confirm`, fs, func(ctx context.Context, args []string) error {
			request := storekitapi.AdvancedCommerceRefundRequest{
				Currency:   upperFlag(*currency),
				RefundItem: storekitapi.AdvancedCommerceRefundItem{SKU: strings.TrimSpace(*sku), RefundType: upperFlag(*refundType), RefundReason: upperFlag(*reason)},
			}
			if err := flags.validate(d, func() (err error) {
				if utf8.RuneCountInString(request.RefundItem.SKU) > 128 {
					return d.InvalidUsageError("--sku must be at most 128 characters")
				}
				if err := validateEnumFlag(d, "--refund-type", request.RefundItem.RefundType, []string{"FULL", "PRORATED", "CUSTOM"}); err != nil {
					return err
				}
				if err := flags.validateRefundReason(d, request.RefundItem.RefundReason); err != nil {
					return err
				}
				if !revoke.IsSet() {
					return d.RequiredFlagError("--revoke", "--revoke is required")
				}
				request.RefundItem.Revoke = revoke.Value()
				if risking.IsSet() {
					value := risking.Value()
					request.RefundRiskingPreference = &value
				}
				custom := request.RefundItem.RefundType == "CUSTOM"
				if !custom && shared.FlagProvided(fs, "refund-amount") {
					return shared.WithDiagnostic(d.InvalidUsageError("--refund-amount is required for --refund-type CUSTOM and allowed only with it"), shared.DiagnosticConflictingInput, "--refund-amount")
				}
				if custom && !shared.FlagProvided(fs, "refund-amount") {
					return d.MissingUsageError("--refund-amount is required for --refund-type CUSTOM and allowed only with it")
				}
				if custom {
					if *amount < 0 {
						return d.InvalidUsageError("--refund-amount must not be negative")
					}
					request.RefundItem.RefundAmount = amount
				}
				if shared.FlagProvided(fs, "currency") && !isThreeUpperLetters(request.Currency) {
					return d.InvalidUsageError("--currency must be a three-letter ISO 4217 code")
				}
				request.RequestInfo, request.Storefront, err = flags.requestInfo(d)
				return err
			}, requiredFlag{"--transaction-id", *id}, requiredFlag{"--sku", *sku}, requiredFlag{"--refund-type", *refundType}, requiredFlag{"--refund-reason", *reason}); err != nil {
				return err
			}
			return flags.send(ctx, d, fs.Name(), func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return c.RequestAdvancedCommerceRefund(ctx, *id, request)
			})
		})
}

const advancedCommerceRetryHelp = `Pass a new --request-reference-id UUID for each request. Reuse the same value
only to retry a request with an uncertain outcome. Pass --consistency-token with
the advancedCommerceConsistencyToken from the latest renewal information when
you have it. Add --decode with --output json to decode signed JWS fields
without signature verification.`

type advancedCommerceWriteFlags struct {
	serverWriteFlags
	decode                              *bool
	requestReferenceID, appAccountToken *string
	consistencyToken, storefront        *string
}

func bindAdvancedCommerceWriteFlags(d *shared.Deps, fs *flag.FlagSet) advancedCommerceWriteFlags {
	return advancedCommerceWriteFlags{
		serverWriteFlags:   bindServerWriteFlags(d, fs),
		decode:             fs.Bool("decode", false, "Add <field>Decoded siblings with signed JWS payloads decoded WITHOUT signature verification (JSON only)"),
		requestReferenceID: fs.String("request-reference-id", "", "Required: UUID that identifies this request; reuse only to retry it"),
		appAccountToken:    fs.String("app-account-token", "", "Optional customer account UUID to associate with the transaction"),
		consistencyToken:   fs.String("consistency-token", "", "Optional advancedCommerceConsistencyToken from the latest renewal information"),
		storefront:         fs.String("storefront", "", "Optional three-letter storefront country code, such as USA"),
	}
}

func (f advancedCommerceWriteFlags) validate(d *shared.Deps, check func() error, required ...requiredFlag) error {
	required = append(required, requiredFlag{"--request-reference-id", *f.requestReferenceID})
	return f.serverWriteFlags.validate(d, func() error {
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		if *f.decode && shared.NormalizeOutputFormat(*f.output.Output) != "json" {
			return d.UsageError("--decode requires --output json")
		}
		return nil
	}, required...)
}

func (f advancedCommerceWriteFlags) validateRefundReason(d *shared.Deps, reason string) error {
	if err := validateEnumFlag(d, "--refund-reason", reason, advancedCommerceRefundReasons); err != nil {
		return err
	}
	if reason == "SIMULATE_REFUND_DECLINE" {
		if environment, err := resolveEnvironment(f.common.Environment); err == nil && environment == storekitapi.Production {
			return d.UsageError("--refund-reason SIMULATE_REFUND_DECLINE requires --environment sandbox")
		}
	}
	return nil
}

func (f advancedCommerceWriteFlags) requestInfo(d *shared.Deps) (storekitapi.AdvancedCommerceRequestInfo, string, error) {
	var info storekitapi.AdvancedCommerceRequestInfo
	var err error
	if info.RequestReferenceID, err = parseUUIDFlag(d, "--request-reference-id", *f.requestReferenceID); err != nil {
		return info, "", err
	}
	if strings.TrimSpace(*f.appAccountToken) != "" {
		if info.AppAccountToken, err = parseUUIDFlag(d, "--app-account-token", *f.appAccountToken); err != nil {
			return info, "", err
		}
	}
	info.ConsistencyToken = strings.TrimSpace(*f.consistencyToken)
	storefront := upperFlag(*f.storefront)
	if storefront != "" && !isThreeUpperLetters(storefront) {
		return info, "", d.InvalidUsageError("--storefront must be a three-letter country code")
	}
	return info, storefront, nil
}

func (f advancedCommerceWriteFlags) send(ctx context.Context, d *shared.Deps, command string, call func(context.Context, *storekitapi.Client) (json.RawMessage, error)) error {
	raw, err := serverRequest(ctx, d, command, f.common, call)
	if err != nil {
		return err
	}
	return printServerResponse(d, raw, serverReadFlags{common: f.common, output: f.output, decode: f.decode}, advancedCommerceTransactionsTable)
}

func validateEnumFlag(d *shared.Deps, name, value string, allowed []string) error {
	if !slices.Contains(allowed, value) {
		return d.InvalidUsageError(name + " must be one of: " + strings.Join(allowed, ", "))
	}
	return nil
}

func upperFlag(value string) string { return strings.ToUpper(strings.TrimSpace(value)) }

func isThreeUpperLetters(value string) bool {
	return len(value) == 3 && strings.IndexFunc(value, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0
}

func advancedCommerceTransactionsTable(raw json.RawMessage) ([]string, [][]string, error) {
	var response struct {
		SignedTransactionInfo string `json:"signedTransactionInfo"`
		Transactions          []struct {
			SignedTransactionInfo string `json:"signedTransactionInfo"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, nil, fmt.Errorf("decode StoreKit response: %w", err)
	}
	var tokens []string
	if response.SignedTransactionInfo != "" {
		tokens = append(tokens, response.SignedTransactionInfo)
	}
	for _, transaction := range response.Transactions {
		if transaction.SignedTransactionInfo != "" {
			tokens = append(tokens, transaction.SignedTransactionInfo)
		}
	}
	rows, err := transactionRows(tokens)
	return transactionHeaders, rows, err
}

func bundleItemsTable(raw json.RawMessage) ([]string, [][]string, error) {
	var response struct {
		Items []struct {
			SKU            string            `json:"SKU"`
			IsUnbundleable *bool             `json:"isUnbundleable"`
			BundleItems    []json.RawMessage `json:"bundleItems"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, nil, fmt.Errorf("decode StoreKit response: %w", err)
	}
	rows := make([][]string, 0, len(response.Items))
	for _, item := range response.Items {
		rows = append(rows, []string{item.SKU, optionalBoolText(item.IsUnbundleable), strconv.Itoa(len(item.BundleItems))})
	}
	return []string{"SKU", "Unbundleable", "Bundle Items"}, rows, nil
}
