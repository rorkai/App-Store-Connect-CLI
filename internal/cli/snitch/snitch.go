package snitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	githubTokenEnvVar    = "GITHUB_TOKEN"
	githubTokenGHEnvVar  = "GH_TOKEN"
	defaultOwner         = "rorkai"
	defaultRepo          = "App-Store-Connect-CLI"
	maxSearchResults     = 5
	maxResponseBodyBytes = 8192
	maxLabelPages        = 10
	labelsPerPage        = 100
)

// githubAPIBase is a variable so tests can override it with httptest servers.
var githubAPIBase = "https://api.github.com"

// setGitHubAPIBase is used by tests to point at httptest servers.
func setGitHubAPIBase(base string) {
	githubAPIBase = base
}

var validSeverities = []string{"bug", "friction", "feature-request"}

func githubHTTPClient(d *shared.Deps) *http.Client {
	return &http.Client{
		Timeout:   d.ResolveTimeout(shared.RequestTimeoutSetting, asc.DefaultTimeout),
		Transport: d.HTTPTransport(),
	}
}

type stringListFlag []string

func (f *stringListFlag) String() string {
	if f == nil {
		return ""
	}
	return strings.Join(*f, ",")
}

func (f *stringListFlag) Set(value string) error {
	label := strings.TrimSpace(value)
	if label == "" {
		return fmt.Errorf("label must not be empty")
	}
	*f = append(*f, label)
	return nil
}

