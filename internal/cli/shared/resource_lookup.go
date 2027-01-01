package shared

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

var (
	errSelectorNotFound  = errors.New("selector not found")
	errSelectorAmbiguous = errors.New("selector ambiguous")
)

type selectorNotFoundError struct {
	resourceName string
	fieldName    string
	selector     string
}

func (e selectorNotFoundError) Error() string {
	return fmt.Sprintf("%s %s %q not found", e.resourceName, e.fieldName, e.selector)
}

func (e selectorNotFoundError) Is(target error) bool {
	return target == errSelectorNotFound
}

// Diagnostic classifies the miss as a missing resource. The selector flag is
// left unset because commands bind the selector to different flags.
func (e selectorNotFoundError) Diagnostic() Diagnostic {
	return Diagnostic{Code: DiagnosticResourceNotFound}
}

// appSelectorNotFoundError records the app a selector was resolved in, so the
// caller can say where that app came from.
type appSelectorNotFoundError struct {
	error
	appID string
}

func (e appSelectorNotFoundError) Unwrap() error { return e.error }

// SelectorNotFoundAppID returns the app in which a selector matched nothing.
func SelectorNotFoundAppID(err error) (string, bool) {
	miss, ok := errors.AsType[appSelectorNotFoundError](err)
	return miss.appID, ok
}

// withSelectorNotFoundHint names the command that lists the app's resources
// when a selector matches none of them.
func withSelectorNotFoundHint(err error, appID string, resourceName, listCommand JSONHint) error {
	if !errors.Is(err, errSelectorNotFound) {
		return err
	}
	hint := "No " + resourceName + " in the app has this ID, product ID, or exact name. List them with " + listCommand + " and use a data[].id."
	return WithRecoveryHints(appSelectorNotFoundError{error: err, appID: appID}, string(hint), hint)
}

func withProductIDNotFoundHint(err error, appID string, resourceName, listCommand JSONHint) error {
	if !errors.Is(err, errSelectorNotFound) {
		return err
	}
	hint := "No " + resourceName + " in the app has this product ID. List them with " + listCommand + " and use a data[].attributes.productId, or pass a resource ID with --id instead."
	return WithRecoveryHints(appSelectorNotFoundError{error: err, appID: appID}, string(hint), hint)
}

type selectorAmbiguousError struct {
	resourceName string
	fieldName    string
	selector     string
	matches      []ExactSelectorCandidate
	// flag overrides the default stable-selector flag named in the message.
	flag string
}

func (e selectorAmbiguousError) Error() string {
	return e.ambiguous().Error()
}

// Unwrap exposes the rendered ambiguity error so callers can detect stable
// selector ambiguity with IsAmbiguousSelection and read the candidates.
func (e selectorAmbiguousError) Unwrap() error { return e.ambiguous() }

func (e selectorAmbiguousError) ambiguous() *AmbiguousSelectionError {
	flag := strings.TrimSpace(e.flag)
	if flag == "" {
		flag = SelectorFlagForResource(e.resourceName)
	}
	displayTextLimit := 0
	switch strings.TrimSpace(e.resourceName) {
	case "in-app purchase", "subscription", "subscription group":
		displayTextLimit = AmbiguousDiagnosticTextLimit
	}
	return &AmbiguousSelectionError{
		Kind:             e.resourceName,
		Description:      fmt.Sprintf("%q by %s", e.selector, e.fieldName),
		Flag:             flag,
		Candidates:       ExactSelectorAmbiguousCandidates(e.matches),
		DisplayTextLimit: displayTextLimit,
	}
}

// SelectorFlagForResource names the stable-selector flag that accepts an
// explicit ASC ID for a resource kind resolved by ResolveIAPID,
// ResolveSubscriptionID, or ResolveExactSelectorCandidate. Commands that bind
// a different flag wrap the resolver error with WithSelectorFlag.
func SelectorFlagForResource(resourceName string) string {
	switch strings.TrimSpace(resourceName) {
	case "in-app purchase":
		return "--iap-id"
	case "subscription":
		return "--subscription-id"
	case "subscription group":
		return "--group-id"
	default:
		return ""
	}
}

