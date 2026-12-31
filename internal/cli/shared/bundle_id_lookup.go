package shared

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// ErrBundleIDNotFound reports that no bundle ID has the requested identifier.
var ErrBundleIDNotFound = errors.New("bundle ID not found")

// FindBundleID returns the bundle ID whose identifier equals identifier.
// App Store Connect's filter[identifier] is a prefix/substring match, so the
// filtered list is read in full and the exact identifier is selected instead
// of trusting the first result.
func FindBundleID(ctx context.Context, client *asc.Client, identifier string) (*asc.BundleIDResponse, error) {
	matches, err := findExactBundleIDs(ctx, client, identifier, true)
	if err != nil {
		return nil, err
	}
	return &asc.BundleIDResponse{Data: matches[0]}, nil
}

// FindUniqueBundleID is FindBundleID for callers that must not pick one of
// several bundle IDs sharing an identifier, such as one per platform. It reads
// every page and selects the match with SelectUniqueBundleID.
func FindUniqueBundleID(ctx context.Context, client *asc.Client, identifier, flag string, platforms ...asc.BundleIDPlatform) (*asc.BundleIDResponse, error) {
	matches, err := findExactBundleIDs(ctx, client, identifier, false)
	if err != nil {
		return nil, err
	}
	match, err := SelectUniqueBundleID(identifier, flag, matches, platforms...)
	if err != nil {
		return nil, err
	}
	return &asc.BundleIDResponse{Data: match}, nil
}

// ResolveBundleIDResource returns the resource ID of the bundle ID that value
// names by resource ID or by exact identifier. flag is the option that holds
// value. Several exact matches are an error that lists them.
func ResolveBundleIDResource(ctx context.Context, client *asc.Client, value, flag string) (string, error) {
	bundle, err := client.GetBundleID(ctx, value)
	if err == nil {
		if bundle == nil || bundle.Data.ID == "" {
			return "", fmt.Errorf("bundle ID lookup returned no resource ID: %s", value)
		}
		return bundle.Data.ID, nil
	}
	if !asc.IsNotFound(err) {
		return "", err
	}
	resp, err := FindUniqueBundleID(ctx, client, value, flag)
	if errors.Is(err, ErrBundleIDNotFound) {
		hint := fmt.Sprintf("No bundle ID has the resource ID or identifier %q. List them with asc bundle-ids list --paginate, then rerun with %s set to a data[].id or attributes.identifier.", value, flag)
		recovery := "No bundle ID has this resource ID or identifier. List them with asc bundle-ids list --paginate and pass a data[].id or attributes.identifier as " + flag + "."
		return "", WithDiagnostic(WithRecoveryHints(NewErrorWithCause(err, asc.ErrNotFound), hint, JSONHint(recovery)), DiagnosticResourceNotFound, flag)
	}
	if err != nil {
		return "", err
	}
	return resp.Data.ID, nil
}

// ResolveDottedBundleID is ResolveBundleIDResource for a value with a dot, such
// as com.example.app. It returns any other value unchanged without a request,
// because Apple's resource IDs have no dots.
func ResolveDottedBundleID(ctx context.Context, client *asc.Client, value, flag string) (string, error) {
	if !strings.Contains(value, ".") {
		return value, nil
	}
	return ResolveBundleIDResource(ctx, client, value, flag)
}

// BundleIDPlatformError reports that identifier is registered only on
// platforms the caller cannot use. It matches ErrBundleIDNotFound.
type BundleIDPlatformError struct {
	Identifier string
	Registered []asc.BundleIDPlatform
	Required   []asc.BundleIDPlatform
}

func (e *BundleIDPlatformError) Error() string {
	return fmt.Sprintf("bundle ID %s is registered for %s, not %s", e.Identifier, joinBundleIDPlatforms(e.Registered), joinBundleIDPlatforms(e.Required))
}

func (e *BundleIDPlatformError) Unwrap() error { return ErrBundleIDNotFound }

func joinBundleIDPlatforms(platforms []asc.BundleIDPlatform) string {
	names := make([]string, 0, len(platforms))
	for _, platform := range platforms {
		names = append(names, string(platform))
	}
	return strings.Join(names, " or ")
}

// SelectUniqueBundleID returns the only bundle ID in matches, which all share
// identifier, whose platform is in platforms; with no platforms every match
// qualifies, and a match without a platform qualifies when no other does.
// When none qualifies it returns a BundleIDPlatformError, and when several do
// an AmbiguousSelectionError naming flag.
func SelectUniqueBundleID(identifier, flag string, matches []asc.Resource[asc.BundleIDAttributes], platforms ...asc.BundleIDPlatform) (asc.Resource[asc.BundleIDAttributes], error) {
	compatible := matches
	if len(platforms) > 0 {
		var unreported []asc.Resource[asc.BundleIDAttributes]
		var registered []asc.BundleIDPlatform
		compatible = nil
		for _, match := range matches {
			switch {
			case match.Attributes.Platform == "":
				unreported = append(unreported, match)
			case slices.Contains(platforms, match.Attributes.Platform):
				compatible = append(compatible, match)
			default:
				registered = append(registered, match.Attributes.Platform)
			}
		}
		if len(compatible) == 0 {
			compatible = unreported
		}
		if len(compatible) == 0 {
			return asc.Resource[asc.BundleIDAttributes]{}, &BundleIDPlatformError{Identifier: identifier, Registered: registered, Required: platforms}
		}
	}
	if len(compatible) == 1 {
		return compatible[0], nil
	}
	candidates := make([]AmbiguousCandidate, 0, len(compatible))
	for _, match := range compatible {
		candidates = append(candidates, AmbiguousCandidate{ID: match.ID, Label: match.Attributes.Identifier, Extra: string(match.Attributes.Platform)})
	}
	return asc.Resource[asc.BundleIDAttributes]{}, AmbiguousError("bundle ID", flag, identifier, candidates)
}

func findExactBundleIDs(ctx context.Context, client *asc.Client, identifier string, firstOnly bool) ([]asc.Resource[asc.BundleIDAttributes], error) {
	want := strings.TrimSpace(identifier)
	next := ""
	page := 1
	var nextGuard asc.NextPageGuard
	var matches []asc.Resource[asc.BundleIDAttributes]
	seen := make(map[string]struct{})
	for {
		opts := []asc.BundleIDsOption{asc.WithBundleIDsFilterIdentifier(identifier), asc.Limit[asc.BundleIDsOption](200)}
		if next != "" {
			opts = []asc.BundleIDsOption{asc.NextURL[asc.BundleIDsOption](next)}
		}
		resp, err := client.GetBundleIDs(ctx, opts...)
		if err != nil {
			return nil, err
		}
		for _, item := range resp.Data {
			if _, exists := seen[item.ID]; exists {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(item.Attributes.Identifier), want) {
				seen[item.ID] = struct{}{}
				matches = append(matches, item)
				if firstOnly {
					return matches, nil
				}
			}
		}
		if strings.TrimSpace(resp.Links.Next) == "" {
			if len(matches) == 0 {
				return nil, fmt.Errorf("%w: %s", ErrBundleIDNotFound, identifier)
			}
			return matches, nil
		}
		if err := nextGuard.Check(page+1, resp.Links.Next); err != nil {
			return nil, fmt.Errorf("list bundle IDs %w", err)
		}
		page++
		next = resp.Links.Next
	}
}
