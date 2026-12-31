package web

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

const webCapabilityRequestFormUsage = "Form name: the last part of https://developer.apple.com/contact/request/FORM/, such as carplay"

var webCapabilityRequestFormPattern = &lazyregexp.Regexp{Expr: `^[a-z0-9-]+$`}

func newWebCapabilityRequestsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web capability-requests",
		Name:        "capability-requests",
		ShortUsage:  "asc web capability-requests <subcommand> [flags]",
		ShortHelp:   "Read and send Apple's request forms for managed capabilities.",
		LongHelp: `Read and send the forms at https://developer.apple.com/contact/request/ with which
a team asks Apple for a managed capability, such as CarPlay, Critical Alerts,
Family Controls (Distribution) or Multicast Networking. Apple shows them only to
the Account Holder of the team, and some only to organizations.

Examples:
  asc web capability-requests view --form "carplay"
  asc web capability-requests submit --form "carplay" --version "VERSION" --answers "./answers.json" --dry-run
`,
	}, newWebCapabilityRequestsViewCommand(d), newWebCapabilityRequestsSubmitCommand(d))
}

func validateWebCapabilityRequestForm(d *shared.Deps, form string) error {
	if form == "" {
		return d.RequiredFlag("--form")
	}
	if !webCapabilityRequestFormPattern.MatchString(form) {
		return shared.WithDiagnostic(d.InvalidUsageError("--form must be a form name of lowercase letters, digits and hyphens, such as carplay"), shared.DiagnosticInvalidInput, "--form")
	}
	return nil
}

func newWebCapabilityRequestsViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web capability-requests view", flag.ExitOnError)
	form := fs.String("form", "", webCapabilityRequestFormUsage)
	authFlags := bindWebSessionFlags(fs)
	portalFlags := bindDeveloperPortalFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc web capability-requests view --form FORM [flags]",
		ShortHelp:  "Read a request form: its questions, limits and terms.",
		LongHelp: `Read one of Apple's capability request forms. JSON output has every question
with its name, type, options and limits, the page's other text in reading order,
including any terms, and a version for ` + "`submit`" + `; so do table and markdown output.
It leaves out your name, email address and team ID. ` + "`default`" + ` is what Apple's page fills in; it is sent
for a question left out of the answers.

A question with ` + "`conditional`" + ` true starts hidden. Apple's page shows it depending
on other answers, and only then does its ` + "`required`" + ` hold. ` + "`unsupported`" + ` says why a
form can be read but not sent with asc. A file question has ` + "`accept`" + `, its file
extensions or media types, and ` + "`maxBytes`" + `, if the page states them.

Examples:
  asc web capability-requests view --form "notifications-critical-alerts-entitlement" --output json
  asc web capability-requests view --form "family-controls-distribution" --output json --pretty
`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			name := strings.TrimSpace(*form)
			if err := validateWebCapabilityRequestForm(d, name); err != nil {
				return err
			}
			if err := validateDeveloperPortalFlagsWith(d, portalFlags); err != nil {
				return err
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			var result *asc.WebCapabilityRequestForm
			err = withWebSpinnerWith(d, "Loading capability request form", func() error {
				var err error
				result, err = newDeveloperPortalClient(session, portalFlags).ViewCapabilityRequestForm(requestCtx, name)
				return err
			})
			if err != nil {
				return classifyWebCapabilityRequestError(err, "web capability-requests view")
			}
			persistDeveloperPortalSessionWith(d, session)
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// webCapabilityRequestFilesFlag keeps every --file value as given, because
// spaces can be part of a file name.
type webCapabilityRequestFilesFlag []string

func (f *webCapabilityRequestFilesFlag) String() string { return strings.Join(*f, ",") }

func (f *webCapabilityRequestFilesFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

func newWebCapabilityRequestsSubmitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web capability-requests submit", flag.ExitOnError)
	form := fs.String("form", "", webCapabilityRequestFormUsage)
	version := fs.String("version", "", "Version of the form the answers were written for, from view")
	answersFile := fs.String("answers", "", "JSON file with an object of field names to answers (\"-\" for stdin); use {} for a form without questions")
	var files webCapabilityRequestFilesFlag
	fs.Var(&files, "file", "Send the file at PATH as the answer to the file question FIELD, as FIELD=PATH (repeatable)")
	dryRun := fs.Bool("dry-run", false, "Read the form and check the answers without sending them")
	confirm := fs.Bool("confirm", false, "Confirm sending the request and accepting the form's terms (required unless --dry-run)")
	authFlags := bindWebSessionFlags(fs)
	portalFlags := bindDeveloperPortalFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submit",
		ShortUsage: "asc web capability-requests submit --form FORM --version VERSION --answers FILE [--file FIELD=PATH ...] [--dry-run | --confirm] [flags]",
		ShortHelp:  "Answer a request form and send it to Apple.",
		LongHelp: `Send one of Apple's capability request forms as the signed-in Account Holder.
Sending it accepts the terms the form shows; read them with ` + "`view`" + ` first.

The request is for the team of your web session, or for the only team the form
offers. ` + "`--dry-run`" + ` shows it as ` + "`teamId`" + `; --developer-team sets it.

--answers is a JSON object of field names to a string, or to a list of strings
for a field with ` + "`multiple`" + ` true. Options are given by their value.

  {"app_type": "AUDIO", "chk_policy_agree": "yes"}

--file answers a question of type ` + "`file`" + `; repeat it for each such question. The
file's name, type, content and size are checked against the form first.

A question left out of the answers sends its ` + "`default`" + `, if it has one; ` + "`\"\"`" + ` or ` + "`[]`" + `
leaves it empty. Answer each question that is both ` + "`required`" + ` and ` + "`conditional`" + `, or
set it to null if Apple's page does not show it for your other answers; until
then nothing is sent.

The command prints a verdict and exits 0 only for ` + "`sent`" + ` and ` + "`ready`" + `, and 1 for every
other ` + "`outcome`" + `:

  sent      Apple confirmed the request; ` + "`message`" + ` is its text
  rejected  Apple showed the form again with ` + "`errors`" + `
  unknown   the request left, but Apple's answer is missing or unclear; check
            your email before sending it again
  invalid   the answers do not fit the form (` + "`errors`" + `); nothing was sent
  changed   the form is not at --version (` + "`page`" + ` is the current one); nothing was sent
  ready     --dry-run found nothing wrong; nothing was sent

The request is sent once and never repeated. An error without a verdict means that
nothing was sent. Read-only mode (` + "`ASC_READ_ONLY`" + ` or
` + "`--read-only`" + `) allows only --dry-run.

Examples:
  asc web capability-requests submit --form "carplay" --version "VERSION" --answers "./answers.json" --dry-run
  asc web capability-requests submit --form "carplay" --version "VERSION" --answers "./answers.json" --confirm
  asc web capability-requests submit --form "carplay" --version "VERSION" --answers "./answers.json" --file "screenshot_upload=./map.jpg" --file "screenshot_upload_1=./route.jpg" --file "screenshot_upload_2=./search.jpg" --confirm
`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			submission := webcore.CapabilityRequestSubmission{
				Form: strings.TrimSpace(*form), Version: strings.TrimSpace(*version), DryRun: *dryRun,
			}
			if err := validateWebCapabilityRequestForm(d, submission.Form); err != nil {
				return err
			}
			if submission.Version == "" {
				return d.RequiredFlag("--version")
			}
			if strings.TrimSpace(*answersFile) == "" {
				return d.RequiredFlag("--answers")
			}
			for _, value := range files {
				if field, path, ok := strings.Cut(value, "="); !ok || strings.TrimSpace(field) == "" || strings.TrimSpace(path) == "" {
					return shared.WithDiagnostic(d.InvalidUsageErrorf("--file must be FIELD=PATH, got %q", value), shared.DiagnosticInvalidInput, "--file")
				}
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}
			if err := validateDeveloperPortalFlagsWith(d, portalFlags); err != nil {
				return err
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			if !*dryRun {
				if err := readonly.Check(ctx, http.MethodPost, "capability request form "+submission.Form); err != nil {
					return err
				}
			}
			path := *answersFile
			if path != "-" {
				path = d.OSPath(path)
			}
			payload, err := d.ReadJSONFilePayload(path)
			if err == nil {
				submission.Answers, err = webcore.ParseCapabilityRequestAnswers(payload)
			}
			if err != nil {
				return shared.ClassifyLocalFileError(fmt.Errorf("--answers: %w", err), "--answers", shared.DiagnosticFileInvalidFormat)
			}
			for _, value := range files {
				file, err := readWebCapabilityRequestFile(d, value)
				if err != nil {
					return shared.ClassifyLocalFileError(fmt.Errorf("--file: %w", err), "--file", shared.DiagnosticFileInvalidFormat)
				}
				submission.Files = append(submission.Files, file)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			label := "Sending capability request"
			if *dryRun {
				label = "Checking capability request"
			} else if len(files) > 0 {
				uploadCtx, uploadCancel := d.UploadTimeout(shared.ContextWithoutTimeout(ctx))
				defer uploadCancel()
				requestCtx = uploadCtx
			}
			var result *asc.WebCapabilityRequestResult
			err = withWebSpinnerWith(d, label, func() error {
				var err error
				result, err = newDeveloperPortalClient(session, portalFlags).SubmitCapabilityRequest(requestCtx, submission)
				return err
			})
			if err != nil {
				return classifyWebCapabilityRequestError(err, "web capability-requests submit")
			}
			persistDeveloperPortalSessionWith(d, session)
			if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
				return fmt.Errorf("web capability-requests submit: the outcome is %q, but it could not be printed: %w", result.Outcome, err)
			}
			return webCapabilityRequestVerdictError(result)
		},
	}
}