// WithSelectorFlag names the flag that accepts an explicit ASC ID in an
// ambiguous stable-selector error, for commands whose selector flag differs
// from the default for the resource kind. Other errors pass through
// unchanged.
func WithSelectorFlag(err error, flag string) error {
	var ambiguous selectorAmbiguousError
	if !errors.As(err, &ambiguous) {
		return err
	}
	ambiguous.flag = strings.TrimSpace(flag)
	return ambiguous
}

// ExactSelectorAmbiguousCandidates converts selector matches into ambiguity
// candidates (ID, product ID, name).
func ExactSelectorAmbiguousCandidates(matches []ExactSelectorCandidate) []AmbiguousCandidate {
	candidates := make([]AmbiguousCandidate, 0, len(matches))
	for _, match := range matches {
		candidates = append(candidates, AmbiguousCandidate{
			ID:    strings.TrimSpace(match.ID),
			Label: strings.TrimSpace(match.ProductID),
			Extra: strings.TrimSpace(match.Name),
		})
	}
	return candidates
}

func (e selectorAmbiguousError) Is(target error) bool {
	return target == errSelectorAmbiguous
}

// ExactSelectorCandidate is a resource that can be matched by ASC ID, product ID, or current name.
type ExactSelectorCandidate struct {
	ID        string
	ProductID string
	Name      string
}

type iapSelectorClient interface {
	GetInAppPurchasesV2(ctx context.Context, appID string, opts ...asc.IAPOption) (*asc.InAppPurchasesV2Response, error)
}

type subscriptionSelectorClient interface {
	GetSubscriptionGroups(ctx context.Context, appID string, opts ...asc.SubscriptionGroupsOption) (*asc.SubscriptionGroupsResponse, error)
	GetSubscriptions(ctx context.Context, groupID string, opts ...asc.SubscriptionsOption) (*asc.SubscriptionsResponse, error)
}

// SelectorNeedsLookup reports whether a selector needs app-scoped lookup instead of direct ASC ID passthrough.
func SelectorNeedsLookup(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	return !isNumericSelectorID(value)
}

// ForProductRead is ForRead for an in-app purchase or subscription selector. Only
// a value with the form of an ID names the product by itself: a product ID or a
// name is still looked up in the default app.
func (s AppSelector) ForProductRead(selector string) AppSelector {
	if !looksLikeAppleID(strings.TrimSpace(selector)) {
		return s
	}
	return s.ForRead(selector)
}

// SuggestedWriteApp is the --app value of a write that a product read suggests.
// The write checks the default app and the read of an ID does not, so a default
// app that was not checked becomes a placeholder for the owning app.
func (s AppSelector) SuggestedWriteApp(selector string) string {
	if checked := s.ForProductRead(selector); checked.Value != s.Value {
		return "APP_ID"
	}
	return s.Value
}

// RequireAppForStableSelector returns a usage error, with its "Error:" line on
// d's stderr, when a non-numeric selector needs app context.
func (d *Deps) RequireAppForStableSelector(appID, selector, flagName string) error {
	return requireAppForStableSelectorTo(d.IO.ErrOut, appID, selector, flagName)
}

func requireAppForStableSelectorTo(stderr io.Writer, appID, selector, flagName string) error {
	if !SelectorNeedsLookup(selector) {
		return nil
	}
	if strings.TrimSpace(appID) != "" {
		return nil
	}
	return WithDiagnostic(
		missingUsageErrorfTo(stderr, "--app is required (or set ASC_APP_ID) when %s is a product ID or name", strings.TrimSpace(flagName)),
		DiagnosticRequiredInputMissing,
		"--app",
	)
}

// productIDFlag is --product-id on a command that also selects by idFlag.
// It sets idFlag's value, and records that the value is a product ID, which
// the command looks up in the selected app even when it is numeric.
type productIDFlag struct {
	target *flag.Flag
	given  bool
}

func (f *productIDFlag) String() string {
	if f == nil || f.target == nil {
		return ""
	}
	return f.target.Value.String()
}

func (f *productIDFlag) Set(value string) error {
	f.given = true
	return f.target.Value.Set(value)
}

