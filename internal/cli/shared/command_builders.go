package shared

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// IDGetCommandConfig configures a standard "get by ID" command.
type IDGetCommandConfig struct {
	// FlagSetName names the flag set, which parse errors show. It defaults
	// to Name.
	FlagSetName string
	Name        string
	ShortUsage  string
	ShortHelp   string
	LongHelp    string

	IDFlag  string
	IDUsage string
	// IDType is the API resource type named by the ID flag. When set, the flag
	// also accepts that resource's self-link and rejects links of other types.
	IDType string
	// ResolveApp reads the ID flag through ResolveAppID, which falls back to
	// ASC_APP_ID and the config file; a missing app is reported as
	// "--<flag> is required (or set ASC_APP_ID)".
	ResolveApp bool

	// ErrorPrefix wraps the client error. It defaults to the command path in
	// ShortUsage without "asc ".
	ErrorPrefix string
	// FetchErrorPrefix wraps errors returned by Fetch. It defaults to
	// ErrorPrefix followed by ": failed to fetch".
	FetchErrorPrefix string
	// NotFoundHint names the command that lists valid IDs. When set, a 404
	// from Fetch is reported as a missing resource selected by the ID flag.
	// The hint must not include invocation values.
	NotFoundHint JSONHint

	// Flags registers command-specific flags and returns their validation,
	// which runs after the ID check. The returned function may be nil.
	Flags func(*flag.FlagSet) func() error

	// Deps supplies the client, streams and timeout.
	Deps *Deps

	ContextTimeout func(context.Context) (context.Context, context.CancelFunc)
	Fetch          func(context.Context, *asc.Client, string) (any, error)
}

// IncludeFlag returns an IDGetCommandConfig.Flags that registers --include and
// stores the chosen relationships, which must be among allowed, in include.
func IncludeFlag(d *Deps, include *[]string, allowed ...string) func(*flag.FlagSet) func() error {
	return func(fs *flag.FlagSet) func() error {
		value := BindOnceCSVFlag(fs, "include", "Include related resources, comma-separated: "+strings.Join(allowed, ", "))
		return func() (err error) {
			if err := d.RejectBlankFlags(fs, "include"); err != nil {
				return err
			}
			if *include, err = NormalizeSelection(value.String(), allowed, "--include"); err != nil {
				return d.UsageErr(err)
			}
			return nil
		}
	}
}

