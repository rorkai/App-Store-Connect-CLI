package ads

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type endpointFlagValues struct {
	common  commonFlags
	output  shared.OutputFlags
	flagSet *flag.FlagSet

	file     *string
	confirm  *bool
	paginate *bool

	pathStrings   map[string]*string
	queryStrings  map[string]*string
	queryRepeated map[string]*repeatedFlagValue
	queryInts     map[string]*int
	queryBools    map[string]*bool
}

// repeatedFlagValue preserves each occurrence of a repeated CLI flag. A
// single occurrence may still contain comma-separated values for compatibility
// with the API's existing examples.
type repeatedFlagValue struct {
	values []string
}

func (v *repeatedFlagValue) String() string {
	if v == nil {
		return ""
	}
	return strings.Join(v.values, ",")
}

func (v *repeatedFlagValue) Set(value string) error {
	v.values = append(v.values, value)
	return nil
}

type commandNode struct {
	name     string
	children map[string]*commandNode
	spec     *appleads.EndpointSpec
}

func platformEndpointCommands(d *shared.Deps) []*ffcli.Command {
	root := &commandNode{children: map[string]*commandNode{}}
	for _, spec := range appleads.PlatformEndpointSpecs() {
		addSpec(root, spec)
	}
	commands := make([]*ffcli.Command, 0, len(root.children))
	for _, name := range sortedChildNames(root) {
		commands = append(commands, buildNodeCommand(d, root.children[name], nil))
	}
	return commands
}

func addSpec(root *commandNode, spec appleads.EndpointSpec) {
	current := root
	for _, part := range spec.CommandPath {
		child := current.children[part]
		if child == nil {
			child = &commandNode{name: part, children: map[string]*commandNode{}}
			current.children[part] = child
		}
		current = child
	}
	specCopy := spec
	current.spec = &specCopy
}

func buildNodeCommand(d *shared.Deps, node *commandNode, parentPath []string) *ffcli.Command {
	path := append(append([]string(nil), parentPath...), node.name)
	if node.spec != nil && node.spec.Name == "platform-upload-asset" {
		return newPlatformAssetUploadCommand(d)
	}
	var flags endpointFlagValues
	var fs *flag.FlagSet
	if node.spec != nil {
		fs, flags = bindEndpointFlags(d, *node.spec, strings.Join(path, " "))
	} else {
		fs = d.NewFlagSet(strings.Join(path, " "), flag.ExitOnError)
	}

	subcommands := []*ffcli.Command{}
	for _, name := range sortedChildNames(node) {
		subcommands = append(subcommands, buildNodeCommand(d, node.children[name], path))
	}
	subcommands = append(subcommands, platformWorkflowSubcommands(d, path)...)

	command := &ffcli.Command{
		Name:        node.name,
		ShortUsage:  "asc ads " + strings.Join(path, " ") + " [flags]",
		ShortHelp:   endpointShortHelp(node),
		LongHelp:    endpointLongHelp(node, path),
		FlagSet:     fs,
		UsageFunc:   d.DefaultUsageFunc,
		Subcommands: subcommands,
	}
	if node.spec != nil {
		spec := *node.spec
		command.Exec = func(ctx context.Context, args []string) error {
			return executeEndpoint(ctx, d, spec, flags)
		}
	} else {
		command.Exec = func(context.Context, []string) error {
			return flag.ErrHelp
		}
	}
	return command
}

func sortedChildNames(node *commandNode) []string {
	names := make([]string, 0, len(node.children))
	for name := range node.children {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func endpointShortHelp(node *commandNode) string {
	if node.spec == nil {
		return endpointGroupHelp(node.name)
	}
	if len(node.children) > 0 {
		return "Manage Apple Ads " + strings.ReplaceAll(node.name, "-", " ") + "."
	}
	return sentenceFromEndpointName(node.spec.Name)
}

func endpointLongHelp(node *commandNode, path []string) string {
	if node.spec == nil {
		return fmt.Sprintf("%s\n\nExamples:\n  asc ads %s --help", endpointGroupHelp(node.name), strings.Join(path, " "))
	}
	example := "  asc ads " + strings.Join(path, " ")
	optional := ""
	for _, param := range node.spec.PathParams {
		if param.ContextValue {
			continue
		}
		example += fmt.Sprintf(" --%s %s", param.Flag, strings.ToUpper(param.Flag))
	}
	for _, param := range node.spec.QueryParams {
		if !param.Required {
			continue
		}
		switch {
		case param.Type == appleads.ParamBool:
			example += fmt.Sprintf(" --%s", param.Flag)
		case len(param.Allowed) > 0:
			example += fmt.Sprintf(" --%s %s", param.Flag, param.Allowed[0])
		default:
			example += fmt.Sprintf(" --%s %s", param.Flag, strings.ToUpper(strings.ReplaceAll(param.Flag, "-", "_")))
		}
	}
	if node.spec.BodyKind != appleads.BodyNone {
		bodyFile := node.spec.BodyFileExample
		if bodyFile == "" {
			bodyFile = "payload.json"
		}
		if node.spec.BodyOptional && !node.spec.CLIRequiresBody {
			optional += " --file " + bodyFile
		} else {
			example += " --file " + bodyFile
		}
	}
	switch {
	case node.spec.RequiresConfirm || node.spec.RiskConfirm:
		if node.spec.RiskConfirm && node.spec.RiskConfirmBodyField != "" && !node.spec.RequiresConfirm {
			optional += " --confirm"
		} else {
			example += " --confirm"
		}
	case node.spec.ConfirmBodyField != "":
		optional += " --confirm"
	}
	switch node.spec.Context {
	case appleads.ContextAdAccount:
		example += " --ad-account AD_ACCOUNT_ID"
	case appleads.ContextAdAccountOptional:
		optional += " --ad-account AD_ACCOUNT_ID"
	}
	examples := []string{example}
	if optional != "" {
		examples = append(examples, example+optional)
	}
	help := fmt.Sprintf("%s\n\nEndpoint: %s %s", endpointShortHelp(node), node.spec.Method, node.spec.Path)
	if node.spec.Name == "platform-search-apps" {
		examples = []string{
			`  asc ads apps search --ad-account AD_ACCOUNT_ID --query "Example"`,
			`  asc ads apps search --ad-account AD_ACCOUNT_ID --cpids "123456,789012"`,
			"  asc ads apps search --ad-account AD_ACCOUNT_ID --return-owned-apps",
		}
		help += `

Search modes:
  At least one of --query, --cpids, or --return-owned-apps is required.
  --query must contain at least 3 alphanumeric characters (2 for CJK text);
  punctuation-only and shorter values are rejected before authentication.
  These selectors can be combined. --query searches app and developer names;
  --cpids scopes results to content providers; --return-owned-apps returns
  apps owned by the current organization.`
	}
	if node.spec.BodyKind != appleads.BodyNone {
		help += endpointBodyHelp(*node.spec)
	}
	return help + "\n\nExamples:\n" + strings.Join(examples, "\n")
}

func endpointBodyHelp(spec appleads.EndpointSpec) string {
	required := "yes"
	if spec.BodyOptional && !spec.CLIRequiresBody {
		required = "no"
	}
	help := fmt.Sprintf("\n\nRequest body:\n  Schema: %s\n  Shape: %s\n  Required: %s", spec.BodyType, endpointBodyShape(spec.BodyKind), required)
	if strings.TrimSpace(spec.BodyHint) != "" {
		hint := strings.TrimSpace(spec.BodyHint)
		hint = strings.ReplaceAll(hint, "\n", "\n  ")
		help += "\n  Guidance: " + hint
	}
	if strings.TrimSpace(spec.BodyExample) != "" {
		fileName := strings.TrimSpace(spec.BodyFileExample)
		if fileName == "" {
			fileName = "payload.json"
		}
		example := strings.ReplaceAll(strings.TrimSpace(spec.BodyExample), "\n", "\n    ")
		help += fmt.Sprintf("\n  Starter payload (%s):\n    %s", fileName, example)
	}
	return help
}

func endpointBodyShape(kind appleads.BodyKind) string {
	switch kind {
	case appleads.BodyObject:
		return "JSON object"
	case appleads.BodyArray:
		return "JSON array"
	case appleads.BodyMultipart:
		return "multipart/form-data"
	default:
		return string(kind)
	}
}

func endpointGroupHelp(name string) string {
	switch name {
	case "acls":
		return "List Apple Ads account ACLs."
	case "advertiser-resources":
		return "List Apple Ads advertiser resources."
	case "me":
		return "View the current Apple Ads user."
	case "orgs":
		return "View Apple Ads organizations."
	case "geo":
		return "Manage Apple Ads geographic targeting resources."
	default:
		return "Manage Apple Ads " + strings.ReplaceAll(name, "-", " ") + "."
	}
}

func sentenceFromEndpointName(name string) string {
	switch name {
	case "platform-get-me-details":
		return "View the current Apple Ads user."
	case "platform-get-user-acls":
		return "List Apple Ads account ACLs."
	}
	text := strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(name), "platform-"), "-", " ")
	replacements := []struct {
		old string
		new string
	}{
		{"get all ", "List all "},
		{"get a ", "View a "},
		{"get an ", "View an "},
		{"get ", "View "},
		{"gets a ", "View a "},
		{"search for ", "Search for "},
		{"search ", "Search "},
		{"query ", "Find "},
		{"find ", "Find "},
		{"create a ", "Create a "},
		{"create an ", "Create an "},
		{"create ", "Create "},
		{"update a ", "Update a "},
		{"update an ", "Update an "},
		{"update ", "Update "},
		{"delete a ", "Delete a "},
		{"delete an ", "Delete an "},
		{"delete ", "Delete "},
		{"apply ", "Apply "},
		{"dismiss ", "Dismiss "},
		{"impression share report", "Create impression share report"},
	}
	for _, replacement := range replacements {
		if strings.HasPrefix(text, replacement.old) {
			text = replacement.new + strings.TrimPrefix(text, replacement.old)
			break
		}
	}
	if text == "" {
		text = name
	}
	return strings.TrimSuffix(text, ".") + "."
}