// BindProductIDFlag accepts a hidden --product-id beside idFlag, which must
// already be bound on fs. The returned func reports whether --product-id was
// given, so its value is always looked up as a product ID.
func BindProductIDFlag(fs *flag.FlagSet, idFlag string) func() bool {
	value := &productIDFlag{target: boundFlag(fs, "product-id", idFlag)}
	fs.Var(value, "product-id", "Product ID, looked up in --app (or ASC_APP_ID)")
	HideFlagFromHelp(fs.Lookup("product-id"))
	return func() bool { return value.given }
}

// RequireAppForProductID returns a usage error, with its "Error:" line on d's
// stderr, when --product-id is given with idFlag or without app context.
func (d *Deps) RequireAppForProductID(fs *flag.FlagSet, idFlag, appID string) error {
	if FlagProvided(fs, idFlag) {
		return WithDiagnostic(d.InvalidUsageErrorf("--%s and --product-id are mutually exclusive", idFlag), DiagnosticConflictingInput, "--product-id")
	}
	if strings.TrimSpace(appID) != "" {
		return nil
	}
	return WithDiagnostic(
		d.MissingUsageErrorf("--app is required (or set ASC_APP_ID) when --product-id is given"),
		DiagnosticRequiredInputMissing,
		"--app",
	)
}

// ResolveExactSelectorCandidate resolves a unique candidate by exact product ID first, then exact current name.
func ResolveExactSelectorCandidate(selector, resourceName string, candidates []ExactSelectorCandidate) (ExactSelectorCandidate, error) {
	candidate, err := resolveExactProductIDCandidate(selector, resourceName, candidates)
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}
	return resolveExactNameCandidate(selector, resourceName, candidates)
}

// ResolveIAPID resolves an in-app purchase selector to its canonical ASC ID.
func ResolveIAPID(ctx context.Context, client iapSelectorClient, appID, selector string) (string, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return "", nil
	}
	resolvedAppID := strings.TrimSpace(appID)
	needsLookup := SelectorNeedsLookup(selector)
	if !needsLookup && resolvedAppID == "" {
		return selector, nil
	}
	if resolvedAppID == "" {
		return "", fmt.Errorf("app context is %w to resolve in-app purchase selector %q", inputerror.ErrRequired, selector)
	}
	if client == nil {
		return "", fmt.Errorf("in-app purchase lookup client is %w", inputerror.ErrRequired)
	}

	candidate, err := resolveIAPCandidate(ctx, client, resolvedAppID, selector)
	if err != nil {
		return "", withSelectorNotFoundHint(err, resolvedAppID, "in-app purchase", "asc iap list --app APP_ID --paginate --output json")
	}
	return candidate.ID, nil
}

func ResolveIAPIDWithAppSelector(ctx context.Context, client *asc.Client, appSelector AppSelector, selector string) (string, error) {
	appID, err := ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return "", err
	}
	id, err := ResolveIAPID(ctx, client, appID, selector)
	return id, withScopedAppNotFound(err, appSelector)
}

// ResolveSubscriptionID resolves a subscription selector to its canonical ASC ID.
func ResolveSubscriptionID(ctx context.Context, client subscriptionSelectorClient, appID, selector string) (string, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return "", nil
	}
	resolvedAppID := strings.TrimSpace(appID)
	needsLookup := SelectorNeedsLookup(selector)
	if !needsLookup && resolvedAppID == "" {
		return selector, nil
	}
	if resolvedAppID == "" {
		return "", fmt.Errorf("app context is %w to resolve subscription selector %q", inputerror.ErrRequired, selector)
	}
	if client == nil {
		return "", fmt.Errorf("subscription lookup client is %w", inputerror.ErrRequired)
	}

	candidate, err := resolveSubscriptionCandidate(ctx, client, resolvedAppID, selector)
	if err != nil {
		return "", withSelectorNotFoundHint(err, resolvedAppID, "subscription", "asc subscriptions list --app APP_ID --paginate --output json")
	}
	return candidate.ID, nil
}

func ResolveSubscriptionIDWithAppSelector(ctx context.Context, client *asc.Client, appSelector AppSelector, selector string) (string, error) {
	appID, err := ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return "", err
	}
	id, err := ResolveSubscriptionID(ctx, client, appID, selector)
	return id, withScopedAppNotFound(err, appSelector)
}

