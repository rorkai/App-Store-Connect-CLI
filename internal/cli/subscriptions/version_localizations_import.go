package subscriptions

import (
	"context"
	"errors"
	"sync"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSubscriptionsVersionLocalizationsImportCommand creates or updates
// subscription version localizations from a JSON file.
func newSubscriptionsVersionLocalizationsImportCommand(d *shared.Deps) *ffcli.Command {
	return newSubscriptionVersionLocalizationImportCommand(shared.VersionLocalizationImportConfig{
		CommandPath:         "subscriptions versions localizations import",
		VersionResourceType: "subscriptionVersions",
		VersionFlagUsage:    "Subscription version ID",
		ResourceType:        "subscriptionLocalizations",
		OptionalField:       "description",
		ExampleValues:       `{"en-US": {"name": "Premium", "description": "All features"}, "de-DE": {"name": "Premium"}}`,
		ValidateValues:      shared.ValidateProductLocalizationDescriptionImportValues,
		NewClient:           d.Client,
		Deps:                d,
		Ops:                 subscriptionVersionLocalizationImportOps,
	})
}

// newSubscriptionsGroupsVersionLocalizationsImportCommand creates or updates
// subscription group version localizations from a JSON file.
func newSubscriptionsGroupsVersionLocalizationsImportCommand(d *shared.Deps) *ffcli.Command {
	return newSubscriptionVersionLocalizationImportCommand(shared.VersionLocalizationImportConfig{
		CommandPath:         "subscriptions groups versions localizations import",
		VersionResourceType: "subscriptionGroupVersions",
		VersionFlagUsage:    "Subscription group version ID",
		ResourceType:        "subscriptionGroupLocalizations",
		OptionalField:       "customAppName",
		ExampleValues:       `{"en-US": {"name": "Premium", "customAppName": "Premium App"}, "de-DE": {"name": "Premium"}}`,
		NewClient:           d.Client,
		Deps:                d,
		Ops:                 subscriptionGroupVersionLocalizationImportOps,
	})
}

// newSubscriptionVersionLocalizationImportCommand preserves the first write
// failure on a multi-locale BatchWriteError so telemetry classifies the real
// underlying API or transport failure instead of falling through to
// internal_error while keeping exit code 1.
func newSubscriptionVersionLocalizationImportCommand(config shared.VersionLocalizationImportConfig) *ffcli.Command {
	var (
		firstWriteErrMu sync.Mutex
		firstWriteErr   error
	)
	recordWriteErr := func(err error) {
		if err == nil {
			return
		}
		firstWriteErrMu.Lock()
		if firstWriteErr == nil {
			firstWriteErr = err
		}
		firstWriteErrMu.Unlock()
	}
	baseOps := config.Ops
	config.Ops = func(client *asc.Client) shared.VersionLocalizationImportOps {
		ops := baseOps(client)
		origCreate := ops.Create
		ops.Create = func(ctx context.Context, versionID, locale string, values map[string]string) (string, error) {
			id, err := origCreate(ctx, versionID, locale, values)
			recordWriteErr(err)
			return id, err
		}
		origUpdate := ops.Update
		ops.Update = func(ctx context.Context, localizationID string, values map[string]string) error {
			err := origUpdate(ctx, localizationID, values)
			recordWriteErr(err)
			return err
		}
		return ops
	}
	cmd := shared.NewVersionLocalizationImportCommand(config)
	origExec := cmd.Exec
	cmd.Exec = func(ctx context.Context, args []string) error {
		firstWriteErrMu.Lock()
		firstWriteErr = nil
		firstWriteErrMu.Unlock()
		err := origExec(ctx, args)
		firstWriteErrMu.Lock()
		cause := firstWriteErr
		firstWriteErrMu.Unlock()
		if err != nil && cause != nil {
			if batchErr, ok := errors.AsType[*shared.BatchWriteError](err); ok && batchErr.Unwrap() == nil {
				return shared.NewErrorWithCause(err, cause)
			}
		}
		return err
	}
	return cmd
}

func subscriptionVersionLocalizationImportOps(client *asc.Client) shared.VersionLocalizationImportOps {
	return shared.VersionLocalizationImportOps{
		List: func(ctx context.Context, versionID string) ([]shared.VersionLocalization, error) {
			first, err := client.GetSubscriptionVersionLocalizations(ctx, versionID, asc.Limit[asc.SubscriptionVersionLocalizationsOption](200))
			if err != nil {
				return nil, err
			}
			all, err := asc.PaginateAll(ctx, first, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return client.GetSubscriptionVersionLocalizations(ctx, versionID, asc.WithSubscriptionVersionLocalizationsNextURL(nextURL))
			})
			if err != nil {
				return nil, err
			}
			resp := all.(*asc.SubscriptionLocalizationsV2Response)
			existing := make([]shared.VersionLocalization, 0, len(resp.Data))
			for _, item := range resp.Data {
				existing = append(existing, shared.VersionLocalization{
					ID:     item.ID,
					Locale: item.Attributes.Locale,
					Values: map[string]string{"name": item.Attributes.Name, "description": item.Attributes.Description},
				})
			}
			return existing, nil
		},
		Create: func(ctx context.Context, versionID, locale string, values map[string]string) (string, error) {
			resp, err := client.CreateSubscriptionLocalizationV2(ctx, versionID, asc.SubscriptionLocalizationV2CreateAttributes{
				Name:        values["name"],
				Locale:      locale,
				Description: shared.VersionLocalizationValue(values, "description"),
			})
			if err != nil {
				return "", err
			}
			return resp.Data.ID, nil
		},
		Update: func(ctx context.Context, localizationID string, values map[string]string) error {
			_, err := client.UpdateSubscriptionLocalizationV2(ctx, localizationID, asc.SubscriptionLocalizationV2UpdateAttributes{
				Name:        shared.VersionLocalizationValue(values, "name"),
				Description: shared.VersionLocalizationValue(values, "description"),
			})
			return err
		},
	}
}

