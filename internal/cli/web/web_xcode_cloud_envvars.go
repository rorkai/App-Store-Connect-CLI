package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

const (
	maxEnvVarBatchStdinBytes = 4 << 20
	maxEnvVarBatchEntries    = 1000
)

func webXcodeCloudEnvVarsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web xcode-cloud env-vars",
		Name:        "env-vars",
		ShortUsage:  "asc web xcode-cloud env-vars <subcommand> [flags]",
		ShortHelp:   "Manage Xcode Cloud environment variables.",
		LongHelp: `WEB SESSION WORKFLOWS

Manage environment variables on Xcode Cloud workflows and products
using Apple's CI API. Requires a web session.

Use list/set/delete for workflow-scoped variables.
Use "shared" subcommand for product-level shared variables.



Examples:
  asc web xcode-cloud env-vars list --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com"
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --name MY_VAR --value hello --apple-id "user@example.com"
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --name MY_SECRET --value s3cret --secret --apple-id "user@example.com"
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --name MY_SECRET --value-stdin --secret --apple-id "user@example.com" < ./secret.pem
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --batch-stdin --apple-id "user@example.com" < ./env-vars.json
  asc web xcode-cloud env-vars delete --product-id "UUID" --workflow-id "WF-UUID" --name MY_VAR --confirm --apple-id "user@example.com"
  asc web xcode-cloud env-vars shared list --product-id "UUID" --apple-id "user@example.com"
  asc web xcode-cloud env-vars shared set --product-id "UUID" --name MY_VAR --value hello --apple-id "user@example.com"`,
	},
		webXcodeCloudEnvVarsListCommand(d),
		webXcodeCloudEnvVarsSetCommand(d),
		webXcodeCloudEnvVarsDeleteCommand(d),
		webXcodeCloudEnvVarsSharedCommand(d),
	)
}

// CIEnvVarsListResult is the output type for the env-vars list command.
type CIEnvVarsListResult struct {
	WorkflowID string                          `json:"workflow_id"`
	Variables  []webcore.CIEnvironmentVariable `json:"variables"`
}

// CIEnvVarsSetResult is the output type for the env-vars set command.
type CIEnvVarsSetResult struct {
	WorkflowID   string `json:"workflow_id"`
	WorkflowName string `json:"workflow_name"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Action       string `json:"action"`
}

type envVarSetEntry struct {
	Name   string
	Value  string
	Secret bool
}

type envVarSetRequest struct {
	ProductID  string
	WorkflowID string
	Entries    []envVarSetEntry
	Batch      bool
}

// CIEnvVarsDeleteResult is the output type for the env-vars delete command.
type CIEnvVarsDeleteResult struct {
	WorkflowID   string `json:"workflow_id"`
	WorkflowName string `json:"workflow_name"`
	Name         string `json:"name"`
}

func webXcodeCloudEnvVarsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud env-vars list", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (required)")

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc web xcode-cloud env-vars list --product-id ID --workflow-id ID [flags]",
		ShortHelp:  "List workflow environment variables.",
		LongHelp: `WEB SESSION WORKFLOWS

List environment variables for an Xcode Cloud workflow.
Plaintext variables show their values; secret variables show "(redacted)".



Examples:
  asc web xcode-cloud env-vars list --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com"
  asc web xcode-cloud env-vars list --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com" --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}
			wfID := strings.TrimSpace(*workflowID)
			if wfID == "" {
				return d.RequiredFlag("--workflow-id")
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
			defer cancel()
			if err != nil {
				return err
			}
			teamID := strings.TrimSpace(session.PublicProviderID)
			if teamID == "" {
				return fmt.Errorf("xcode-cloud env-vars list failed: session has no public provider ID")
			}

			client := newCIClientFn(session)
			result := &CIEnvVarsListResult{}
			err = withWebSpinnerWith(d, "Loading Xcode Cloud workflow environment variables", func() error {
				workflow, err := client.GetCIWorkflow(requestCtx, teamID, pid, wfID)
				if err != nil {
					return err
				}
				vars, err := webcore.ExtractEnvVars(workflow.Content)
				if err != nil {
					return fmt.Errorf("xcode-cloud env-vars list failed: %w", err)
				}

				result = &CIEnvVarsListResult{
					WorkflowID: wfID,
					Variables:  vars,
				}
				return nil
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud env-vars list")
			}
			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderEnvVarsTable(d, result) },
				func() error { return renderEnvVarsMarkdown(d, result) },
			)
		},
	}
}

func webXcodeCloudEnvVarsSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud env-vars set", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (required)")
	name := fs.String("name", "", "Environment variable name (required unless --batch-stdin)")
	value := fs.String("value", "", "Environment variable value (required unless --value-stdin or --batch-stdin)")
	shared.AllowBlankFlags(fs, "value")
	valueStdin := fs.Bool("value-stdin", false, "Read environment variable value from stdin")
	batchStdin := fs.Bool("batch-stdin", false, "Read a JSON batch of variables from stdin and apply atomically")
	secret := fs.Bool("secret", false, "Encrypt the value as a secret")

	return &ffcli.Command{
		Name:       "set",
		ShortUsage: "asc web xcode-cloud env-vars set --product-id ID --workflow-id ID (--name NAME (--value VALUE | --value-stdin) [--secret] | --batch-stdin) [flags]",
		ShortHelp:  "Set workflow environment variables.",
		LongHelp: `WEB SESSION WORKFLOWS

Set (create or update) environment variables on an Xcode Cloud workflow.
Use --secret to encrypt a single variable value using ECIES (the same scheme as the ASC web UI).
Use --value-stdin to read a single variable value (including multiline keys) from stdin
without passing it in process arguments; one trailing CR+LF or LF is trimmed while internal
newlines are preserved.
Use --batch-stdin to pipe a JSON array of {"name","value","secret"} objects (or
{"variables":[...]}) and apply all updates atomically in one workflow update while
preserving untouched variables (including existing redacted secrets).
If a variable with the same name already exists, it is updated.



Examples:
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --name MY_VAR --value hello --apple-id "user@example.com"
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --name MY_SECRET --value s3cret --secret --apple-id "user@example.com"
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --name MY_SECRET --value-stdin --secret --apple-id "user@example.com" < ./secret.pem
  asc web xcode-cloud env-vars set --product-id "UUID" --workflow-id "WF-UUID" --batch-stdin --apple-id "user@example.com" < ./env-vars.json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			req, err := parseEnvVarSetRequest(
				ctx,
				d,
				fs,
				*productID,
				*workflowID,
				*name,
				*value,
				*valueStdin,
				*batchStdin,
				*secret,
				*output.Output,
				*output.Pretty,
			)
			if err != nil {
				return err
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
			defer cancel()
			if err != nil {
				return err
			}
			teamID := strings.TrimSpace(session.PublicProviderID)
			if teamID == "" {
				return fmt.Errorf("xcode-cloud env-vars set failed: session has no public provider ID")
			}

			client := newCIClientFn(session)
			var (
				wfName string
				items  []asc.WebXcodeCloudEnvVarBatchSetItem
			)
			err = withWebSpinnerWith(d, "Updating Xcode Cloud workflow environment variables", func() error {
				var applyErr error
				wfName, items, applyErr = applyEnvVarSetEntries(requestCtx, client, teamID, req)
				return applyErr
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud env-vars set")
			}

			if req.Batch {
				result := &asc.WebXcodeCloudEnvVarsBatchSetResult{
					WorkflowID:   req.WorkflowID,
					WorkflowName: wfName,
					Variables:    items,
				}
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			result := &CIEnvVarsSetResult{
				WorkflowID:   req.WorkflowID,
				WorkflowName: wfName,
				Name:         items[0].Name,
				Type:         items[0].Type,
				Action:       items[0].Action,
			}
			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderEnvVarsSetTable(d, result) },
				func() error { return renderEnvVarsSetMarkdown(d, result) },
			)
		},
	}
}

func parseEnvVarSetRequest(
	ctx context.Context,
	d *shared.Deps,
	fs *flag.FlagSet,
	productID, workflowID, name, value string,
	valueStdin, batchStdin, secret bool,
	outputFormat string,
	pretty bool,
) (envVarSetRequest, error) {
	pid := strings.TrimSpace(productID)
	if pid == "" {
		return envVarSetRequest{}, d.RequiredFlag("--product-id")
	}
	wfID := strings.TrimSpace(workflowID)
	if wfID == "" {
		return envVarSetRequest{}, d.RequiredFlag("--workflow-id")
	}
	if _, err := shared.ValidateOutputFormat(outputFormat, pretty); err != nil {
		return envVarSetRequest{}, d.UsageErr(err)
	}

	if batchStdin {
		if shared.FlagProvided(fs, "name", "value", "value-stdin", "secret") {
			return envVarSetRequest{}, d.InvalidUsageError("--batch-stdin cannot be combined with --name, --value, --value-stdin, or --secret")
		}
		entries, err := readEnvVarBatchStdin(ctx, d)
		if err != nil {
			return envVarSetRequest{}, err
		}
		return envVarSetRequest{
			ProductID:  pid,
			WorkflowID: wfID,
			Entries:    entries,
			Batch:      true,
		}, nil
	}

	varName := strings.TrimSpace(name)
	if varName == "" {
		return envVarSetRequest{}, d.RequiredFlag("--name")
	}
	if valueStdin && shared.FlagProvided(fs, "value") {
		return envVarSetRequest{}, d.InvalidUsageError("--value and --value-stdin are mutually exclusive")
	}

	varValue := value
	if valueStdin {
		var err error
		varValue, err = readEnvVarValueStdin(ctx, d)
		if err != nil {
			return envVarSetRequest{}, err
		}
	} else if varValue == "" {
		return envVarSetRequest{}, d.RequiredFlag("--value")
	}

	return envVarSetRequest{
		ProductID:  pid,
		WorkflowID: wfID,
		Entries: []envVarSetEntry{{
			Name:   varName,
			Value:  varValue,
			Secret: secret,
		}},
	}, nil
}

type stdinReadResult struct {
	data []byte
	err  error
}

func readStdinLimited(ctx context.Context, d *shared.Deps, flagName, terminalMsg, emptyMsg string, maxBytes int64) ([]byte, error) {
	if d.IO != nil && d.IO.StdinTerminal() {
		return nil, d.UsageError(flagName + " " + terminalMsg)
	}
	if d.IO == nil || d.IO.In == nil {
		return nil, d.UsageError(flagName + ": " + emptyMsg)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	r := d.IO.In
	done := make(chan stdinReadResult, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
		done <- stdinReadResult{data: data, err: err}
	}()

	var res stdinReadResult
	select {
	case res = <-done:
	case <-ctx.Done():
		waitDone := false
		if rd, ok := r.(interface{ SetReadDeadline(time.Time) error }); ok {
			if err := rd.SetReadDeadline(time.Now()); err == nil {
				waitDone = true
				defer func() {
					_ = rd.SetReadDeadline(time.Time{})
				}()
			}
		}
		if !waitDone {
			if pr, ok := r.(*io.PipeReader); ok {
				if err := pr.Close(); err == nil {
					waitDone = true
				}
			} else if closer, ok := r.(io.Closer); ok {
				_ = closer.Close()
			}
		}
		if waitDone {
			<-done
		}
		return nil, ctx.Err()
	}

	if res.err != nil {
		return nil, fmt.Errorf("xcode-cloud env-vars set: read stdin: %w", res.err)
	}
	if int64(len(res.data)) > maxBytes {
		return nil, d.InvalidUsageErrorf("%s: stdin exceeds the %d-byte limit", flagName, maxBytes)
	}
	return res.data, nil
}

func readEnvVarValueStdin(ctx context.Context, d *shared.Deps) (string, error) {
	data, err := readStdinLimited(ctx, d, "--value-stdin", "needs a value piped to stdin", "stdin value is empty", shared.MaxIndirectFileValueSize)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", d.InvalidUsageError("--value-stdin: stdin must not contain NUL bytes")
	}
	if !utf8.Valid(data) {
		return "", d.InvalidUsageError("--value-stdin: stdin must be valid UTF-8")
	}
	val := trimSingleTrailingLineEnding(string(data))
	if val == "" {
		return "", d.UsageError("--value-stdin: stdin value is empty")
	}
	return val, nil
}

func trimSingleTrailingLineEnding(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2]
	}
	return strings.TrimSuffix(s, "\n")
}

func readEnvVarBatchStdin(ctx context.Context, d *shared.Deps) ([]envVarSetEntry, error) {
	data, err := readStdinLimited(ctx, d, "--batch-stdin", "needs JSON piped to stdin", "stdin JSON payload is empty", maxEnvVarBatchStdinBytes)
	if err != nil {
		return nil, err
	}
	return parseEnvVarBatchJSON(d, data)
}

func parseEnvVarBatchJSON(d *shared.Deps, data []byte) ([]envVarSetEntry, error) {
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, d.InvalidUsageError("--batch-stdin: stdin must not contain NUL bytes")
	}
	if !utf8.Valid(data) {
		return nil, d.InvalidUsageError("--batch-stdin: stdin must be valid UTF-8")
	}
	if isBlankJSONWhitespace(data) {
		return nil, d.UsageError("--batch-stdin: stdin JSON payload is empty")
	}
	if err := validateJSONNoUnpairedSurrogates(d, data); err != nil {
		return nil, err
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
	}

	var entries []envVarSetEntry
	switch tok {
	case json.Delim('['):
		entries, err = parseEnvVarBatchArray(d, dec)
	case json.Delim('{'):
		entries, err = parseEnvVarBatchWrapper(d, dec)
	default:
		return nil, d.UsageError(`--batch-stdin: expected a JSON array or an object with a "variables" array`)
	}
	if err != nil {
		return nil, err
	}

	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, d.InvalidUsageErrorf("--batch-stdin: unexpected trailing JSON data at byte offset %d", dec.InputOffset())
	}
	if len(entries) == 0 {
		return nil, d.UsageError("--batch-stdin: batch input must contain at least one variable")
	}

	seen := make(map[string]struct{}, len(entries))
	for i, entry := range entries {
		key := foldEnvVarKey(entry.Name)
		if _, exists := seen[key]; exists {
			return nil, d.InvalidUsageErrorf("--batch-stdin: duplicate variable name %q at index %d", entry.Name, i)
		}
		seen[key] = struct{}{}
	}
	return entries, nil
}

func isBlankJSONWhitespace(data []byte) bool {
	for _, b := range data {
		switch b {
		case ' ', '\t', '\n', '\r':
		default:
			return false
		}
	}
	return true
}

func validateJSONNoUnpairedSurrogates(d *shared.Deps, data []byte) error {
	inString := false
	for i := 0; i < len(data); i++ {
		b := data[i]
		if !inString {
			if b == '"' {
				inString = true
			}
			continue
		}
		if b == '"' {
			inString = false
			continue
		}
		if b != '\\' {
			continue
		}
		escapeStart := i
		i++
		if i >= len(data) {
			return d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", escapeStart)
		}
		if data[i] != 'u' {
			continue
		}
		if i+4 >= len(data) {
			return d.InvalidUsageErrorf("--batch-stdin: invalid JSON Unicode escape at byte offset %d", escapeStart)
		}
		unit, ok := parseJSONHexUint16(data[i+1 : i+5])
		if !ok {
			return d.InvalidUsageErrorf("--batch-stdin: invalid JSON Unicode escape at byte offset %d", escapeStart)
		}
		i += 4
		if !utf16.IsSurrogate(rune(unit)) {
			continue
		}
		if unit >= 0xDC00 {
			return d.InvalidUsageErrorf("--batch-stdin: invalid JSON Unicode surrogate at byte offset %d", escapeStart)
		}
		if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
			return d.InvalidUsageErrorf("--batch-stdin: unpaired JSON Unicode surrogate at byte offset %d", escapeStart)
		}
		low, ok := parseJSONHexUint16(data[i+3 : i+7])
		if !ok {
			return d.InvalidUsageErrorf("--batch-stdin: invalid JSON Unicode escape at byte offset %d", i+1)
		}
		if low < 0xDC00 || low > 0xDFFF {
			return d.InvalidUsageErrorf("--batch-stdin: invalid JSON Unicode surrogate pair at byte offset %d", escapeStart)
		}
		i += 6
	}
	return nil
}

func parseJSONHexUint16(hex []byte) (uint16, bool) {
	if len(hex) != 4 {
		return 0, false
	}
	var value uint16
	for _, b := range hex {
		value <<= 4
		switch {
		case b >= '0' && b <= '9':
			value += uint16(b - '0')
		case b >= 'a' && b <= 'f':
			value += uint16(b-'a') + 10
		case b >= 'A' && b <= 'F':
			value += uint16(b-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

func parseEnvVarBatchWrapper(d *shared.Deps, dec *json.Decoder) ([]envVarSetEntry, error) {
	seenKeys := make(map[string]struct{}, 1)
	hasVariables := false
	var entries []envVarSetEntry

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
		}
		foldedKey := foldEnvVarKey(key)
		if _, exists := seenKeys[foldedKey]; exists {
			return nil, d.InvalidUsageErrorf("--batch-stdin: wrapper object has a duplicate field at byte offset %d", dec.InputOffset())
		}
		seenKeys[foldedKey] = struct{}{}

		if key != "variables" {
			return nil, d.InvalidUsageErrorf(`--batch-stdin: wrapper object has an unknown field at byte offset %d (allowed: "variables")`, dec.InputOffset())
		}
		hasVariables = true

		valTok, err := dec.Token()
		if err != nil {
			return nil, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
		}
		if valTok != json.Delim('[') {
			return nil, d.InvalidUsageError(`--batch-stdin: "variables" must be a JSON array`)
		}
		entries, err = parseEnvVarBatchArray(d, dec)
		if err != nil {
			return nil, err
		}
	}

	endTok, err := dec.Token()
	if err != nil || endTok != json.Delim('}') {
		return nil, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
	}
	if !hasVariables {
		return nil, d.UsageError(`--batch-stdin: wrapper object requires a "variables" array`)
	}
	return entries, nil
}

func parseEnvVarBatchArray(d *shared.Deps, dec *json.Decoder) ([]envVarSetEntry, error) {
	entries := make([]envVarSetEntry, 0)
	for index := 0; dec.More(); index++ {
		if index >= maxEnvVarBatchEntries {
			return nil, d.InvalidUsageErrorf("--batch-stdin: batch exceeds the %d-variable limit", maxEnvVarBatchEntries)
		}
		tok, err := dec.Token()
		if err != nil {
			return nil, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
		}
		if tok != json.Delim('{') {
			return nil, d.InvalidUsageErrorf("--batch-stdin: variable at index %d must be a JSON object", index)
		}
		entry, err := parseEnvVarBatchEntry(d, dec, index)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}

	endTok, err := dec.Token()
	if err != nil || endTok != json.Delim(']') {
		return nil, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
	}
	return entries, nil
}

func parseEnvVarBatchEntry(d *shared.Deps, dec *json.Decoder, index int) (envVarSetEntry, error) {
	seenKeys := make(map[string]struct{}, 3)
	var (
		name     string
		value    string
		hasValue bool
		isSecret bool
	)

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
		}
		key, ok := keyTok.(string)
		if !ok {
			return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
		}
		foldedKey := foldEnvVarKey(key)
		if _, exists := seenKeys[foldedKey]; exists {
			return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: variable at index %d has a duplicate field at byte offset %d", index, dec.InputOffset())
		}
		seenKeys[foldedKey] = struct{}{}

		switch key {
		case "name":
			valTok, err := dec.Token()
			if err != nil {
				return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
			}
			s, ok := valTok.(string)
			if !ok {
				return envVarSetEntry{}, d.InvalidUsageErrorf(`--batch-stdin: variable at index %d requires a string "name"`, index)
			}
			if strings.ContainsRune(s, 0) {
				return envVarSetEntry{}, d.InvalidUsageErrorf(`--batch-stdin: variable at index %d "name" must not contain NUL bytes`, index)
			}
			name = strings.TrimSpace(s)
		case "value":
			valTok, err := dec.Token()
			if err != nil {
				return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
			}
			s, ok := valTok.(string)
			if !ok {
				return envVarSetEntry{}, d.InvalidUsageErrorf(`--batch-stdin: variable at index %d requires a string "value"`, index)
			}
			if strings.ContainsRune(s, 0) {
				return envVarSetEntry{}, d.InvalidUsageErrorf(`--batch-stdin: variable at index %d "value" must not contain NUL bytes`, index)
			}
			value = s
			hasValue = true
		case "secret":
			valTok, err := dec.Token()
			if err != nil {
				return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
			}
			b, ok := valTok.(bool)
			if !ok {
				return envVarSetEntry{}, d.InvalidUsageErrorf(`--batch-stdin: variable at index %d "secret" must be a boolean`, index)
			}
			isSecret = b
		default:
			return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: variable at index %d has an unknown field at byte offset %d (allowed: name, value, secret)", index, dec.InputOffset())
		}
	}

	endTok, err := dec.Token()
	if err != nil || endTok != json.Delim('}') {
		return envVarSetEntry{}, d.InvalidUsageErrorf("--batch-stdin: invalid JSON at byte offset %d", dec.InputOffset())
	}

	if name == "" {
		return envVarSetEntry{}, d.MissingUsageErrorf(`--batch-stdin: variable at index %d requires a non-empty "name"`, index)
	}
	if !hasValue || value == "" {
		return envVarSetEntry{}, d.MissingUsageErrorf(`--batch-stdin: variable at index %d requires a non-empty "value"`, index)
	}

	return envVarSetEntry{
		Name:   name,
		Value:  value,
		Secret: isSecret,
	}, nil
}

func foldEnvVarKey(key string) string {
	return strings.Map(func(r rune) rune {
		minRune := r
		for folded := unicode.SimpleFold(r); folded != r; folded = unicode.SimpleFold(folded) {
			if folded < minRune {
				minRune = folded
			}
		}
		return minRune
	}, key)
}

func applyEnvVarSetEntries(ctx context.Context, client *webcore.Client, teamID string, req envVarSetRequest) (string, []asc.WebXcodeCloudEnvVarBatchSetItem, error) {
	workflow, err := client.GetCIWorkflow(ctx, teamID, req.ProductID, req.WorkflowID)
	if err != nil {
		return "", nil, err
	}
	vars, err := webcore.ExtractEnvVars(workflow.Content)
	if err != nil {
		return "", nil, fmt.Errorf("xcode-cloud env-vars set failed: %w", err)
	}

	var encryptionKey string
	for _, entry := range req.Entries {
		if entry.Secret {
			keyResp, err := client.GetCIEncryptionKey(ctx)
			if err != nil {
				return "", nil, fmt.Errorf("xcode-cloud env-vars set failed: could not fetch encryption key: %w", err)
			}
			encryptionKey = keyResp.Key
			break
		}
	}

	prepared := make([]webcore.CIEnvironmentVariable, 0, len(req.Entries))
	for _, entry := range req.Entries {
		envVar := webcore.CIEnvironmentVariable{Name: entry.Name}
		if entry.Secret {
			ct, err := webcore.ECIESEncrypt(encryptionKey, entry.Value)
			if err != nil {
				return "", nil, fmt.Errorf("xcode-cloud env-vars set failed: encryption error: %w", err)
			}
			envVar.Value = webcore.CIEnvironmentVariableValue{Ciphertext: &ct}
		} else {
			val := entry.Value
			envVar.Value = webcore.CIEnvironmentVariableValue{Plaintext: &val}
		}
		prepared = append(prepared, envVar)
	}

	updatedVars := slices.Clone(vars)
	existingIndex := make(map[string]int, len(updatedVars))
	for i, existing := range updatedVars {
		key := foldEnvVarKey(existing.Name)
		if _, exists := existingIndex[key]; !exists {
			existingIndex[key] = i
		}
	}

	items := make([]asc.WebXcodeCloudEnvVarBatchSetItem, 0, len(prepared))
	for i, envVar := range prepared {
		action := "created"
		key := foldEnvVarKey(envVar.Name)
		if idx, found := existingIndex[key]; found {
			existing := updatedVars[idx]
			if existing.ID != "" {
				envVar.ID = existing.ID
			} else {
				envVar.ID = newUUID()
			}
			updatedVars[idx] = envVar
			action = "updated"
		} else {
			envVar.ID = newUUID()
			existingIndex[key] = len(updatedVars)
			updatedVars = append(updatedVars, envVar)
		}
		varType := "plaintext"
		if req.Entries[i].Secret {
			varType = "secret"
		}
		items = append(items, asc.WebXcodeCloudEnvVarBatchSetItem{
			Name:   envVar.Name,
			Type:   varType,
			Action: action,
		})
	}

	newContent, err := webcore.SetEnvVars(workflow.Content, updatedVars)
	if err != nil {
		return "", nil, fmt.Errorf("xcode-cloud env-vars set failed: %w", err)
	}
	if err := client.UpdateCIWorkflow(ctx, teamID, req.ProductID, req.WorkflowID, newContent); err != nil {
		return "", nil, err
	}

	return extractWorkflowName(workflow.Content), items, nil
}

func webXcodeCloudEnvVarsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud env-vars delete", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (required)")
	name := fs.String("name", "", "Environment variable name to delete (required)")
	confirm := fs.Bool("confirm", false, "Confirm deletion (required)")

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc web xcode-cloud env-vars delete --product-id ID --workflow-id ID --name NAME --confirm [flags]",
		ShortHelp:  "Delete a workflow environment variable.",
		LongHelp: `WEB SESSION WORKFLOWS

Delete an environment variable from an Xcode Cloud workflow by name.



Examples:
  asc web xcode-cloud env-vars delete --product-id "UUID" --workflow-id "WF-UUID" --name MY_VAR --confirm --apple-id "user@example.com"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}
			wfID := strings.TrimSpace(*workflowID)
			if wfID == "" {
				return d.RequiredFlag("--workflow-id")
			}
			varName := strings.TrimSpace(*name)
			if varName == "" {
				return d.RequiredFlag("--name")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
			defer cancel()
			if err != nil {
				return err
			}
			teamID := strings.TrimSpace(session.PublicProviderID)
			if teamID == "" {
				return fmt.Errorf("xcode-cloud env-vars delete failed: session has no public provider ID")
			}

			client := newCIClientFn(session)
			var (
				workflow *webcore.CIWorkflowFull
				vars     []webcore.CIEnvironmentVariable
			)
			err = withWebSpinnerWith(d, "Loading Xcode Cloud workflow environment variables", func() error {
				var err error
				workflow, err = client.GetCIWorkflow(requestCtx, teamID, pid, wfID)
				if err != nil {
					return err
				}
				vars, err = webcore.ExtractEnvVars(workflow.Content)
				if err != nil {
					return fmt.Errorf("xcode-cloud env-vars delete failed: %w", err)
				}
				return nil
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud env-vars delete")
			}

			found := false
			filtered := make([]webcore.CIEnvironmentVariable, 0, len(vars))
			for _, v := range vars {
				if strings.EqualFold(v.Name, varName) {
					found = true
					continue
				}
				filtered = append(filtered, v)
			}
			if !found {
				return fmt.Errorf("environment variable %q not found in workflow %s", varName, wfID)
			}

			result := &CIEnvVarsDeleteResult{}
			err = withWebSpinnerWith(d, "Deleting Xcode Cloud workflow environment variable", func() error {
				newContent, err := webcore.SetEnvVars(workflow.Content, filtered)
				if err != nil {
					return fmt.Errorf("xcode-cloud env-vars delete failed: %w", err)
				}
				if err := client.UpdateCIWorkflow(requestCtx, teamID, pid, wfID, newContent); err != nil {
					return err
				}

				wfName := extractWorkflowName(workflow.Content)
				result = &CIEnvVarsDeleteResult{
					WorkflowID:   wfID,
					WorkflowName: wfName,
					Name:         varName,
				}
				return nil
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud env-vars delete")
			}
			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderEnvVarsDeleteTable(d, result) },
				func() error { return renderEnvVarsDeleteMarkdown(d, result) },
			)
		},
	}
}