// NewSnitchCommand returns the top-level snitch command.
func NewSnitchCommand(d *shared.Deps, version string) *ffcli.Command {
	fs := d.NewFlagSet("snitch", flag.ExitOnError)

	repro := fs.String("repro", "", "Reproduction command (e.g., the exact asc command that failed)")
	expected := fs.String("expected", "", "Expected behavior")
	actual := fs.String("actual", "", "Actual behavior or error message")
	severity := fs.String("severity", "bug", "Severity: bug, friction, or feature-request")
	dryRun := fs.Bool("dry-run", false, "Search for duplicates and preview without filing")
	local := fs.Bool("local", false, "Log to .asc/snitch.log instead of filing on GitHub")
	confirm := fs.Bool("confirm", false, "Create the GitHub issue after duplicate search")
	var labels stringListFlag
	fs.Var(&labels, "label", "Existing repo label to attach (repeatable)")

	return &ffcli.Command{
		Name:       "snitch",
		ShortUsage: `asc snitch [flags] "description"`,
		ShortHelp:  "Report CLI friction as a GitHub issue.",
		LongHelp: `Report CLI friction directly from the terminal.

Searches for duplicate issues when GITHUB_TOKEN or GH_TOKEN is available.
Without --confirm, snitch prints a preview only. Use --local to log friction
offline for later review with "asc snitch flush".
Place flags before the description. If the description itself contains text
that looks like a flag (for example, "--app"), wrap the full description in quotes.

Examples:
  asc snitch --repro 'asc crashes --app "com.example"' --expected "Should resolve bundle ID" --actual "Error: AppId is invalid" --confirm "crashes --app doesn't support bundle ID"
  asc snitch --label enhancement --label p3 "support extra snitch labels"
  asc snitch --dry-run "group name ambiguity"
  asc snitch --local "status command needs bundle ID support"
  asc snitch flush
  asc snitch flush --file .asc/snitch.log`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newFlushCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			terminated := len(args) > 0 && args[0] == shared.FlagTerminatorSentinel
			if terminated {
				args = args[1:]
			}
			if len(args) == 0 {
				return d.MissingUsageError("description is required")
			}

			description, err := descriptionFromArgs(d, args, fs, terminated)
			if err != nil {
				return err
			}

			sev := strings.TrimSpace(strings.ToLower(*severity))
			if !isValidSeverity(sev) {
				return d.InvalidUsageErrorf("--severity must be one of: %s", strings.Join(validSeverities, ", "))
			}

			entry := LogEntry{
				Description: description,
				Repro:       strings.TrimSpace(*repro),
				Expected:    strings.TrimSpace(*expected),
				Actual:      strings.TrimSpace(*actual),
				Labels:      append([]string(nil), labels...),
				Severity:    sev,
				Timestamp:   d.Now().UTC(),
				ASCVersion:  version,
				OS:          fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
			}
			entry, redacted := redactLogEntry(entry)
			if redacted {
				fmt.Fprintln(d.IO.ErrOut, redactionNotice)
			}

			token := resolveGitHubToken()

			if len(entry.Labels) > 0 && (!*local || *dryRun) {
				validationCtx, validationCancel := d.Timeout(ctx)
				validatedLabels, err := validateRequestedLabels(validationCtx, d, token, entry.Labels)
				validationCancel()
				if err != nil {
					if errors.Is(err, flag.ErrHelp) {
						return err
					}
					fmt.Fprintf(d.IO.ErrOut, "Warning: %s; continuing without preflight label validation.\n", asc.SanitizeTerminalText(err.Error()))
					entry.Labels = dedupeLabels(entry.Labels)
				} else {
					entry.Labels = validatedLabels
				}
			}

			if *local && !*dryRun {
				return writeLocalLog(d, entry)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			var duplicates []GitHubIssue
			if token != "" {
				var err error
				duplicates, err = searchIssues(requestCtx, d, token, issueTitle(entry))
				if err != nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: duplicate search failed: %s\n", asc.SanitizeTerminalText(err.Error()))
				}
			} else {
				fmt.Fprintln(d.IO.ErrOut, "Note: skipping duplicate search because GITHUB_TOKEN or GH_TOKEN is not set.")
			}

			printPotentialDuplicates(d.IO.ErrOut, duplicates)

			if *dryRun || !*confirm {
				printPreview(d.IO.ErrOut, entry, *dryRun)
				return nil
			}

			if token == "" {
				return fmt.Errorf("snitch: GITHUB_TOKEN or GH_TOKEN is %w to create issues", inputerror.ErrRequired)
			}

			issue, err := createIssue(requestCtx, d, token, entry)
			if err != nil {
				return fmt.Errorf("snitch: failed to create issue: %w", err)
			}
			if labels := issueLabels(entry); len(labels) > 0 {
				if err := addIssueLabels(requestCtx, d, token, issue.Number, labels); err != nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: issue created, but labels could not be applied: %s\n", asc.SanitizeTerminalText(err.Error()))
				}
			}

			fmt.Fprintf(d.IO.ErrOut, "Issue created: #%d %s\n", issue.Number, asc.SanitizeTerminalText(issue.HTMLURL))
			result := map[string]any{
				"number":   issue.Number,
				"html_url": issue.HTMLURL,
				"title":    issue.Title,
			}
			return json.NewEncoder(d.IO.Out).Encode(result)
		},
	}
}

// descriptionFromArgs joins the report text. terminated reports that a -- came
// before it, so a help token in it is text and not a misplaced help request.
func descriptionFromArgs(d *shared.Deps, args []string, fs *flag.FlagSet, terminated bool) (string, error) {
	parts := make([]string, 0, len(args))
	for i, raw := range args {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}

		if i > 0 {
			if misplacedFlag := trailingSnitchFlag(part, fs, terminated); misplacedFlag != "" {
				return "", d.UsageErrorf(
					"flags must appear before the description; move %s before the description or quote it if it is part of the report text",
					misplacedFlag,
				)
			}
		}

		parts = append(parts, part)
	}

	description := strings.TrimSpace(strings.Join(parts, " "))
	if description == "" {
		return "", d.InvalidUsageError("description must not be empty")
	}

	return description, nil
}

func trailingSnitchFlag(token string, fs *flag.FlagSet, terminated bool) string {
	if token == "" || token == "--" {
		return ""
	}

	prefix := "-"
	if strings.HasPrefix(token, "--") {
		prefix = "--"
	} else if !strings.HasPrefix(token, "-") {
		return ""
	}

	name, _, _ := strings.Cut(token[len(prefix):], "=")
	if fs.Lookup(name) != nil || !terminated && (name == "help" || name == "h") {
		return prefix + name
	}
	return ""
}

func newFlushCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("snitch flush", flag.ExitOnError)
	logFile := fs.String("file", "", "Path to snitch log file (default: .asc/snitch.log)")

	return &ffcli.Command{
		Name:       "flush",
		ShortUsage: "asc snitch flush [--file PATH]",
		ShortHelp:  "Review locally logged friction entries.",
		LongHelp: `Review friction entries logged with --local.

Prints all entries from .asc/snitch.log (or --file path) in a readable format.
Filing from flush is manual: copy the description and rerun "asc snitch"
with --confirm when you're ready to create the issue.

Examples:
  asc snitch flush
  asc snitch flush --file .asc/snitch.log`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			path := *logFile
			if path == "" {
				path = filepath.Join(".asc", "snitch.log")
			}

			entries, err := readLocalLog(d, path)
			if os.IsNotExist(err) {
				fmt.Fprintln(d.IO.ErrOut, "No local snitch entries found.")
				return nil
			}
			if err != nil {
				return fmt.Errorf("snitch flush: %w", err)
			}

			if len(entries) == 0 {
				fmt.Fprintln(d.IO.ErrOut, "No local snitch entries found.")
				return nil
			}
			entries, redacted := redactLogEntries(entries)
			if redacted {
				fmt.Fprintln(d.IO.ErrOut, redactionNotice)
			}

			fmt.Fprint(d.IO.Out, formatLocalEntries(entries))
			return nil
		},
	}
}

// LogEntry represents a friction report.
type LogEntry struct {
	Description string    `json:"description"`
	Repro       string    `json:"repro,omitempty"`
	Expected    string    `json:"expected,omitempty"`
	Actual      string    `json:"actual,omitempty"`
	Labels      []string  `json:"labels,omitempty"`
	Severity    string    `json:"severity"`
	Timestamp   time.Time `json:"timestamp"`
	ASCVersion  string    `json:"asc_version"`
	OS          string    `json:"os"`
}

// GitHubIssue represents a GitHub issue (search result or creation response).
type GitHubIssue struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
}

func isValidSeverity(s string) bool {
	for _, v := range validSeverities {
		if s == v {
			return true
		}
	}
	return false
}

func resolveGitHubToken() string {
	if v := strings.TrimSpace(os.Getenv(githubTokenEnvVar)); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv(githubTokenGHEnvVar)); v != "" {
		return v
	}
	return ""
}

func issueTitle(e LogEntry) string {
	e, _ = redactLogEntry(e)
	prefix := ""
	switch e.Severity {
	case "friction":
		prefix = "Friction: "
	case "feature-request":
		prefix = "Feature: "
	}
	return prefix + e.Description
}

func issueBody(e LogEntry) string {
	e, _ = redactLogEntry(e)
	var b strings.Builder

	b.WriteString("## Summary\n\n")
	b.WriteString(e.Description)
	b.WriteString("\n")

	if e.Repro != "" {
		b.WriteString("\n## Reproduction\n\n```bash\n")
		b.WriteString(e.Repro)
		b.WriteString("\n```\n")
	}

	if e.Expected != "" {
		b.WriteString("\n## Expected behavior\n\n")
		b.WriteString(e.Expected)
		b.WriteString("\n")
	}

	if e.Actual != "" {
		b.WriteString("\n## Actual behavior\n\n```\n")
		b.WriteString(e.Actual)
		b.WriteString("\n```\n")
	}

	b.WriteString("\n## Environment\n\n")
	fmt.Fprintf(&b, "- **asc version:** %s\n", e.ASCVersion)
	fmt.Fprintf(&b, "- **OS:** %s\n", e.OS)
	b.WriteString("- **Filed via:** `asc snitch`\n")

	return b.String()
}

