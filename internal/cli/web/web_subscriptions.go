package web

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var (
	listWebSubscriptionPlanAvailabilitiesFn = func(ctx context.Context, client *webcore.Client, subscriptionID string) ([]webcore.SubscriptionPlanAvailability, error) {
		return client.ListSubscriptionPlanAvailabilities(ctx, subscriptionID)
	}
	removeWebSubscriptionPlanAvailabilityFromSaleFn = func(ctx context.Context, client *webcore.Client, planAvailabilityID, planType string) (*webcore.SubscriptionPlanAvailability, error) {
		return client.RemoveSubscriptionPlanAvailabilityFromSale(ctx, planAvailabilityID, planType)
	}
)

type webSubscriptionRemoveFromSaleResult struct {
	SubscriptionID            string   `json:"subscriptionId"`
	PlanAvailabilityID        string   `json:"planAvailabilityId"`
	PlanType                  string   `json:"planType,omitempty"`
	RemovedFromSale           bool     `json:"removedFromSale"`
	AvailableInNewTerritories bool     `json:"availableInNewTerritories"`
	AvailableTerritories      []string `json:"availableTerritories"`
	RequiresAccountHolderRole bool     `json:"requiresAccountHolderRole"`
}

// newWebSubscriptionsCommand returns the web subscriptions command group.
func newWebSubscriptionsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web subscriptions",
		Name:        "subscriptions",
		ShortUsage:  "asc web subscriptions <subcommand> [flags]",
		ShortHelp:   "Manage subscriptions via web sessions.",
		LongHelp: `WEB SESSION WORKFLOWS

Manage subscription workflows that App Store Connect exposes only through web-session endpoints.

`,
	},
		newWebSubscriptionsAvailabilityCommand(d),
		newWebSubscriptionsPricingCommand(d),
	)
}

// newWebSubscriptionsAvailabilityCommand returns the web subscription availability command group.
func newWebSubscriptionsAvailabilityCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web subscriptions availability",
		Name:        "availability",
		ShortUsage:  "asc web subscriptions availability <subcommand> [flags]",
		ShortHelp:   "Manage subscription sale availability via web sessions.",
		LongHelp: `WEB SESSION WORKFLOWS

Manage subscription sale availability through Apple's internal web API.

`,
	},
		newWebSubscriptionsAvailabilityRemoveFromSaleCommand(d),
	)
}