// webCapabilityRequestVerdictError returns the error of a printed verdict, or
// nil if the request was sent or is ready to be.
func webCapabilityRequestVerdictError(result *asc.WebCapabilityRequestResult) error {
	err := fmt.Errorf("web capability-requests submit: %s: %s", result.Outcome, result.Message)
	switch result.Outcome {
	case webcore.CapabilityRequestSent, webcore.CapabilityRequestReady:
		return nil
	case webcore.CapabilityRequestUnknown:
		return shared.NewReportedError(shared.WithJSONRecoveryHint(
			&shared.MutationOutcomeUnknownError{Err: err}, "Check your email for Apple's confirmation before sending the request again.",
		))
	case webcore.CapabilityRequestInvalid:
		if len(result.Errors) > 0 {
			return shared.NewReportedError(shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, ""))
		}
		return shared.NewReportedError(shared.WithDiagnostic(err, shared.DiagnosticStateNotReady, ""))
	case webcore.CapabilityRequestChanged:
		return shared.NewReportedError(shared.WithDiagnostic(err, shared.DiagnosticStateNotReady, "--version"))
	default:
		return shared.NewReportedError(shared.WithDiagnostic(err, shared.DiagnosticRequestFailed, ""))
	}
}

// readWebCapabilityRequestFile reads the file of a FIELD=PATH value, up to one
// byte more than any form takes, so that the check against the form refuses it.
func readWebCapabilityRequestFile(d *shared.Deps, value string) (webcore.CapabilityRequestFile, error) {
	field, path, _ := strings.Cut(value, "=")
	opened, err := rootfs.OpenFile(d.OSPath(path))
	if err != nil {
		return webcore.CapabilityRequestFile{}, err
	}
	defer opened.Close()
	data, err := io.ReadAll(io.LimitReader(opened, webcore.CapabilityRequestMaxFileBytes+1))
	if err != nil {
		return webcore.CapabilityRequestFile{}, err
	}
	return webcore.CapabilityRequestFile{Field: strings.TrimSpace(field), Name: filepath.Base(path), Data: data}, nil
}

func classifyWebCapabilityRequestError(err error, operation string) error {
	if refusal := brokerRefusalError(operation, "capability request forms can't be used through the lent web session",
		"The web session broker does not lend this request, so do not retry; ask the Account Holder to use the form on Apple's page.", err); refusal != nil {
		return refusal
	}
	wrapped := withWebAuthHint(err, operation)
	unavailable, ok := errors.AsType[*webcore.CapabilityRequestUnavailableError](err)
	switch {
	case !ok:
		return wrapped
	case unavailable.NotFound:
		return shared.WithDiagnostic(wrapped, shared.DiagnosticResourceNotFound, "--form")
	default:
		return shared.WithDiagnostic(wrapped, shared.DiagnosticAuthenticationRejected, "")
	}
}
