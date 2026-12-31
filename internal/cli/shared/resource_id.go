package shared

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// selfLinkHost names the API host in errors; asc.IsAPIHost decides which URLs
// are treated as resource self-links.
const selfLinkHost = "api.appstoreconnect.apple.com"

var (
	selfLinkVersionSegment     = &lazyregexp.Regexp{Expr: `^v[0-9]+$`}
	appBundleIdentifierPattern = &lazyregexp.Regexp{Expr: `^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+$`}
)

func isAppBundleIdentifier(value string) bool {
	return appBundleIdentifierPattern.MatchString(strings.TrimSpace(value))
}

// ResourceIDFromValue accepts a bare App Store Connect resource ID or the
// resource's API self-link (for example the links.self value from JSON output
// or a webhook delivery) and returns the bare ID.
//
// Only URLs on an API host whose path is exactly
// /v<n>/<type>/<id> are accepted. When resourceType is non-empty the <type>
// segment must match it. Values that are not http(s) URLs are returned
// trimmed and otherwise unchanged so bundle identifiers, product IDs, names,
// and other selector shapes keep working.
func ResourceIDFromValue(value, resourceType string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if !looksLikeHTTPURL(trimmed) {
		return trimmed, nil
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid resource URL: %w", err)
	}
	if !asc.IsAPIHost(strings.ToLower(parsed.Hostname())) {
		return "", fmt.Errorf("only App Store Connect API self-links on %s are accepted as resource IDs", selfLinkHost)
	}

	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) != 3 || !selfLinkVersionSegment.MatchString(segments[0]) || segments[1] == "" || segments[2] == "" {
		return "", fmt.Errorf("self-link must point at a single resource, /v1/<type>/<id>; relationship and related-resource paths are not accepted")
	}

	linkType, id := segments[1], segments[2]
	if resourceType != "" && linkType != resourceType {
		return "", fmt.Errorf("expected a self-link of type %s, got %s", resourceType, linkType)
	}
	if strings.ContainsAny(id, "?#") {
		return "", fmt.Errorf("self-link resource ID must not contain URL delimiters")
	}
	return id, nil
}

func looksLikeHTTPURL(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")
}

// resourceIDValue is a flag.Value that stores a bare resource ID, accepting
// either the ID itself or its API self-link.
type resourceIDValue struct {
	target       *string
	resourceType string
	listName     string // the flag's name when it takes several IDs
	set          bool   // such a flag was given once already
}

// BindResourceIDFlag registers a string flag that accepts a bare App Store
// Connect resource ID or the resource's API self-link. Self-links of another
// resource type, on another host, or with a longer path are rejected during
// flag parsing so the command exits with usage code 2 before any request.
func BindResourceIDFlag(fs *flag.FlagSet, name, resourceType, usage string) *string {
	target := new(string)
	fs.Var(&resourceIDValue{target: target, resourceType: resourceType}, name, usage)
	return target
}

// BindResourceIDListFlag is BindResourceIDFlag for a flag that also accepts
// several comma-separated IDs or self-links. The target holds the bare IDs
// joined by commas; an empty entry between commas is rejected.
func BindResourceIDListFlag(fs *flag.FlagSet, name, resourceType, usage string) *string {
	target := new(string)
	fs.Var(&resourceIDValue{target: target, resourceType: resourceType, listName: name}, name, usage)
	return target
}

func (v *resourceIDValue) storage() any {
	return v.target
}

func (v *resourceIDValue) String() string {
	if v == nil || v.target == nil {
		return ""
	}
	return *v.target
}

func (v *resourceIDValue) Set(raw string) error {
	if v.listName != "" {
		return v.setList(raw)
	}
	id, err := ResourceIDFromValue(raw, v.resourceType)
	if err != nil {
		return err
	}
	*v.target = id
	return nil
}

func (v *resourceIDValue) setList(raw string) error {
	if v.set {
		return fmt.Errorf(
			"--%s specified multiple times; pass one comma-separated list, for example --%s %q",
			v.listName, v.listName, *v.target+","+raw,
		)
	}
	values := strings.Split(raw, ",")
	for i, value := range values {
		// A comma after ? or # may belong to the link or separate the next ID.
		if len(values) > 1 && looksLikeHTTPURL(strings.TrimSpace(value)) && strings.ContainsAny(value, "?#") {
			return fmt.Errorf("remove everything from ? or # on from the self-link; commas separate IDs")
		}
		id, err := ResourceIDFromValue(value, v.resourceType)
		switch {
		case err != nil:
			return err
		case strings.Contains(id, ","):
			return fmt.Errorf("a self-link names one resource, but its ID contains a comma")
		case strings.TrimSpace(id) == "" && strings.TrimSpace(raw) != "":
			return fmt.Errorf("the value contains an empty ID")
		}
		values[i] = id
	}
	*v.target, v.set = strings.Join(values, ","), true
	return nil
}

// Get returns the stored bare ID so the flag satisfies flag.Getter like the
// other custom flag values in this package.
func (v *resourceIDValue) Get() any {
	return v.String()
}

// repeatableResourceIDValue is a repeatable flag.Value that collects bare
// resource IDs or API self-links into target while rejecting empty entries.
type repeatableResourceIDValue struct {
	target       *[]string
	resourceType string
}

// BindRepeatableResourceIDFlag registers a repeatable string flag that accepts
// bare IDs (or selectors) and API self-links for resourceType, rejecting empty
// values and mismatched self-links during flag parsing.
func BindRepeatableResourceIDFlag(fs *flag.FlagSet, name, resourceType, usage string) *[]string {
	target := new([]string)
	fs.Var(&repeatableResourceIDValue{target: target, resourceType: resourceType}, name, usage)
	return target
}

func (v *repeatableResourceIDValue) storage() any {
	return v.target
}

func (v *repeatableResourceIDValue) String() string {
	if v == nil || v.target == nil {
		return ""
	}
	return strings.Join(*v.target, ",")
}

func (v *repeatableResourceIDValue) Set(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("value cannot be empty")
	}
	id, err := ResourceIDFromValue(trimmed, v.resourceType)
	if err != nil {
		return err
	}
	*v.target = append(*v.target, id)
	return nil
}

// Get returns the joined values so the flag satisfies flag.Getter.
func (v *repeatableResourceIDValue) Get() any {
	return v.String()
}

// AppIDFlagValue normalizes the value of an --app flag that keeps a plain
// string default (for example one seeded from ASC_APP_ID) and so cannot be
// bound with BindResourceIDFlag without changing its help text. It accepts an
// apps self-link and reports a link of another type as a concise usage error
// with the same message as a flag-parse failure, written to d's stderr.
func (d *Deps) AppIDFlagValue(value string) (string, error) {
	return appIDFlagValueTo(d.IO.ErrOut, value)
}

func appIDFlagValueTo(stderr io.Writer, value string) (string, error) {
	id, err := ResourceIDFromValue(value, "apps")
	if err != nil {
		message := SanitizeTerminal(fmt.Sprintf("invalid value %q for flag --app: %v", strings.TrimSpace(value), err))
		fmt.Fprintf(stderr, "Error: %s\n", message)
		return "", NewReportedUsageError(UsageErrorInvalidValue, message)
	}
	return id, nil
}
