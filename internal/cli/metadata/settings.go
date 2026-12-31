package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type metadataSettingFieldKind int

const (
	metadataSettingString metadataSettingFieldKind = iota
	metadataSettingBool
)

// A secret field is never written in clear text: pull writes
// "@env:<secretEnv>" in its place, the local file must reference the value
// with @env:NAME or @file:PATH, and plan output and receipts redact it.
type metadataSettingField struct {
	name      string
	kind      metadataSettingFieldKind
	values    []string
	secretEnv string
	nullUnset bool
	// replacedBy names the field that supersedes this deprecated one. App
	// Store Connect can return both, but one update must not carry both.
	replacedBy string
}

// metadataSecretMode says how a settings file's secret references are read.
type metadataSecretMode int

const (
	// metadataSecretsResolved resolves every reference and fails when it cannot.
	metadataSecretsResolved metadataSecretMode = iota
	// metadataSecretsPulled also accepts the reference pull writes while its
	// variable is unset: the reference is kept without a value.
	metadataSecretsPulled
	// metadataSecretsUnread checks the form of a reference without reading it.
	metadataSecretsUnread
)

// metadataSecretReferenceSuffix keys the @env:/@file: reference of a secret
// field in the local values, so the plan and its approval bind the reference
// without exposing the resolved secret.
const metadataSecretReferenceSuffix = ":reference"

type metadataSettingTarget struct {
	appInfoID string
	versionID string
}

// metadataSettingScope is a non-localized metadata surface stored in one
// canonical JSON file at the root of --dir and selected with --include.
type metadataSettingScope struct {
	name         string
	fileName     string
	fields       []metadataSettingField
	needsAppInfo bool
	// skipUnset, when set, receives the fields whose value is null or the
	// placeholder of a hidden secret, and leaves them out instead of refusing them.
	skipUnset func(field metadataSettingField, hidden bool)
	// requiredOnCreate names the fields App Store Connect demands when the
	// resource does not exist yet.
	requiredOnCreate []string
	validate         func(map[string]string, bool) error
	// fetch returns nil values only when the resource does not exist.
	fetch  func(ctx context.Context, d *shared.Deps, client *asc.Client, target metadataSettingTarget) (map[string]string, error)
	update func(ctx context.Context, d *shared.Deps, client *asc.Client, target metadataSettingTarget, changed map[string]string) (string, error)
}

type metadataSettingPlan struct {
	action  string
	scope   metadataSettingScope
	local   map[string]string
	changed map[string]string
}

func metadataSettingScopes() []metadataSettingScope {
	return []metadataSettingScope{categoriesSettingScope, ageRatingSettingScope, reviewInformationSettingScope}
}

func metadataSettingScopeNames() []string {
	names := []string{}
	for _, scope := range metadataSettingScopes() {
		names = append(names, scope.name)
	}
	return names
}

func metadataIncludeFlagUsage() string {
	scopes := append([]string{includeLocalizations, "app-clip", "previews"}, metadataSettingScopeNames()...)
	return "Scopes to include: " + strings.Join(scopes, ",") + " (comma-separated; a value replaces the default)"
}