func renderEnvVarsTable(d *shared.Deps, result *CIEnvVarsListResult) error {
	if result == nil || len(result.Variables) == 0 {
		fmt.Fprintln(d.IO.Out, "No environment variables found.")
		return nil
	}
	asc.RenderTableTo(
		d.IO.Out,
		[]string{"Name", "Type", "Value"},
		buildEnvVarRows(result.Variables),
	)
	return nil
}

func renderEnvVarsMarkdown(d *shared.Deps, result *CIEnvVarsListResult) error {
	if result == nil || len(result.Variables) == 0 {
		fmt.Fprintln(d.IO.Out, "No environment variables found.")
		return nil
	}
	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{"Name", "Type", "Value"},
		buildEnvVarRows(result.Variables),
	)
	return nil
}

func renderEnvVarsSetTable(d *shared.Deps, result *CIEnvVarsSetResult) error {
	asc.RenderTableTo(
		d.IO.Out,
		[]string{"Action", "Name", "Type", "Workflow", "Workflow ID"},
		[][]string{{result.Action, result.Name, result.Type, result.WorkflowName, result.WorkflowID}},
	)
	return nil
}

func renderEnvVarsSetMarkdown(d *shared.Deps, result *CIEnvVarsSetResult) error {
	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{"Action", "Name", "Type", "Workflow", "Workflow ID"},
		[][]string{{result.Action, result.Name, result.Type, result.WorkflowName, result.WorkflowID}},
	)
	return nil
}