// newWebSubscriptionsAvailabilityRemoveFromSaleCommand removes an approved subscription from sale.
func newWebSubscriptionsAvailabilityRemoveFromSaleCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web subscriptions availability remove-from-sale", flag.ExitOnError)

	appID := fs.String("app", "", "App ID; enables product ID or exact name lookup")
	subscriptionID := fs.String("subscription-id", "", "Subscription ID, product ID, or exact current name")
	planAvailabilityID := fs.String("plan-availability-id", "", "Subscription plan availability ID")
	confirm := fs.Bool("confirm", false, "Confirm removing the subscription from sale")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "remove-from-sale",
		ShortUsage: "asc web subscriptions availability remove-from-sale --subscription-id SUB_ID --confirm [flags]",
		ShortHelp:  "Remove an auto-renewable subscription from sale.",
		LongHelp: `WEB SESSION WORKFLOWS

Remove an approved auto-renewable subscription from sale using the same internal web API flow
as App Store Connect. Apple allows this action only for Account Holder users.

A subscription with a monthly commitment has two plans, UPFRONT and MONTHLY.
When both exist, omitting --plan-availability-id removes only the UPFRONT plan
from sale, and a note on stderr names the other plan if it may still be on sale.

Examples:
  asc web subscriptions availability remove-from-sale --subscription-id "SUB_ID" --confirm
  asc web subscriptions availability remove-from-sale --app "APP_ID" --subscription-id "com.example.monthly" --confirm
  asc web subscriptions availability remove-from-sale --subscription-id "SUB_ID" --plan-availability-id "PLAN_AVAILABILITY_ID" --confirm

`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectBlankFlags(fs, "plan-availability-id"); err != nil {
				return err
			}
			trimmedSubscriptionID := strings.TrimSpace(*subscriptionID)
			trimmedAppID := strings.TrimSpace(d.ResolveAppID(*appID))
			trimmedPlanAvailabilityID := strings.TrimSpace(*planAvailabilityID)
			switch {
			case trimmedSubscriptionID == "":
				return d.RequiredFlagError("--subscription-id", "--subscription-id is required")
			case !*confirm:
				return d.RequireConfirm(*confirm)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			client := newWebClientFn(session)

			if trimmedAppID != "" {
				subscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Loading subscriptions")
				if err != nil {
					return withWebAuthHint(err, "web subscriptions availability remove-from-sale")
				}
				selected, err := findReviewSubscription(subscriptions, trimmedSubscriptionID)
				if err != nil {
					return fmt.Errorf("subscription lookup for app %q failed: %w", trimmedAppID, err)
				}
				trimmedSubscriptionID = strings.TrimSpace(selected.ID)
			}

			availabilities, err := withWebSpinnerValueWith(d, "Loading subscription plan availability", func() ([]webcore.SubscriptionPlanAvailability, error) {
				return listWebSubscriptionPlanAvailabilitiesFn(requestCtx, client, trimmedSubscriptionID)
			})
			if err != nil {
				return withWebAuthHint(err, "web subscriptions availability remove-from-sale")
			}

			var selected webcore.SubscriptionPlanAvailability
			if trimmedPlanAvailabilityID != "" {
				selected, err = findSubscriptionPlanAvailability(availabilities, trimmedPlanAvailabilityID)
				if err != nil {
					return fmt.Errorf("web subscriptions availability remove-from-sale failed: plan availability %q was not found for subscription %q", trimmedPlanAvailabilityID, trimmedSubscriptionID)
				}
			} else {
				selected, err = selectSubscriptionPlanAvailability(availabilities)
				if err != nil {
					return fmt.Errorf("web subscriptions availability remove-from-sale failed: %w", err)
				}
				trimmedPlanAvailabilityID = strings.TrimSpace(selected.ID)
			}

			removed, err := withWebSpinnerValueWith(d, "Removing subscription from sale", func() (*webcore.SubscriptionPlanAvailability, error) {
				return removeWebSubscriptionPlanAvailabilityFromSaleFn(requestCtx, client, trimmedPlanAvailabilityID, selected.PlanType)
			})
			if err != nil {
				return withWebAccountHolderHint(err, "web subscriptions availability remove-from-sale")
			}
			if removed == nil || strings.TrimSpace(removed.ID) == "" {
				return fmt.Errorf("web subscriptions availability remove-from-sale failed: plan availability ID missing from response")
			}
			if !strings.EqualFold(strings.TrimSpace(removed.ID), trimmedPlanAvailabilityID) {
				return fmt.Errorf("web subscriptions availability remove-from-sale failed: Apple returned plan availability %q after patching %q", strings.TrimSpace(removed.ID), trimmedPlanAvailabilityID)
			}

			verifiedAvailabilities, err := withWebSpinnerValueWith(d, "Verifying subscription removal from sale", func() ([]webcore.SubscriptionPlanAvailability, error) {
				return listWebSubscriptionPlanAvailabilitiesFn(requestCtx, client, trimmedSubscriptionID)
			})
			if err != nil {
				return withWebAuthHint(err, "web subscriptions availability remove-from-sale")
			}
			verified, err := findSubscriptionPlanAvailability(verifiedAvailabilities, trimmedPlanAvailabilityID)
			if err != nil {
				return fmt.Errorf("web subscriptions availability remove-from-sale failed: could not verify plan availability %q for subscription %q after patch", trimmedPlanAvailabilityID, trimmedSubscriptionID)
			}
			removedFromSale := subscriptionPlanAvailabilityRemovedFromSale(verified)
			if !removedFromSale {
				return fmt.Errorf(
					"web subscriptions availability remove-from-sale failed: plan availability %q is still available after patch (availableInNewTerritories=%t, availableTerritoriesLoaded=%t, availableTerritories=%d)",
					trimmedPlanAvailabilityID,
					verified.AvailableInNewTerritories,
					verified.AvailableTerritoriesLoaded,
					len(verified.AvailableTerritories),
				)
			}

			if strings.TrimSpace(*planAvailabilityID) == "" {
				for _, other := range verifiedAvailabilities {
					if !strings.EqualFold(other.ID, trimmedPlanAvailabilityID) && !subscriptionPlanAvailabilityRemovedFromSale(other) {
						fmt.Fprintf(d.IO.ErrOut, "Note: only the %s plan was removed from sale. The %s plan %q was not changed and may still be on sale; remove it with --plan-availability-id %q.\n", verified.PlanType, other.PlanType, other.ID, other.ID)
					}
				}
			}

			result := webSubscriptionRemoveFromSaleResult{
				SubscriptionID:            trimmedSubscriptionID,
				PlanAvailabilityID:        strings.TrimSpace(verified.ID),
				PlanType:                  strings.TrimSpace(verified.PlanType),
				RemovedFromSale:           removedFromSale,
				AvailableInNewTerritories: verified.AvailableInNewTerritories,
				AvailableTerritories:      verified.AvailableTerritories,
				RequiresAccountHolderRole: true,
			}
			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderWebSubscriptionRemoveFromSaleTable(d, result) },
				func() error { return renderWebSubscriptionRemoveFromSaleMarkdown(d, result) },
			)
		},
	}
}