func subscriptionGroupVersionLocalizationImportOps(client *asc.Client) shared.VersionLocalizationImportOps {
	return shared.VersionLocalizationImportOps{
		List: func(ctx context.Context, versionID string) ([]shared.VersionLocalization, error) {
			first, err := client.GetSubscriptionGroupVersionLocalizations(ctx, versionID, asc.Limit[asc.SubscriptionGroupVersionLocalizationsOption](200))
			if err != nil {
				return nil, err
			}
			all, err := asc.PaginateAll(ctx, first, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return client.GetSubscriptionGroupVersionLocalizations(ctx, versionID, asc.WithSubscriptionGroupVersionLocalizationsNextURL(nextURL))
			})
			if err != nil {
				return nil, err
			}
			resp := all.(*asc.SubscriptionGroupLocalizationsV2Response)
			existing := make([]shared.VersionLocalization, 0, len(resp.Data))
			for _, item := range resp.Data {
				existing = append(existing, shared.VersionLocalization{
					ID:     item.ID,
					Locale: item.Attributes.Locale,
					Values: map[string]string{"name": item.Attributes.Name, "customAppName": item.Attributes.CustomAppName},
				})
			}
			return existing, nil
		},
		Create: func(ctx context.Context, versionID, locale string, values map[string]string) (string, error) {
			resp, err := client.CreateSubscriptionGroupLocalizationV2(ctx, versionID, asc.SubscriptionGroupLocalizationV2CreateAttributes{
				Name:          values["name"],
				Locale:        locale,
				CustomAppName: shared.VersionLocalizationValue(values, "customAppName"),
			})
			if err != nil {
				return "", err
			}
			return resp.Data.ID, nil
		},
		Update: func(ctx context.Context, localizationID string, values map[string]string) error {
			_, err := client.UpdateSubscriptionGroupLocalizationV2(ctx, localizationID, asc.SubscriptionGroupLocalizationV2UpdateAttributes{
				Name:          shared.VersionLocalizationValue(values, "name"),
				CustomAppName: shared.VersionLocalizationValue(values, "customAppName"),
			})
			return err
		},
	}
}
