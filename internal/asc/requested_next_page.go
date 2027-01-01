package asc

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"
)

type requestedNextURLContextKey struct{}

// WithRequestedNextURL records the links.next URL the caller of a command
// passed in. The client refuses it when it belongs to another collection than
// the one the command reads. Links that Apple returns while paging are not
// compared this way.
func WithRequestedNextURL(ctx context.Context, nextURL string) context.Context {
	return context.WithValue(ctx, requestedNextURLContextKey{}, strings.TrimSpace(nextURL))
}

// OtherCollectionError reports a requested links.next URL of another
// collection. Collection is the path the command reads, with ID for each ID.
type OtherCollectionError struct{ Collection string }

func (e *OtherCollectionError) Error() string {
	return "pagination URL must be a URL of " + e.Collection
}

// sharedCollectionNames are the last path segments that name collections of
// different resources below different parents, such as the prices of a
// subscription and of an offer code. Every other name always lists one resource
// type, and commands read some of those through several paths, such as
// /v1/builds and /v1/apps/ID/builds.
var sharedCollectionNames = []string{
	"automaticPrices", "availableTerritories", "betaTesterUsages", "customCodes", "equalizations", "images", "localizations",
	"manualPrices", "offerCodes", "oneTimeUseCodes", "pricePoints", "prices", "releases", "versions",
}

// ValidateNextPage checks that nextURL is safe to request and, when the caller
// passed it in, that it is a page of the collection at path. The parent in path
// may be empty or a name that is not escaped and holds slashes, because only its
// type is compared.
func ValidateNextPage(ctx context.Context, nextURL, path string) error {
	if err := validateNextURL(nextURL); err != nil {
		return err
	}
	requested, _ := ctx.Value(requestedNextURLContextKey{}).(string)
	if requested == "" || collectionPath(requested) != collectionPath(nextURL) {
		return nil
	}
	want := strings.Split(path, "/")
	got := strings.Split(collectionPath(nextURL), "/")
	name, _, _ := strings.Cut(want[len(want)-1], "?")
	want[len(want)-1] = name
	if len(want) > 4 {
		tail := want[len(want)-1:]
		if parent := want[len(want)-2]; len(want) > 5 && (parent == "relationships" || parent == "metrics") {
			tail = want[len(want)-2:]
		}
		want = append([]string{"", want[1], want[2], "ID"}, tail...)
	}
	// /v1/devices and /v1/apps/ID/builds list; /v1/apps/ID reads one resource.
	same := len(got) != 4 && !slices.Contains(got[1:], "") &&
		unversionedName(got[len(got)-1]) == unversionedName(name) &&
		slices.Contains(got, "relationships") == slices.Contains(want, "relationships")
	if same && slices.Contains(sharedCollectionNames, name) {
		same = len(got) == len(want) && got[2] == want[2]
	}
	if same {
		return nil
	}
	if len(want) > 4 {
		want[2] = cmp.Or(want[2], "TYPE")
	}
	return &OtherCollectionError{Collection: strings.Join(want, "/")}
}

// unversionedName drops the V2 of a Game Center collection, whose resources are
// decoded the same way as those of the first version.
func unversionedName(name string) string {
	if strings.HasPrefix(name, "gameCenter") {
		return strings.TrimSuffix(name, "V2")
	}
	return name
}

func collectionPath(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rawURL
	}
	return strings.TrimSuffix(parsed.Path, "/")
}