// ResolveIAPProductIDWithAppSelector resolves an in-app purchase by exact product ID only.
func ResolveIAPProductIDWithAppSelector(ctx context.Context, client *asc.Client, appSelector AppSelector, productID string) (string, error) {
	appID, err := ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return "", err
	}
	productID = strings.TrimSpace(productID)
	candidates, err := listIAPCandidates(ctx, client, appID, asc.WithIAPProductIDs([]string{productID}))
	if err != nil {
		return "", withScopedAppNotFound(fmt.Errorf("resolve in-app purchase by product ID: %w", err), appSelector)
	}
	candidate, err := resolveExactProductIDCandidate(productID, "in-app purchase", candidates)
	if err != nil {
		return "", withProductIDNotFoundHint(err, appID, "in-app purchase", "asc iap list --app APP_ID --paginate --output json")
	}
	return candidate.ID, nil
}

// ResolveSubscriptionProductIDWithAppSelector resolves a subscription by exact product ID only.
func ResolveSubscriptionProductIDWithAppSelector(ctx context.Context, client *asc.Client, appSelector AppSelector, productID string) (string, error) {
	appID, err := ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return "", err
	}
	productID = strings.TrimSpace(productID)
	candidates, err := listSubscriptionCandidates(ctx, client, appID, asc.WithSubscriptionsProductIDs([]string{productID}))
	if err != nil {
		return "", withScopedAppNotFound(fmt.Errorf("resolve subscription by product ID: %w", err), appSelector)
	}
	candidate, err := resolveExactProductIDCandidate(productID, "subscription", candidates)
	if err != nil {
		return "", withProductIDNotFoundHint(err, appID, "subscription", "asc subscriptions list --app APP_ID --paginate --output json")
	}
	return candidate.ID, nil
}

// withScopedAppNotFound attributes App Store Connect's 404 for the selected
// app to --app when the user passed it, so a later not-found recovery for the
// resource selector does not claim it.
func withScopedAppNotFound(err error, appSelector AppSelector) error {
	if !asc.IsMissingResourceOfType(err, "apps") {
		return err
	}
	parameter := ""
	if appSelector.Source == AppSelectorFromFlag {
		parameter = "--app"
	}
	return WithDiagnostic(err, DiagnosticResourceNotFound, parameter)
}

func resolveIAPCandidate(ctx context.Context, client iapSelectorClient, appID, selector string) (ExactSelectorCandidate, error) {
	candidates, err := listIAPCandidates(ctx, client, appID, asc.WithIAPProductIDs([]string{selector}))
	if err != nil {
		return ExactSelectorCandidate{}, fmt.Errorf("resolve in-app purchase by product ID: %w", err)
	}

	candidate, err := resolveExactProductIDCandidate(selector, "in-app purchase", candidates)
	if err == nil && looksLikeAppleID(selector) {
		candidates, err = listIAPCandidates(ctx, client, appID)
		if err != nil {
			return ExactSelectorCandidate{}, fmt.Errorf("resolve in-app purchase by ID: %w", err)
		}
		return candidate, rejectOtherResourceWithID(selector, "in-app purchase", candidate, candidates)
	}
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}
	if isNumericSelectorID(selector) {
		candidates, err = listIAPCandidates(ctx, client, appID)
		if err != nil {
			return ExactSelectorCandidate{}, fmt.Errorf("resolve in-app purchase by ID: %w", err)
		}
		candidate, err = resolveExactResourceIDCandidate(selector, "in-app purchase", candidates)
		if err == nil {
			return candidate, nil
		}
		if !errors.Is(err, errSelectorNotFound) {
			return candidate, err
		}
		candidate, err = resolveExactNameCandidate(selector, "in-app purchase", candidates)
		if errors.Is(err, errSelectorNotFound) {
			return ExactSelectorCandidate{}, fmt.Errorf("in-app purchase resource ID %q is not a member of selected app %q: %w", selector, appID, err)
		}
		return candidate, err
	}

	candidates, err = listIAPCandidates(ctx, client, appID, asc.WithIAPNames([]string{selector}))
	if err != nil {
		return ExactSelectorCandidate{}, fmt.Errorf("resolve in-app purchase by name: %w", err)
	}

	candidate, err = resolveExactNameCandidate(selector, "in-app purchase", candidates)
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}

	candidates, err = listIAPCandidates(ctx, client, appID)
	if err != nil {
		return ExactSelectorCandidate{}, fmt.Errorf("resolve in-app purchase by name: %w", err)
	}

	candidate, err = resolveExactResourceIDCandidate(selector, "in-app purchase", candidates)
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}

	return resolveExactNameCandidate(selector, "in-app purchase", candidates)
}