func bindEndpointFlags(d *shared.Deps, spec appleads.EndpointSpec, flagSetName string) (*flag.FlagSet, endpointFlagValues) {
	fs := d.NewFlagSet(flagSetName, flag.ExitOnError)
	values := endpointFlagValues{
		common: commonFlags{
			AdsProfile: fs.String("ads-profile", "", "Use named Apple Ads authentication profile"),
		},
		output:        bindAdsRawOutputFlags(fs),
		flagSet:       fs,
		pathStrings:   map[string]*string{},
		queryStrings:  map[string]*string{},
		queryRepeated: map[string]*repeatedFlagValue{},
		queryInts:     map[string]*int{},
		queryBools:    map[string]*bool{},
	}
	if spec.Context == appleads.ContextAdAccount || spec.Context == appleads.ContextAdAccountOptional {
		values.common.AdAccount = fs.String("ad-account", "", "Apple Ads ad account ID (or ASC_ADS_AD_ACCOUNT_ID env)")
	}
	for _, param := range spec.PathParams {
		if param.ContextValue {
			continue
		}
		values.pathStrings[param.Name] = fs.String(param.Flag, "", flagUsage(param))
	}
	for _, param := range spec.QueryParams {
		switch param.Type {
		case appleads.ParamInt:
			values.queryInts[param.Name] = fs.Int(param.Flag, param.Default, flagUsage(param))
		case appleads.ParamBool:
			values.queryBools[param.Name] = fs.Bool(param.Flag, false, flagUsage(param))
		default:
			if param.Repeated {
				repeated := &repeatedFlagValue{}
				values.queryRepeated[param.Name] = repeated
				fs.Var(repeated, param.Flag, flagUsage(param))
				continue
			}
			values.queryStrings[param.Name] = fs.String(param.Flag, "", flagUsage(param))
		}
	}
	if spec.BodyKind != appleads.BodyNone {
		values.file = fs.String("file", "", "Path to Apple Ads JSON payload ('-' reads stdin)")
	}
	if spec.RequiresConfirm || spec.RiskConfirm {
		values.confirm = fs.Bool("confirm", false, confirmFlagUsage(spec))
	}
	if spec.ConfirmBodyField != "" && values.confirm == nil {
		values.confirm = fs.Bool("confirm", false, "Confirm an Apple Ads update that replaces delegations")
	}
	if spec.SupportsPaginate {
		values.paginate = fs.Bool("paginate", false, shared.PaginateFlagUsage)
	}
	return fs, values
}

func flagUsage(param appleads.ParamSpec) string {
	usage := param.Description
	if usage == "" {
		usage = strings.ReplaceAll(param.Flag, "-", " ")
	}
	if param.Required {
		usage += " (required)"
	}
	if param.Max > 0 {
		usage += fmt.Sprintf(" (max %d)", param.Max)
	}
	if len(param.Allowed) > 0 {
		usage += " (" + strings.Join(param.Allowed, ", ") + ")"
	}
	return usage
}

const riskConfirmationImpact = "potential Apple Ads spend, billing, delivery, targeting, or access impact"

func confirmFlagUsage(spec appleads.EndpointSpec) string {
	switch {
	case spec.RiskConfirm:
		return "Acknowledge " + riskConfirmationImpact
	case spec.RequiresConfirm:
		return "Confirm deletion of this Apple Ads resource"
	case spec.ConfirmBodyField != "":
		return "Confirm an Apple Ads update that replaces delegations"
	default:
		return "Confirm this Apple Ads operation"
	}
}

func executeEndpoint(ctx context.Context, d *shared.Deps, spec appleads.EndpointSpec, flags endpointFlagValues) error {
	outputFormat, err := validateAdsRawOutput(flags.output)
	if err != nil {
		return d.UsageErr(err)
	}
	pathParams, err := collectPathParams(spec, flags)
	if err != nil {
		return d.UsageErr(err)
	}
	query, err := collectQuery(spec, flags)
	if err != nil {
		return d.UsageErr(err)
	}
	if spec.RequiresConfirm && flags.confirm != nil {
		if err := d.RequireConfirm(*flags.confirm); err != nil {
			return err
		}
	}
	if spec.RiskConfirm && spec.RiskConfirmBodyField == "" && flags.confirm != nil && !*flags.confirm {
		return missingConfirm(d.MissingUsageError("--confirm is required to acknowledge " + riskConfirmationImpact))
	}
	body, err := readBody(d, spec, flags)
	if err != nil {
		return err
	}
	if err := validateEndpointBody(spec, body, flags.confirm != nil && *flags.confirm); err != nil {
		diagnostic, ok := shared.DiagnosticFromError(err)
		if !ok {
			diagnostic = shared.Diagnostic{Code: shared.DiagnosticInvalidInput, Parameter: "--file"}
		}
		usageErr := shared.WithDiagnostic(d.UsageErr(err), diagnostic.Code, diagnostic.Parameter)
		if _, ok := errors.AsType[bodyRule](err); ok {
			fmt.Fprintln(d.IO.ErrOut, "Hint: "+starterBodyHint(spec))
		}
		return shared.WithJSONRecoveryHint(usageErr, shared.CarriedJSONHint(err))
	}

	client, adAccountID, err := resolvePlatformClientAndAdAccountID(ctx, d, flags.common, spec.Context)
	if err != nil {
		return fmt.Errorf("ads: %w", err)
	}
	for _, param := range spec.PathParams {
		if param.ContextValue {
			pathParams[param.Name] = adAccountID
		}
	}

	paginate := flags.paginate != nil && *flags.paginate
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	var result appleads.RawResponse
	if paginate {
		startOffset := intValue(flags.queryInts["offset"])
		pageSize := intValue(flags.queryInts["limit"])
		if pageSize == 0 {
			// Geo search uses the Platform API's pageSize spelling instead of
			// the limit used by apps.
			pageSize = intValue(flags.queryInts["pageSize"])
		}
		result, err = client.PaginateAll(requestCtx, spec, pathParams, query, startOffset, pageSize, body)
	} else {
		result, err = executeEndpointWithRetry(requestCtx, client, spec, pathParams, query, body)
	}
	if err != nil {
		requestErr := fmt.Errorf("ads %s: %w", strings.Join(spec.CommandPath, " "), err)
		if isConcurrentUpdateConflict(err) {
			return shared.WithJSONRecoveryHint(requestErr, "Another update is modifying this campaign or ad group concurrently. Retry sequentially or batch changes with create-bulk/update-bulk.")
		}
		if apiErr, ok := errors.AsType[*appleads.APIError](err); ok && apiErr.StatusCode == http.StatusBadRequest {
			if hint := badRequestBodyHint(spec, value(flags.file)); hint != "" {
				return shared.WithRecoveryHints(requestErr, hint, shared.JSONHint(hint))
			}
		}
		return requestErr
	}
	return printAdsResponse(d, "ads "+strings.Join(spec.CommandPath, " "), result, outputFormat, *flags.output.Pretty)
}