func issueLabels(e LogEntry) []string {
	e, _ = redactLogEntry(e)
	labels := []string{"asc-snitch"}
	switch e.Severity {
	case "bug":
		labels = append(labels, "bug")
	case "feature-request":
		labels = append(labels, "enhancement")
	}
	labels = append(labels, e.Labels...)
	return dedupeLabels(labels)
}

func printPotentialDuplicates(w io.Writer, duplicates []GitHubIssue) {
	if len(duplicates) == 0 {
		return
	}

	fmt.Fprintf(w, "Potentially related issues (%d):\n", len(duplicates))
	for _, dup := range duplicates {
		fmt.Fprintf(
			w,
			"  #%d %s\n       %s\n",
			dup.Number,
			asc.SanitizeTerminalText(dup.Title),
			asc.SanitizeTerminalText(dup.HTMLURL),
		)
	}
	fmt.Fprintln(w)
}

func printPreview(w io.Writer, entry LogEntry, dryRun bool) {
	if dryRun {
		fmt.Fprintln(w, "--- Dry run: would create issue ---")
	} else {
		fmt.Fprintln(w, "--- Preview only: rerun with --confirm to create issue ---")
	}
	fmt.Fprintf(w, "Title: %s\n", asc.SanitizeTerminalText(issueTitle(entry)))
	if labels := issueLabels(entry); len(labels) > 0 {
		fmt.Fprintf(w, "Labels: %s\n", asc.SanitizeTerminalText(strings.Join(labels, ", ")))
	}
	fmt.Fprintf(w, "Body:\n%s\n", sanitizeTerminalBlock(issueBody(entry)))
}

// sanitizeTerminalBlock removes terminal control and bidi sequences from a
// multi-line value while keeping the line structure that makes the block
// readable. Line breaks the CLI itself writes stay intact; every other control
// character is dropped.
func sanitizeTerminalBlock(value string) string {
	if !asc.HasInterpretedTerminalSequence(value) {
		return value
	}

	lines := strings.Split(value, "\n")
	for i, line := range lines {
		lines[i] = asc.SanitizeTerminalText(line)
	}
	return strings.Join(lines, "\n")
}

func dedupeLabels(labels []string) []string {
	if len(labels) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(labels))
	deduped := make([]string, 0, len(labels))
	for _, raw := range labels {
		label := strings.TrimSpace(raw)
		if label == "" {
			continue
		}
		key := strings.ToLower(label)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, label)
	}

	return deduped
}

func newGitHubRequest(ctx context.Context, method, rawURL, token string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

func listRepoLabels(ctx context.Context, d *shared.Deps, token string) ([]string, error) {
	seen := make(map[string]struct{})
	labels := make([]string, 0, labelsPerPage)

	for page := 1; page <= maxLabelPages; page++ {
		labelsURL := fmt.Sprintf(
			"%s/repos/%s/%s/labels?per_page=%d&page=%d",
			githubAPIBase,
			defaultOwner,
			defaultRepo,
			labelsPerPage,
			page,
		)

		req, err := newGitHubRequest(ctx, http.MethodGet, labelsURL, token, nil)
		if err != nil {
			return nil, err
		}

		resp, err := githubHTTPClient(d).Do(req)
		if err != nil {
			return nil, err
		}

		var pageLabels []struct {
			Name string `json:"name"`
		}
		if resp.StatusCode == http.StatusOK {
			err = json.NewDecoder(resp.Body).Decode(&pageLabels)
		} else {
			err = readGitHubAPIError(resp)
		}
		resp.Body.Close()
		if err != nil {
			return nil, err
		}

		for _, label := range pageLabels {
			name := strings.TrimSpace(label.Name)
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			labels = append(labels, name)
		}

		if len(pageLabels) < labelsPerPage {
			break
		}
	}

	sort.Strings(labels)
	return labels, nil
}

func validateRequestedLabels(ctx context.Context, d *shared.Deps, token string, requested []string) ([]string, error) {
	requested, _ = redactStringSlice(requested)
	requested = dedupeLabels(requested)
	if len(requested) == 0 {
		return nil, nil
	}

	repoLabels, err := listRepoLabels(ctx, d, token)
	if err != nil {
		return nil, fmt.Errorf("failed to validate --label values: %w", err)
	}

	labelIndex := make(map[string]string, len(repoLabels))
	for _, label := range repoLabels {
		labelIndex[strings.ToLower(label)] = label
	}

	validated := make([]string, 0, len(requested))
	unknown := make([]string, 0, len(requested))
	for _, label := range requested {
		canonical, ok := labelIndex[strings.ToLower(label)]
		if !ok {
			unknown = append(unknown, label)
			continue
		}
		validated = append(validated, canonical)
	}

	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, d.InvalidUsageErrorf("--label must reference existing repo labels; unknown label(s): %s", strings.Join(unknown, ", "))
	}

	return validated, nil
}

