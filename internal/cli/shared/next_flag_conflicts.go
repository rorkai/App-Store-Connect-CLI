package shared

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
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
		mismatch = nextOfAnotherParentError(stderr, command, f.Name, value, pageID)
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

func nextOfAnotherParentError(stderr io.Writer, command, flagName, value, pageID string) error {
	return WithDiagnostic(
		invalidUsageErrorTo(stderr, fmt.Sprintf("%s: --next is a page of %q, not of --%s %q; use --%s %q for this page, or pass a links.next URL from the list of %q", command, pageID, flagName, value, flagName, pageID, value)),
		DiagnosticConflictingInput,
		"--"+flagName,
	)
}

// rejectNextOfAnotherApp is rejectNextOfAnotherParent for an --app that names
// the app by bundle ID or name, which is looked up to compare it.
func (d *Deps) rejectNextOfAnotherApp(ctx context.Context, fs *flag.FlagSet, command string) error {
	parsed, err := url.Parse(requestedNextURL(fs))
	if err != nil || !FlagProvided(fs, "app") {
		return nil
	}
	app := appSelfLinkID(strings.TrimSpace(fs.Lookup("app").Value.String()))
	pageID := nextPageParentID(parsed, "apps")
	if app == "" || strings.Contains(app, ",") || IsNumericAppID(app) || !looksLikeAppleID(pageID) {
		return nil
	}
	command = RewriteUsageMessage(ctx, command)
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("%s: %w", command, err)
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	appID, err := ResolveAppIDWithLookup(requestCtx, client, app)
	if err != nil {
		return fmt.Errorf("%s: %w", command, err)
	}
	if appID != pageID {
		return nextOfAnotherParentError(d.IO.ErrOut, command, "app", app, pageID)
	}
	return nil
}

func requestedNextURL(fs *flag.FlagSet) string {
	if fs == nil {
		return ""
	}
	next, _ := flagValue(fs, "next").(string)
	return strings.TrimSpace(next)
}

// nextOfAnotherCollection turns the client's refusal of a --next page of
// another collection into a usage error of cmd. It returns other errors, and a
// refusal the command has already reported, as they are.
func nextOfAnotherCollection(ctx context.Context, d *Deps, cmd *ffcli.Command, err error) error {
	other, ok := errors.AsType[*asc.OtherCollectionError](err)
	if !ok || errors.Is(err, flag.ErrHelp) {
		return err
	}
	command := RewriteUsageMessage(ctx, commandErrorPrefixFromUsage(cmd.ShortUsage))
	return WithDiagnostic(d.InvalidUsageErrorf("%s: --next must be a URL of %s", command, other.Collection), DiagnosticInvalidInput, "--next")
}

// nextPageParentID returns the resource of resourceType that a links.next URL
// lists, from /vN/<type>/<id>/... or from filter[app] or filter[apps] for an app
// and filter[build] for a build. It returns "" when filter[build] names several.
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
		query := next.Query()
		return strings.TrimSpace(cmp.Or(query.Get("filter[app]"), query.Get("filter[apps]")))
	}
	if builds := next.Query()["filter[build]"]; resourceType == "builds" && len(builds) == 1 && !strings.Contains(builds[0], ",") {
		return strings.TrimSpace(builds[0])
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