func resolveSubscriptionCandidate(ctx context.Context, client subscriptionSelectorClient, appID, selector string) (ExactSelectorCandidate, error) {
	if isNumericSelectorID(selector) {
		candidates, err := listAppSubscriptionCandidates(ctx, client, appID)
		if err != nil {
			return ExactSelectorCandidate{}, fmt.Errorf("resolve subscription by ID: %w", err)
		}
		return resolveNumericSubscriptionCandidate(appID, selector, candidates)
	}

	candidates, err := listSubscriptionCandidates(ctx, client, appID, asc.WithSubscriptionsProductIDs([]string{selector}))
	if err != nil {
		return ExactSelectorCandidate{}, fmt.Errorf("resolve subscription by product ID: %w", err)
	}

	candidate, err := resolveExactProductIDCandidate(selector, "subscription", candidates)
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}

	candidates, err = listSubscriptionCandidates(ctx, client, appID, asc.WithSubscriptionsNames([]string{selector}))
	if err != nil {
		return ExactSelectorCandidate{}, fmt.Errorf("resolve subscription by name: %w", err)
	}

	candidate, err = resolveExactNameCandidate(selector, "subscription", candidates)
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}

	candidates, err = listSubscriptionCandidates(ctx, client, appID)
	if err != nil {
		return ExactSelectorCandidate{}, fmt.Errorf("resolve subscription by name: %w", err)
	}

	candidate, err = resolveExactResourceIDCandidate(selector, "subscription", candidates)
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}

	return resolveExactNameCandidate(selector, "subscription", candidates)
}

// resolveNumericSubscriptionCandidate matches a numeric selector as a product
// ID, a resource ID and a name, in that order, among all subscriptions of appID.
func resolveNumericSubscriptionCandidate(appID, selector string, candidates []ExactSelectorCandidate) (ExactSelectorCandidate, error) {
	candidate, err := resolveExactProductIDCandidate(selector, "subscription", candidates)
	if err == nil && looksLikeAppleID(selector) {
		return candidate, rejectOtherResourceWithID(selector, "subscription", candidate, candidates)
	}
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}
	candidate, err = resolveExactResourceIDCandidate(selector, "subscription", candidates)
	if err == nil || !errors.Is(err, errSelectorNotFound) {
		return candidate, err
	}
	candidate, err = resolveExactNameCandidate(selector, "subscription", candidates)
	if errors.Is(err, errSelectorNotFound) {
		return ExactSelectorCandidate{}, fmt.Errorf("subscription resource ID %q is not a member of selected app %q: %w", selector, appID, err)
	}
	return candidate, err
}

func listIAPCandidates(ctx context.Context, client iapSelectorClient, appID string, opts ...asc.IAPOption) ([]ExactSelectorCandidate, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	opts = append([]asc.IAPOption{asc.Limit[asc.IAPOption](200)}, opts...)
	firstPage, err := client.GetInAppPurchasesV2(ctx, appID, opts...)
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, nil
	}

	candidates := make([]ExactSelectorCandidate, 0, len(firstPage.Data))
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			path := fmt.Sprintf("/v1/apps/%s/inAppPurchasesV2", strings.TrimSpace(appID))
			nextURL, err := ScopedPaginationURL(nextURL, path)
			if err != nil {
				return nil, err
			}
			return client.GetInAppPurchasesV2(ctx, appID, asc.NextURL[asc.IAPOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.InAppPurchasesV2Response)
			if !ok {
				return fmt.Errorf("unexpected in-app purchases pagination type %T", page)
			}
			appendUniqueSelectorCandidates(&candidates, mapIAPCandidates(resp.Data))
			return nil
		},
	); err != nil {
		return nil, err
	}

	return candidates, nil
}