// BuildIDGetCommand builds a standard "get by ID" command.
func BuildIDGetCommand(config IDGetCommandConfig) *ffcli.Command {
	d := config.Deps
	fs := d.NewFlagSet(builderDefault(config.FlagSetName, config.Name), flag.ExitOnError)

	idFlagName := strings.TrimSpace(config.IDFlag)
	if idFlagName == "" {
		idFlagName = "id"
	}
	idUsage := strings.TrimSpace(config.IDUsage)
	if idUsage == "" {
		idUsage = "Resource ID"
	}

	id := bindBuilderIDFlag(fs, idFlagName, config.IDType, idUsage)
	output := d.BindOutputFlags(fs)
	validate := bindBuilderFlags(fs, config.Flags)
	constraints := CommandConstraints{Rules: []ConstraintRule{{Kind: "required", Flags: []string{"--" + idFlagName}}}}
	if config.ResolveApp {
		constraints = CommandConstraints{DynamicRules: []string{"appIdFallback"}}
	}
	SetCommandConstraints(fs, constraints)

	timeout := builderTimeout(d, config.ContextTimeout)
	errorPrefix := builderDefault(config.ErrorPrefix, commandErrorPrefixFromUsage(config.ShortUsage))
	fetchErrorPrefix := builderDefault(config.FetchErrorPrefix, errorPrefix+": failed to fetch")

	return &ffcli.Command{
		Name:       config.Name,
		ShortUsage: config.ShortUsage,
		ShortHelp:  config.ShortHelp,
		LongHelp:   config.LongHelp,
		FlagSet:    fs,
		UsageFunc:  DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			idValue := readBuilderFlag(d, *id, config.ResolveApp)
			if idValue == "" {
				return missingBuilderInput(d, config.ResolveApp, idFlagName)
			}
			if err := validate(); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			requestCtx, cancel := timeout(ctx)
			defer cancel()

			resp, err := config.Fetch(requestCtx, client, idValue)
			if err != nil {
				err = fmt.Errorf("%s: %w", fetchErrorPrefix, err)
				if config.NotFoundHint != "" {
					err = WithNotFoundRecovery(err, "--"+idFlagName, config.NotFoundHint)
				}
				return err
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// PaginatedListCommandConfig configures a standard list command with
// --limit/--next/--paginate and, unless TopLevel is set, a required parent
// resource ID.
type PaginatedListCommandConfig struct {
	// FlagSetName names the flag set, which parse errors show. It defaults
	// to Name.
	FlagSetName string
	Name        string
	ShortUsage  string
	ShortHelp   string
	LongHelp    string

	ParentFlag  string
	ParentUsage string
	// ParentType is the API resource type named by the parent flag. When set,
	// the flag also accepts that resource's self-link.
	ParentType string
	// TopLevel lists a collection that has no parent: no parent flag is
	// registered, and FetchPage receives an empty parent ID.
	TopLevel bool
	// ResolveApp reads the parent flag through ResolveAppID, which falls back
	// to ASC_APP_ID and the config file; a missing app is reported as
	// "--<flag> is required (or set ASC_APP_ID)".
	ResolveApp bool
	// LookupParent turns the parent ID into the ID FetchPage receives. It
	// runs after validation, once the client exists, and its error is
	// returned unwrapped, except an *EmptyListError. With --next it is
	// skipped and FetchPage receives an empty parent ID.
	LookupParent func(context.Context, *asc.Client, string) (string, error)
	// LookupParentSelector is the selector-aware variant of LookupParent for
	// app-scoped parents. It preserves whether the app came from a flag or
	// configuration so scoped resolution can enforce the configured contract.
	LookupParentSelector func(context.Context, *asc.Client, AppSelector) (string, error)
	// DirectIDFlag names a flag that takes the ID a lookup would return. It
	// replaces the parent flag, whose lookup is then skipped. DirectIDUsage and
	// DirectIDType are its usage text and API resource type.
	DirectIDFlag  string
	DirectIDUsage string
	DirectIDType  string
	// DirectIDWithNext keeps the direct ID allowed next to --next, for a flag
	// that was the parent flag before the lookup existed.
	DirectIDWithNext bool
	// LookupFlag names a second flag, for callers without the parent ID.
	// LookupParent then runs only for its value and returns the parent ID.
	// LookupFlagUsage and LookupFlagType are its usage text and API resource
	// type.
	LookupFlag      string
	LookupFlagUsage string
	LookupFlagType  string

	LimitMax int
	// PaginateIgnoresLimit makes --paginate request LimitMax items per page
	// even when --limit is set.
	PaginateIgnoresLimit bool
	// NoSpinner makes --paginate fetch without the stderr spinner. The first
	// page's error is then wrapped with FetchErrorPrefix, later pages' errors
	// with ErrorPrefix.
	NoSpinner bool

	// NextConflicts names flags that cannot be combined with --next.
	NextConflicts []string
	// NextPath is the path of the listed collection, with * for an ID. When
	// set, a --next URL of another collection is refused.
	NextPath string
	// NotFoundHint names the command that lists valid parent IDs. When set, a
	// 404 for the first page names the parent flag and this command.
	NotFoundHint JSONHint
	// Flags registers command-specific flags and returns their validation,
	// which runs after the --limit, --next and parent checks. The returned
	// function may be nil.
	Flags func(*flag.FlagSet) func() error

	// ErrorPrefix wraps the client error and the error of a --paginate
	// request after its first page. It defaults to the command path in
	// ShortUsage without "asc ".
	ErrorPrefix string
	// FetchErrorPrefix wraps the error of a single-page request. It defaults
	// to ErrorPrefix followed by ": failed to fetch".
	FetchErrorPrefix string

	// Deps supplies the client, streams and timeout.
	Deps *Deps

	ContextTimeout func(context.Context) (context.Context, context.CancelFunc)
	FetchPage      func(context.Context, *asc.Client, string, int, string) (asc.PaginatedResponse, error)
}

// EmptyListError is returned by a parent lookup when the parent has nothing
// to list. The list command prints Warning to stderr, prints Response, and
// succeeds without fetching.
type EmptyListError struct {
	Warning  string
	Response asc.PaginatedResponse
}

func (e *EmptyListError) Error() string { return e.Warning }

// BuildPaginatedListCommand builds a list command that supports --next and
// --paginate semantics shared by many resources.
func BuildPaginatedListCommand(config PaginatedListCommandConfig) *ffcli.Command {
	d := config.Deps
	fs := d.NewFlagSet(builderDefault(config.FlagSetName, config.Name), flag.ExitOnError)

	parentFlagName := strings.TrimSpace(config.ParentFlag)
	if parentFlagName == "" {
		parentFlagName = "id"
	}
	parentUsage := strings.TrimSpace(config.ParentUsage)
	if parentUsage == "" {
		parentUsage = "Parent resource ID"
	}
	limitMax := builderDefaultLimitMax(config.LimitMax)

	parentID := new(string)
	if !config.TopLevel {
		parentID = bindBuilderIDFlag(fs, parentFlagName, config.ParentType, parentUsage)
	}
	directID := new(string)
	nextConflicts := slices.Clone(config.NextConflicts)
	if config.DirectIDFlag != "" {
		directID = bindBuilderIDFlag(fs, config.DirectIDFlag, config.DirectIDType, config.DirectIDUsage)
		if !config.DirectIDWithNext {
			nextConflicts = append(nextConflicts, config.DirectIDFlag)
		}
	}
	lookupValue := new(string)
	if config.LookupFlag != "" {
		lookupValue = bindBuilderIDFlag(fs, config.LookupFlag, config.LookupFlagType, config.LookupFlagUsage)
		nextConflicts = append(nextConflicts, config.LookupFlag)
	}
	limit := fs.Int("limit", 0, LimitFlagUsage(limitMax))
	next := fs.String("next", "", NextFlagUsage)
	paginate := fs.Bool("paginate", false, PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	validate := bindBuilderFlags(fs, config.Flags)
	constraints := CommandConstraints{Rules: []ConstraintRule{
		{Kind: "integerRange", Flags: []string{"--limit"}, Minimum: new(0), Maximum: new(limitMax)},
		{Kind: "conflicts", WhenNonEmpty: "--next", Flags: []string{"--limit"}},
	}}
	for _, name := range nextConflicts {
		constraints.Rules[1].Flags = append(constraints.Rules[1].Flags, "--"+name)
	}
	if !config.TopLevel {
		if config.ResolveApp {
			constraints.DynamicRules = []string{"appIdFallback"}
		} else {
			parents := []string{"--" + parentFlagName}
			if config.DirectIDFlag != "" {
				parents = append(parents, "--"+config.DirectIDFlag)
			}
			if config.LookupFlag != "" {
				parents = append(parents, "--"+config.LookupFlag)
			}
			constraints.Rules = append(constraints.Rules, ConstraintRule{Kind: "anyOf", Flags: append(parents, "--next")})
		}
	}
	SetCommandConstraints(fs, constraints)

	timeout := config.ContextTimeout
	if timeout == nil {
		timeout = d.Timeout
	}
	errorPrefix := builderDefault(config.ErrorPrefix, commandErrorPrefixFromUsage(config.ShortUsage))
	fetchErrorPrefix := builderDefault(config.FetchErrorPrefix, errorPrefix+": failed to fetch")

	cmd := &ffcli.Command{
		Name:       config.Name,
		ShortUsage: config.ShortUsage,
		ShortHelp:  config.ShortHelp,
		LongHelp:   config.LongHelp,
		FlagSet:    fs,
		UsageFunc:  DefaultUsageFunc,
	}

	usageErrorPrefix := func() string {
		if prefix := commandErrorPrefixFromUsage(cmd.ShortUsage); prefix != "" {
			return prefix
		}
		return errorPrefix
	}

	fetchError := func(err error) error {
		err = fmt.Errorf("%s: %w", fetchErrorPrefix, err)
		if config.NotFoundHint != "" && strings.TrimSpace(*next) == "" {
			err = WithNotFoundRecovery(err, "--"+parentFlagName, config.NotFoundHint)
		}
		return err
	}

	cmd.Exec = func(ctx context.Context, args []string) error {
		if err := d.ValidatePaginationFlags(ctx, fs, usageErrorPrefix(), limitMax, nextConflicts...); err != nil {
			return err
		}
		if err := validateNextPath(d, usageErrorPrefix(), *next, config.NextPath); err != nil {
			return err
		}
		directIDValue := strings.TrimSpace(*directID)
		if config.DirectIDFlag != "" {
			if err := d.RejectBlankFlags(fs, config.DirectIDFlag); err != nil {
				return err
			}
			if directIDValue != "" && FlagProvided(fs, parentFlagName) {
				return WithDiagnostic(d.InvalidUsageErrorf("--%s and --%s are mutually exclusive", parentFlagName, config.DirectIDFlag), DiagnosticConflictingInput, "--"+config.DirectIDFlag)
			}
		}

		lookupID := strings.TrimSpace(*lookupValue)
		if lookupID != "" && FlagProvided(fs, parentFlagName) {
			return WithDiagnostic(d.InvalidUsageErrorf("--%s and --%s are mutually exclusive", parentFlagName, config.LookupFlag), DiagnosticConflictingInput, "--"+config.LookupFlag)
		}

		resolvedParentID := ""
		var parentSelector AppSelector
		if config.LookupParentSelector != nil {
			parentSelector = AppSelector{Source: AppSelectorFromFlag}
			if config.ResolveApp {
				parentSelector = d.ResolveAppSelector(*parentID)
				resolvedParentID = parentSelector.Value
			} else {
				resolvedParentID = strings.TrimSpace(*parentID)
				parentSelector.Value = resolvedParentID
			}
		} else {
			resolvedParentID = readBuilderFlag(d, *parentID, config.ResolveApp)
		}
		if !config.TopLevel && resolvedParentID == "" && directIDValue == "" && lookupID == "" && strings.TrimSpace(*next) == "" {
			if config.LookupFlag != "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --%s is required (or pass --%s)\n", parentFlagName, config.LookupFlag)
				return MissingRequiredUsageError("--" + parentFlagName)
			}
			if config.DirectIDFlag != "" && !config.ResolveApp {
				return d.RequiredFlagError("--"+parentFlagName, fmt.Sprintf("--%s or --%s is required", parentFlagName, config.DirectIDFlag))
			}
			return missingBuilderInput(d, config.ResolveApp, parentFlagName)
		}
		if err := validate(); err != nil {
			return err
		}

		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		requestCtx, cancel := timeout(ctx)
		defer cancel()

		if directIDValue != "" {
			resolvedParentID = directIDValue
		} else if config.LookupFlag != "" {
			if lookupID != "" {
				if resolvedParentID, err = config.LookupParent(requestCtx, client, lookupID); err != nil {
					return err
				}
			}
		} else if config.LookupParentSelector != nil || config.LookupParent != nil {
			lookedUpID := ""
			if strings.TrimSpace(*next) == "" {
				if config.LookupParentSelector != nil {
					lookedUpID, err = config.LookupParentSelector(requestCtx, client, parentSelector)
				} else {
					lookedUpID, err = config.LookupParent(requestCtx, client, resolvedParentID)
				}
				if empty, ok := errors.AsType[*EmptyListError](err); ok {
					fmt.Fprintln(d.IO.ErrOut, empty.Warning)
					return d.PrintOutput(empty.Response, *output.Output, *output.Pretty)
				}
				if err != nil {
					return err
				}
			}
			resolvedParentID = lookedUpID
		}

		if *paginate {
			firstPageLimit := *limit
			if firstPageLimit == 0 || config.PaginateIgnoresLimit {
				firstPageLimit = limitMax
			}
			fetchFirst := func(ctx context.Context) (asc.PaginatedResponse, error) {
				return config.FetchPage(ctx, client, resolvedParentID, firstPageLimit, *next)
			}
			fetchNext := func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return config.FetchPage(ctx, client, resolvedParentID, 0, nextURL)
			}

			var resp asc.PaginatedResponse
			if config.NoSpinner {
				firstPage, err := fetchFirst(requestCtx)
				if err != nil {
					return fetchError(err)
				}
				resp, err = asc.PaginateAll(requestCtx, firstPage, fetchNext)
				if err != nil {
					return fmt.Errorf("%s: %w", errorPrefix, err)
				}
			} else {
				resp, err = d.PaginateWithSpinner(requestCtx, fetchFirst, fetchNext)
				if err != nil {
					return fmt.Errorf("%s: %w", errorPrefix, err)
				}
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		}

		resp, err := config.FetchPage(requestCtx, client, resolvedParentID, *limit, *next)
		if err != nil {
			return fetchError(err)
		}

		return d.PrintOutput(resp, *output.Output, *output.Pretty)
	}

	return cmd
}

// builderDefaultLimitMax returns the --limit maximum of a list builder: limitMax,
// or 200 when it is not set.
func builderDefaultLimitMax(limitMax int) int {
	if limitMax <= 0 {
		return 200
	}
	return limitMax
}

// readBuilderFlag reads a parent or ID flag; with resolveApp the value goes
// through ResolveAppID unchanged, as the hand-written app commands did.
func readBuilderFlag(d *Deps, value string, resolveApp bool) string {
	if resolveApp {
		return d.ResolveAppID(value)
	}
	return strings.TrimSpace(value)
}

// missingBuilderInput reports a missing parent or ID flag; an app flag names
// its ASC_APP_ID fallback.
func missingBuilderInput(d *Deps, resolveApp bool, name string) error {
	if !resolveApp {
		return missingBuilderFlag(d, name)
	}
	fmt.Fprintf(d.IO.ErrOut, "Error: --%s is required (or set ASC_APP_ID)\n", name)
	return MissingRequiredUsageError("--" + name)
}

// PricePointEqualizationsCommandConfig configures a standard equalizations list
// command for app, IAP, and subscription price points.
type PricePointEqualizationsCommandConfig struct {
	FlagSetName string
	Name        string

	ShortUsage  string
	BaseExample string
	Subject     string

	ParentFlag  string
	ParentUsage string
	ParentType  string
	LimitMax    int

	ErrorPrefix string

	ContextTimeout func(context.Context) (context.Context, context.CancelFunc)
	// Deps supplies the client, streams and timeout.
	Deps *Deps
	// FetchPage receives the --include values for a first page and nil for a
	// links.next page, which already carries them. The client ignores the
	// sparse fields on a links.next page for the same reason.
	FetchPage func(context.Context, *asc.Client, string, int, string, []string, asc.IncludedFields) (asc.PaginatedResponse, error)
}

// BuildPricePointEqualizationsCommand builds a standard equalizations list
// command with shared help/examples and --limit/--next/--paginate semantics.
func BuildPricePointEqualizationsCommand(config PricePointEqualizationsCommandConfig) *ffcli.Command {
	d := config.Deps
	baseUsage := strings.TrimSpace(config.ShortUsage)
	if baseUsage == "" {
		baseUsage = "asc equalizations"
	}

	baseExample := strings.TrimSpace(config.BaseExample)
	if baseExample == "" {
		baseExample = baseUsage
	}

	commandPath := commandPathFromUsage(baseUsage)
	if commandPath == "" {
		commandPath = baseUsage
	}

	subject := strings.TrimSpace(config.Subject)
	if subject == "" {
		subject = "a price point"
	}

	var cmd *ffcli.Command
	var include *string
	var included asc.IncludedFields
	cmd = BuildPaginatedListCommand(PaginatedListCommandConfig{
		FlagSetName: config.FlagSetName,
		Name:        config.Name,
		ShortUsage:  baseUsage + " [--limit N] [--next URL] [--paginate]",
		ShortHelp:   fmt.Sprintf("List equalized price points for %s.", subject),
		LongHelp: fmt.Sprintf(`List equalized price points for %s.

Use --include territory to return each price point's territory and currency.

Examples:
  %s
  %s --include territory
  %s --limit 175
  %s --paginate
  %s --next "NEXT_URL"`, subject, baseExample, baseExample, baseExample, baseExample, commandPath),
		ParentFlag:       config.ParentFlag,
		ParentUsage:      config.ParentUsage,
		ParentType:       config.ParentType,
		LimitMax:         config.LimitMax,
		ErrorPrefix:      config.ErrorPrefix,
		FetchErrorPrefix: config.ErrorPrefix,
		ContextTimeout:   config.ContextTimeout,
		Deps:             d,
		NextConflicts:    []string{"include"},
		Flags: func(fs *flag.FlagSet) func() error {
			include = fs.String("include", "", "Relationships to include (comma-separated): territory")
			includedFields := BindIncludedFieldFlags(fs, map[string]string{"territory": "territories"})
			return func() error {
				values, err := SplitSelectionCSV(*include, InvalidFlagValueError{Flag: "--include", Allowed: []string{"territory"}, List: true})
				if err != nil {
					return d.UsageErr(err)
				}
				for _, value := range values {
					if value != "territory" {
						return d.UsageErr(&InvalidFlagValueError{
							Flag:    "--include",
							Allowed: []string{"territory"},
							List:    true,
							Message: "--include must be: territory",
						})
					}
				}
				prefix := commandErrorPrefixFromUsage(cmd.ShortUsage)
				if prefix == "" {
					prefix = config.ErrorPrefix
				}
				included, err = includedFields.ResolveWith(d, prefix, fs.Lookup("next").Value.String(), values)
				return err
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, parentID string, limit int, next string) (asc.PaginatedResponse, error) {
			var values []string
			if strings.TrimSpace(next) == "" {
				values = SplitCSV(*include)
			}
			return config.FetchPage(ctx, client, parentID, limit, next, values, included)
		},
	})
	return cmd
}

// ConfirmDeleteCommandConfig configures a standard delete command requiring
// --id and --confirm.
type ConfirmDeleteCommandConfig struct {
	// FlagSetName names the flag set, which parse errors show. It defaults
	// to Name.
	FlagSetName string
	Name        string
	ShortUsage  string
	ShortHelp   string
	LongHelp    string

	IDFlag  string
	IDUsage string
	// IDType is the API resource type named by the ID flag; see
	// IDGetCommandConfig.IDType.
	IDType string
	// ConfirmUsage is the --confirm flag usage. It defaults to
	// "Confirm deletion".
	ConfirmUsage string

	// ErrorPrefix wraps the client error. It defaults to the command path in
	// ShortUsage without "asc ".
	ErrorPrefix string
	// DeleteErrorPrefix wraps errors returned by Delete. It defaults to
	// ErrorPrefix followed by ": failed to delete".
	DeleteErrorPrefix string

	// Deps supplies the client, streams and timeout.
	Deps *Deps

	ContextTimeout func(context.Context) (context.Context, context.CancelFunc)
	Delete         func(context.Context, *asc.Client, string) error
	Result         func(string) any
}

// BuildConfirmDeleteCommand builds a standard delete command requiring --id and
// --confirm and printing a caller-provided result payload.
func BuildConfirmDeleteCommand(config ConfirmDeleteCommandConfig) *ffcli.Command {
	d := config.Deps
	fs := d.NewFlagSet(builderDefault(config.FlagSetName, config.Name), flag.ExitOnError)

	idFlagName := strings.TrimSpace(config.IDFlag)
	if idFlagName == "" {
		idFlagName = "id"
	}
	idUsage := strings.TrimSpace(config.IDUsage)
	if idUsage == "" {
		idUsage = "Resource ID"
	}
	confirmUsage := config.ConfirmUsage
	if confirmUsage == "" {
		confirmUsage = "Confirm deletion"
	}

	id := bindBuilderIDFlag(fs, idFlagName, config.IDType, idUsage)
	confirm := fs.Bool("confirm", false, confirmUsage)
	output := d.BindOutputFlags(fs)

	timeout := builderTimeout(d, config.ContextTimeout)
	errorPrefix := builderDefault(config.ErrorPrefix, commandErrorPrefixFromUsage(config.ShortUsage))
	deleteErrorPrefix := builderDefault(config.DeleteErrorPrefix, errorPrefix+": failed to delete")

	return &ffcli.Command{
		Name:       config.Name,
		ShortUsage: config.ShortUsage,
		ShortHelp:  config.ShortHelp,
		LongHelp:   config.LongHelp,
		FlagSet:    fs,
		UsageFunc:  DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			idValue := strings.TrimSpace(*id)
			if idValue == "" {
				return missingBuilderFlag(d, idFlagName)
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			requestCtx, cancel := timeout(ctx)
			defer cancel()

			if err := config.Delete(requestCtx, client, idValue); err != nil {
				return fmt.Errorf("%s: %w", deleteErrorPrefix, err)
			}

			result := config.Result(idValue)
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func builderTimeout(d *Deps, timeout func(context.Context) (context.Context, context.CancelFunc)) func(context.Context) (context.Context, context.CancelFunc) {
	if timeout != nil {
		return timeout
	}
	return d.Timeout
}

func builderDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func bindBuilderFlags(fs *flag.FlagSet, bind func(*flag.FlagSet) func() error) func() error {
	var validate func() error
	if bind != nil {
		validate = bind(fs)
	}
	if validate == nil {
		return func() error { return nil }
	}
	return validate
}

func missingBuilderFlag(d *Deps, name string) error {
	return d.RequiredFlag("--" + name)
}

// bindBuilderIDFlag registers a builder's ID flag, accepting the resource's
// self-link when the builder config names its resource type.
func bindBuilderIDFlag(fs *flag.FlagSet, name, resourceType, usage string) *string {
	if strings.TrimSpace(resourceType) == "" {
		return fs.String(name, "", usage)
	}
	return BindResourceIDFlag(fs, name, resourceType, usage)
}

// GroupHelp describes a command group that only lists its subcommands.
type GroupHelp struct {
	// FlagSetName names the group's flag set. It defaults to Name.
	FlagSetName string
	Name        string
	ShortUsage  string
	ShortHelp   string
	LongHelp    string
}

// NewGroupCommand returns a command group whose help lists every subcommand.
// Running the group without a subcommand prints that help.
func NewGroupCommand(d *Deps, help GroupHelp, subcommands ...*ffcli.Command) *ffcli.Command {
	return newGroupCommand(d, help, d.DefaultUsageFunc, subcommands)
}

// NewVisibleGroupCommand is NewGroupCommand with help that omits deprecated
// and removed subcommands.
func NewVisibleGroupCommand(d *Deps, help GroupHelp, subcommands ...*ffcli.Command) *ffcli.Command {
	return newGroupCommand(d, help, d.VisibleUsageFunc, subcommands)
}

// newGroupCommand stays out of line so the hundreds of group constructors
// share one copy of its code.
//
//go:noinline
func newGroupCommand(d *Deps, help GroupHelp, usage func(*ffcli.Command) string, subcommands []*ffcli.Command) *ffcli.Command {
	return &ffcli.Command{
		Name:        help.Name,
		ShortUsage:  help.ShortUsage,
		ShortHelp:   help.ShortHelp,
		LongHelp:    help.LongHelp,
		FlagSet:     d.NewFlagSet(builderDefault(help.FlagSetName, help.Name), flag.ExitOnError),
		UsageFunc:   usage,
		Subcommands: subcommands,
		Exec:        execGroupHelp,
	}
}

func execGroupHelp(context.Context, []string) error { return flag.ErrHelp }
