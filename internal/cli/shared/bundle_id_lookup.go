package shared

import (
	"context"
	"errors"
	"fmt"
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
// every page and returns an AmbiguousSelectionError naming flag when more than
// one bundle ID matches exactly.
func FindUniqueBundleID(ctx context.Context, client *asc.Client, identifier, flag string) (*asc.BundleIDResponse, error) {
	matches, err := findExactBundleIDs(ctx, client, identifier, false)
	if err != nil {
		return nil, err
	}
	if len(matches) > 1 {
		candidates := make([]AmbiguousCandidate, 0, len(matches))
		for _, match := range matches {
			candidates = append(candidates, AmbiguousCandidate{ID: match.ID, Label: match.Attributes.Identifier, Extra: string(match.Attributes.Platform)})
		}
		return nil, AmbiguousError("bundle ID", flag, identifier, candidates)
	}
	return &asc.BundleIDResponse{Data: matches[0]}, nil
}

func findExactBundleIDs(ctx context.Context, client *asc.Client, identifier string, firstOnly bool) ([]asc.Resource[asc.BundleIDAttributes], error) {
	want := strings.TrimSpace(identifier)
	next := ""
	page := 1
	seenNext := make(map[string]struct{})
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
		if _, repeated := seenNext[resp.Links.Next]; repeated {
			return nil, fmt.Errorf("list bundle IDs page %d: %w", page+1, asc.ErrRepeatedPaginationURL)
		}
		seenNext[resp.Links.Next] = struct{}{}
		page++
		next = resp.Links.Next
	}
}
