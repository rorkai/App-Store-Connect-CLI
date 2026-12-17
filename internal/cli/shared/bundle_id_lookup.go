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

// SelectUniqueBundleID returns the only bundle ID in matches, which all share
// identifier. When several match, the one whose platform is in platforms is
// used; otherwise it returns an AmbiguousSelectionError naming flag.
func SelectUniqueBundleID(identifier, flag string, matches []asc.Resource[asc.BundleIDAttributes], platforms ...asc.BundleIDPlatform) (asc.Resource[asc.BundleIDAttributes], error) {
	if len(matches) == 1 {
		return matches[0], nil
	}
	var compatible []asc.Resource[asc.BundleIDAttributes]
	for _, match := range matches {
		if slices.Contains(platforms, match.Attributes.Platform) {
			compatible = append(compatible, match)
		}
	}
	if len(compatible) == 1 {
		return compatible[0], nil
	}
	candidates := make([]AmbiguousCandidate, 0, len(matches))
	for _, match := range matches {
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
			if strings.EqualFold(strings.TrimSpace(item.Attributes.Identifier), want) {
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
