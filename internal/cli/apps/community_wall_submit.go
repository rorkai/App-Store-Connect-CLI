package apps

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"golang.org/x/term"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/itunes"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const (
	communityWallUpstreamOwner        = "rorkai"
	communityWallUpstreamRepo         = "App-Store-Connect-CLI"
	communityWallTransferredFromOwner = "rudrankriyam"
	communityWallUpstreamBranch       = "main"
	communityWallGitHubMaxBodyBytes   = 8192
	defaultCommunityWallSubmitOutput  = "json"
	defaultCommunityWallSubmitMessage = "Create the fork, branch, commit, and pull request"
	// GitHub creates a fork asynchronously. Checking once a second, the wait
	// gives up after about two minutes.
	communityWallForkWaitChecks = 120
)

var (
	communityWallGitHubAPIBase     = "https://api.github.com"
	communityWallAppStoreLookupURL = "https://itunes.apple.com"
	communityWallGitHubClient      = func() *http.Client {
		return &http.Client{Timeout: asc.ResolveTimeout()}
	}
	communityWallGHCommandRunner = defaultCommunityWallGHCommandRunner
	communityWallPromptEnabled   = func() bool {
		return term.IsTerminal(int(os.Stdin.Fd()))
	}
	communityWallPromptSubmitText = promptCommunityWallSubmitText
	communityWallLookupAppDetails = fetchCommunityWallAppDetails
)

const (
	communityWallGHInstallHint   = "Install the GitHub CLI from https://cli.github.com/, then run `gh auth login`."
	communityWallGHLoginHint     = "Run `gh auth login` so the GitHub CLI session can fork the repository and open pull requests."
	communityWallAlreadyListed   = "This app is already on the Wall of Apps; no new submission is needed."
	communityWallPRExistsHint    = "Open the existing pull request on GitHub instead of submitting again."
	communityWallForkPendingHint = "GitHub is still creating your fork; rerun the command in a minute."
	communityWallNotFoundHint    = "Pass --country <code> if the app is only published in a non-US storefront, or use --link with --name for non-App-Store entries."
	communityWallNotForkHint     = "Rename or remove the existing repository, then rerun the command."
)

var (
	errCommunityWallUsage               = errors.New("community wall usage")
	communityWallAppStoreIDPattern      = &lazyregexp.Regexp{Expr: `/id(\d+)`}
	communityWallAppStoreCountryPattern = &lazyregexp.Regexp{Expr: `^https?://apps\.apple\.com/([a-zA-Z]{2})/app(?:/|$)`}
	communityWallNumericIDPattern       = &lazyregexp.Regexp{Expr: `^\d+$`}
)

type communityWallSubmitInput struct {
	AppID   string
	Name    string
	Link    string
	Country string
}

type communityWallSubmitRequest struct {
	Input       communityWallSubmitInput
	GitHubToken string
	GitHubLogin string
	DryRun      bool
}

type communityWallSubmitResult struct {
	Mode              string   `json:"mode"`
	AppID             string   `json:"appId,omitempty"`
	App               string   `json:"app"`
	Link              string   `json:"link"`
	UpstreamRepo      string   `json:"upstreamRepo"`
	ForkRepo          string   `json:"forkRepo"`
	Branch            string   `json:"branch"`
	ChangedFiles      []string `json:"changedFiles"`
	CommitMessage     string   `json:"commitMessage"`
	PullRequestTitle  string   `json:"pullRequestTitle"`
	PullRequestBody   string   `json:"pullRequestBody"`
	PullRequestURL    string   `json:"pullRequestUrl,omitempty"`
	PullRequestNumber int      `json:"pullRequestNumber,omitempty"`
	WillCreateFork    bool     `json:"willCreateFork,omitempty"`
	CreatedFork       bool     `json:"createdFork,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
}

type communityWallAppDetails struct {
	Name string
	Link string
	Icon string
}

type communityWallGitHubUser struct {
	Login string `json:"login"`
}

type communityWallGitHubRepo struct {
	FullName string                        `json:"full_name"`
	Fork     bool                          `json:"fork"`
	Parent   *communityWallGitHubRepoBrief `json:"parent,omitempty"`
}

type communityWallGitHubRepoBrief struct {
	FullName string `json:"full_name"`
}

type communityWallGitHubRef struct {
	Object struct {
		SHA string `json:"sha"`
	} `json:"object"`
}

type communityWallGitHubContent struct {
	SHA      string `json:"sha"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

type communityWallGitHubPullRequest struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
}

type communityWallGitHubClientAPI struct {
	Token string
	after func(time.Duration) <-chan time.Time
}

type communityWallUsageError struct {
	message string
	cause   error
}

func (e communityWallUsageError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.message
}

func (e communityWallUsageError) Unwrap() error { return e.cause }

func (e communityWallUsageError) Is(target error) bool {
	return target == errCommunityWallUsage
}