func renderEnvVarsDeleteTable(d *shared.Deps, result *CIEnvVarsDeleteResult) error {
	asc.RenderTableTo(
		d.IO.Out,
		[]string{"Action", "Name", "Workflow", "Workflow ID"},
		[][]string{{"deleted", result.Name, result.WorkflowName, result.WorkflowID}},
	)
	return nil
}

func renderEnvVarsDeleteMarkdown(d *shared.Deps, result *CIEnvVarsDeleteResult) error {
	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{"Action", "Name", "Workflow", "Workflow ID"},
		[][]string{{"deleted", result.Name, result.WorkflowName, result.WorkflowID}},
	)
	return nil
}

func buildEnvVarRows(vars []webcore.CIEnvironmentVariable) [][]string {
	rows := make([][]string, 0, len(vars))
	for _, v := range vars {
		varType := "plaintext"
		varValue := ""
		switch {
		case v.Value.Plaintext != nil:
			varType = "plaintext"
			varValue = *v.Value.Plaintext
		case v.Value.Ciphertext != nil || v.Value.RedactedValue != nil:
			varType = "secret"
			varValue = "(redacted)"
		}
		rows = append(rows, []string{v.Name, varType, varValue})
	}
	return rows
}

// extractWorkflowName extracts the "name" field from raw workflow content JSON.
func extractWorkflowName(content json.RawMessage) string {
	var m struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(content, &m); err != nil || m.Name == "" {
		return "unknown"
	}
	return m.Name
}

// newUUID generates a random UUID v4 string.
func newUUID() string {
	var uuid [16]byte
	_, _ = rand.Read(uuid[:])
	uuid[6] = (uuid[6] & 0x0f) | 0x40 // version 4
	uuid[8] = (uuid[8] & 0x3f) | 0x80 // variant 2
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		uuid[0:4], uuid[4:6], uuid[6:8], uuid[8:10], uuid[10:16])
}
