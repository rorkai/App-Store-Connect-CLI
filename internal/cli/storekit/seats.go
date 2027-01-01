package storekit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

func groupsSeatsClaimCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit groups seats claim", flag.ExitOnError)
	id := fs.String("original-transaction-id", "", "Original transaction ID of the group purchaser's subscription")
	requestID := fs.String("request-id", "", "Required: new unique identifier for this claim (max 128 characters); reuse only to retry it")
	appTransactionID := fs.String("app-transaction-id", "", "Optional app transaction ID of the customer who takes the seat")
	flags := bindServerWriteFlags(d, fs)
	return documentedLeafCommand(d, "claim", "asc storekit groups seats claim --original-transaction-id ID --request-id ID --environment ENV --confirm [flags]",
		"Claim a seat for a group member (Claim Seat).",
		`Claim one seat for a member other than the group purchaser, and print its seat
claim ID. Store that ID with the member: unclaim and associate need it.

Save a new --request-id before each claim. If the outcome is unknown, run the
command again with the same --request-id: Apple returns the existing claim
instead of claiming another seat. A new --request-id claims another seat. The
CLI sends the claim once, without automatic retries. Requires --confirm.

Examples:
  asc storekit groups seats claim --original-transaction-id 2000000000000001 --request-id 11111111-2222-4333-8444-555555555555 --environment sandbox --confirm`, fs,
		func(ctx context.Context, args []string) error {
			request := storekitapi.ClaimSeatRequest{AppTransactionID: strings.TrimSpace(*appTransactionID)}
			if err := flags.validate(d, func() (err error) {
				request.RequestIdentifier, err = extensionRequestID(d, strings.TrimSpace(*requestID), false)
				return err
			}, requiredFlag{"--original-transaction-id", *id}); err != nil {
				return err
			}
			typedRequestID := d.TypedFlagValue(fs.Lookup("request-id"))
			// A closed stdout must not end asc before it says how to retry.
			defer shared.ReportClosedPipes()()
			raw, err := flags.request(ctx, d, fs.Name(), func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				// A key problem stops the request before anything is claimed.
				if err := c.Validate(); err != nil {
					return nil, err
				}
				raw, err := c.ClaimSeat(ctx, *id, request)
				if err == nil {
					err = requireSeatClaimID(raw)
				}
				return raw, unknownClaimError(typedRequestID, err)
			})
			if err != nil {
				return err
			}
			return unknownClaimError(typedRequestID, printServerResponse(d, raw, serverReadFlags{common: flags.common, output: flags.output}, seatClaimTable))
		})
}

