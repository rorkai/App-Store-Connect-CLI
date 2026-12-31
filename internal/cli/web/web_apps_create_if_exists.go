package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// webAppCreateExistsCodes are the Apple error codes that make a failed
// POST /iris/v1/apps a candidate "already exists" conflict. Captured live on
// 2026-09-29 by re-creating disposable app 6759231657 with its own name,
// bundle ID and SKU: HTTP 409 with three errors[] entries, codes
// DUPLICATE, DUPLICATE and DUPLICATE.SAME_ACCOUNT. The detail and source of
// each entry were not captured, so which attribute each code refers to is
// unknown and nothing here keys on it; the public-API read-back is decisive.
// DUPLICATE.DIFFERENT_ACCOUNT (a name held by another team) is deliberately
// not listed: it cannot mean the caller's own app exists.
var webAppCreateExistsCodes = []string{
	"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE",
	"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.SAME_ACCOUNT",
}

// webAppCreateIfExistsModes are the --if-exists modes web apps create accepts.
// update is not offered: the create inputs that could differ on an app whose
// bundle ID, name and SKU all match (initial platform and version string,
// company name) are create-only, and changing the primary locale of an
// existing app is not what a retried create means.
var webAppCreateIfExistsModes = []shared.IfExistsMode{shared.IfExistsSkip}

func isWebAppCreateSameAccountConflict(err error) bool {
	apiErr, ok := errors.AsType[*webcore.APIError](err)
	if !ok || apiErr == nil {
		return false
	}
	codes := apiErr.AllCodes()
	if len(codes) <= 1 && webcore.IsDuplicateAppNameError(err) {
		return false
	}
	for _, code := range codes {
		if strings.EqualFold(code, "ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.SAME_ACCOUNT") {
			return true
		}
	}
	return false
}

// isWebAppCreateExistsConflict reports whether err is a web API 409 any of
// whose errors[] codes is one of webAppCreateExistsCodes.
func isWebAppCreateExistsConflict(err error) bool {
	apiErr, ok := errors.AsType[*webcore.APIError](err)
	if !ok || apiErr == nil || apiErr.Status != http.StatusConflict {
		return false
	}
	for _, code := range apiErr.AllCodes() {
		for _, candidate := range webAppCreateExistsCodes {
			if strings.EqualFold(code, candidate) {
				return true
			}
		}
	}
	return false
}

// acceptedExistingAppNames lists the names an existing app may carry and still
// be the app this invocation asked for: the requested name and, when
// --auto-rename is on, every suffixed name the rename loop could have created
// on an earlier run.
func acceptedExistingAppNames(opts AppsCreateRunOptions) []string {
	names := []string{opts.Name}
	if !opts.AutoRename {
		return names
	}
	suffix := bundleIDNameSuffix(opts.BundleID)
	if suffix == "" {
		return names
	}
	for attempt := 0; attempt < appCreateAutoRenameAttempts; attempt++ {
		if candidate := autoRenameCandidate(opts.Name, suffix, attempt); candidate != "" {
			names = append(names, candidate)
		}
		// Before 7.26.0, the name limit cut the number off a long suffix. The
		// first attempt has no number.
		if attempt > 0 {
			names = append(names, formatAppNameWithSuffix(opts.Name, fmt.Sprintf("%s-%d", suffix, attempt+1)))
		}
	}
	return names
}

