package iap

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newIAPVersionImagesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "versions images",
		Name:        "images",
		ShortUsage:  "asc iap versions images <subcommand> [flags]",
		ShortHelp:   "Manage version-scoped IAP promotional images.",
		LongHelp:    "Manage version-scoped IAP promotional images.",
	}, newIAPVersionImagesListCommand(d), newIAPVersionImagesCreateCommand(d), newIAPVersionImagesViewCommand(d), newIAPVersionImagesUpdateCommand(d), newIAPVersionImagesDeleteCommand(d))
}

func newIAPVersionImagesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images list", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "inAppPurchaseVersions", "In-app purchase version ID")
	shared.BindFlagAlias(fs, "id", "version-id")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	imageFields := fs.String("image-fields", "", "fields[inAppPurchaseImages] (comma-separated)")
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "list", ShortUsage: `asc iap versions images list --version-id "VERSION_ID" [flags]`, ShortHelp: "List images for an IAP version.", LongHelp: "List images for an IAP version.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "iap versions images list", 200, "limit", "image-fields"); err != nil {
				return err
			}
			id := strings.TrimSpace(*versionID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--version-id")
			}
			fields, err := shared.NormalizeSelection(*imageFields, iapVersionImageFields, "--image-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap versions images list: %w", err))
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap versions images list: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			firstPageLimit := *limit
			if *paginate && firstPageLimit == 0 {
				firstPageLimit = 200
			}
			resp, err := client.GetInAppPurchaseVersionImages(requestCtx, id, asc.Limit[asc.IAPVersionImagesOption](firstPageLimit), asc.WithIAPVersionImagesNextURL(*next), asc.WithIAPVersionImagesFields(fields))
			if err != nil {
				return fmt.Errorf("iap versions images list: failed to fetch: %w", err)
			}
			if *paginate {
				aggregated, err := asc.PaginateAll(requestCtx, resp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetInAppPurchaseVersionImages(ctx, id, asc.WithIAPVersionImagesNextURL(nextURL))
				})
				if err != nil {
					return fmt.Errorf("iap versions images list: %w", err)
				}
				return d.PrintOutput(aggregated, *output.Output, *output.Pretty)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newIAPVersionImagesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images create", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "inAppPurchaseVersions", "In-app purchase version ID")
	shared.BindFlagAlias(fs, "id", "version-id")
	filePath := fs.String("file", "", "Path to image file")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "create", ShortUsage: `asc iap versions images create --version-id "VERSION_ID" --file "./image.png"`, ShortHelp: "Upload the promotional image of an IAP version.",
		LongHelp: `Reserve, upload, commit, and fetch the promotional image of an IAP version.

App Store Connect asks for a PNG or JPEG image of 1024x1024 pixels. It can
appear on the App Store when you promote the in-app purchase.

This is not the App Review screenshot. Upload that with
asc iap review-screenshots create.`, FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			vid := strings.TrimSpace(*versionID)
			if vid == "" {
				return d.RequiredFlag("--version-id")
			}
			path := strings.TrimSpace(*filePath)
			if path == "" {
				return d.RequiredFlag("--file")
			}
			file, info, err := shared.OpenValidatedImageFile(path)
			if err != nil {
				return fmt.Errorf("iap versions images create: %w", err)
			}
			defer file.Close()
			d.WarnPromotionalImageSize(path, file, info.Size(), "asc iap review-screenshots create")
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap versions images create: %w", err)
			}
			requestCtx, cancel := contextWithAssetUploadTimeout(ctx, d)
			defer cancel()
			reservation, err := client.CreateInAppPurchaseImageV2(requestCtx, vid, info.Name(), info.Size())
			if err != nil {
				return markAssetUploadDeadline(requestCtx, fmt.Errorf("iap versions images create: failed to create: %w", err))
			}
			if reservation == nil {
				return fmt.Errorf("iap versions images create: no upload operations returned")
			}
			reservedID := reservation.Data.ID
			if len(reservation.Data.Attributes.UploadOperations) == 0 {
				return fmt.Errorf("iap versions images create: no upload operations returned for reserved image %q", reservedID)
			}
			if err := asc.UploadAssetFromFile(requestCtx, file, info.Size(), reservation.Data.Attributes.UploadOperations); err != nil {
				return markAssetUploadDeadline(requestCtx, fmt.Errorf("iap versions images create: upload failed for reserved image %q: %w", reservedID, err))
			}
			uploaded := true
			committed, err := client.UpdateInAppPurchaseImageV2(requestCtx, reservedID, asc.InAppPurchaseImageV2UpdateAttributes{Uploaded: &asc.NullableBool{Value: &uploaded}})
			if err != nil {
				return markAssetUploadDeadline(requestCtx, fmt.Errorf("iap versions images create: failed to commit upload for reserved image %q: %w", reservedID, err))
			}
			if err := iapVersionImageDeliveryError(reservedID, committed); err != nil {
				return err
			}
			resp, err := client.GetInAppPurchaseImageV2(requestCtx, reservedID)
			if err != nil {
				return markAssetUploadDeadline(requestCtx, fmt.Errorf("iap versions images create: failed to fetch reserved image %q: %w", reservedID, err))
			}
			if err := iapVersionImageDeliveryError(reservedID, resp); err != nil {
				return err
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func iapVersionImageDeliveryError(imageID string, resp *asc.InAppPurchaseImageV2Response) error {
	err := shared.VersionImageDeliveryError(imageID, resp.Data.Attributes.AssetDeliveryState, "asc iap versions images view --image-id", "asc iap versions images delete --image-id")
	if err != nil {
		return fmt.Errorf("iap versions images create: %w", err)
	}
	return nil
}

func newIAPVersionImagesViewCommand(d *shared.Deps) *ffcli.Command {
	var fields []string

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName: "versions images view",
		Name:        "view",
		ShortUsage:  `asc iap versions images view --image-id "IMAGE_ID"`,
		ShortHelp:   "View a version-scoped IAP image.",
		LongHelp:    "View a version-scoped IAP image.",
		IDFlag:      "image-id",
		IDUsage:     "Image ID",
		IDType:      "inAppPurchaseImages",
		Deps:        d,
		Flags: func(fs *flag.FlagSet) func() error {
			imageFields := fs.String("image-fields", "", "fields[inAppPurchaseImages] (comma-separated)")
			return func() (err error) {
				fields, err = shared.NormalizeSelection(*imageFields, iapVersionImageFields, "--image-fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("iap versions images view: %w", err))
				}
				return nil
			}
		},
		NotFoundHint: "List the version's images with asc iap versions images list --version-id VERSION_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetInAppPurchaseImageV2(ctx, id, asc.WithIAPImageV2Fields(fields))
		},
	})
}

func newIAPVersionImagesUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions images update", flag.ExitOnError)
	id := shared.BindResourceIDFlag(fs, "image-id", "inAppPurchaseImages", "Image ID")
	uploaded := fs.String("uploaded", "", "Set upload completion state: true or false")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "update", ShortUsage: `asc iap versions images update --image-id "IMAGE_ID" --uploaded true`, ShortHelp: "Update a version-scoped IAP image.", LongHelp: "Update the upload completion state for a version-scoped IAP image.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			value := strings.TrimSpace(*id)
			if value == "" {
				return d.RequiredFlag("--image-id")
			}
			if !shared.FlagProvided(fs, "uploaded") {
				return d.RequiredFlag("--uploaded")
			}
			uploadedValue, err := strconv.ParseBool(strings.TrimSpace(*uploaded))
			if err != nil {
				return d.InvalidUsageError("iap versions images update: --uploaded must be true or false")
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap versions images update: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.UpdateInAppPurchaseImageV2(requestCtx, value, asc.InAppPurchaseImageV2UpdateAttributes{Uploaded: &asc.NullableBool{Value: &uploadedValue}})
			if err != nil {
				return fmt.Errorf("iap versions images update: failed to update: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newIAPVersionImagesDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		FlagSetName: "versions images delete",
		Name:        "delete",
		ShortUsage:  `asc iap versions images delete --image-id "IMAGE_ID" --confirm`,
		ShortHelp:   "Delete a version-scoped IAP image.",
		LongHelp:    "Delete a version-scoped IAP image.",
		IDFlag:      "image-id",
		IDUsage:     "Image ID",
		IDType:      "inAppPurchaseImages",
		Deps:        d,
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteInAppPurchaseImageV2(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
}