func metadataSettingsHelp(indent string, withFields bool) string {
	lines := []string{}
	for _, scope := range metadataSettingScopes() {
		lines = append(lines, fmt.Sprintf("%s- %s: <dir>/%s", indent, scope.name, scope.fileName))
		if !withFields {
			continue
		}
		line := indent + "   "
		for i, field := range scope.fields {
			name := field.name
			if i < len(scope.fields)-1 {
				name += ","
			}
			if len(line)+len(name)+1 > 100 {
				lines = append(lines, line)
				line = indent + "   "
			}
			line += " " + name
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func isMetadataSettingScope(name string) bool {
	for _, scope := range metadataSettingScopes() {
		if scope.name == name {
			return true
		}
	}
	return false
}

func selectedMetadataSettingScopes(includes []string) []metadataSettingScope {
	selected := []metadataSettingScope{}
	for _, scope := range metadataSettingScopes() {
		if includesScope(includes, scope.name) {
			selected = append(selected, scope)
		}
	}
	return selected
}

func metadataSettingsNeedAppInfo(scopes []metadataSettingScope) bool {
	for _, scope := range scopes {
		if scope.needsAppInfo {
			return true
		}
	}
	return false
}

// requireMetadataDir reports a missing metadata directory, or a file in its
// place, before any selected scope reads from it. Other failures to open it
// surface when a scope reads it.
func requireMetadataDir(d *shared.Deps, dir, dirFlag string, includes []string) error {
	root, err := rootfs.NewExisting(dir)
	if err == nil {
		return root.Close()
	}
	if info, statErr := os.Stat(dir); statErr == nil && !info.IsDir() {
		return shared.WithDiagnostic(d.InvalidUsageErrorf("%s must be a directory; %q is a file", dirFlag, dir), shared.DiagnosticInvalidInput, dirFlag)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	hint := fmt.Sprintf("Pass the directory that holds your metadata files to %s, or pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current --include %s.", dirFlag, strings.Join(includes, ","))
	missing := d.MissingUsageErrorf("%s does not exist: %s", dirFlag, dir)
	return shared.WithDiagnostic(d.WithUsageHint(missing, shared.JSONHint(hint)), shared.DiagnosticFileNotFound, dirFlag)
}

func readMetadataSettingFile(d *shared.Deps, dir string, scope metadataSettingScope, parameter, missingFilePrefix string, secrets metadataSecretMode) (map[string]string, error) {
	path := filepath.Join(dir, scope.fileName)
	var data []byte
	root, err := rootfs.NewExisting(dir)
	if err == nil {
		defer root.Close()
		data, err = root.ReadFileLimited(scope.fileName, shared.MaxIndirectFileValueSize)
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			hint := settingsSchemaError{filename: scope.fileName, scope: scope.name, parameter: parameter}.hint()
			missing := d.UsageErrorf("%s %s", missingFilePrefix, path)
			return nil, shared.WithDiagnostic(d.WithUsageHint(missing, shared.JSONHint(hint)), shared.DiagnosticFileNotFound, parameter)
		}
		return nil, shared.ClassifyLocalFileError(fmt.Errorf("failed to read %s: %w", path, err), parameter, shared.DiagnosticInvalidInput)
	}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	invalidSchemaWithHint := func(hintOverride, detail, format string, args ...any) error {
		return metadataSettingSchemaError(d, path, scope, parameter, hintOverride, detail, fmt.Sprintf(format, args...))
	}
	var raw map[string]json.RawMessage
	if err := decodeMetadataSettingFields(data, &raw); err != nil {
		if syntaxErr, ok := errors.AsType[*json.SyntaxError](err); ok {
			line, column := jsonOffsetPosition(data, syntaxErr.Offset)
			return nil, invalidSchemaWithHint("", fmt.Sprintf("Fix the JSON syntax at line %d, column %d of %s.", line, column, parameter), "line %d, column %d: %v", line, column, err)
		}
		return nil, invalidSchemaWithHint("", parameter+" must hold one JSON object that names each field once.", "%v", err)
	}
	values := make(map[string]string, len(raw))
	var unknown, problems, invalidFields []string
	var secretEnvHint string
	for _, key := range slices.Sorted(maps.Keys(raw)) {
		rawValue := raw[key]
		field, ok := scope.field(key)
		if !ok {
			unknown = append(unknown, strconv.Quote(key))
			continue
		}
		if field.nullUnset && isJSONNull(rawValue) {
			continue
		}
		if scope.skipUnset != nil {
			hidden := field.secretEnv != "" && isRedactedJSONString(rawValue)
			if hidden || isJSONNull(rawValue) {
				scope.skipUnset(field, hidden)
				continue
			}
		}
		value, err := decodeMetadataSettingValue(d, dir, field, rawValue, secrets)
		if errors.Is(err, errMetadataSecretUnread) {
			values[field.name+metadataSecretReferenceSuffix] = value
			continue
		}
		if err != nil {
			problems = append(problems, err.Error())
			invalidFields = append(invalidFields, field.name)
			if envErr, ok := errors.AsType[unsetMetadataSecretEnvError](err); ok && secretEnvHint == "" {
				secretEnvHint = metadataSecretEnvHint(scope, envErr.fieldName)
			}
			continue
		}
		values[field.name] = value
		if field.secretEnv != "" {
			var reference string
			_ = json.Unmarshal(rawValue, &reference)
			values[field.name+metadataSecretReferenceSuffix] = reference
		}
	}
	var details []string
	if len(unknown) > 0 {
		noun := "field"
		if len(unknown) > 1 {
			noun = "fields"
		}
		names := make([]string, 0, len(scope.fields))
		for _, known := range scope.fields {
			names = append(names, known.name)
		}
		problems = slices.Insert(problems, 0, fmt.Sprintf("unknown %s %s; %s fields: %s", noun, strings.Join(unknown, ", "), scope.name, strings.Join(names, ", ")))
		details = append(details, fmt.Sprintf("Remove the %d unsupported %s from %s; supported fields: %s.", len(unknown), noun, parameter, strings.Join(names, ", ")))
	}
	if len(invalidFields) > 0 {
		details = append(details, fmt.Sprintf("Fix the value of %s in %s.", strings.Join(invalidFields, ", "), parameter))
	}
	if len(problems) > 0 {
		hintOverride := ""
		if len(unknown) == 0 && len(problems) == 1 && secretEnvHint != "" {
			hintOverride = secretEnvHint
		}
		return nil, invalidSchemaWithHint(hintOverride, strings.Join(details, " "), "%s", strings.Join(problems, "; "))
	}
	if scope.validate != nil {
		if err := scope.validate(values, false); err != nil {
			return nil, invalidSchemaWithHint("", err.Error()+".", "%v", err)
		}
	}
	return values, nil
}

func metadataSettingSchemaError(d *shared.Deps, path string, scope metadataSettingScope, parameter, hintOverride, detail, message string) error {
	err := d.InvalidUsageErrorf("invalid metadata schema in %s: %s", path, message)
	err = shared.WithDiagnostic(err, shared.DiagnosticFileInvalidFormat, parameter)
	schemaErr := settingsSchemaError{error: err, filename: scope.fileName, scope: scope.name, parameter: parameter, hintOverride: hintOverride, detail: detail}
	d.PrintHint(schemaErr.hint())
	return schemaErr
}

func metadataSecretEnvHint(scope metadataSettingScope, fieldName string) string {
	return fmt.Sprintf(
		"Set the referenced @env:NAME environment variable, switch %s to @file:PATH, or remove %s from %s to keep the existing App Store Connect value unchanged.",
		fieldName, fieldName, scope.fileName,
	)
}

// keepUnresolvedMetadataSecrets leaves a secret whose pulled reference names an
// unset variable as App Store Connect holds it, and says so. Without a remote
// value there is nothing to keep, so the unset variable is an error.
func keepUnresolvedMetadataSecrets(d *shared.Deps, dir string, scope metadataSettingScope, local, remote map[string]string) error {
	for _, field := range scope.fields {
		reference, referenced := local[field.name+metadataSecretReferenceSuffix]
		if _, resolved := local[field.name]; !referenced || resolved {
			continue
		}
		if remote[field.name] == "" {
			_, err := resolveMetadataSecretValue(d, dir, field, reference)
			return metadataSettingSchemaError(d, filepath.Join(dir, scope.fileName), scope, "--include", metadataSecretEnvHint(scope, field.name), fmt.Sprintf("Fix the value of %s in --include.", field.name), err.Error())
		}
		fmt.Fprintf(d.IO.ErrOut, "Note: %s stays unchanged in App Store Connect because %s is not set.\n", field.name, field.secretEnv)
	}
	return nil
}

// replacedMetadataSetting returns a deprecated field that values holds next to
// the field that replaces it.
func replacedMetadataSetting(scope metadataSettingScope, values map[string]string) (metadataSettingField, bool) {
	for _, field := range scope.fields {
		if field.replacedBy == "" {
			continue
		}
		_, hasOld := values[field.name]
		_, hasNew := values[field.replacedBy]
		if hasOld && hasNew {
			return field, true
		}
	}
	return metadataSettingField{}, false
}

// dropReplacedMetadataSetting takes an unchanged deprecated field out of a
// plan that sends its replacement, because App Store Connect may change both.
// It refuses a changed deprecated field next to its replacement.
func dropReplacedMetadataSetting(d *shared.Deps, plan metadataSettingPlan) (metadataSettingPlan, error) {
	field, ok := replacedMetadataSetting(plan.scope, plan.local)
	if !ok {
		return plan, nil
	}
	if _, changed := plan.changed[field.name]; changed {
		return plan, fmt.Errorf("%s cannot be combined with %s; keep only %s, with the value you want", field.name, field.replacedBy, field.replacedBy)
	}
	if _, changed := plan.changed[field.replacedBy]; changed {
		plan.local = maps.Clone(plan.local)
		delete(plan.local, field.name)
		fmt.Fprintf(d.IO.ErrOut, "Note: remove %s from %s before the next push; %s replaces it.\n", field.name, plan.scope.fileName, field.replacedBy)
	}
	return plan, nil
}

func isRedactedJSONString(raw json.RawMessage) bool {
	var value string
	return json.Unmarshal(raw, &value) == nil && asc.IsRedactedValue(value)
}

func (scope metadataSettingScope) field(name string) (metadataSettingField, bool) {
	for _, field := range scope.fields {
		if field.name == name {
			return field, true
		}
	}
	return metadataSettingField{}, false
}

func decodeMetadataSettingValue(d *shared.Deps, dir string, field metadataSettingField, raw json.RawMessage, secrets metadataSecretMode) (string, error) {
	if isJSONNull(raw) {
		return "", fmt.Errorf("%s cannot be null; omit it to leave the value unchanged", field.name)
	}
	switch field.kind {
	case metadataSettingBool:
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", fmt.Errorf("%s must be a boolean", field.name)
		}
		return strconv.FormatBool(value), nil
	default:
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", fmt.Errorf("%s must be a string", field.name)
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return "", fmt.Errorf("%s cannot be empty; omit it to leave the value unchanged", field.name)
		}
		if field.secretEnv != "" {
			if keepsMetadataSecretUnread(d, dir, field, value, secrets) {
				return value, errMetadataSecretUnread
			}
			return resolveMetadataSecretValue(d, dir, field, value)
		}
		if isMetadataValueReference(value) {
			return "", fmt.Errorf("%s holds the reference %q, which asc does not read in this field; write the text itself (or omit %s to leave it unchanged)", field.name, value, field.name)
		}
		if len(field.values) > 0 && !slices.Contains(field.values, value) {
			return "", fmt.Errorf("%s must be one of %s", field.name, strings.Join(field.values, ", "))
		}
		return value, nil
	}
}

// errMetadataSecretUnread accompanies a secret reference that was accepted
// without reading the secret.
var errMetadataSecretUnread = errors.New("secret reference was not read")

func keepsMetadataSecretUnread(d *shared.Deps, dir string, field metadataSettingField, reference string, secrets metadataSecretMode) bool {
	switch secrets {
	case metadataSecretsPulled:
		if reference != "@env:"+field.secretEnv || d.LookupEnv == nil {
			return false
		}
		_, set := d.LookupEnv(field.secretEnv)
		return !set
	case metadataSecretsUnread:
		if name, ok := strings.CutPrefix(reference, "@env:"); ok {
			return strings.TrimSpace(name) != ""
		}
		if path, ok := strings.CutPrefix(reference, "@file:"); ok && path != "" {
			root, err := rootfs.New(dir)
			if err != nil {
				return false
			}
			defer root.Close()
			// An escaping path falls through to the resolver, which refuses it.
			return root.CheckContained(path) == nil
		}
	}
	return false
}

// isMetadataValueReference reports whether value is nothing but an @env:NAME
// or @file:PATH reference, which App Store Connect would store as that text.
func isMetadataValueReference(value string) bool {
	for _, prefix := range []string{"@env:", "@file:"} {
		if target, ok := strings.CutPrefix(value, prefix); ok {
			return target != "" && target == strings.TrimSpace(target) && !strings.ContainsAny(target, "\r\n")
		}
	}
	return false
}

type unsetMetadataSecretEnvError struct {
	fieldName string
	envName   string
	message   string
}

func (e unsetMetadataSecretEnvError) Error() string {
	return e.message
}

func resolveMetadataSecretValue(d *shared.Deps, dir string, field metadataSettingField, value string) (string, error) {
	var resolved string
	switch {
	case strings.HasPrefix(value, "@env:"):
		envValue, err := d.ResolveFlagValueIndirection(field.name, value)
		if err != nil {
			reason := strings.TrimPrefix(err.Error(), "--"+field.name+": ")
			msg := fmt.Sprintf("%s: %s (set that environment variable, use @file:PATH, or omit %s to leave it unchanged)", field.name, reason, field.name)
			if envName := strings.TrimSpace(strings.TrimPrefix(value, "@env:")); envName != "" && (strings.Contains(reason, "is not set") || strings.Contains(reason, "is empty")) {
				return "", unsetMetadataSecretEnvError{fieldName: field.name, envName: envName, message: msg}
			}
			return "", errors.New(msg)
		}
		resolved = envValue
	case strings.HasPrefix(value, "@file:"):
		root, err := rootfs.New(dir)
		if err != nil {
			return "", err
		}
		defer root.Close()
		data, err := root.ReadFileLimited(strings.TrimPrefix(value, "@file:"), shared.MaxIndirectFileValueSize)
		if err != nil {
			return "", fmt.Errorf("%s: cannot read the referenced file below the JSON file's directory: %w", field.name, err)
		}
		resolved = shared.IndirectFileText(data)
	default:
		if asc.IsRedactedValue(value) {
			return "", fmt.Errorf("%s contains the redacted placeholder %q and must reference the secret with @env:NAME or @file:PATH instead of storing it in the file (or omit %s to leave it unchanged)", field.name, value, field.name)
		}
		return "", fmt.Errorf("%s must reference the secret with @env:NAME or @file:PATH instead of storing it in the file (or omit %s to leave it unchanged)", field.name, field.name)
	}
	if strings.TrimSpace(resolved) == "" {
		return "", fmt.Errorf("%s resolved to an empty value", field.name)
	}
	if isMetadataValueReference(strings.TrimSpace(resolved)) {
		return "", fmt.Errorf("%s resolved to another @env: or @file: reference instead of the value itself; put the value in the referenced variable or file", field.name)
	}
	return resolved, nil
}

func metadataSettingObject(fields []metadataSettingField, values map[string]string) map[string]any {
	object := make(map[string]any, len(values))
	for _, field := range fields {
		value, ok := values[field.name]
		if !ok {
			continue
		}
		if field.kind == metadataSettingBool {
			object[field.name] = value == "true"
			continue
		}
		object[field.name] = value
	}
	return object
}

func encodeMetadataSettingFile(scope metadataSettingScope, values map[string]string) ([]byte, error) {
	object := metadataSettingObject(scope.fields, values)
	for _, field := range scope.fields {
		if _, ok := object[field.name]; ok && field.secretEnv != "" {
			object[field.name] = "@env:" + field.secretEnv
		}
	}
	data, err := json.MarshalIndent(object, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// pulledMetadataSettingPlan plans the file pull writes for scope. It leaves out
// a deprecated field when its replacement is present, and still recognizes a
// file from an earlier pull that holds both.
func pulledMetadataSettingPlan(dir string, scope metadataSettingScope, values map[string]string) (WritePlan, error) {
	plan := WritePlan{Path: filepath.Join(dir, scope.fileName)}
	var err error
	if field, ok := replacedMetadataSetting(scope, values); ok {
		if plan.earlierContents, err = encodeMetadataSettingFile(scope, values); err != nil {
			return WritePlan{}, err
		}
		values = maps.Clone(values)
		delete(values, field.name)
	}
	plan.Contents, err = encodeMetadataSettingFile(scope, values)
	return plan, err
}

func buildMetadataSettingPlan(scope metadataSettingScope, local, remote map[string]string) (metadataSettingPlan, []PlanItem, []PlanItem) {
	plan := metadataSettingPlan{action: "update", scope: scope, local: local, changed: map[string]string{}}
	if remote == nil {
		plan.action = "create"
	}
	adds := []PlanItem{}
	updates := []PlanItem{}
	for _, field := range scope.fields {
		value, ok := local[field.name]
		if !ok {
			continue
		}
		item := PlanItem{Key: scope.name + ":" + field.name, Scope: scope.name, Field: field.name, To: value}
		if field.secretEnv != "" {
			item.To = asc.RedactedPlanValue + " " + local[field.name+metadataSecretReferenceSuffix]
		}
		remoteValue, remoteOK := remote[field.name]
		switch {
		case !remoteOK:
			item.Reason = "field exists locally but not remotely"
			adds = append(adds, item)
		case remoteValue != value:
			item.Reason = "field value differs"
			item.From = redactMetadataSetting(field, remoteValue)
			updates = append(updates, item)
		default:
			continue
		}
		plan.changed[field.name] = value
	}
	return plan, adds, updates
}

func applyMetadataSettingPlan(ctx context.Context, d *shared.Deps, client *asc.Client, target metadataSettingTarget, plan metadataSettingPlan) (ApplyAction, error) {
	scope := plan.scope
	action := plan.action
	_, _, err := shared.RunReconciledMutationWith(ctx, d, func(requestCtx context.Context) (struct{}, error) {
		actualAction, err := scope.update(requestCtx, d, client, target, plan.changed)
		if actualAction != "" {
			action = actualAction
		}
		return struct{}{}, err
	}, func(readCtx context.Context) (struct{}, bool, error) {
		remote, err := scope.fetch(readCtx, d, client, target)
		return struct{}{}, err == nil && metadataFieldsMatch(remote, plan.changed), err
	})
	if err == nil {
		err = verifyMetadataSetting(ctx, d, client, target, plan)
	}
	if err != nil {
		err = newMetadataMutationActionError(fmt.Errorf("%s %s: %w", action, scope.name, err))
		desired := make(map[string]string, len(plan.changed))
		for _, field := range scope.fields {
			if value, ok := plan.changed[field.name]; ok {
				desired[field.name] = redactMetadataSetting(field, value)
			}
		}
		return failedMetadataAction(scope.name, "", "", action, "", desired, err), err
	}
	return successfulMetadataAction(scope.name, "", "", action, ""), nil
}

func verifyMetadataSetting(ctx context.Context, d *shared.Deps, client *asc.Client, target metadataSettingTarget, plan metadataSettingPlan) error {
	remote, err := plan.scope.fetch(ctx, d, client, target)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	mismatches := []string{}
	for _, field := range plan.scope.fields {
		want, ok := plan.local[field.name]
		if !ok || remote[field.name] == want {
			continue
		}
		if field.secretEnv != "" {
			mismatches = append(mismatches, field.name+" differs")
			continue
		}
		mismatches = append(mismatches, fmt.Sprintf("%s=%q (want %q)", field.name, remote[field.name], want))
	}
	if len(mismatches) > 0 {
		differs := fmt.Errorf("read back differs: %s", strings.Join(mismatches, ", "))
		return shared.WithDiagnostic(shared.WithRecoveryHints(differs, metadataReadBackDiffersHint, metadataReadBackDiffersHint), shared.DiagnosticRequestFailed, "")
	}
	return nil
}

func redactMetadataSetting(field metadataSettingField, value string) string {
	if field.secretEnv != "" {
		return asc.RedactedPlanValue
	}
	return value
}

// jsonOffsetPosition returns the 1-based line and column of the byte that
// ended at offset, the position encoding/json reports for a syntax error.
func jsonOffsetPosition(data []byte, offset int64) (line, column int) {
	prefix := data[:min(max(offset-1, 0), int64(len(data)))]
	line = bytes.Count(prefix, []byte("\n")) + 1
	return line, len(prefix) - bytes.LastIndexByte(prefix, '\n')
}

func decodeMetadataSettingFields(data []byte, target *map[string]json.RawMessage) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return fmt.Errorf("expected a JSON object")
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("expected field name")
		}
		if _, exists := fields[key]; exists {
			return fmt.Errorf("duplicate field %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		fields[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("trailing data")
	}
	*target = fields
	return nil
}