func selectSubscriptionPlanAvailability(availabilities []webcore.SubscriptionPlanAvailability) (webcore.SubscriptionPlanAvailability, error) {
	if len(availabilities) == 0 {
		return webcore.SubscriptionPlanAvailability{}, fmt.Errorf("no subscription plan availability was found; pass --plan-availability-id if App Store Connect returned one elsewhere")
	}
	if len(availabilities) == 1 {
		return availabilities[0], nil
	}
	upfrontMatches := make([]webcore.SubscriptionPlanAvailability, 0, 1)
	for _, availability := range availabilities {
		if strings.EqualFold(strings.TrimSpace(availability.PlanType), "UPFRONT") {
			upfrontMatches = append(upfrontMatches, availability)
		}
	}
	if len(upfrontMatches) == 1 {
		return upfrontMatches[0], nil
	}
	return webcore.SubscriptionPlanAvailability{}, fmt.Errorf("multiple subscription plan availabilities matched; pass --plan-availability-id")
}

func findSubscriptionPlanAvailability(availabilities []webcore.SubscriptionPlanAvailability, planAvailabilityID string) (webcore.SubscriptionPlanAvailability, error) {
	planAvailabilityID = strings.TrimSpace(planAvailabilityID)
	for _, availability := range availabilities {
		if strings.EqualFold(strings.TrimSpace(availability.ID), planAvailabilityID) {
			return availability, nil
		}
	}
	return webcore.SubscriptionPlanAvailability{}, fmt.Errorf("plan availability not found")
}

func subscriptionPlanAvailabilityRemovedFromSale(availability webcore.SubscriptionPlanAvailability) bool {
	return !availability.AvailableInNewTerritories && availability.AvailableTerritoriesLoaded && len(availability.AvailableTerritories) == 0
}

func withWebAccountHolderHint(err error, operation string) error {
	if err == nil {
		return nil
	}
	if forbidden, ok := webForbiddenError(err, operation, "removing an approved auto-renewable subscription from sale requires the App Store Connect Account Holder role"); ok {
		return forbidden
	}
	return withWebAuthHint(err, operation)
}

func renderWebSubscriptionRemoveFromSaleTable(d *shared.Deps, result webSubscriptionRemoveFromSaleResult) error {
	asc.RenderTableTo(d.IO.Out,
		[]string{"Subscription ID", "Plan Availability ID", "Plan Type", "Removed From Sale", "Available In New Territories", "Available Territories"},
		[][]string{{
			result.SubscriptionID,
			result.PlanAvailabilityID,
			result.PlanType,
			fmt.Sprintf("%t", result.RemovedFromSale),
			fmt.Sprintf("%t", result.AvailableInNewTerritories),
			strings.Join(result.AvailableTerritories, ","),
		}},
	)
	return nil
}

func renderWebSubscriptionRemoveFromSaleMarkdown(d *shared.Deps, result webSubscriptionRemoveFromSaleResult) error {
	fmt.Fprintln(d.IO.Out, "| Subscription ID | Plan Availability ID | Plan Type | Removed From Sale | Available In New Territories | Available Territories |")
	fmt.Fprintln(d.IO.Out, "|---|---|---|---|---|---|")
	fmt.Fprintf(
		d.IO.Out,
		"| %s | %s | %s | %t | %t | %s |\n",
		result.SubscriptionID,
		result.PlanAvailabilityID,
		result.PlanType,
		result.RemovedFromSale,
		result.AvailableInNewTerritories,
		strings.Join(result.AvailableTerritories, ","),
	)
	return nil
}