// resolveWebAppCreateConflict applies --if-exists skip to a failed create.
//
// It returns handled=false when the failure is not a listed 409 or when
// neither the bundle ID nor the SKU is held by an app on this account; the
// caller then continues exactly as without --if-exists (including
// --auto-rename). It returns handled=true with a receipt when the app whose
// bundle ID matches also has the requested SKU and name, and handled=true with
// an error, which the caller must not auto-rename past, when the bundle ID or
// SKU belongs to a different app or the read-back fails.
func resolveWebAppCreateConflict(ctx context.Context, d *shared.Deps, client *asc.Client, opts AppsCreateRunOptions, createErr error) (*asc.WebAppCreateIfExistsResult, bool, error) {
	if !isWebAppCreateExistsConflict(createErr) {
		return nil, false, nil
	}

	readCtx, cancel := d.Timeout(ctx)
	defer cancel()

	byBundleID, err := client.GetApps(readCtx, asc.WithAppsBundleIDs([]string{opts.BundleID}), asc.Limit[asc.AppsOption](200))
	if err != nil {
		return nil, true, fmt.Errorf("%w (read-back after conflict failed: %w)", createErr, err)
	}
	if existing := findAppByBundleID(byBundleID, opts.BundleID); existing != nil {
		attrs := existing.Attributes
		if attrs.SKU == opts.SKU && containsExactString(acceptedExistingAppNames(opts), attrs.Name) {
			return &asc.WebAppCreateIfExistsResult{
				ID:       strings.TrimSpace(existing.ID),
				Name:     attrs.Name,
				BundleID: attrs.BundleID,
				SKU:      attrs.SKU,
				IdempotentWriteReceipt: asc.IdempotentWriteReceipt{
					AlreadyExists: true,
					Action:        asc.IdempotentWriteActionSkipped,
				},
			}, true, nil
		}
		return nil, true, fmt.Errorf(
			"%w (--if-exists skip: bundle ID %q belongs to app %s with name %q and SKU %q, which does not match the requested name %q and SKU %q; not retrying with --auto-rename)",
			createErr, opts.BundleID, strings.TrimSpace(existing.ID), attrs.Name, attrs.SKU, opts.Name, opts.SKU,
		)
	}

	bySKU, err := client.GetApps(readCtx, asc.WithAppsSKUs([]string{opts.SKU}), asc.Limit[asc.AppsOption](200))
	if err != nil {
		return nil, true, fmt.Errorf("%w (read-back after conflict failed: %w)", createErr, err)
	}
	if bySKU != nil {
		for i := range bySKU.Data {
			app := &bySKU.Data[i]
			if app.Attributes.SKU == opts.SKU {
				return nil, true, fmt.Errorf(
					"%w (--if-exists skip: SKU %q is already used by app %s with bundle ID %q; not retrying with --auto-rename)",
					createErr, opts.SKU, strings.TrimSpace(app.ID), app.Attributes.BundleID,
				)
			}
		}
	}
	return nil, false, nil
}