func requireSeatClaimID(raw json.RawMessage) error {
	var response struct {
		SeatClaimID string `json:"seatClaimId"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &response); err != nil {
			return fmt.Errorf("decode StoreKit response: %w", err)
		}
	}
	if response.SeatClaimID == "" {
		return errors.New("StoreKit response has no seatClaimId")
	}
	return nil
}

// unknownClaimError names the request ID when the seat may be claimed although
// the caller did not get the claim ID. A refusal from Apple claimed nothing.
func unknownClaimError(requestID string, err error) error {
	if err == nil || errors.Is(err, readonly.ErrRefused) {
		return err
	}
	if apiErr, ok := errors.AsType[*storekitapi.APIError](err); ok && apiErr.StatusCode < http.StatusInternalServerError && apiErr.StatusCode != http.StatusRequestTimeout {
		return err
	}
	const hint = "The seat may be claimed. Run the same command again with the same --request-id: Apple then returns the existing claim instead of claiming another seat."
	text := hint
	// A stand-in would itself be a valid new ID, so name only the exact value.
	if quoted, ok := shared.ShellQuote(requestID); ok {
		text = strings.Replace(hint, "--request-id:", "--request-id "+quoted+":", 1)
	}
	return shared.WithRecoveryHints(&shared.MutationOutcomeUnknownError{Err: err}, text, hint)
}

func groupsSeatsUnclaimCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit groups seats unclaim", flag.ExitOnError)
	id := fs.String("original-transaction-id", "", "Original transaction ID of the group purchaser's subscription")
	seatClaimID := fs.String("seat-claim-id", "", "Seat claim UUID from seats claim or seats view")
	shared.RefuseRepeatedFlag(fs, "original-transaction-id", "one original transaction ID")
	shared.RefuseRepeatedFlag(fs, "seat-claim-id", "one seat claim ID")
	flags := bindServerWriteFlags(d, fs)
	return documentedLeafCommand(d, "unclaim", "asc storekit groups seats unclaim --original-transaction-id ID --seat-claim-id UUID --environment ENV --confirm [flags]",
		"Release a claimed seat (Unclaim Seat).",
		`Release a seat when a member leaves the group or the purchaser removes them.
Apple does not end the member's access: revoke it in your own system. Claiming
a seat again creates a new seat claim ID. Requires --confirm.

Examples:
  asc storekit groups seats unclaim --original-transaction-id 2000000000000001 --seat-claim-id 8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c --environment sandbox --confirm`, fs,
		func(ctx context.Context, args []string) error {
			var claimID string
			if err := flags.validate(d, func() (err error) {
				claimID, err = parseUUIDFlag(d, "--seat-claim-id", *seatClaimID)
				return err
			}, requiredFlag{"--original-transaction-id", *id}, requiredFlag{"--seat-claim-id", *seatClaimID}); err != nil {
				return err
			}
			if _, err := flags.request(ctx, d, fs.Name(), func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return nil, seatClaimNotFoundError(c.UnclaimSeat(ctx, *id, claimID))
			}); err != nil {
				return err
			}
			return d.PrintOutput(&asc.StoreKitSeatUnclaimResult{OriginalTransactionID: strings.TrimSpace(*id), SeatClaimID: claimID, Unclaimed: true}, *flags.output.Output, *flags.output.Pretty)
		})
}

func groupsSeatsAssociateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit groups seats associate", flag.ExitOnError)
	id := fs.String("original-transaction-id", "", "Original transaction ID of the group purchaser's subscription")
	seatClaimID := fs.String("seat-claim-id", "", "Seat claim UUID from seats claim or seats view")
	appTransactionID := fs.String("app-transaction-id", "", "App transaction ID of the customer who has the seat")
	flags := bindServerWriteFlags(d, fs)
	return documentedLeafCommand(d, "associate", "asc storekit groups seats associate --original-transaction-id ID --seat-claim-id UUID --app-transaction-id ID --environment ENV --confirm [flags]",
		"Name the customer who has a claimed seat (Associate Seat).",
		`Tell Apple which customer has a seat that you already claimed, when you learn
the app transaction ID after the claim. This does not give the customer access:
your own system does that. Requires --confirm.

Examples:
  asc storekit groups seats associate --original-transaction-id 2000000000000001 --seat-claim-id 8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c --app-transaction-id 700000000000000001 --environment sandbox --confirm`, fs,
		func(ctx context.Context, args []string) error {
			var claimID string
			appID := strings.TrimSpace(*appTransactionID)
			if err := flags.validate(d, func() (err error) {
				claimID, err = parseUUIDFlag(d, "--seat-claim-id", *seatClaimID)
				return err
			}, requiredFlag{"--original-transaction-id", *id}, requiredFlag{"--seat-claim-id", *seatClaimID}, requiredFlag{"--app-transaction-id", appID}); err != nil {
				return err
			}
			if _, err := flags.request(ctx, d, fs.Name(), func(ctx context.Context, c *storekitapi.Client) (json.RawMessage, error) {
				return nil, seatClaimNotFoundError(c.AssociateSeat(ctx, *id, claimID, appID))
			}); err != nil {
				return err
			}
			return d.PrintOutput(&asc.StoreKitSeatAssociateResult{OriginalTransactionID: strings.TrimSpace(*id), SeatClaimID: claimID, AppTransactionID: appID, Associated: true}, *flags.output.Output, *flags.output.Pretty)
		})
}

// seatClaimNotFoundError names the command that lists the active seat claims
// when Apple reports SeatClaimIdNotFoundError.
func seatClaimNotFoundError(err error) error {
	if apiErr, ok := errors.AsType[*storekitapi.APIError](err); !ok || apiErr.Code != "4040025" {
		return err
	}
	const hint = "The subscription has no claim with this ID. List its active claims with `asc storekit groups seats view` and the same --original-transaction-id and --environment."
	return shared.WithRecoveryHints(err, hint, hint)
}

func seatClaimTable(raw json.RawMessage) ([]string, [][]string, error) {
	var response struct {
		SeatClaimID string `json:"seatClaimId"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, nil, fmt.Errorf("decode StoreKit response: %w", err)
	}
	return []string{"Seat Claim ID"}, [][]string{{response.SeatClaimID}}, nil
}