func badRequestBodyHint(spec appleads.EndpointSpec, file string) string {
	if file == "" {
		return ""
	}
	var kept strings.Builder
	for _, sentence := range strings.SplitAfter(strings.TrimSpace(spec.BodyHint), ". ") {
		if !strings.Contains(sentence, "--confirm") {
			kept.WriteString(sentence)
		}
	}
	return strings.TrimSpace(kept.String())
}

func printAdsResponse(d *shared.Deps, command string, result appleads.RawResponse, outputFormat string, pretty bool) error {
	if len(bytes.TrimSpace(result)) > 0 && !json.Valid(result) {
		return shared.WithDiagnostic(fmt.Errorf("%s: the Apple Ads API returned a successful response that is not JSON", command), shared.DiagnosticRequestFailed, "")
	}
	return d.PrintOutput(result, outputFormat, pretty)
}

var concurrentUpdateRetryDelays = []time.Duration{
	250 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
}

func executeEndpointWithRetry(ctx context.Context, client *appleads.Client, spec appleads.EndpointSpec, pathParams map[string]string, query url.Values, body json.RawMessage) (appleads.RawResponse, error) {
	result, err := client.Do(ctx, spec, pathParams, query, body)
	if err == nil || !supportsConcurrentUpdateRetry(spec) || !isConcurrentUpdateConflict(err) {
		return result, err
	}
	retryOpts := asc.ResolveRetryOptions()
	if retryOpts.MaxRetries <= 0 {
		return result, err
	}
	maxRetries := min(len(concurrentUpdateRetryDelays), retryOpts.MaxRetries)
	for _, delay := range concurrentUpdateRetryDelays[:maxRetries] {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return result, err
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return result, fmt.Errorf("%w (retry interrupted: %w)", err, ctx.Err())
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			return result, fmt.Errorf("%w (retry interrupted: %w)", err, ctx.Err())
		}
		result, err = client.Do(ctx, spec, pathParams, query, body)
		if err == nil || !isConcurrentUpdateConflict(err) {
			return result, err
		}
	}
	return result, err
}

func supportsConcurrentUpdateRetry(spec appleads.EndpointSpec) bool {
	switch spec.Name {
	case "platform-update-keyword",
		"platform-bulk-update-keywords",
		"platform-update-negative-keyword",
		"platform-bulk-update-negative-keywords":
		return true
	default:
		return false
	}
}

func isConcurrentUpdateConflict(err error) bool {
	apiErr, ok := errors.AsType[*appleads.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(apiErr.Code), "CONCURRENT_UPDATE") ||
		strings.EqualFold(strings.TrimSpace(apiErr.MessageCode), "CONCURRENT_UPDATE") {
		return true
	}
	for _, detail := range apiErr.Details {
		if strings.EqualFold(strings.TrimSpace(detail.Code), "CONCURRENT_UPDATE") {
			return true
		}
	}
	return false
}

func collectPathParams(spec appleads.EndpointSpec, flags endpointFlagValues) (map[string]string, error) {
	params := map[string]string{}
	for _, param := range spec.PathParams {
		if param.ContextValue {
			continue
		}
		ptr := flags.pathStrings[param.Name]
		value := value(ptr)
		if param.Required && value == "" {
			return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s is %w", param.Flag, inputerror.ErrRequired))
		}
		if value != "" && param.Type == appleads.ParamInt {
			if parsed, err := strconv.ParseInt(value, 10, 64); err != nil {
				return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s must be an integer", param.Flag))
			} else if parsed < 0 {
				return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s must be >= 0", param.Flag))
			}
		}
		params[param.Name] = value
	}
	return params, nil
}

func flagInputError(flag string, err error) error {
	code := shared.DiagnosticInvalidInput
	if errors.Is(err, inputerror.ErrRequired) {
		code = shared.DiagnosticRequiredInputMissing
	}
	return shared.WithDiagnostic(err, code, flag)
}

func collectQuery(spec appleads.EndpointSpec, flags endpointFlagValues) (url.Values, error) {
	query := url.Values{}
	for _, param := range spec.QueryParams {
		switch param.Type {
		case appleads.ParamInt:
			raw := intValue(flags.queryInts[param.Name])
			provided := shared.FlagProvided(flags.flagSet, param.Flag)
			if raw == 0 {
				if param.Required {
					return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s is %w", param.Flag, inputerror.ErrRequired))
				}
				if provided && (param.Name == "limit" || param.Name == "pageSize") {
					maxLimit := appleads.MaxPageLimit(spec)
					if maxLimit > 0 {
						return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s must be between 1 and %d", param.Flag, maxLimit))
					}
					return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s must be greater than 0", param.Flag))
				}
				continue
			}
			if raw < 0 {
				return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s must be >= 0", param.Flag))
			}
			if param.Max > 0 && param.Name != "limit" && raw > param.Max {
				return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s must be at most %d", param.Flag, param.Max))
			}
			if param.Name == "limit" {
				maxLimit := appleads.MaxPageLimit(spec)
				if raw < 1 || (maxLimit > 0 && raw > maxLimit) {
					if maxLimit == 0 {
						return nil, flagInputError("--limit", fmt.Errorf("--limit must be greater than 0"))
					}
					return nil, flagInputError("--limit", fmt.Errorf("--limit must be between 1 and %d", maxLimit))
				}
			}
			query.Set(param.Name, strconv.Itoa(raw))
		case appleads.ParamBool:
			if ptr := flags.queryBools[param.Name]; ptr != nil && *ptr {
				query.Set(param.Name, "true")
			}
		default:
			raw := value(flags.queryStrings[param.Name])
			if spec.Name == "platform-search-geo-locations" && (param.Name == "supplySource" || param.Name == "countrycode") {
				raw = strings.ToUpper(raw)
			}
			if param.Repeated {
				rawValues := []string(nil)
				if repeated := flags.queryRepeated[param.Name]; repeated != nil {
					rawValues = repeated.values
				} else if raw != "" {
					rawValues = []string{raw}
				}
				if len(rawValues) == 0 {
					if param.Required {
						return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s is %w", param.Flag, inputerror.ErrRequired))
					}
					continue
				}
				for _, occurrence := range rawValues {
					for _, part := range strings.Split(occurrence, ",") {
						part = strings.TrimSpace(part)
						if part == "" {
							return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s must not contain empty values", param.Flag))
						}
						if err := validateAllowed(param, part); err != nil {
							return nil, flagInputError("--"+param.Flag, err)
						}
						if param.Name == "storeFronts" {
							if len(part) != 2 || !isASCIIAlpha(part[0]) || !isASCIIAlpha(part[1]) {
								return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s values must be ISO 3166-1 alpha-2 country or region codes", param.Flag))
							}
							part = strings.ToUpper(part)
						}
						query.Add(param.Name, part)
					}
				}
				continue
			}
			if raw == "" {
				if param.Required {
					return nil, flagInputError("--"+param.Flag, fmt.Errorf("--%s is %w", param.Flag, inputerror.ErrRequired))
				}
				continue
			}
			if err := validateAllowed(param, raw); err != nil {
				return nil, flagInputError("--"+param.Flag, err)
			}
			query.Set(param.Name, raw)
		}
	}
	if spec.Name == "platform-search-apps" {
		if err := validatePlatformAppSearch(query); err != nil {
			return nil, err
		}
	}
	if spec.Name == "platform-search-geo-locations" {
		if err := validatePlatformGeoSearch(query); err != nil {
			return nil, err
		}
	}
	return query, nil
}