func listSubscriptionCandidates(ctx context.Context, client subscriptionSelectorClient, appID string, opts ...asc.SubscriptionsOption) ([]ExactSelectorCandidate, error) {
	groupIDs, err := ListSubscriptionGroupIDs(ctx, client, appID)
	if err != nil {
		return nil, err
	}

	candidates := make([]ExactSelectorCandidate, 0)
	for _, groupID := range groupIDs {
		groupCandidates, err := listSubscriptionsForGroup(ctx, client, groupID, opts...)
		if err != nil {
			return nil, err
		}
		appendUniqueSelectorCandidates(&candidates, groupCandidates)
	}

	return candidates, nil
}

// includedSubscriptionsLimit is Apple's maximum for limit[subscriptions].
const includedSubscriptionsLimit = 50

// listAppSubscriptionCandidates reads all subscriptions of the app together
// with its groups. Only a group that came without all of its subscriptions is
// read on its own.
func listAppSubscriptionCandidates(ctx context.Context, client subscriptionSelectorClient, appID string) ([]ExactSelectorCandidate, error) {
	candidates := make([]ExactSelectorCandidate, 0)
	var incomplete []string
	seen := make(map[string]struct{})
	err := eachSubscriptionGroupsPage(ctx, client, appID, func(page *asc.SubscriptionGroupsResponse) error {
		var resources []asc.Resource[asc.SubscriptionAttributes]
		if len(page.Included) > 0 {
			if err := json.Unmarshal(page.Included, &resources); err != nil {
				return fmt.Errorf("parse included subscriptions: %w", err)
			}
		}
		included := make(map[string]asc.Resource[asc.SubscriptionAttributes], len(resources))
		for _, resource := range resources {
			if resource.Type == asc.ResourceTypeSubscriptions {
				included[resource.ID] = resource
			}
		}
		for _, group := range page.Data {
			groupID := strings.TrimSpace(group.ID)
			if _, ok := seen[groupID]; ok || groupID == "" {
				continue
			}
			seen[groupID] = struct{}{}
			subscriptions, ok := includedGroupSubscriptions(group.Relationships, included)
			if !ok {
				incomplete = append(incomplete, groupID)
				continue
			}
			appendUniqueSelectorCandidates(&candidates, mapSubscriptionCandidates(subscriptions))
		}
		return nil
	},
		asc.WithSubscriptionGroupsInclude([]string{"subscriptions"}),
		asc.WithSubscriptionGroupsSubscriptionFields([]string{"productId", "name"}),
		asc.WithSubscriptionGroupsSubscriptionsLimit(includedSubscriptionsLimit),
	)
	if err != nil {
		return nil, err
	}

	for _, groupID := range incomplete {
		groupCandidates, err := listSubscriptionsForGroup(ctx, client, groupID)
		if err != nil {
			return nil, err
		}
		appendUniqueSelectorCandidates(&candidates, groupCandidates)
	}

	return candidates, nil
}

// includedGroupSubscriptions returns the subscriptions that a group's
// relationships name, and false unless included holds every one of them with
// its product ID and name.
func includedGroupSubscriptions(relationships json.RawMessage, included map[string]asc.Resource[asc.SubscriptionAttributes]) ([]asc.Resource[asc.SubscriptionAttributes], bool) {
	var group asc.SubscriptionGroupRelationships
	if len(relationships) == 0 || json.Unmarshal(relationships, &group) != nil || group.Subscriptions == nil {
		return nil, false
	}
	linked := group.Subscriptions.Data
	if total, ok := asc.ParsePagingTotalOK(group.Subscriptions.Meta); !ok || total != len(linked) {
		return nil, false
	}
	subscriptions := make([]asc.Resource[asc.SubscriptionAttributes], 0, len(linked))
	for _, link := range linked {
		subscription := included[link.ID]
		if subscription.Attributes.ProductID == "" || subscription.Attributes.Name == "" {
			return nil, false
		}
		subscriptions = append(subscriptions, subscription)
	}
	return subscriptions, true
}