// localLogRoot anchors snitch log access to the working directory so the
// repository-controlled .asc directory and log file cannot redirect the log, and
// falls back to the log's own parent for a log the operator placed elsewhere.
func localLogRoot(d *shared.Deps, path string) (rootfs.Root, string, error) {
	if path == "" {
		return rootfs.Root{}, "", fmt.Errorf("log path must not be empty")
	}

	absolute, err := d.Abs(path)
	if err != nil {
		return rootfs.Root{}, "", err
	}
	if cwd, cwdErr := d.Getwd(); cwdErr == nil {
		if root, rootErr := rootfs.New(cwd); rootErr == nil {
			if relative, relErr := filepath.Rel(root.Path(), absolute); relErr == nil {
				if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
					return root, relative, nil
				}
			}
			_ = root.Close()
		}
	}
	root, err := rootfs.New(filepath.Dir(absolute))
	if err != nil {
		return rootfs.Root{}, "", err
	}
	return root, filepath.Base(absolute), nil
}

func readLocalLog(d *shared.Deps, path string) ([]LogEntry, error) {
	root, name, err := localLogRoot(d, path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, err
	}

	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, nil
	}

	lines := strings.Split(trimmed, "\n")
	entries := make([]LogEntry, 0, len(lines))
	for i, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}

		var entry LogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, fmt.Errorf("invalid log entry on line %d: %w", i+1, err)
		}
		entries = append(entries, entry)
	}

	return entries, nil
}

// formatLocalEntries renders log entries for human review. The log file is
// repository-controlled text, so every field is stripped of terminal control and
// bidi sequences before printing; the file on disk keeps its original values.
func formatLocalEntries(entries []LogEntry) string {
	entries, _ = redactLogEntries(entries)
	var b strings.Builder

	for i, entry := range entries {
		fmt.Fprintf(&b, "[%d] %s: %s\n", i+1, asc.SanitizeTerminalText(entry.Severity), asc.SanitizeTerminalText(entry.Description))
		if !entry.Timestamp.IsZero() {
			fmt.Fprintf(&b, "Timestamp: %s\n", entry.Timestamp.Format(time.RFC3339))
		}
		if entry.ASCVersion != "" {
			fmt.Fprintf(&b, "ASC version: %s\n", asc.SanitizeTerminalText(entry.ASCVersion))
		}
		if entry.OS != "" {
			fmt.Fprintf(&b, "OS: %s\n", asc.SanitizeTerminalText(entry.OS))
		}
		if entry.Repro != "" {
			fmt.Fprintf(&b, "Reproduction:\n%s\n", sanitizeTerminalBlock(entry.Repro))
		}
		if entry.Expected != "" {
			fmt.Fprintf(&b, "Expected:\n%s\n", sanitizeTerminalBlock(entry.Expected))
		}
		if entry.Actual != "" {
			fmt.Fprintf(&b, "Actual:\n%s\n", sanitizeTerminalBlock(entry.Actual))
		}
		if len(entry.Labels) > 0 {
			fmt.Fprintf(&b, "Labels: %s\n", asc.SanitizeTerminalText(strings.Join(entry.Labels, ", ")))
		}
		if i < len(entries)-1 {
			b.WriteString("\n")
		}
	}

	return b.String()
}