func isASCIIAlpha(value byte) bool {
	return value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z'
}

func validatePlatformAppSearch(query url.Values) error {
	text := strings.TrimSpace(query.Get("query"))
	if text == "" && strings.TrimSpace(query.Get("cpids")) == "" && query.Get("returnOwnedApps") != "true" {
		return flagInputError("", fmt.Errorf("at least one of --query, --cpids, or --return-owned-apps is %w", inputerror.ErrRequired))
	}
	if text == "" {
		return nil
	}
	if !strings.ContainsFunc(text, unicode.IsLetter) && !strings.ContainsFunc(text, unicode.IsDigit) {
		return flagInputError("--query", fmt.Errorf("--query must contain at least one alphanumeric character"))
	}
	minimum := 3
	if strings.ContainsFunc(text, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	}) {
		minimum = 2
	}
	if utf8.RuneCountInString(text) < minimum {
		return flagInputError("--query", fmt.Errorf("--query must contain at least %d characters", minimum))
	}
	return nil
}

func validatePlatformGeoSearch(query url.Values) error {
	text := strings.TrimSpace(query.Get("query"))
	if text != "" && text != "*" && utf8.RuneCountInString(text) < 2 {
		return flagInputError("--query", fmt.Errorf("--query must contain at least 2 characters"))
	}
	countryCode := query.Get("countrycode")
	if countryCode != "" && (len(countryCode) != 2 || !isASCIIAlpha(countryCode[0]) || !isASCIIAlpha(countryCode[1])) {
		return flagInputError("--country-code", fmt.Errorf("--country-code must be an ISO 3166-1 alpha-2 country or region code"))
	}
	return nil
}

func validateAllowed(param appleads.ParamSpec, raw string) error {
	if len(param.Allowed) == 0 {
		return nil
	}
	allowed := map[string]struct{}{}
	for _, item := range param.Allowed {
		allowed[item] = struct{}{}
	}
	for _, part := range strings.Split(raw, ",") {
		value := strings.TrimSpace(part)
		if _, ok := allowed[value]; !ok {
			return fmt.Errorf("--%s must be one of: %s", param.Flag, strings.Join(param.Allowed, ", "))
		}
	}
	return nil
}

func readBody(d *shared.Deps, spec appleads.EndpointSpec, flags endpointFlagValues) (json.RawMessage, error) {
	if spec.BodyKind == appleads.BodyNone {
		return nil, nil
	}
	fileValue := value(flags.file)
	if fileValue == "" {
		if spec.Name == "platform-query-assets" {
			return json.RawMessage(`{}`), nil
		}
		if spec.BodyOptional && !spec.CLIRequiresBody {
			return nil, nil
		}
		return nil, d.RequiredFlag("--file")
	}
	kind := shared.JSONPayloadObject
	if spec.BodyKind == appleads.BodyArray {
		kind = shared.JSONPayloadArray
	}
	payload, err := readAdsPayload(d, fileValue, kind)
	if err != nil {
		return nil, fmt.Errorf("ads %s: %w", strings.Join(spec.CommandPath, " "), err)
	}
	return payload, nil
}

func readAdsPayload(d *shared.Deps, path string, kind shared.JSONPayloadKind) (json.RawMessage, error) {
	payload, err := d.ReadJSONFilePayloadKind(path, kind)
	if err == nil {
		return payload, nil
	}
	err = shared.ClassifyLocalFileError(err, "--file", shared.DiagnosticFileInvalidFormat)
	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		return nil, err
	}
	var hint shared.JSONHint = "Check the --file path and read permissions."
	if diagnostic.Code == shared.DiagnosticFileInvalidFormat {
		hint = "Pass valid JSON with --file or pipe it to --file -."
		if kind != shared.JSONPayloadAny {
			hint = shared.JSONHint(fmt.Sprintf("Pass a JSON %s with --file or pipe it to --file -.", kind))
		}
	}
	return nil, shared.WithJSONRecoveryHint(err, hint)
}

func missingConfirm(err error) error {
	return shared.WithDiagnostic(err, shared.DiagnosticRequiredInputMissing, "--confirm")
}

func validateEndpointBody(spec appleads.EndpointSpec, body json.RawMessage, confirmed bool) error {
	if len(body) == 0 {
		return nil
	}
	if spec.RiskConfirm && spec.RiskConfirmBodyField != "" && !confirmed && riskConfirmationRequired(spec, body) {
		if spec.Name == "platform-update-campaign" {
			return missingConfirm(fmt.Errorf("--confirm is %w unless status is %q and only non-spend fields are changed", inputerror.ErrRequired, spec.RiskConfirmBodyValue))
		}
		return missingConfirm(fmt.Errorf("--confirm is %w unless %s is explicitly %q; otherwise acknowledge %s", inputerror.ErrRequired, spec.RiskConfirmBodyField, spec.RiskConfirmBodyValue, riskConfirmationImpact))
	}
	if spec.Method == http.MethodPost && strings.HasPrefix(spec.Path, "v1/") && strings.HasSuffix(spec.Path, "/query") {
		if err := validatePlatformQueryMigration(spec, body); err != nil {
			return err
		}
	}
	switch spec.Name {
	case "platform-query-change-history":
		if err := validateChangeHistoryQuery(body); err != nil {
			return withBodyHint(err, spec)
		}
	case "platform-query-keywords", "platform-query-negative-keywords":
		if err := validateKeywordQuerySelector(spec.Name, body); err != nil {
			return withBodyHint(err, spec)
		}
	case "platform-query-category-suggestions", "platform-query-phrase-suggestions":
		if err := validateSuggestionQuery(spec, body); err != nil {
			return withBodyHint(err, spec)
		}
	case "platform-query-keyword-suggestions", "platform-query-target-cpa-suggestion",
		"platform-query-daily-budget-recommendations", "platform-query-target-cpa-recommendations":
		if err := validatePromotedObjectQuery(spec.Name, body); err != nil {
			return withBodyHint(err, spec)
		}
	}
	if spec.BodyType == "AppsReportingRequest" {
		if err := validateAppsReportingRequest(spec.Name, body); err != nil {
			return withBodyHint(err, spec)
		}
	}
	if spec.Name != "platform-create-ad-account" && spec.Name != "platform-update-ad-account" {
		return nil
	}

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid JSON object: %w", err)
	}
	if spec.Name == "platform-create-ad-account" {
		if err := requireNonEmptyJSONString(payload, "name"); err != nil {
			return err
		}
		features, ok := payload["productFeatures"]
		if !ok {
			return fmt.Errorf("productFeatures is %w", inputerror.ErrRequired)
		}
		if err := validateProductFeatures(features); err != nil {
			return err
		}
	}
	if spec.Name == "platform-update-ad-account" {
		if _, present := payload["productFeatures"]; present {
			return fmt.Errorf("productFeatures is immutable and is not supported by ad-account update")
		}
		if rawName, present := payload["name"]; present {
			var name string
			if err := json.Unmarshal(rawName, &name); err != nil || strings.TrimSpace(name) == "" {
				return fmt.Errorf("name must be a non-empty string")
			}
		}
	}
	if delegations, present := payload["delegations"]; present {
		if spec.ConfirmBodyField == "delegations" && !confirmed {
			return missingConfirm(fmt.Errorf("--confirm is %w when replacing delegations", inputerror.ErrRequired))
		}
		if err := validateDelegations(delegations); err != nil {
			return err
		}
	}
	return nil
}