// ListSubscriptionGroupIDs returns the IDs of every subscription group of appID.
func ListSubscriptionGroupIDs(ctx context.Context, client subscriptionSelectorClient, appID string) ([]string, error) {
	var groupIDs []string
	err := eachSubscriptionGroupsPage(ctx, client, appID, func(page *asc.SubscriptionGroupsResponse) error {
		for _, group := range page.Data {
			groupID := strings.TrimSpace(group.ID)
			if groupID == "" || slices.Contains(groupIDs, groupID) {
				continue
			}
			groupIDs = append(groupIDs, groupID)
		}
		return nil
	})
	return groupIDs, err
}

func eachSubscriptionGroupsPage(ctx context.Context, client subscriptionSelectorClient, appID string, visit func(*asc.SubscriptionGroupsResponse) error, opts ...asc.SubscriptionGroupsOption) error {
	ctx = asc.WithNoRedirectReads(ctx)
	opts = append([]asc.SubscriptionGroupsOption{asc.Limit[asc.SubscriptionGroupsOption](200)}, opts...)
	firstPage, err := client.GetSubscriptionGroups(ctx, appID, opts...)
	if err != nil {
		return err
	}
	if firstPage == nil {
		return nil
	}

	return asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			path := fmt.Sprintf("/v1/apps/%s/subscriptionGroups", strings.TrimSpace(appID))
			nextURL, err := ScopedPaginationURL(nextURL, path)
			if err != nil {
				return nil, err
			}
			return client.GetSubscriptionGroups(ctx, appID, asc.NextURL[asc.SubscriptionGroupsOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionGroupsResponse)
			if !ok {
				return fmt.Errorf("unexpected subscription groups pagination type %T", page)
			}
			return visit(resp)
		},
	)
}

func listSubscriptionsForGroup(ctx context.Context, client subscriptionSelectorClient, groupID string, opts ...asc.SubscriptionsOption) ([]ExactSelectorCandidate, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	opts = append([]asc.SubscriptionsOption{asc.Limit[asc.SubscriptionsOption](200)}, opts...)
	firstPage, err := client.GetSubscriptions(ctx, groupID, opts...)
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, nil
	}

	candidates := make([]ExactSelectorCandidate, 0, len(firstPage.Data))
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			path := fmt.Sprintf("/v1/subscriptionGroups/%s/subscriptions", strings.TrimSpace(groupID))
			nextURL, err := ScopedPaginationURL(nextURL, path)
			if err != nil {
				return nil, err
			}
			return client.GetSubscriptions(ctx, groupID, asc.NextURL[asc.SubscriptionsOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionsResponse)
			if !ok {
				return fmt.Errorf("unexpected subscriptions pagination type %T", page)
			}
			appendUniqueSelectorCandidates(&candidates, mapSubscriptionCandidates(resp.Data))
			return nil
		},
	); err != nil {
		return nil, err
	}

	return candidates, nil
}

func ScopedPaginationURL(nextURL, expectedPath string) (string, error) {
	trimmed := strings.TrimSpace(nextURL)
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid pagination URL: %w", err)
	}
	if parsed.Scheme == "" {
		if parsed.Host != "" || strings.HasPrefix(trimmed, "//") || !strings.HasPrefix(parsed.Path, "/") {
			return "", fmt.Errorf("pagination URL must be a root-relative path or HTTPS App Store Connect URL")
		}
	} else {
		if !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" || parsed.User != nil || !asc.IsAPIHost(parsed.Host) {
			return "", fmt.Errorf("pagination URL must be an HTTPS App Store Connect URL")
		}
		parsed.Scheme = "https"
		trimmed = parsed.String()
	}
	if parsed.Path != expectedPath {
		return "", fmt.Errorf("pagination URL escaped scoped collection: expected path %q, got %q", expectedPath, parsed.Path)
	}
	return trimmed, nil
}

func mapIAPCandidates(resources []asc.Resource[asc.InAppPurchaseV2Attributes]) []ExactSelectorCandidate {
	candidates := make([]ExactSelectorCandidate, 0, len(resources))
	for _, resource := range resources {
		candidates = append(candidates, ExactSelectorCandidate{
			ID:        strings.TrimSpace(resource.ID),
			ProductID: strings.TrimSpace(resource.Attributes.ProductID),
			Name:      strings.TrimSpace(resource.Attributes.Name),
		})
	}
	return candidates
}