func searchIssues(ctx context.Context, d *shared.Deps, token string, query string) ([]GitHubIssue, error) {
	query, _ = redactSensitiveText(query)
	// Search open issue titles first to reduce noisy matches from generic terms.
	q := fmt.Sprintf("repo:%s/%s is:issue is:open in:title %q", defaultOwner, defaultRepo, strings.TrimSpace(query))
	searchURL := fmt.Sprintf("%s/search/issues?q=%s&per_page=%d",
		githubAPIBase, url.QueryEscape(q), maxSearchResults)

	req, err := newGitHubRequest(ctx, http.MethodGet, searchURL, token, nil)
	if err != nil {
		return nil, err
	}

	client := githubHTTPClient(d)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		limited := io.LimitReader(resp.Body, maxResponseBodyBytes)
		body, _ := io.ReadAll(limited)
		return nil, fmt.Errorf("GitHub search returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result struct {
		Items []GitHubIssue `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode search results: %w", err)
	}

	return result.Items, nil
}

func createIssue(ctx context.Context, d *shared.Deps, token string, entry LogEntry) (*GitHubIssue, error) {
	issueURL := fmt.Sprintf("%s/repos/%s/%s/issues", githubAPIBase, defaultOwner, defaultRepo)

	payload := map[string]any{
		"title": issueTitle(entry),
		"body":  issueBody(entry),
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(issueURL)); err != nil {
		return nil, err
	}
	req, err := newGitHubRequest(ctx, http.MethodPost, issueURL, token, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	client := githubHTTPClient(d)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return nil, readGitHubAPIError(resp)
	}

	var issue GitHubIssue
	if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
		return nil, fmt.Errorf("failed to decode issue response: %w", err)
	}

	return &issue, nil
}

func addIssueLabels(ctx context.Context, d *shared.Deps, token string, issueNumber int, labels []string) error {
	labels, _ = redactStringSlice(labels)
	if len(labels) == 0 {
		return nil
	}

	labelsURL := fmt.Sprintf(
		"%s/repos/%s/%s/issues/%d/labels",
		githubAPIBase,
		defaultOwner,
		defaultRepo,
		issueNumber,
	)

	payload := map[string]any{
		"labels": labels,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(labelsURL)); err != nil {
		return err
	}
	req, err := newGitHubRequest(ctx, http.MethodPost, labelsURL, token, bytes.NewReader(body))
	if err != nil {
		return err
	}

	client := githubHTTPClient(d)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return readGitHubAPIError(resp)
	}

	return nil
}

// readGitHubAPIError embeds the GitHub response body in the returned error.
// The body is attacker-influenced text that reaches stderr, so terminal control
// and bidi sequences are removed here at the source.
func readGitHubAPIError(resp *http.Response) error {
	limited := io.LimitReader(resp.Body, maxResponseBodyBytes)
	respBody, _ := io.ReadAll(limited)
	return fmt.Errorf("GitHub returned %d: %s", resp.StatusCode, asc.SanitizeTerminalText(strings.TrimSpace(string(respBody))))
}

func writeLocalLog(d *shared.Deps, entry LogEntry) error {
	entry, _ = redactLogEntry(entry)
	dir := ".asc"
	path := filepath.Join(dir, "snitch.log")

	root, name, err := localLogRoot(d, path)
	if err != nil {
		return fmt.Errorf("snitch: %w", err)
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("snitch: failed to create %s: %w", dir, err)
	}

	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("snitch: failed to marshal entry: %w", err)
	}

	// AppendFile refuses a symlinked log and only tightens permissions on the
	// descriptor it opened, so it can never chmod an external file.
	if err := root.AppendFile(name, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("snitch: failed to append to %s: %w", path, err)
	}

	fmt.Fprintf(d.IO.ErrOut, "Friction logged to %s\n", path)
	return nil
}