type querySelectorFilter struct {
	Field    string          `json:"field"`
	Operator string          `json:"operator"`
	Value    json.RawMessage `json:"value"`
}

type legacyPlatformQueryMembers struct {
	selector                   bool
	conditions                 bool
	values                     bool
	orderBy                    bool
	order                      bool
	sortOrder                  bool
	limit                      bool
	selectorFields             bool
	topLevelFields             bool
	legacyOperator             bool
	legacyOrder                bool
	startTime                  bool
	endTime                    bool
	timeZone                   bool
	granularity                bool
	returnRecordsWithNoMetrics bool
	returnRowTotals            bool
	returnGrandTotals          bool
	name                       bool
	dateRange                  bool
}

func validatePlatformQueryMigration(spec appleads.EndpointSpec, body json.RawMessage) error {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid Platform API query body: %w", err)
	}

	legacy := legacyPlatformQueryMembers{}
	inspectLegacyPlatformQueryObject(payload, &legacy, false)
	if rawSelector, present := payload["selector"]; present {
		legacy.selector = true
		var selector map[string]json.RawMessage
		if json.Unmarshal(rawSelector, &selector) == nil {
			inspectLegacyPlatformQueryObject(selector, &legacy, true)
		}
	}

	var migrations []string
	if legacy.selector {
		migrations = append(migrations, `remove the v5 "selector" wrapper; v1 query members are top level`)
	}
	if legacy.conditions {
		migrations = append(migrations, `"conditions" -> "filters"`)
	}
	if legacy.values {
		migrations = append(migrations, `filter "values" -> "value"`)
	}
	if legacy.orderBy {
		migrations = append(migrations, `"orderBy" -> "sorting"`)
	}
	if spec.BodyType == "SearchTermPopularityQueryRequest" {
		if legacy.order {
			migrations = append(migrations, `sorting "order" -> "sortOrder" for Search Term Popularity`)
		}
	} else if legacy.sortOrder {
		migrations = append(migrations, `sorting "sortOrder" -> "order"`)
	}
	if legacy.limit {
		migrations = append(migrations, `"pagination.limit" -> "pagination.pageSize"`)
	}
	if legacy.legacyOperator {
		migrations = append(migrations, `filter operator "STARTSWITH"/"ENDSWITH" -> "STARTS_WITH"/"ENDS_WITH"`)
	}
	if legacy.legacyOrder {
		migrations = append(migrations, `sort order "ASCENDING"/"DESCENDING" -> "ASC"/"DESC"`)
	}
	if legacy.selectorFields {
		if platformQuerySupportsFields(spec.BodyType) {
			migrations = append(migrations, `"selector.fields" -> top-level "fields"`)
		} else {
			migrations = append(migrations, fmt.Sprintf(`remove "selector.fields"; %s has no field-projection member`, spec.BodyType))
		}
	}
	if legacy.topLevelFields && !platformQuerySupportsFields(spec.BodyType) {
		migrations = append(migrations, fmt.Sprintf(`remove top-level "fields"; %s has no field-projection member`, spec.BodyType))
	}
	if platformQuerySupportsTimeRange(spec.BodyType) {
		if legacy.startTime {
			migrations = append(migrations, `"startTime" -> "timeRange.start"`)
		}
		if legacy.endTime {
			migrations = append(migrations, `"endTime" -> "timeRange.end"`)
		}
		if legacy.timeZone {
			migrations = append(migrations, `"timeZone" -> "timeRange.timeZone"`)
		}
		if legacy.granularity {
			migrations = append(migrations, `"granularity" -> "timeRange.granularity"`)
		}
	}
	if platformQueryIsReport(spec.BodyType) {
		if legacy.returnRecordsWithNoMetrics {
			if spec.BodyType == "AppsReportingRequest" {
				migrations = append(migrations, `"returnRecordsWithNoMetrics": true -> add "EMPTY_METRICS" to "options.includeRows"; false -> omit`)
			} else {
				migrations = append(migrations, `remove "returnRecordsWithNoMetrics"; BrandsOptions doesn't support EMPTY_METRICS`)
			}
		}
		if legacy.returnRowTotals {
			migrations = append(migrations, `remove "returnRowTotals"; no v1 report request field exists`)
		}
		if legacy.returnGrandTotals {
			migrations = append(migrations, `"returnGrandTotals": true -> add "GRAND_TOTAL" to "options.includeRows"; false -> omit`)
		}
	}
	if spec.BodyType == "ImpressionShareQueryRequest" {
		if legacy.dateRange {
			migrations = append(migrations, `"dateRange" -> explicit "timeRange.start" and "timeRange.end"`)
		}
		if legacy.name {
			migrations = append(migrations, `remove "name"; ImpressionShareQueryRequest has no saved-report name`)
		}
	}
	if len(migrations) > 0 {
		hint := strings.Join(migrations, "; ")
		return shared.WithJSONRecoveryHint(fmt.Errorf("platform API v1 query payload uses legacy v5 fields: %s", hint), "Update the JSON in --file: "+shared.JSONHint(hint))
	}
	return nil
}

func inspectLegacyPlatformQueryObject(payload map[string]json.RawMessage, legacy *legacyPlatformQueryMembers, selector bool) {
	if _, present := payload["conditions"]; present {
		legacy.conditions = true
	}
	if _, present := payload["orderBy"]; present {
		legacy.orderBy = true
	}
	if _, present := payload["fields"]; present {
		if selector {
			legacy.selectorFields = true
		} else {
			legacy.topLevelFields = true
		}
	}
	for _, key := range []string{"filters", "conditions"} {
		inspectLegacyPlatformFilters(payload[key], legacy)
	}
	for _, key := range []string{"sorting", "orderBy"} {
		inspectLegacyPlatformSorting(payload[key], legacy)
	}
	var pagination map[string]json.RawMessage
	if json.Unmarshal(payload["pagination"], &pagination) == nil {
		if _, present := pagination["limit"]; present {
			legacy.limit = true
		}
	}
	for key, target := range map[string]*bool{
		"startTime":                  &legacy.startTime,
		"endTime":                    &legacy.endTime,
		"timeZone":                   &legacy.timeZone,
		"granularity":                &legacy.granularity,
		"returnRecordsWithNoMetrics": &legacy.returnRecordsWithNoMetrics,
		"returnRowTotals":            &legacy.returnRowTotals,
		"returnGrandTotals":          &legacy.returnGrandTotals,
		"name":                       &legacy.name,
		"dateRange":                  &legacy.dateRange,
	} {
		if _, present := payload[key]; present {
			*target = true
		}
	}
}