func mapSubscriptionCandidates(resources []asc.Resource[asc.SubscriptionAttributes]) []ExactSelectorCandidate {
	candidates := make([]ExactSelectorCandidate, 0, len(resources))
	for _, resource := range resources {
		candidates = append(candidates, ExactSelectorCandidate{
			ID:        strings.TrimSpace(resource.ID),
			ProductID: strings.TrimSpace(resource.Attributes.ProductID),
			Name:      strings.TrimSpace(resource.Attributes.Name),
		})
	}
	return candidates
}

func appendUniqueSelectorCandidates(dst *[]ExactSelectorCandidate, candidates []ExactSelectorCandidate) {
	if len(candidates) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(*dst))
	for _, candidate := range *dst {
		if candidate.ID == "" {
			continue
		}
		seen[candidate.ID] = struct{}{}
	}
	for _, candidate := range candidates {
		if candidate.ID == "" {
			continue
		}
		if _, ok := seen[candidate.ID]; ok {
			continue
		}
		seen[candidate.ID] = struct{}{}
		*dst = append(*dst, candidate)
	}
}

func resolveExactProductIDCandidate(selector, resourceName string, candidates []ExactSelectorCandidate) (ExactSelectorCandidate, error) {
	return resolveUniqueSelectorCandidate(
		selector,
		resourceName,
		"product ID",
		candidates,
		func(candidate ExactSelectorCandidate, selector string) bool {
			return strings.TrimSpace(candidate.ProductID) == selector
		},
	)
}

func resolveExactNameCandidate(selector, resourceName string, candidates []ExactSelectorCandidate) (ExactSelectorCandidate, error) {
	return resolveUniqueSelectorCandidate(
		selector,
		resourceName,
		"name",
		candidates,
		func(candidate ExactSelectorCandidate, selector string) bool {
			return strings.EqualFold(strings.TrimSpace(candidate.Name), selector)
		},
	)
}

func resolveExactResourceIDCandidate(selector, resourceName string, candidates []ExactSelectorCandidate) (ExactSelectorCandidate, error) {
	return resolveUniqueSelectorCandidate(
		selector,
		resourceName,
		"ID",
		candidates,
		func(candidate ExactSelectorCandidate, selector string) bool {
			return strings.TrimSpace(candidate.ID) == selector
		},
	)
}

// rejectOtherResourceWithID reports a selector that is the product ID of match
// and the ID of another resource, so neither is changed by mistake.
func rejectOtherResourceWithID(selector, resourceName string, match ExactSelectorCandidate, candidates []ExactSelectorCandidate) error {
	other, err := resolveExactResourceIDCandidate(selector, resourceName, candidates)
	if err != nil || other.ID == match.ID {
		return nil
	}
	return WithDiagnostic(
		NewValidationError(fmt.Errorf("%s %q is the ID of %q and the product ID of %q; pass product ID %q for the first or ID %q for the second", resourceName, selector, other.Name, match.Name, other.ProductID, match.ID)),
		DiagnosticConflictingInput,
		"",
	)
}

func resolveUniqueSelectorCandidate(
	selector string,
	resourceName string,
	fieldName string,
	candidates []ExactSelectorCandidate,
	match func(candidate ExactSelectorCandidate, selector string) bool,
) (ExactSelectorCandidate, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return ExactSelectorCandidate{}, selectorNotFoundError{resourceName: resourceName, fieldName: fieldName, selector: selector}
	}

	matches := make([]ExactSelectorCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if !match(candidate, selector) {
			continue
		}
		matches = append(matches, candidate)
	}

	switch len(matches) {
	case 0:
		return ExactSelectorCandidate{}, selectorNotFoundError{resourceName: resourceName, fieldName: fieldName, selector: selector}
	case 1:
		return matches[0], nil
	default:
		return ExactSelectorCandidate{}, selectorAmbiguousError{
			resourceName: resourceName,
			fieldName:    fieldName,
			selector:     selector,
			matches:      matches,
		}
	}
}

func isNumericSelectorID(value string) bool {
	for _, ch := range strings.TrimSpace(value) {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return strings.TrimSpace(value) != ""
}