// newAppsWallSubmitCommand returns the wall submit subcommand.
func newAppsWallSubmitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("apps wall submit", flag.ExitOnError)

	appID := fs.String("app", "", "App Store or App Store Connect app ID")
	name := fs.String("name", "", "Override the app name resolved from the App Store lookup")
	link := fs.String("link", "", "Manual app URL for non-App-Store entries")
	country := fs.String("country", "", "Storefront country code for the App Store lookup (e.g. \"jp\", \"kr\"); defaults to the US storefront")
	confirm := fs.Bool("confirm", false, defaultCommunityWallSubmitMessage)
	dryRun := fs.Bool("dry-run", false, "Preview the fork, branch, and pull request plan without creating anything")
	output := shared.BindOutputFlagsWithAllowed(fs, "output", defaultCommunityWallSubmitOutput, "Output format: json (default)", "json")

	return &ffcli.Command{
		Name:       "submit",
		ShortUsage: "asc apps wall submit [flags]",
		ShortHelp:  "Open a Wall of Apps pull request using your GitHub CLI session.",
		LongHelp: `Open a Wall of Apps pull request using your authenticated GitHub CLI session.

Use --app for the normal flow: the command resolves the public App Store name, URL,
and icon from the app ID automatically. For entries that are not on the public App
Store yet, use --link with --name instead.

Prompts for missing fields when running interactively. The pull request only updates
docs/wall-of-apps.json so community submissions stay focused to a single file.

Examples:
  asc apps wall submit --app "1234567890" --dry-run
  asc apps wall submit --app "1234567890" --confirm
  asc apps wall submit --app "1435783608" --country "jp" --confirm
  asc apps wall submit --link "https://testflight.apple.com/join/ABCDEFG" --name "My Beta App" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			input, err := collectCommunityWallSubmitInput(*appID, *name, *link, *country)
			if err != nil {
				if errors.Is(err, errCommunityWallUsage) {
					fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", err.Error())
					return shared.HelpErrorFor(err)
				}
				return fmt.Errorf("apps wall submit: %w", err)
			}

			token, ghLogin, err := resolveCommunityWallGitHubIdentity(ctx)
			if err != nil {
				return fmt.Errorf("apps wall submit: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			result, err := submitCommunityWallEntry(requestCtx, d, communityWallSubmitRequest{
				Input:       input,
				GitHubToken: token,
				GitHubLogin: ghLogin,
				DryRun:      *dryRun,
			})
			if err != nil {
				if errors.Is(err, errCommunityWallUsage) {
					fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", err.Error())
					return shared.HelpErrorFor(err)
				}
				return fmt.Errorf("apps wall submit: %w", err)
			}

			for _, warning := range result.Warnings {
				fmt.Fprintf(d.IO.ErrOut, "Warning: %s\n", asc.SanitizeTerminalText(warning))
			}
			if result.PullRequestURL != "" {
				fmt.Fprintf(d.IO.ErrOut, "Pull request created: #%d %s\n", result.PullRequestNumber, asc.SanitizeTerminalText(result.PullRequestURL))
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func resolveCommunityWallGitHubIdentity(ctx context.Context) (string, string, error) {
	if _, _, err := communityWallGHCommandRunner(ctx, "auth", "status"); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", communityWallGHMissingError()
		}
		return "", "", communityWallGHAuthError(fmt.Errorf("gh auth status failed; run 'gh auth login' first"))
	}

	stdout, stderr, err := communityWallGHCommandRunner(ctx, "auth", "token")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", communityWallGHMissingError()
		}
		message := strings.TrimSpace(string(stderr))
		if message == "" {
			message = strings.TrimSpace(err.Error())
		}
		return "", "", communityWallGHAuthError(fmt.Errorf("failed to read GitHub token from gh: %s", message))
	}

	token := strings.TrimSpace(string(stdout))
	if token == "" {
		return "", "", communityWallGHAuthError(fmt.Errorf("gh auth token returned an empty token; run 'gh auth login' first"))
	}

	client := communityWallGitHubClientAPI{Token: token}
	login, err := client.currentUserLogin(ctx)
	if err != nil {
		return "", "", err
	}
	return token, login, nil
}

func communityWallGHMissingError() error {
	err := fmt.Errorf("gh CLI is %w; install it from https://cli.github.com/", inputerror.ErrRequired)
	err = shared.WithRecoveryHints(err, communityWallGHInstallHint, communityWallGHInstallHint)
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticDependencyFailed, "")
}

func communityWallGHAuthError(err error) error {
	err = shared.WithRecoveryHints(err, communityWallGHLoginHint, communityWallGHLoginHint)
	return shared.WithDiagnostic(err, shared.DiagnosticAuthenticationRejected, "")
}

func collectCommunityWallSubmitInput(appIDValue, nameValue, linkValue, countryValue string) (communityWallSubmitInput, error) {
	canPrompt := communityWallPromptEnabled()

	appIDValue = normalizeCommunityWallAppID(appIDValue)
	nameValue = strings.TrimSpace(nameValue)
	linkValue = strings.TrimSpace(linkValue)
	countryValue = strings.TrimSpace(countryValue)

	if appIDValue != "" && linkValue != "" {
		return communityWallSubmitInput{}, communityWallUsageError{message: "use either --app or --link, not both"}
	}

	var err error
	countryValue, err = normalizeCommunityWallCountryFlag(countryValue, linkValue)
	if err != nil {
		return communityWallSubmitInput{}, err
	}

	if appIDValue == "" && linkValue == "" {
		if !canPrompt {
			return communityWallSubmitInput{}, communityWallUsageError{cause: &shared.MissingFlagError{Flag: "--app"}}
		}
		prompted, err := communityWallPromptSubmitText(
			"App ID:",
			"Paste the App Store or App Store Connect app ID. Leave blank to use a manual link instead.",
			validateCommunityWallOptionalAppIDValue,
		)
		if err != nil {
			return communityWallSubmitInput{}, err
		}
		appIDValue = normalizeCommunityWallAppID(prompted)
	}

	if appIDValue == "" && linkValue == "" {
		if !canPrompt {
			return communityWallSubmitInput{}, communityWallUsageError{message: "--app or --link is required"}
		}
		prompted, err := communityWallPromptSubmitText(
			"Manual link:",
			"Paste the TestFlight, GitHub, or product URL for entries that are not on the public App Store yet.",
			validateCommunityWallLinkValue,
		)
		if err != nil {
			return communityWallSubmitInput{}, err
		}
		linkValue = prompted
	}

	if appIDValue != "" {
		if err := validateCommunityWallAppID(appIDValue); err != nil {
			return communityWallSubmitInput{}, communityWallUsageError{message: "--app must be a numeric app ID"}
		}
	} else {
		if err := validateCommunityWallHTTPURL(linkValue); err != nil {
			return communityWallSubmitInput{}, communityWallUsageError{message: "--link must be a valid http/https URL"}
		}
		if nameValue == "" {
			if !canPrompt {
				return communityWallSubmitInput{}, communityWallUsageError{message: "--name is required when --link is used"}
			}
			prompted, err := communityWallPromptSubmitText(
				"App name:",
				"The name that should appear on the Wall of Apps",
				validateCommunityWallRequiredValue,
			)
			if err != nil {
				return communityWallSubmitInput{}, err
			}
			nameValue = prompted
		}
	}

	countryValue, err = normalizeCommunityWallCountryFlag(countryValue, linkValue)
	if err != nil {
		return communityWallSubmitInput{}, err
	}

	input := communityWallSubmitInput{
		AppID:   appIDValue,
		Name:    nameValue,
		Link:    linkValue,
		Country: countryValue,
	}

	if input.AppID == "" && input.Link == "" {
		return communityWallSubmitInput{}, communityWallUsageError{message: "--app or --link is required"}
	}

	return input, nil
}

func normalizeCommunityWallCountryFlag(countryValue, linkValue string) (string, error) {
	countryValue = strings.TrimSpace(countryValue)
	if countryValue == "" {
		return "", nil
	}
	if strings.TrimSpace(linkValue) != "" {
		return "", communityWallUsageError{message: "--country is only valid with --app; the storefront is read from the URL when --link is used"}
	}
	normalizedCountry, err := itunes.NormalizeCountryCode(countryValue)
	if err != nil {
		return "", communityWallUsageError{message: fmt.Sprintf("--country %q is not a supported App Store storefront", countryValue)}
	}
	return normalizedCountry, nil
}

func promptCommunityWallSubmitText(message, help string, validator shared.PromptValidator) (string, error) {
	answer := ""
	if err := shared.AskOne(&shared.PromptInput{
		Message: message,
		Help:    help,
	}, &answer, validator); err != nil {
		return "", err
	}
	return strings.TrimSpace(answer), nil
}

func validateCommunityWallRequiredValue(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("value is %w", inputerror.ErrRequired)
	}
	return nil
}

func validateCommunityWallLinkValue(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("value is %w", inputerror.ErrRequired)
	}
	if err := validateCommunityWallHTTPURL(value); err != nil {
		return fmt.Errorf("must be a valid http/https URL")
	}
	return nil
}

func validateCommunityWallOptionalAppIDValue(value string) error {
	value = normalizeCommunityWallAppID(value)
	if value == "" {
		return nil
	}
	if err := validateCommunityWallAppID(value); err != nil {
		return fmt.Errorf("must be a numeric app ID")
	}
	return nil
}

func validateCommunityWallAppID(value string) error {
	if !communityWallNumericIDPattern.MatchString(strings.TrimSpace(value)) {
		return fmt.Errorf("invalid app ID")
	}
	return nil
}

func resolveCommunityWallCandidate(ctx context.Context, input communityWallSubmitInput) (communityWallEntry, []string, error) {
	candidate := communityWallEntry{}
	warnings := []string{}

	if input.AppID != "" {
		detailsByID, err := communityWallLookupAppDetails(ctx, []string{input.AppID}, input.Country)
		if err != nil {
			return communityWallEntry{}, nil, fmt.Errorf("failed to resolve app %q from the App Store lookup: %w", input.AppID, err)
		}
		details, ok := detailsByID[input.AppID]
		if !ok {
			var notFound error
			if input.Country == "" {
				notFound = fmt.Errorf("app %q was not found in the App Store lookup; pass --country if the app is only published in a non-US storefront (e.g. --country jp), or use --link with --name for non-App-Store entries", input.AppID)
			} else {
				notFound = fmt.Errorf("app %q was not found in the %q App Store storefront; verify the storefront or use --link with --name for non-App-Store entries", input.AppID, strings.ToUpper(input.Country))
			}
			return communityWallEntry{}, nil, shared.WithDiagnostic(shared.WithJSONRecoveryHint(notFound, communityWallNotFoundHint), shared.DiagnosticResourceNotFound, "--app")
		}

		candidate.App = strings.TrimSpace(input.Name)
		if candidate.App == "" {
			candidate.App = strings.TrimSpace(details.Name)
		}
		candidate.Link = strings.TrimSpace(details.Link)
		if candidate.Link == "" {
			candidate.Link = communityWallAppStoreURL(input.AppID)
		}
		candidate.Icon = strings.TrimSpace(details.Icon)
	} else {
		candidate.App = strings.TrimSpace(input.Name)
		candidate.Link = strings.TrimSpace(input.Link)
		if iconURL, err := communityWallIconForLink(ctx, candidate.Link); err != nil {
			warnings = append(warnings, fmt.Sprintf("unable to refresh App Store icon: %v", err))
		} else if strings.TrimSpace(iconURL) != "" {
			candidate.Icon = iconURL
		}
	}

	if strings.TrimSpace(candidate.App) == "" {
		return communityWallEntry{}, nil, fmt.Errorf("app name could not be resolved")
	}
	if strings.TrimSpace(candidate.Link) == "" {
		return communityWallEntry{}, nil, fmt.Errorf("app link could not be resolved")
	}

	return candidate, warnings, nil
}

func submitCommunityWallEntry(ctx context.Context, d *shared.Deps, req communityWallSubmitRequest) (*communityWallSubmitResult, error) {
	if strings.TrimSpace(req.GitHubToken) == "" {
		return nil, fmt.Errorf("missing GitHub token")
	}
	if strings.TrimSpace(req.GitHubLogin) == "" {
		return nil, fmt.Errorf("missing GitHub login")
	}

	client := communityWallGitHubClientAPI{Token: req.GitHubToken, after: d.After}
	candidate, warnings, err := resolveCommunityWallCandidate(ctx, req.Input)
	if err != nil {
		return nil, err
	}

	branch := communityWallBranchName(candidate.App, d.Now().UTC())
	changeTitle := communityWallChangeTitle(candidate.App)
	commitMessage := changeTitle
	prTitle := changeTitle
	prBody := communityWallPullRequestBody(req.Input, candidate)
	upstreamRepo := communityWallUpstreamOwner + "/" + communityWallUpstreamRepo
	forkRepo := req.GitHubLogin + "/" + communityWallUpstreamRepo

	result := &communityWallSubmitResult{
		Mode:             "dry-run",
		AppID:            req.Input.AppID,
		App:              candidate.App,
		Link:             candidate.Link,
		UpstreamRepo:     upstreamRepo,
		ForkRepo:         forkRepo,
		Branch:           branch,
		ChangedFiles:     []string{communityWallSourcePath},
		CommitMessage:    commitMessage,
		PullRequestTitle: prTitle,
		PullRequestBody:  prBody,
		Warnings:         warnings,
	}

	forkRepoInfo, err := client.repo(ctx, req.GitHubLogin, communityWallUpstreamRepo)
	if err != nil {
		return nil, err
	}
	forkExists := forkRepoInfo != nil
	result.WillCreateFork = !forkExists
	if forkRepoInfo != nil && !forkRepoInfo.isForkOf(upstreamRepo) {
		err := fmt.Errorf(
			"existing repo %s is not a fork of %s; rename or remove it before using apps wall submit",
			forkRepoInfo.displayName(req.GitHubLogin, communityWallUpstreamRepo),
			upstreamRepo,
		)
		return nil, shared.WithDiagnostic(shared.NewValidationError(shared.WithJSONRecoveryHint(err, communityWallNotForkHint)), shared.DiagnosticResourceConflict, "")
	}

	baseRefSHA, err := client.refSHA(ctx, communityWallUpstreamOwner, communityWallUpstreamRepo, "heads/"+communityWallUpstreamBranch)
	if err != nil {
		return nil, err
	}

	upstreamContent, upstreamFileSHA, err := client.fileContents(ctx, communityWallUpstreamOwner, communityWallUpstreamRepo, communityWallSourcePath, baseRefSHA)
	if err != nil {
		return nil, err
	}
	entries, err := parseCommunityWallSourceEntries(upstreamContent, communityWallSourcePath)
	if err != nil {
		return nil, err
	}

	updatedEntries, err := addCommunityWallSourceEntry(entries, candidate)
	if err != nil {
		return nil, err
	}
	updatedContent, err := renderCommunityWallSourceEntries(updatedEntries)
	if err != nil {
		return nil, err
	}

	if req.DryRun {
		return result, nil
	}

	if !forkExists {
		if err := client.createFork(ctx, communityWallUpstreamOwner, communityWallUpstreamRepo); err != nil {
			return nil, err
		}
		if err := client.waitForRepo(ctx, req.GitHubLogin, communityWallUpstreamRepo); err != nil {
			return nil, err
		}
		forkRepoInfo, err = client.repo(ctx, req.GitHubLogin, communityWallUpstreamRepo)
		if err != nil {
			return nil, err
		}
		if forkRepoInfo == nil || !forkRepoInfo.isForkOf(upstreamRepo) {
			return nil, fmt.Errorf("created repo %s/%s is not recognized as a fork of %s", req.GitHubLogin, communityWallUpstreamRepo, upstreamRepo)
		}
		result.CreatedFork = true
	}

	if err := client.createBranch(ctx, req.GitHubLogin, communityWallUpstreamRepo, branch, baseRefSHA); err != nil {
		return nil, err
	}
	if err := client.updateFile(ctx, req.GitHubLogin, communityWallUpstreamRepo, communityWallSourcePath, upstreamFileSHA, branch, commitMessage, []byte(updatedContent)); err != nil {
		return nil, err
	}

	pr, err := client.createPullRequest(ctx, communityWallUpstreamOwner, communityWallUpstreamRepo, prTitle, prBody, req.GitHubLogin+":"+branch, communityWallUpstreamBranch)
	if err != nil {
		return nil, err
	}

	result.Mode = "submitted"
	result.PullRequestNumber = pr.Number
	result.PullRequestURL = pr.HTMLURL
	return result, nil
}

func communityWallChangeTitle(appName string) string {
	return fmt.Sprintf("apps wall: add %s", strings.TrimSpace(appName))
}

func communityWallPullRequestBody(input communityWallSubmitInput, candidate communityWallEntry) string {
	var builder strings.Builder
	builder.WriteString("## Summary\n\n")
	fmt.Fprintf(&builder, "- add `%s` to the Wall of Apps\n", strings.TrimSpace(candidate.App))
	builder.WriteString("\n## Entry\n\n")
	if strings.TrimSpace(input.AppID) != "" {
		fmt.Fprintf(&builder, "- App ID: %s\n", strings.TrimSpace(input.AppID))
	}
	fmt.Fprintf(&builder, "- App: %s\n", strings.TrimSpace(candidate.App))
	fmt.Fprintf(&builder, "- Link: %s\n", strings.TrimSpace(candidate.Link))
	builder.WriteString("\n## Notes\n\n")
	builder.WriteString("- Submitted via `asc apps wall submit`\n")
	return builder.String()
}

func communityWallBranchName(appName string, now time.Time) string {
	slug := communityWallSlug(appName)
	if slug == "" {
		slug = "app"
	}
	return fmt.Sprintf("wall-of-apps/%s-%s", slug, now.UTC().Format("20060102150405"))
}

func communityWallSlug(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return ""
	}

	var builder strings.Builder
	lastDash := false
	for _, r := range value {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlphaNum {
			builder.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			builder.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(builder.String(), "-")
}

func parseCommunityWallSourceEntries(raw []byte, source string) ([]communityWallEntry, error) {
	entries, err := decodeCommunityWallEntries(raw, source)
	if err != nil {
		return nil, err
	}

	normalized := make([]communityWallEntry, 0, len(entries))
	for idx, entry := range entries {
		item, err := normalizeCommunityWallSourceEntry(entry, idx+1)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, item)
	}

	sortCommunityWallSourceEntries(normalized)
	return normalized, nil
}

func normalizeCommunityWallSourceEntry(entry communityWallEntry, index int) (communityWallEntry, error) {
	entry.App = strings.TrimSpace(entry.App)
	entry.Link = strings.TrimSpace(entry.Link)
	entry.Icon = strings.TrimSpace(entry.Icon)

	if entry.App == "" {
		return communityWallEntry{}, fmt.Errorf("entry #%d: 'app' is %w", index, inputerror.ErrRequired)
	}
	if entry.Link == "" {
		return communityWallEntry{}, fmt.Errorf("entry #%d: 'link' is %w", index, inputerror.ErrRequired)
	}
	if err := validateCommunityWallHTTPURL(entry.Link); err != nil {
		return communityWallEntry{}, fmt.Errorf("entry #%d: 'link' must be a valid http/https URL", index)
	}
	if entry.Icon != "" {
		if err := validateCommunityWallHTTPURL(entry.Icon); err != nil {
			return communityWallEntry{}, fmt.Errorf("entry #%d: 'icon' must be a valid http/https URL", index)
		}
	}

	return entry, nil
}

func validateCommunityWallHTTPURL(value string) error {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("invalid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("invalid URL scheme")
	}
	return nil
}

func addCommunityWallSourceEntry(entries []communityWallEntry, candidate communityWallEntry) ([]communityWallEntry, error) {
	candidate, err := normalizeCommunityWallSourceEntry(candidate, len(entries)+1)
	if err != nil {
		return nil, err
	}

	candidateAppStoreID := extractCommunityWallAppStoreID(candidate.Link)
	for _, entry := range entries {
		if strings.EqualFold(strings.TrimSpace(entry.App), candidate.App) {
			return nil, communityWallAlreadyListedError(fmt.Errorf("app %q already exists in %s", candidate.App, communityWallSourcePath))
		}
		if strings.EqualFold(strings.TrimSpace(entry.Link), candidate.Link) {
			return nil, communityWallAlreadyListedError(fmt.Errorf("link %q already exists in %s", candidate.Link, communityWallSourcePath))
		}
		if candidateAppStoreID != "" && candidateAppStoreID == extractCommunityWallAppStoreID(entry.Link) {
			return nil, communityWallAlreadyListedError(fmt.Errorf("app ID %q already exists in %s", candidateAppStoreID, communityWallSourcePath))
		}
	}

	updated := append(append([]communityWallEntry(nil), entries...), candidate)
	sortCommunityWallSourceEntries(updated)
	return updated, nil
}

func communityWallAlreadyListedError(err error) error {
	err = shared.WithRecoveryHints(err, communityWallAlreadyListed, communityWallAlreadyListed)
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceConflict, "")
}

func sortCommunityWallSourceEntries(entries []communityWallEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		leftApp := strings.ToLower(strings.TrimSpace(entries[i].App))
		rightApp := strings.ToLower(strings.TrimSpace(entries[j].App))
		if leftApp != rightApp {
			return leftApp < rightApp
		}
		return strings.ToLower(strings.TrimSpace(entries[i].Link)) < strings.ToLower(strings.TrimSpace(entries[j].Link))
	})
}

func renderCommunityWallSourceEntries(entries []communityWallEntry) (string, error) {
	var builder strings.Builder
	builder.WriteString("[\n")
	for index, entry := range entries {
		appValue, err := quoteCommunityWallJSON(entry.App)
		if err != nil {
			return "", err
		}
		linkValue, err := quoteCommunityWallJSON(entry.Link)
		if err != nil {
			return "", err
		}
		builder.WriteString("  {\n")
		fields := []string{
			"    \"app\": " + appValue,
			"    \"link\": " + linkValue,
		}
		if strings.TrimSpace(entry.Icon) != "" {
			iconValue, err := quoteCommunityWallJSON(strings.TrimSpace(entry.Icon))
			if err != nil {
				return "", err
			}
			fields = append(fields, "    \"icon\": "+iconValue)
		}
		builder.WriteString(strings.Join(fields, ",\n"))
		builder.WriteString("\n")
		builder.WriteString("  }")
		if index < len(entries)-1 {
			builder.WriteString(",")
		}
		builder.WriteString("\n")
	}
	builder.WriteString("]\n")
	return builder.String(), nil
}

func quoteCommunityWallJSON(value string) (string, error) {
	buffer := &bytes.Buffer{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buffer.String(), "\n"), nil
}

func communityWallIconForLink(ctx context.Context, link string) (string, error) {
	appStoreID := extractCommunityWallAppStoreID(link)
	if appStoreID == "" {
		return "", nil
	}

	detailsByID, err := fetchCommunityWallAppDetailsWithOptions(ctx, []string{appStoreID}, itunes.LookupOptions{
		Country:               extractCommunityWallAppStoreCountry(link),
		IncludeSoftwareEntity: true,
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(detailsByID[appStoreID].Icon), nil
}

func communityWallAppStoreURL(appStoreID string) string {
	return "https://apps.apple.com/app/id" + canonicalizeCommunityWallAppID(appStoreID)
}

func normalizeCommunityWallAppID(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}

	if matches := communityWallAppStoreIDPattern.FindStringSubmatch(trimmed); len(matches) == 2 {
		return matches[1]
	}
	lowered := strings.ToLower(trimmed)
	if strings.HasPrefix(lowered, "id") {
		return strings.TrimSpace(trimmed[2:])
	}
	return trimmed
}

func canonicalizeCommunityWallAppID(value string) string {
	normalized := normalizeCommunityWallAppID(value)
	if normalized == "" {
		return ""
	}

	parsed, err := strconv.ParseInt(normalized, 10, 64)
	if err != nil {
		return normalized
	}
	return strconv.FormatInt(parsed, 10)
}

func extractCommunityWallAppStoreID(link string) string {
	matches := communityWallAppStoreIDPattern.FindStringSubmatch(strings.TrimSpace(link))
	if len(matches) != 2 {
		return ""
	}
	return matches[1]
}

func extractCommunityWallAppStoreCountry(link string) string {
	matches := communityWallAppStoreCountryPattern.FindStringSubmatch(strings.TrimSpace(link))
	if len(matches) != 2 {
		return ""
	}

	country, err := itunes.NormalizeCountryCode(matches[1])
	if err != nil {
		return ""
	}
	return country
}

func fetchCommunityWallAppDetails(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
	return fetchCommunityWallAppDetailsWithOptions(ctx, ids, itunes.LookupOptions{
		Country:               country,
		IncludeSoftwareEntity: true,
	})
}

func fetchCommunityWallAppDetailsWithOptions(ctx context.Context, ids []string, opts itunes.LookupOptions) (map[string]communityWallAppDetails, error) {
	client := itunes.NewClient()
	client.HTTPClient = &http.Client{Timeout: asc.ResolveTimeout()}
	client.BaseURL = communityWallAppStoreLookupURL

	opts.IncludeSoftwareEntity = true
	apps, err := client.LookupApps(ctx, ids, opts)
	if err != nil {
		return nil, fmt.Errorf("app store lookup request failed: %w", err)
	}

	detailsByID := make(map[string]communityWallAppDetails, len(ids))
	for _, id := range ids {
		trimmedID := strings.TrimSpace(id)
		if trimmedID == "" {
			continue
		}
		app, ok := apps[trimmedID]
		if !ok {
			continue
		}
		detailsByID[trimmedID] = communityWallAppDetails{
			Name: app.Name,
			Link: app.URL,
			Icon: app.ArtworkURL,
		}
	}
	return detailsByID, nil
}

func defaultCommunityWallGHCommandRunner(ctx context.Context, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_TERMINAL_PROMPT=0")

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func (client communityWallGitHubClientAPI) currentUserLogin(ctx context.Context) (string, error) {
	body, status, err := client.request(ctx, http.MethodGet, "/user", nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", communityWallGitHubStatusFailure("failed to fetch GitHub user", status, body)
	}

	var user communityWallGitHubUser
	if err := json.Unmarshal(body, &user); err != nil {
		return "", fmt.Errorf("decode GitHub user response: %w", err)
	}
	if strings.TrimSpace(user.Login) == "" {
		return "", fmt.Errorf("GitHub user login was empty")
	}
	return strings.TrimSpace(user.Login), nil
}

func (client communityWallGitHubClientAPI) repo(ctx context.Context, owner, repo string) (*communityWallGitHubRepo, error) {
	body, status, err := client.request(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s", owner, repo), nil)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
		var payload communityWallGitHubRepo
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, fmt.Errorf("decode GitHub repo response: %w", err)
		}
		return &payload, nil
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, communityWallGitHubStatusFailure(fmt.Sprintf("failed to inspect fork %s/%s", owner, repo), status, body)
	}
}

func (client communityWallGitHubClientAPI) createFork(ctx context.Context, owner, repo string) error {
	body, status, err := client.request(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/forks", owner, repo), map[string]any{})
	if err != nil {
		return err
	}
	if status != http.StatusAccepted && status != http.StatusCreated {
		return communityWallGitHubStatusFailure("failed to create fork", status, body)
	}
	return nil
}

func (client communityWallGitHubClientAPI) waitForRepo(ctx context.Context, owner, repo string) error {
	for checks := 1; ; checks++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("timed out waiting for fork %s/%s: %w", owner, repo, err)
		}

		repoInfo, err := client.repo(ctx, owner, repo)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fmt.Errorf("timed out waiting for fork %s/%s: %w", owner, repo, ctxErr)
			}
			return err
		}
		if repoInfo != nil {
			return nil
		}
		if checks >= communityWallForkWaitChecks {
			err := fmt.Errorf("timed out waiting for fork %s/%s: GitHub had not created it after %d checks", owner, repo, checks)
			err = shared.WithRecoveryHints(err, communityWallForkPendingHint, communityWallForkPendingHint)
			return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for fork %s/%s: %w", owner, repo, ctx.Err())
		default:
			<-client.after(time.Second)
		}
	}
}

func (repo *communityWallGitHubRepo) isForkOf(upstreamFullName string) bool {
	if repo == nil || !repo.Fork || repo.Parent == nil {
		return false
	}
	parent := strings.TrimSpace(repo.Parent.FullName)
	for _, allowed := range communityWallAcceptedForkParents(upstreamFullName) {
		if strings.EqualFold(parent, allowed) {
			return true
		}
	}
	return false
}

func communityWallAcceptedForkParents(upstreamFullName string) []string {
	return []string{
		strings.TrimSpace(upstreamFullName),
		communityWallTransferredFromOwner + "/" + communityWallUpstreamRepo,
	}
}

func (repo *communityWallGitHubRepo) displayName(owner, name string) string {
	if repo == nil {
		return strings.TrimSpace(owner) + "/" + strings.TrimSpace(name)
	}
	if strings.TrimSpace(repo.FullName) != "" {
		return strings.TrimSpace(repo.FullName)
	}
	return strings.TrimSpace(owner) + "/" + strings.TrimSpace(name)
}

func (client communityWallGitHubClientAPI) refSHA(ctx context.Context, owner, repo, ref string) (string, error) {
	body, status, err := client.request(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s/git/ref/%s", owner, repo, ref), nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", communityWallGitHubStatusFailure(fmt.Sprintf("failed to fetch Git ref %s for %s/%s", ref, owner, repo), status, body)
	}

	var payload communityWallGitHubRef
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("decode Git ref response: %w", err)
	}
	if strings.TrimSpace(payload.Object.SHA) == "" {
		return "", fmt.Errorf("git ref %s for %s/%s returned an empty SHA", ref, owner, repo)
	}
	return strings.TrimSpace(payload.Object.SHA), nil
}

func (client communityWallGitHubClientAPI) createBranch(ctx context.Context, owner, repo, branch, sha string) error {
	body, status, err := client.request(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/git/refs", owner, repo), map[string]any{
		"ref": "refs/heads/" + branch,
		"sha": sha,
	})
	if err != nil {
		return err
	}
	if status != http.StatusCreated {
		return communityWallGitHubStatusFailure(fmt.Sprintf("failed to create branch %s in %s/%s", branch, owner, repo), status, body)
	}
	return nil
}

func (client communityWallGitHubClientAPI) fileContents(ctx context.Context, owner, repo, path, ref string) ([]byte, string, error) {
	body, status, err := client.request(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s/contents/%s?ref=%s", owner, repo, path, url.QueryEscape(ref)), nil)
	if err != nil {
		return nil, "", err
	}
	if status != http.StatusOK {
		return nil, "", communityWallGitHubStatusFailure(fmt.Sprintf("failed to fetch %s from %s/%s", path, owner, repo), status, body)
	}

	var payload communityWallGitHubContent
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, "", fmt.Errorf("decode GitHub contents response: %w", err)
	}
	if payload.Encoding != "base64" {
		return nil, "", fmt.Errorf("unsupported GitHub contents encoding %q", payload.Encoding)
	}

	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(payload.Content, "\n", ""))
	if err != nil {
		return nil, "", fmt.Errorf("decode GitHub contents payload: %w", err)
	}
	return decoded, strings.TrimSpace(payload.SHA), nil
}

func (client communityWallGitHubClientAPI) updateFile(ctx context.Context, owner, repo, path, sha, branch, message string, content []byte) error {
	body, status, err := client.request(ctx, http.MethodPut, fmt.Sprintf("/repos/%s/%s/contents/%s", owner, repo, path), map[string]any{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"sha":     sha,
		"branch":  branch,
	})
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return communityWallGitHubStatusFailure(fmt.Sprintf("failed to update %s in %s/%s", path, owner, repo), status, body)
	}
	return nil
}

func (client communityWallGitHubClientAPI) createPullRequest(ctx context.Context, owner, repo, title, bodyText, head, base string) (*communityWallGitHubPullRequest, error) {
	body, status, err := client.request(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/pulls", owner, repo), map[string]any{
		"title": title,
		"body":  bodyText,
		"head":  head,
		"base":  base,
	})
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnprocessableEntity && strings.Contains(string(body), "A pull request already exists") {
		err := &communityWallGitHubStatusError{message: "failed to create pull request: a pull request for this branch already exists", status: status}
		return nil, shared.WithDiagnostic(shared.WithRecoveryHints(err, communityWallPRExistsHint, communityWallPRExistsHint), shared.DiagnosticResourceConflict, "")
	}
	if status != http.StatusCreated {
		return nil, communityWallGitHubStatusFailure("failed to create pull request", status, body)
	}

	var pullRequest communityWallGitHubPullRequest
	if err := json.Unmarshal(body, &pullRequest); err != nil {
		return nil, fmt.Errorf("decode pull request response: %w", err)
	}
	return &pullRequest, nil
}

// communityWallGitHubStatusError is a GitHub API response with an
// unexpected status. The status lets callers and the exit code tell an
// authorization, missing-resource, conflict, or server failure apart.
type communityWallGitHubStatusError struct {
	message string
	status  int
}

func (e *communityWallGitHubStatusError) Error() string       { return e.message }
func (e *communityWallGitHubStatusError) HTTPStatusCode() int { return e.status }

func communityWallGitHubStatusFailure(operation string, status int, body []byte) error {
	err := &communityWallGitHubStatusError{
		message: operation + ": " + strings.TrimSpace(asc.SanitizeTerminalText(string(body))),
		status:  status,
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return communityWallGHAuthError(err)
	case http.StatusNotFound:
		return shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, "")
	case http.StatusConflict:
		return shared.WithDiagnostic(err, shared.DiagnosticResourceConflict, "")
	}
	return err
}

// communityWallGitHubRateLimitError reports HTTP 429 whether GitHub answered
// 403 or 429, because GitHub uses both for the same limits and a 403 would
// exit as an authentication failure.
type communityWallGitHubRateLimitError struct {
	message    string
	retryAfter time.Duration
}

func (e *communityWallGitHubRateLimitError) Error() string                  { return e.message }
func (e *communityWallGitHubRateLimitError) HTTPStatusCode() int            { return http.StatusTooManyRequests }
func (e *communityWallGitHubRateLimitError) RetryAfterDelay() time.Duration { return e.retryAfter }

// communityWallGitHubRateLimit returns nil when the response is not a rate limit. See
// https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#exceeding-the-rate-limit
func communityWallGitHubRateLimit(request string, status int, header http.Header, body []byte) error {
	exhausted := header.Get("X-RateLimit-Remaining") == "0"
	limited := status == http.StatusTooManyRequests || status == http.StatusForbidden &&
		(exhausted || header.Get("Retry-After") != "" || strings.Contains(strings.ToLower(string(body)), "rate limit"))
	if !limited {
		return nil
	}

	advice := "wait at least a minute before retrying"
	retryAfter := asc.ParseRetryAfter(header.Get("Retry-After"))
	if retryAfter > 0 {
		advice = "retry after " + retryAfter.Round(time.Second).String()
	} else if reset, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); exhausted && err == nil {
		resetAt := time.Unix(reset, 0).UTC()
		retryAfter = time.Until(resetAt)
		advice = "retry after " + resetAt.Format(time.RFC3339)
	}
	message := fmt.Sprintf("GitHub rate limit reached on %s (HTTP %d); %s", request, status, advice)
	if detail := strings.TrimSpace(asc.SanitizeTerminalText(string(body))); detail != "" {
		message += ": " + detail
	}
	return &communityWallGitHubRateLimitError{message: message, retryAfter: retryAfter}
}

func (client communityWallGitHubClientAPI) request(ctx context.Context, method, path string, payload any) ([]byte, int, error) {
	var bodyReader io.Reader
	if payload != nil {
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		bodyReader = bytes.NewReader(body)
	}

	if err := readonly.Check(ctx, method, readonly.Target(communityWallGitHubAPIBase+path)); err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, method, communityWallGitHubAPIBase+path, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+client.Token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := communityWallGitHubClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		limited := io.LimitReader(resp.Body, communityWallGitHubMaxBodyBytes)
		body, _ := io.ReadAll(limited)
		if err := communityWallGitHubRateLimit(method+" "+path, resp.StatusCode, resp.Header, body); err != nil {
			return nil, 0, err
		}
		return body, resp.StatusCode, nil
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, err
	}
	return body, resp.StatusCode, nil
}