func inspectLegacyPlatformFilters(raw json.RawMessage, legacy *legacyPlatformQueryMembers) {
	var entries []map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return
	}
	for _, entry := range entries {
		if _, present := entry["values"]; present {
			legacy.values = true
		}
		var operator string
		if json.Unmarshal(entry["operator"], &operator) == nil && (operator == "STARTSWITH" || operator == "ENDSWITH") {
			legacy.legacyOperator = true
		}
	}
}

func inspectLegacyPlatformSorting(raw json.RawMessage, legacy *legacyPlatformQueryMembers) {
	var entries []map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return
	}
	for _, entry := range entries {
		if _, present := entry["order"]; present {
			legacy.order = true
		}
		if _, present := entry["sortOrder"]; present {
			legacy.sortOrder = true
		}
		for _, key := range []string{"order", "sortOrder"} {
			var order string
			if json.Unmarshal(entry[key], &order) == nil && (order == "ASCENDING" || order == "DESCENDING") {
				legacy.legacyOrder = true
			}
		}
	}
}

func platformQuerySupportsFields(bodySchema string) bool {
	return bodySchema != "AuditQuery"
}

func platformQuerySupportsTimeRange(bodySchema string) bool {
	switch bodySchema {
	case "AppsReportingRequest", "BrandsReportingRequest", "ImpressionShareQueryRequest", "SearchTermPopularityQueryRequest":
		return true
	default:
		return false
	}
}

func platformQueryIsReport(bodySchema string) bool {
	return bodySchema == "AppsReportingRequest" || bodySchema == "BrandsReportingRequest"
}

// bodyRule states what a valid request body needs without repeating values from
// the file, so it can also appear in a JSON hint.
type bodyRule string

func (r bodyRule) Error() string { return string(r) }

type bodyValueFailure struct {
	error
	rule bodyRule
}

func (e bodyValueFailure) Unwrap() error { return e.rule }

// bodyValueError reports a broken rule with a message that names the values
// from the file.
func bodyValueError(rule, format string, args ...any) error {
	return bodyValueFailure{error: fmt.Errorf(format, args...), rule: bodyRule(rule)}
}

// bodyShapeError names the request body field that holds the wrong JSON type.
func bodyShapeError(err error) error {
	typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err)
	if !ok {
		return err
	}
	wanted := "a number"
	switch typeErr.Type.Kind() {
	case reflect.Slice:
		wanted = "an array"
	case reflect.Struct:
		wanted = "an object"
	case reflect.String:
		wanted = "a string"
	}
	kind, literal, _ := strings.Cut(typeErr.Value, " ")
	found := "type " + kind
	if typeErr.Type.Kind() == reflect.Int {
		wanted = "a whole number"
		if literal != "" {
			found = rejectedIntegerShape(literal)
		}
	}
	return bodyRule(fmt.Sprintf("%s must hold %s; found %s", typeErr.Field, wanted, found))
}

// rejectedIntegerShape says why a JSON number does not fit an integer field,
// without repeating the number.
func rejectedIntegerShape(literal string) string {
	number, err := strconv.ParseFloat(literal, 64)
	switch {
	case err != nil || math.Abs(number) >= math.MaxInt:
		return "a number outside the supported range"
	case number != math.Trunc(number):
		return "a fraction"
	default:
		return "a number written with a decimal point or an exponent"
	}
}

func withBodyHint(err error, spec appleads.EndpointSpec) error {
	hint := spec.BodyHint
	if rule, ok := errors.AsType[bodyRule](err); ok {
		hint = fmt.Sprintf("Fix the JSON in --file: %s. %s", rule, hint)
	}
	return shared.WithJSONRecoveryHint(err, shared.JSONHint(hint+" "+starterBodyHint(spec)))
}

func starterBodyHint(spec appleads.EndpointSpec) string {
	return "See asc ads " + strings.Join(spec.CommandPath, " ") + " --help for a starter file."
}

func validateChangeHistoryQuery(body json.RawMessage) error {
	var payload struct {
		Filters []querySelectorFilter `json:"filters"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid AuditQuery filters: %w", bodyShapeError(err))
	}
	for _, field := range []string{"eventTime", "entityType"} {
		if !slices.ContainsFunc(payload.Filters, func(f querySelectorFilter) bool { return f.Field == field }) {
			return bodyRule(fmt.Sprintf("change-history find requires an %s filter", field))
		}
	}
	return nil
}

func validateKeywordQuerySelector(specName string, body json.RawMessage) error {
	var payload struct {
		Filters []querySelectorFilter `json:"filters"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid QueryRequest selector filters: %w", bodyShapeError(err))
	}
	for _, filter := range payload.Filters {
		if err := validateQuerySelectorFilter(filter); err != nil {
			return err
		}
		operator := strings.TrimSpace(filter.Operator)
		switch strings.TrimSpace(filter.Field) {
		case "campaignId":
			if operator != "EQUALS" {
				return bodyRule("campaignId filter must use operator EQUALS with one campaign ID")
			}
		case "adGroupId":
			if specName == "platform-query-keywords" && (operator == "IS_NULL" || operator == "IS_NOT_NULL" || operator == "NOT_EQUALS") {
				return bodyRule("targeting-keywords find takes an adGroupId filter only with operator EQUALS or IN")
			}
		}
	}
	switch specName {
	case "platform-query-keywords":
		for _, filter := range payload.Filters {
			switch filter.Field {
			case "id", "adGroupId", "campaignId":
				return nil
			}
		}
		return bodyRule("targeting-keywords find requires at least one filter field id, adGroupId, or campaignId")
	case "platform-query-negative-keywords":
		var hasID, hasAdGroup, hasCampaign, hasAdGroupIsNull bool
		for _, filter := range payload.Filters {
			switch filter.Field {
			case "id":
				hasID = true
			case "adGroupId":
				hasAdGroup = true
				if filter.Operator == "IS_NULL" {
					hasAdGroupIsNull = true
				}
			case "campaignId":
				hasCampaign = true
			}
		}
		if hasID || (hasAdGroup && !hasAdGroupIsNull) || (hasCampaign && hasAdGroupIsNull) {
			return nil
		}
		return bodyRule("negative-keywords find requires a filter for id or adGroupId; campaign-level queries require campaignId plus an adGroupId filter with operator IS_NULL")
	}
	return nil
}

func validateQuerySelectorFilter(filter querySelectorFilter) error {
	field := strings.TrimSpace(filter.Field)
	operator := strings.TrimSpace(filter.Operator)
	if field == "" {
		return bodyRule("each filter requires a non-empty field")
	}
	if operator == "" {
		return bodyValueError("each filter requires a non-empty operator", "filter %q requires a non-empty operator", field)
	}
	rawValue := strings.TrimSpace(string(filter.Value))
	switch operator {
	case "IS_NULL", "IS_NOT_NULL":
		if rawValue != "" && rawValue != "null" {
			return bodyValueError("a filter with operator IS_NULL or IS_NOT_NULL must not include value", "filter %q with operator %s must not include value", field, operator)
		}
		return nil
	case "IN", "NOT_IN":
		var items []json.RawMessage
		if rawValue == "" || rawValue == "null" || json.Unmarshal(filter.Value, &items) != nil || len(items) == 0 {
			return bodyValueError("a filter with operator IN or NOT_IN requires a non-empty JSON array value", "filter %q with operator %s requires a non-empty JSON array value", field, operator)
		}
		return nil
	default:
		if rawValue == "" || rawValue == "null" || rawValue == `""` || rawValue == "[]" {
			return bodyValueError("each filter requires a non-empty value, except with operator IS_NULL or IS_NOT_NULL", "filter %q with operator %s requires a non-empty value", field, operator)
		}
		return nil
	}
}