// webAppCreateOutcomeUnknown reports whether a failed create request may still
// have created the app: Apple answered 408 or 5xx, its answer could not be
// read or decoded, or the request failed or was canceled after it may have
// been sent. Apple has answered 500 to creates it
// applied, so a plain retry then fails with a duplicate conflict.
func webAppCreateOutcomeUnknown(err error) bool {
	if apiErr, ok := errors.AsType[*webcore.APIError](err); ok {
		return apiErr.OutcomeUnknown()
	}
	if _, ok := errors.AsType[*webcore.UnreadableResponseError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*webcore.BrokerError](err); ok || errors.Is(err, webcore.ErrWebBrokerRequest) || errors.Is(err, webcore.ErrRequestNotSent) || errfmt.IsNetworkAccessBlocked(err) {
		return false
	}
	if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Op == "dial" {
		return false
	}
	return errfmt.IsNetworkFailure(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// webChangeOutcomeUnknown reports whether the request that makes a change
// failed without a verdict from Apple.
func webChangeOutcomeUnknown(err error) bool {
	_, sent := errors.AsType[*webcore.ChangeRequestError](err)
	return sent && webAppCreateOutcomeUnknown(err)
}

// webAppCreateOutcomeUnknownHint points a create whose outcome is unknown to a
// rerun that cannot create a second app instead of a plain retry.
func webAppCreateOutcomeUnknownHint(err error, opts AppsCreateRunOptions, access string) error {
	const mayExist = "Apple may have created the app even though the request failed. "
	switch {
	case opts.IfExists == shared.IfExistsSkip:
		const hint = mayExist + "Rerunning the same command is safe: --if-exists skip leaves an existing app with this bundle ID and SKU unchanged."
		return shared.WithRecoveryHints(err, hint, hint)
	case access != "":
		bundleID, ok := shared.ShellQuote(opts.BundleID)
		if !ok {
			bundleID = "BUNDLE_ID"
		}
		return shared.WithRecoveryTemplate(err, mayExist+"Do not rerun the create until asc apps list --bundle-id BUNDLE_ID shows whether it exists.", "BUNDLE_ID", bundleID)
	}
	const jsonHint = mayExist + "Do not rerun the plain create; rerun the same command with --if-exists skip, which leaves an existing app with this bundle ID and SKU unchanged."
	text := jsonHint
	if rerun := webAppsCreateSkipRerun(opts); rerun != "" {
		text = mayExist + "Do not rerun the plain create; rerun with --if-exists skip, which leaves an existing app with this bundle ID and SKU unchanged: " + rerun
	}
	return shared.WithRecoveryHints(err, text, jsonHint)
}

func webAppCreateAccessConflictHint(err error, opts AppsCreateRunOptions) error {
	const jsonHint = "An app with this bundle ID, SKU, or name may already exist on this account, and the requested --access change was not applied (--if-exists skip cannot be combined with --access). Check asc apps list --bundle-id BUNDLE_ID and asc apps list --sku SKU, passing the same --profile and --strict-auth flags as the failed command; verify whether the matching app already exists before applying app access separately, or choose a different --name, --bundle-id, or --sku before retrying."
	rootFlags, ok := shared.RootFlagsForNextCommand()
	if !ok {
		const fallback = "An app with this bundle ID, SKU, or name may already exist on this account, and the requested --access change was not applied (--if-exists skip cannot be combined with --access). Check the same account for an existing app with this bundle ID or SKU before applying app access separately, or choose a different --name, --bundle-id, or --sku before retrying."
		return shared.WithRecoveryHints(err, fallback, jsonHint)
	}
	bundleID, ok := shared.ShellQuote(opts.BundleID)
	if !ok {
		bundleID = "BUNDLE_ID"
	}
	sku, ok := shared.ShellQuote(opts.SKU)
	if !ok {
		sku = "SKU"
	}
	prefix := "asc"
	if len(rootFlags) > 0 {
		prefix += " " + strings.Join(rootFlags, " ")
	}
	text := fmt.Sprintf(
		"An app with this bundle ID, SKU, or name may already exist on this account, and the requested --access change was not applied (--if-exists skip cannot be combined with --access). Check %s apps list --bundle-id %s and %s apps list --sku %s; verify whether the matching app already exists before applying app access separately, or choose a different --name, --bundle-id, or --sku before retrying.",
		prefix, bundleID, prefix, sku,
	)
	return shared.WithRecoveryHints(err, text, jsonHint)
}

// webAppsCreateSkipRerun renders the --if-exists skip rerun of a create with
// the selectors skip reads back and every creation option that differs from
// its default, or "" when a value has no shell-neutral rendering.
func webAppsCreateSkipRerun(opts AppsCreateRunOptions) string {
	parts, ok := shared.IfExistsRerunCommand("asc web apps create")
	if !ok {
		return ""
	}
	flags := [][2]string{{"--name", opts.Name}, {"--bundle-id", opts.BundleID}, {"--sku", opts.SKU}, {"--apple-id", opts.AppleID}}
	for _, option := range [][3]string{
		{"--primary-locale", opts.PrimaryLocale, appCreateDefaultPrimaryLocale},
		{"--platform", opts.Platform, appCreateDefaultPlatform},
		{"--version", opts.Version, appCreateDefaultVersion},
		{"--company-name", opts.CompanyName, ""},
	} {
		if option[1] != option[2] {
			flags = append(flags, [2]string{option[0], option[1]})
		}
	}
	for _, flag := range flags {
		if flag[1] == "" {
			continue
		}
		quoted, ok := shared.ShellQuoteFlagValue(flag[1])
		if !ok {
			return ""
		}
		parts = append(parts, flag[0], quoted)
	}
	if !opts.AutoRename {
		parts = append(parts, "--auto-rename=false")
	}
	return strings.Join(append(parts, "--if-exists", "skip"), " ")
}

func findAppByBundleID(resp *asc.AppsResponse, bundleID string) *asc.Resource[asc.AppAttributes] {
	if resp == nil {
		return nil
	}
	for i := range resp.Data {
		if strings.EqualFold(strings.TrimSpace(resp.Data[i].Attributes.BundleID), bundleID) {
			return &resp.Data[i]
		}
	}
	return nil
}

func containsExactString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
