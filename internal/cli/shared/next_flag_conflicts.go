package shared

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

func rejectNextFlagConflicts(stderr io.Writer, fs *flag.FlagSet, next, command string, names ...string) error {
	if strings.TrimSpace(next) == "" {
		return nil
	}

	provided := make(map[string]struct{}, len(names))
	fs.Visit(func(f *flag.Flag) {
		provided[f.Name] = struct{}{}
		if alias, ok := f.Value.(*flagAlias); ok {
			for _, target := range alias.targets {
				if target.flag.Value.String() != target.flag.DefValue {
					provided[target.flag.Name] = struct{}{}
				}
			}
		}
	})
	for _, name := range names {
		if _, ok := provided[name]; ok {
			return WithDiagnostic(
				invalidUsageErrorTo(stderr, fmt.Sprintf("%s: --next cannot be combined with --%s", command, name)),
				DiagnosticConflictingInput,
				"--"+name,
			)
		}
	}

	return nil
}

// rejectNextOfAnotherParent reports a --next page that belongs to another
// resource than the one a flag on the command line names. The page is requested
// verbatim, so the flag would be ignored.
func rejectNextOfAnotherParent(stderr io.Writer, fs *flag.FlagSet, next, command string) error {
	parsed, err := url.Parse(strings.TrimSpace(next))
	if err != nil || parsed.Path == "" {
		return nil
	}
	var mismatch error
	check := func(f *flag.Flag) {
		resourceType := ""
		if value, ok := f.Value.(*resourceIDValue); ok {
			resourceType = value.resourceType
		} else if f.Name == "app" {
			resourceType = "apps"
		}
		pageID := nextPageParentID(parsed, resourceType)
		value := strings.TrimSpace(f.Value.String())
		if resourceType == "apps" {
			value = appSelfLinkID(value)
		}
		if mismatch != nil || pageID == "" || value == "" || value == pageID || !comparableResourceIDs(resourceType, value, pageID) {
			return
		}
		mismatch = WithDiagnostic(
			invalidUsageErrorTo(stderr, fmt.Sprintf("%s: --next is a page of %q, not of --%s %q; use --%s %q for this page, or pass a links.next URL from the list of %q", command, pageID, f.Name, value, f.Name, pageID, value)),
			DiagnosticConflictingInput,
			"--"+f.Name,
		)
	}
	fs.Visit(func(f *flag.Flag) {
		if alias, ok := f.Value.(*flagAlias); ok {
			for _, target := range alias.targets {
				check(target.flag)
			}
			return
		}
		check(f)
	})
	return mismatch
}

// nextPageParentID returns the resource of resourceType that a links.next URL
// lists, from /vN/<type>/<id>/... or, for an app, filter[app].
func nextPageParentID(next *url.URL, resourceType string) string {
	if resourceType == "" {
		return ""
	}
	segments := strings.Split(strings.Trim(next.EscapedPath(), "/"), "/")
	for i, segment := range segments {
		if decoded, err := url.PathUnescape(segment); err == nil {
			segments[i] = decoded
		}
	}
	if len(segments) > 3 && segments[1] == resourceType {
		return segments[2]
	}
	if resourceType == "apps" {
		return strings.TrimSpace(next.Query().Get("filter[app]"))
	}
	return ""
}

// comparableResourceIDs reports whether a flag value that differs from id must
// name another resource. Flags of some types also accept a name, product ID,
// identifier or version, which can belong to id.
func comparableResourceIDs(resourceType, value, id string) bool {
	if uuidPattern.MatchString(value) && strings.EqualFold(value, id) {
		return false
	}
	switch resourceType {
	case "apps", "appStoreVersions", "betaGroups", "bundleIds", "inAppPurchases", "subscriptionGroups", "subscriptions":
		return looksLikeAppleID(value) && looksLikeAppleID(id) || uuidPattern.MatchString(value) && uuidPattern.MatchString(id)
	}
	return true
}

var uuidPattern = &lazyregexp.Regexp{Expr: `^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`}

// looksLikeAppleID reports whether value has the form of an app, in-app
// purchase or subscription ID. Shorter numbers are more likely a product ID.
func looksLikeAppleID(value string) bool {
	return len(value) >= 9 && isNumericSelectorID(value)
}