// recommendationFilterValues reads the values of a recommendation or
// suggestion filter. It returns the raw values and those that are strings.
// Apple documents an array, but its answer to a single string or number is
// not known, so that is checked like an array with one element.
func recommendationFilterValues(filter querySelectorFilter) ([]json.RawMessage, []string, error) {
	field := strings.TrimSpace(filter.Field)
	if field == "" {
		return nil, nil, bodyRule("each filter requires a non-empty field")
	}
	if strings.TrimSpace(filter.Operator) == "" {
		return nil, nil, bodyValueError("each filter requires a non-empty operator", "filter %q requires a non-empty operator", field)
	}
	var rawValues []json.RawMessage
	if err := json.Unmarshal(filter.Value, &rawValues); err != nil {
		rawValues = []json.RawMessage{filter.Value}
	}
	if len(rawValues) == 0 {
		return nil, nil, bodyValueError("each filter value must be a non-empty JSON array of strings or numbers", "filter %q requires value to be a non-empty JSON array of strings or numbers", field)
	}
	stringValues := make([]string, 0, len(rawValues))
	for _, raw := range rawValues {
		var strVal string
		if err := json.Unmarshal(raw, &strVal); err == nil {
			if strings.TrimSpace(strVal) == "" {
				return nil, nil, bodyValueError("a filter value must not contain empty strings", "filter %q value must not contain empty strings", field)
			}
			stringValues = append(stringValues, strVal)
			continue
		}
		var numVal json.Number
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&numVal); err == nil && strings.TrimSpace(numVal.String()) != "" {
			var extra any
			if dec.Decode(&extra) == io.EOF {
				continue
			}
		}
		return nil, nil, bodyValueError("each filter value must be a non-empty JSON array of strings or numbers", "filter %q requires value to be a non-empty JSON array of strings or numbers", field)
	}
	return rawValues, stringValues, nil
}

func validatePromotedObjectQuery(specName string, body json.RawMessage) error {
	var payload struct {
		Filters []querySelectorFilter `json:"filters"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid query filters: %w", bodyShapeError(err))
	}
	var hasID, hasType bool
	for _, filter := range payload.Filters {
		if _, _, err := recommendationFilterValues(filter); err != nil {
			return err
		}
		switch field := strings.TrimSpace(filter.Field); field {
		case "promotedObjectId", "promotedObjectType":
			operator := strings.TrimSpace(filter.Operator)
			manyIDs := field == "promotedObjectId" && operator == "IN" && specName == "platform-query-daily-budget-recommendations"
			if operator != "EQUALS" && !manyIDs {
				return bodyRule(field + " filter must use operator EQUALS")
			}
			hasID = hasID || field == "promotedObjectId"
			hasType = hasType || field == "promotedObjectType"
		}
	}
	if !hasID || !hasType {
		return bodyRule("filters must include promotedObjectId and promotedObjectType")
	}
	return nil
}

func validateSuggestionQuery(spec appleads.EndpointSpec, body json.RawMessage) error {
	searchField := "category"
	if spec.Name == "platform-query-phrase-suggestions" {
		searchField = "phrase"
	}
	var payload struct {
		Filters []querySelectorFilter `json:"filters"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid suggestion query filters: %w", bodyShapeError(err))
	}
	if len(payload.Filters) == 0 {
		return bodyRule(fmt.Sprintf("suggestions %s find requires filters with queryType EQUALS [\"SEARCH\"] or [\"SUGGESTION\"]", searchField))
	}

	var (
		queryType          string
		hasSearchFilter    bool
		searchFilterOp     string
		hasPromotedID      bool
		hasPromotedObjType bool
	)
	for _, filter := range payload.Filters {
		field := strings.TrimSpace(filter.Field)
		operator := strings.TrimSpace(filter.Operator)
		rawValues, stringValues, err := recommendationFilterValues(filter)
		if err != nil {
			return err
		}
		switch field {
		case "queryType":
			if operator != "EQUALS" {
				return bodyRule("queryType filter must use operator EQUALS")
			}
			if len(rawValues) != 1 || len(stringValues) != 1 || (stringValues[0] != "SEARCH" && stringValues[0] != "SUGGESTION") {
				return bodyRule("queryType filter value must be [\"SEARCH\"] or [\"SUGGESTION\"]")
			}
			queryType = stringValues[0]
		case searchField:
			hasSearchFilter = true
			searchFilterOp = operator
		case "promotedObjectId", "promotedObjectType":
			if operator != "EQUALS" {
				return bodyRule(fmt.Sprintf("%s filter must use operator EQUALS", field))
			}
			if field == "promotedObjectId" {
				hasPromotedID = true
				continue
			}
			for _, raw := range rawValues {
				var value string
				if json.Unmarshal(raw, &value) != nil || (value != "APPSTORE_APP" && value != "BUSINESS_BRAND") {
					return bodyValueError("promotedObjectType must be APPSTORE_APP or BUSINESS_BRAND", "promotedObjectType must be APPSTORE_APP or BUSINESS_BRAND (got %s)", raw)
				}
			}
			hasPromotedObjType = true
		}
	}

	switch queryType {
	case "":
		return bodyRule("filters must include queryType EQUALS [\"SEARCH\"] or [\"SUGGESTION\"]")
	case "SEARCH":
		if !hasSearchFilter {
			return bodyRule(fmt.Sprintf("queryType SEARCH requires a %s filter with operator IN or LIKE", searchField))
		}
		if searchFilterOp != "IN" && searchFilterOp != "LIKE" {
			return bodyValueError("for queryType SEARCH, the "+searchField+" filter must use operator IN or LIKE", "for queryType SEARCH, %s filter must use operator IN or LIKE (got %s)", searchField, searchFilterOp)
		}
	case "SUGGESTION":
		if !hasPromotedID || !hasPromotedObjType {
			return bodyRule("queryType SUGGESTION requires promotedObjectId and promotedObjectType filters")
		}
	}
	return nil
}

var reportNow = time.Now

