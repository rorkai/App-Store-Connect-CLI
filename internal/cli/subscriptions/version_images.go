package subscriptions

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSubscriptionsVersionImagesCommand returns version image commands.
func newSubscriptionsVersionImagesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "versions images",
		Name:        "images",
		ShortUsage:  "asc subscriptions versions images <subcommand> [flags]",
		ShortHelp:   "Manage version-scoped subscription images.",
		LongHelp: `Manage version-scoped subscription images.

Examples:
  asc subscriptions versions images list --version-id "VERSION_ID"
  asc subscriptions versions images upload --version-id "VERSION_ID" --file "./image.png"`,
	},
		newSubscriptionsVersionImagesListCommand(d),
		newSubscriptionsVersionImagesPrimaryCommand(d),
		newSubscriptionsVersionImagesLinksCommand(d),
		newSubscriptionsVersionImagesPrimaryLinkCommand(d),
		newSubscriptionsVersionImagesViewCommand(d),
		newSubscriptionsVersionImagesUploadCommand(d),
		newSubscriptionsVersionImagesUpdateCommand(d),
		newSubscriptionsVersionImagesDeleteCommand(d),
	)
}

// newSubscriptionsVersionImagesListCommand lists related version images.
func newSubscriptionsVersionImagesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images list", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "subscriptionVersions", "Subscription version ID")
	fields := fs.String("fields", "", "Sparse fields for subscriptionImages")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "list", ShortUsage: "asc subscriptions versions images list [flags]", ShortHelp: "List images for a subscription version.",
		LongHelp: "List version-scoped subscription images.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions versions images list", 200, "fields", "limit"); err != nil {
				return err
			}
			id := strings.TrimSpace(*versionID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--version-id")
			}
			fieldValues, err := normalizeSelectionFlag(d, fs, *fields, "--fields", subscriptionVersionImageFieldsList())
			if err != nil {
				return err
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions versions images list: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			firstPageLimit := *limit
			if *paginate && firstPageLimit == 0 {
				firstPageLimit = 200
			}
			resp, err := client.GetSubscriptionVersionImages(requestCtx, id,
				asc.Limit[asc.SubscriptionVersionImagesOption](firstPageLimit), asc.WithSubscriptionVersionImagesNextURL(*next), asc.WithSubscriptionVersionImagesFields(fieldValues))
			if err != nil {
				return fmt.Errorf("subscriptions versions images list: failed to fetch: %w", err)
			}
			if *paginate {
				aggregated, err := asc.PaginateAll(requestCtx, resp, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetSubscriptionVersionImages(pageCtx, id, asc.WithSubscriptionVersionImagesNextURL(nextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions versions images list: %w", err)
				}
				resp = aggregated.(*asc.SubscriptionImagesV2Response)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsVersionImagesPrimaryCommand reads the singular image relationship.
func newSubscriptionsVersionImagesPrimaryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images primary", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "subscriptionVersions", "Subscription version ID")
	fields := fs.String("fields", "", "Sparse fields for subscriptionImages")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "primary", ShortUsage: "asc subscriptions versions images primary --version-id \"VERSION_ID\"", ShortHelp: "View the singular image for a version.",
		LongHelp: "View the singular image relationship for a subscription version.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*versionID)
			if id == "" {
				return d.RequiredFlag("--version-id")
			}
			fieldValues, err := normalizeSelectionFlag(d, fs, *fields, "--fields", subscriptionVersionImageFieldsList())
			if err != nil {
				return err
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions versions images primary: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.GetSubscriptionVersionImage(requestCtx, id, asc.WithSubscriptionImageV2Fields(fieldValues))
			if err != nil {
				return fmt.Errorf("subscriptions versions images primary: failed to fetch: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsVersionImagesLinksCommand lists plural image linkages.
func newSubscriptionsVersionImagesLinksCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images links", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "subscriptionVersions", "Subscription version ID")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "links", ShortUsage: "asc subscriptions versions images links [flags]", ShortHelp: "List raw image linkages.",
		LongHelp: "List raw plural image relationship linkages for a subscription version.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions versions images links", 200, "limit"); err != nil {
				return err
			}
			id := strings.TrimSpace(*versionID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--version-id")
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions versions images links: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			firstPageLimit := *limit
			if *paginate && firstPageLimit == 0 {
				firstPageLimit = 200
			}
			resp, err := client.GetSubscriptionVersionImagesRelationships(requestCtx, id, asc.Limit[asc.LinkagesOption](firstPageLimit), asc.NextURL[asc.LinkagesOption](*next))
			if err != nil {
				return fmt.Errorf("subscriptions versions images links: failed to fetch: %w", err)
			}
			if *paginate {
				aggregated, err := asc.PaginateAll(requestCtx, resp, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetSubscriptionVersionImagesRelationships(pageCtx, id, asc.NextURL[asc.LinkagesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions versions images links: %w", err)
				}
				resp = aggregated.(*asc.LinkagesResponse)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsVersionImagesPrimaryLinkCommand reads the singular image linkage.
func newSubscriptionsVersionImagesPrimaryLinkCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images primary-link", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "subscriptionVersions", "Subscription version ID")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "primary-link", ShortUsage: "asc subscriptions versions images primary-link --version-id \"VERSION_ID\"", ShortHelp: "View the singular image linkage.",
		LongHelp: "View the raw singular image relationship linkage for a subscription version.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*versionID)
			if id == "" {
				return d.RequiredFlag("--version-id")
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions versions images primary-link: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.GetSubscriptionVersionImageRelationship(requestCtx, id)
			if err != nil {
				return fmt.Errorf("subscriptions versions images primary-link: failed to fetch: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsVersionImagesViewCommand views a v2 image.
func newSubscriptionsVersionImagesViewCommand(d *shared.Deps) *ffcli.Command {
	var fieldValues []string
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "versions images view",
		Name:        "view", ShortUsage: "asc subscriptions versions images view --id \"IMAGE_ID\"", ShortHelp: "View a version-scoped image.",
		LongHelp: "View a version-scoped subscription image by ID.",
		IDUsage:  "Subscription image ID", IDType: "subscriptionImages",
		Flags: func(fs *flag.FlagSet) func() error {
			fields := fs.String("fields", "", "Sparse fields for subscriptionImages")
			return func() (err error) {
				fieldValues, err = normalizeSelectionFlag(d, fs, *fields, "--fields", subscriptionVersionImageFieldsList())
				return err
			}
		},
		NotFoundHint: "List the version's images with asc subscriptions versions images list --version-id VERSION_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetSubscriptionImageV2(ctx, id, asc.WithSubscriptionImageV2Fields(fieldValues))
		},
	})
}

// newSubscriptionsVersionImagesUploadCommand reserves, uploads, and commits a v2 image.
func newSubscriptionsVersionImagesUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images upload", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "subscriptionVersions", "Subscription version ID")
	filePath := fs.String("file", "", "Path to image file")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "upload", ShortUsage: "asc subscriptions versions images upload [flags]", ShortHelp: "Upload the promotional image of a subscription version.",
		LongHelp: `Reserve, upload, and commit the promotional image of a subscription version.

App Store Connect asks for a PNG or JPEG image of 1024x1024 pixels. It can
appear on the App Store when you promote the subscription or use win-back
offers or offer codes.

This is not the App Review screenshot. Upload that with
asc subscriptions review screenshots create.`, FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id, pathValue := strings.TrimSpace(*versionID), strings.TrimSpace(*filePath)
			if id == "" {
				return d.RequiredFlag("--version-id")
			}
			if pathValue == "" {
				return d.RequiredFlag("--file")
			}
			file, info, err := shared.OpenValidatedImageFile(pathValue)
			if err != nil {
				return fmt.Errorf("subscriptions versions images upload: %w", err)
			}
			defer file.Close()
			d.WarnPromotionalImageSize(pathValue, file, info.Size(), "asc subscriptions review screenshots create")
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions versions images upload: %w", err)
			}
			requestCtx, cancel := d.UploadTimeout(ctx)
			defer cancel()
			reservation, err := client.CreateSubscriptionImageV2(requestCtx, id, info.Name(), info.Size())
			if err != nil {
				return fmt.Errorf("subscriptions versions images upload: failed to reserve: %w", err)
			}
			if reservation == nil || len(reservation.Data.Attributes.UploadOperations) == 0 {
				reservedID := "unknown"
				if reservation != nil && strings.TrimSpace(reservation.Data.ID) != "" {
					reservedID = reservation.Data.ID
				}
				return fmt.Errorf("subscriptions versions images upload: reserved image %s returned no upload operations", reservedID)
			}
			if err := uploadSubscriptionVersionImage(requestCtx, file, info.Size(), reservation.Data.Attributes.UploadOperations); err != nil {
				return fmt.Errorf("subscriptions versions images upload: upload failed for reserved image %s: %w", reservation.Data.ID, err)
			}
			uploaded := true
			resp, err := client.UpdateSubscriptionImageV2(requestCtx, reservation.Data.ID, asc.SubscriptionImageV2UpdateAttributes{Uploaded: &asc.NullableBool{Value: &uploaded}})
			if err != nil {
				return fmt.Errorf("subscriptions versions images upload: failed to commit reserved image %s: %w", reservation.Data.ID, err)
			}
			if err := shared.VersionImageDeliveryError(reservation.Data.ID, resp.Data.Attributes.AssetDeliveryState, "asc subscriptions versions images view --id", "asc subscriptions versions images delete --id"); err != nil {
				return fmt.Errorf("subscriptions versions images upload: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsVersionImagesUpdateCommand updates the uploaded state.
func newSubscriptionsVersionImagesUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images update", flag.ExitOnError)
	id := shared.BindResourceIDFlag(fs, "id", "subscriptionImages", "Subscription image ID")
	var uploaded shared.OptionalBool
	fs.Var(&uploaded, "uploaded", "Mark upload complete: true or false")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "update", ShortUsage: "asc subscriptions versions images update --id \"IMAGE_ID\" --uploaded true", ShortHelp: "Update a version-scoped image.",
		LongHelp: "Update the uploaded state for a version-scoped subscription image.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			imageID := strings.TrimSpace(*id)
			if imageID == "" {
				return d.RequiredFlag("--id")
			}
			if !uploaded.IsSet() {
				return d.RequiredFlagError("--uploaded", "--uploaded is required")
			}
			value := uploaded.Value()
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions versions images update: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.UpdateSubscriptionImageV2(requestCtx, imageID, asc.SubscriptionImageV2UpdateAttributes{Uploaded: &asc.NullableBool{Value: &value}})
			if err != nil {
				return fmt.Errorf("subscriptions versions images update: failed to update: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsVersionImagesDeleteCommand deletes a v2 image.
func newSubscriptionsVersionImagesDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "versions images delete",
		Name:        "delete",
		ShortUsage:  "asc subscriptions versions images delete --id \"IMAGE_ID\" --confirm",
		ShortHelp:   "Delete a version-scoped image.",
		LongHelp:    "Delete a version-scoped subscription image.",
		IDFlag:      "id",
		IDUsage:     "Subscription image ID",
		IDType:      "subscriptionImages",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteSubscriptionImageV2(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
}