func validateAppsReportingRequest(specName string, body json.RawMessage) error {
	var payload struct {
		Filters   []querySelectorFilter `json:"filters"`
		TimeRange *struct {
			Start       string `json:"start"`
			End         string `json:"end"`
			TimeZone    string `json:"timeZone"`
			Granularity string `json:"granularity"`
		} `json:"timeRange"`
		GroupBy []string `json:"groupBy"`
		Options *struct {
			IncludeRows []string `json:"includeRows"`
		} `json:"options"`
		Sorting []struct {
			Field string `json:"field"`
		} `json:"sorting"`
		Pagination *struct {
			Offset   *int `json:"offset"`
			PageSize *int `json:"pageSize"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("invalid AppsReportingRequest body: %w", bodyShapeError(err))
	}
	if payload.TimeRange != nil {
		startStr := strings.TrimSpace(payload.TimeRange.Start)
		endStr := strings.TrimSpace(payload.TimeRange.End)
		var (
			startDate time.Time
			endDate   time.Time
			err       error
		)
		if startStr != "" {
			startDate, err = time.Parse("2006-01-02", startStr)
			if err != nil {
				return bodyRule("timeRange.start must be a valid YYYY-MM-DD date")
			}
		}
		if endStr != "" {
			endDate, err = time.Parse("2006-01-02", endStr)
			if err != nil {
				return bodyRule("timeRange.end must be a valid YYYY-MM-DD date")
			}
		}
		if startStr != "" && endStr != "" && startDate.After(endDate) {
			return bodyValueError("timeRange.start must not be after timeRange.end", "timeRange.start (%s) must not be after timeRange.end (%s)", startStr, endStr)
		}
		if tz := strings.TrimSpace(payload.TimeRange.TimeZone); tz != "" && tz != "ORTZ" && tz != "UTC" {
			return bodyRule("timeRange.timeZone must be ORTZ or UTC")
		}
		if g := strings.TrimSpace(payload.TimeRange.Granularity); g != "" {
			switch g {
			case "HOURLY", "DAILY", "WEEKLY", "MONTHLY":
			default:
				return bodyRule("timeRange.granularity must be one of: HOURLY, DAILY, WEEKLY, MONTHLY")
			}
		}
	}
	if payload.Options != nil {
		for _, row := range payload.Options.IncludeRows {
			if row != "GRAND_TOTAL" && row != "EMPTY_METRICS" {
				return bodyValueError("options.includeRows accepts only GRAND_TOTAL and EMPTY_METRICS", "options.includeRows value %q is not supported; use GRAND_TOTAL or EMPTY_METRICS", row)
			}
		}
	}
	if payload.Options != nil && len(payload.GroupBy) > 0 && slices.Contains(payload.Options.IncludeRows, "EMPTY_METRICS") {
		return bodyRule("options.includeRows cannot combine EMPTY_METRICS with groupBy")
	}
	if payload.Pagination != nil {
		if payload.Pagination.Offset != nil && *payload.Pagination.Offset < 0 {
			return bodyRule("pagination.offset must be >= 0")
		}
		if payload.Pagination.PageSize != nil && *payload.Pagination.PageSize < 1 {
			return bodyRule("pagination.pageSize must be >= 1")
		}
	}

	var (
		entity        string
		allowedGroups = appleads.AppReportGroupBy(specName)
		hourly        = true
		utc           = true
	)
	switch specName {
	case "platform-get-app-campaign-reports":
		entity = "campaign"
	case "platform-get-app-ad-group-reports":
		entity = "ad group"
	case "platform-get-app-ad-reports":
		entity, hourly = "ad", false
	case "platform-get-app-keyword-reports":
		entity = "keyword"
	case "platform-get-app-search-term-reports":
		entity, hourly, utc = "search term", false, false
	}
	if entity != "" && entity != "campaign" && !slices.ContainsFunc(payload.Filters, func(f querySelectorFilter) bool { return strings.TrimSpace(f.Field) == "campaignId" }) {
		return bodyRule(fmt.Sprintf("%s reports require a campaignId filter (from asc ads campaigns find)", entity))
	}
	if entity != "" {
		for _, group := range payload.GroupBy {
			if !slices.Contains(allowedGroups, group) {
				supported := strings.Join(allowedGroups, ", ")
				return bodyValueError(entity+" reports support only these groupBy values: "+supported, "%s reports can't group by %q; supported groupBy: %s", entity, group, supported)
			}
		}
	}
	if specName == "platform-get-app-search-term-reports" {
		if payload.Options != nil && slices.Contains(payload.Options.IncludeRows, "EMPTY_METRICS") {
			return bodyRule("search term reports don't support EMPTY_METRICS in options.includeRows")
		}
		for _, sort := range payload.Sorting {
			if sort.Field == "id" || sort.Field == "creationTime" {
				return bodyRule("search term reports can't sort by id or creationTime")
			}
		}
	}
	if payload.TimeRange == nil {
		return nil
	}
	granularity := strings.TrimSpace(payload.TimeRange.Granularity)
	if !hourly && granularity == "HOURLY" {
		return bodyRule(fmt.Sprintf("%s reports don't support HOURLY granularity", entity))
	}
	if !utc && strings.TrimSpace(payload.TimeRange.TimeZone) == "UTC" {
		return bodyRule(fmt.Sprintf("%s reports only support timeRange.timeZone ORTZ", entity))
	}
	start, startErr := time.Parse("2006-01-02", strings.TrimSpace(payload.TimeRange.Start))
	end, endErr := time.Parse("2006-01-02", strings.TrimSpace(payload.TimeRange.End))
	if startErr == nil && granularity == "HOURLY" && start.Before(reportNow().UTC().AddDate(0, 0, -366)) {
		return bodyRule("HOURLY granularity requires timeRange.start within the last 365 days")
	}
	if startErr != nil || endErr != nil {
		return nil
	}
	days := int(end.Sub(start).Hours()/24) + 1
	switch {
	case granularity == "HOURLY" && days > 7:
		return bodyRule("HOURLY granularity requires a timeRange of 7 days or less")
	case granularity == "DAILY" && days > 90:
		return bodyRule("DAILY granularity requires a timeRange of 90 days or less")
	case granularity == "WEEKLY" && days < 14:
		return bodyRule("WEEKLY granularity requires a timeRange of at least 14 days")
	case granularity == "MONTHLY" && days < 90 && end.Before(start.AddDate(0, 3, -1)):
		return bodyRule("MONTHLY granularity requires a timeRange of at least 90 days")
	}
	return nil
}

func riskConfirmationRequired(spec appleads.EndpointSpec, body json.RawMessage) bool {
	if !spec.RiskConfirm {
		return false
	}
	if spec.RiskConfirmBodyField == "" {
		return true
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return true
	}
	checkPayload, field, ok := nestedRiskConfirmationPayload(payload, spec.RiskConfirmBodyField)
	if !ok {
		return true
	}
	if len(spec.RiskConfirmAllowedBodyFields) > 0 {
		allowed := make(map[string]struct{}, len(spec.RiskConfirmAllowedBodyFields))
		for _, field := range spec.RiskConfirmAllowedBodyFields {
			allowed[field] = struct{}{}
		}
		for field := range checkPayload {
			if _, ok := allowed[field]; !ok {
				return true
			}
		}
	}
	rawValue, ok := checkPayload[field]
	if !ok {
		return true
	}
	var value string
	if err := json.Unmarshal(rawValue, &value); err != nil {
		return true
	}
	return value != spec.RiskConfirmBodyValue
}

func nestedRiskConfirmationPayload(payload map[string]json.RawMessage, fieldPath string) (map[string]json.RawMessage, string, bool) {
	parts := strings.Split(fieldPath, ".")
	if len(parts) == 0 {
		return nil, "", false
	}
	current := payload
	for _, part := range parts[:len(parts)-1] {
		raw, ok := current[part]
		if !ok {
			return nil, "", false
		}
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(raw, &nested); err != nil {
			return nil, "", false
		}
		current = nested
	}
	return current, parts[len(parts)-1], true
}

func requireNonEmptyJSONString(payload map[string]json.RawMessage, field string) error {
	raw, ok := payload[field]
	if !ok {
		return fmt.Errorf("%s is %w", field, inputerror.ErrRequired)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must be a non-empty string", field)
	}
	return nil
}

func validateProductFeatures(raw json.RawMessage) error {
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil || len(values) != 1 {
		return fmt.Errorf("productFeatures must contain exactly one value")
	}
	for _, value := range values {
		if value != "APPSTORE_APP_MANUAL" && value != "BUSINESS_BRAND_MANUAL" {
			return fmt.Errorf("productFeatures values must be APPSTORE_APP_MANUAL or BUSINESS_BRAND_MANUAL")
		}
	}
	return nil
}

func validateDelegations(raw json.RawMessage) error {
	var values []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return fmt.Errorf("delegations must be an array")
	}
	for index, delegation := range values {
		if err := requireNonEmptyJSONString(delegation, "resourceId"); err != nil {
			return fmt.Errorf("delegations[%d]: %w", index, err)
		}
		rawType, ok := delegation["resourceType"]
		if !ok {
			return fmt.Errorf("delegations[%d].resourceType is %w", index, inputerror.ErrRequired)
		}
		var resourceType string
		if err := json.Unmarshal(rawType, &resourceType); err != nil || (resourceType != "CONTENT_PROVIDER" && resourceType != "BUSINESS_BRAND") {
			return fmt.Errorf("delegations[%d].resourceType must be CONTENT_PROVIDER or BUSINESS_BRAND", index)
		}
	}
	return nil
}

func intValue(ptr *int) int {
	if ptr == nil {
		return 0
	}
	return *ptr
}
