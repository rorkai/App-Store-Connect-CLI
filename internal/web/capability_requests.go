package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptrace"
	"net/mail"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf16"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// Outcomes of a capability request.
const (
	CapabilityRequestReady    = "ready"
	CapabilityRequestSent     = "sent"
	CapabilityRequestChanged  = "changed"
	CapabilityRequestInvalid  = "invalid"
	CapabilityRequestRejected = "rejected"
	CapabilityRequestUnknown  = "unknown"
)

const capabilityRequestPathPrefix = "/contact/request/"

// CapabilityRequestUnavailableError reports that Apple does not offer a request
// form to this account.
type CapabilityRequestUnavailableError struct {
	// NotFound reports that no form has this name.
	NotFound bool
	message  string
}

func (e *CapabilityRequestUnavailableError) Error() string { return e.message }

// CapabilityRequestSubmission is one set of answers to a request form.
type CapabilityRequestSubmission struct {
	Form string
	// Version is the version of the form the answers were written for.
	Version string
	// Answers maps field names to values. An empty list leaves a field empty. A
	// field without an answer keeps the page's default, and so does one with a
	// nil list, which also says that Apple's page does not show it.
	Answers map[string][]string
	// Files answer the form's file fields, at most one for each.
	Files []CapabilityRequestFile
	// DryRun checks everything and sends nothing.
	DryRun bool
}

// ParseCapabilityRequestAnswers reads answers from a JSON object of field names
// to a string, or to a list of strings for fields that take several. Null, for
// a field Apple's page does not show, becomes a nil list.
func ParseCapabilityRequestAnswers(data []byte) (map[string][]string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("answers must be a JSON object: %w", err)
	}
	answers := make(map[string][]string, len(raw))
	// The map keeps only the last of two answers to one question, so read the
	// checked object again in order.
	decoder := json.NewDecoder(bytes.NewReader(data))
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("answers must be a JSON object: %w", err)
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("answers must be a JSON object: %w", err)
		}
		name, _ := token.(string)
		if _, repeated := answers[name]; repeated {
			return nil, fmt.Errorf("%q is answered twice; keep one answer", name)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("answers must be a JSON object: %w", err)
		}
		var one *string
		if err := json.Unmarshal(value, &one); err == nil {
			answers[name] = nil
			if one != nil {
				answers[name] = []string{*one}
			}
			continue
		}
		var several []*string
		if err := json.Unmarshal(value, &several); err != nil || slices.Contains(several, nil) {
			return nil, fmt.Errorf("the answer to %q must be a string or a list of strings", name)
		}
		answers[name] = []string{}
		for _, one := range several {
			answers[name] = append(answers[name], *one)
		}
	}
	return answers, nil
}

// ViewCapabilityRequestForm reads Apple's request form for a managed capability.
func (c *Client) ViewCapabilityRequestForm(ctx context.Context, form string) (*asc.WebCapabilityRequestForm, error) {
	page, err := c.capabilityRequestPage(ctx, form)
	if err != nil {
		return nil, err
	}
	if c.currentDeveloperTeamSelector() != "" {
		if _, err := c.capabilityRequestTeam(page); err != nil {
			return nil, err
		}
	}
	return &page.form, nil
}

// SubmitCapabilityRequest checks the answers against the current form and sends
// it once. An error means that nothing was sent; everything after the request
// has left is reported as an outcome.
func (c *Client) SubmitCapabilityRequest(ctx context.Context, submission CapabilityRequestSubmission) (*asc.WebCapabilityRequestResult, error) {
	page, err := c.capabilityRequestPage(ctx, submission.Form)
	if err != nil {
		return nil, err
	}
	result := &asc.WebCapabilityRequestResult{Form: page.form.Form}
	if page.form.Version != submission.Version {
		result.Outcome, result.Page = CapabilityRequestChanged, &page.form
		result.Message = "The form is not the version these answers were written for; read it again with view. Nothing was sent."
		return result, nil
	}
	if page.form.Unsupported != "" {
		result.Outcome, result.Message = CapabilityRequestInvalid, "Nothing was sent. "+page.form.Unsupported
		return result, nil
	}
	team, err := c.capabilityRequestTeam(page)
	if err != nil {
		return nil, err
	}
	result.TeamID = team.TeamID
	result.Errors = checkCapabilityRequestAnswers(page.form.Fields, submission.Answers, submission.Files)
	if len(result.Errors) > 0 {
		result.Outcome, result.Message = CapabilityRequestInvalid, "The answers do not fit the form. Nothing was sent."
		return result, nil
	}
	body, contentType, err := encodeCapabilityRequest(page, submission.Answers, submission.Files, team.TeamID)
	if err != nil {
		return nil, fmt.Errorf("failed to encode the capability request: %w", err)
	}
	if submission.DryRun {
		result.Outcome, result.Message = CapabilityRequestReady, "Dry run: the answers fit the form. Nothing was sent."
		return result, nil
	}
	if err := c.postCapabilityRequest(ctx, page, body, contentType, result); err != nil {
		return nil, err
	}
	return result, nil
}

func capabilityRequestHeaders(referer string) http.Header {
	headers := make(http.Header)
	headers.Set("Accept", "text/html,application/xhtml+xml")
	headers.Set("Referer", referer)
	headers.Set("User-Agent", "App-Store-Connect-CLI")
	return headers
}

func (c *Client) capabilityRequestURL(form string) string {
	return c.developerPortalOrigin() + capabilityRequestPathPrefix + form + "/"
}

func (c *Client) capabilityRequestPage(ctx context.Context, form string) (*capabilityRequestPage, error) {
	pageURL := c.capabilityRequestURL(form)
	body, response, err := c.doDeveloperPortalHTTP(ctx, http.MethodGet, pageURL, nil, capabilityRequestHeaders(c.developerPortalOrigin()+"/contact/"))
	if err != nil {
		return nil, err
	}
	switch {
	case response.StatusCode == http.StatusNotFound:
		return nil, &CapabilityRequestUnavailableError{NotFound: true, message: fmt.Sprintf("apple has no request form named %q", form)}
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return nil, developerPortalSessionError(response, body)
	case response.StatusCode < 200 || response.StatusCode >= 300:
		return nil, &APIError{Status: response.StatusCode, AppleRequestID: extractAppleRequestID(response.Header), rawBody: body}
	}
	if response.Request != nil && response.Request.URL != nil {
		if final := response.Request.URL.Path; strings.HasPrefix(final, "/unauthorized/org-account-holder") {
			return nil, &CapabilityRequestUnavailableError{message: fmt.Sprintf("apple offers the %q form only to the Account Holder of an organization's team", form)}
		} else if strings.HasPrefix(final, "/unauthorized/") {
			return nil, &CapabilityRequestUnavailableError{message: fmt.Sprintf("apple does not offer the %q form to this account; only a team's Account Holder can request capabilities", form)}
		} else if strings.TrimSuffix(final, "/") != capabilityRequestPathPrefix+form {
			return nil, &CapabilityRequestUnavailableError{message: fmt.Sprintf("apple redirected the %q form to %s", form, final)}
		}
	}
	return parseCapabilityRequestPage(form, pageURL, body)
}

// capabilityRequestTeam selects the team the request is for among those the
// form offers, by the same rules as every Developer Portal command.
func (c *Client) capabilityRequestTeam(page *capabilityRequestPage) (developerPortalTeam, error) {
	return resolveDeveloperPortalTeam(page.teams, developerPortalTeamSelection{
		Selector:         c.currentDeveloperTeamSelector(),
		CachedTeamID:     c.developerPortalTeamID(),
		PublicProviderID: c.publicProviderID,
		ProviderName:     c.providerName,
	})
}

// checkCapabilityRequestAnswers applies the checks of Apple's page. Whether a
// conditional field is shown is only known to the page's script, so a required
// one needs an answer or a nil list, which says that the page does not show it.
func checkCapabilityRequestAnswers(fields []asc.WebCapabilityRequestField, answers map[string][]string, files []CapabilityRequestFile) []asc.WebCapabilityRequestIssue {
	var issues []asc.WebCapabilityRequestIssue
	unknown := map[string]bool{}
	for name := range answers {
		unknown[name] = true
	}
	filesOf := map[string][]CapabilityRequestFile{}
	for _, file := range files {
		unknown[file.Field] = true
		filesOf[file.Field] = append(filesOf[file.Field], file)
	}
	for _, field := range fields {
		delete(unknown, field.Name)
		add := func(format string, args ...any) {
			issues = append(issues, asc.WebCapabilityRequestIssue{Field: field.Name, Message: fmt.Sprintf(format, args...)})
		}
		values, answered := answers[field.Name]
		given := filesOf[field.Name]
		if !answered && !field.Conditional && len(field.Default) > 0 && len(given) == 0 {
			continue // the page's own choice, which view shows
		}
		empty := len(values) == 0 || (len(values) == 1 && strings.TrimSpace(values[0]) == "")
		if field.Type == "file" && len(given) > 0 {
			if len(given) > 1 {
				add("This question takes one file.")
			} else if problem := checkCapabilityRequestFile(field, given[0]); problem != "" {
				add("%s", problem)
			}
			if empty {
				continue
			}
		} else if len(given) > 0 {
			add("This question does not take a file.")
		}
		if empty {
			switch {
			case field.Required && !field.Conditional:
				add("This question needs an answer.")
			case field.Required && (!answered || values != nil):
				add("Apple requires an answer if its page shows this question for your other answers. Answer it, or set it to null if the page does not show it.")
			}
			continue
		}
		if field.Type == "file" {
			add("Give this file with --file, not with --answers.")
			continue
		}
		if len(values) > 1 && !field.Multiple {
			add("This question takes one answer.")
			continue
		}
		seen := map[string]bool{}
		for _, value := range values {
			switch {
			case seen[value]:
				add("%q is given twice.", value)
			case field.Type == "select" || field.Type == "radio" || field.Type == "checkbox":
				if !slices.ContainsFunc(field.Options, func(option asc.WebCapabilityRequestOption) bool { return option.Value == value }) {
					add("%q is not one of the options.", value)
				}
			case field.MaxLength > 0 && len(utf16.Encode([]rune(normalizeNewlines(value, "\n")))) > field.MaxLength:
				add("The answer is longer than %d characters.", field.MaxLength)
			case field.Type == "email":
				if address, err := mail.ParseAddress(value); err != nil || address.Address != value {
					add("This must be an email address.")
				}
			case field.Type == "url":
				if target, err := url.Parse(value); err != nil || target.Host == "" || !slices.Contains([]string{"http", "https", "ftp"}, target.Scheme) {
					add("This must be a full URL, such as https://example.com.")
				}
			}
			seen[value] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(unknown)) {
		issues = append(issues, asc.WebCapabilityRequestIssue{Field: name, Message: "The form has no such field."})
	}
	return issues
}

func normalizeNewlines(value, newline string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n"), "\n", newline)
}

// encodeCapabilityRequest builds the body a browser sends: every named control
// in document order, empty text and file fields included, unchecked boxes not.
func encodeCapabilityRequest(page *capabilityRequestPage, answers map[string][]string, files []CapabilityRequestFile, teamID string) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	submitted := false
	for _, control := range page.controls {
		if control.name == "" {
			continue
		}
		values := []string{control.value}
		answer := answers[control.name]
		answered := answer != nil
		switch control.kind {
		case "submit":
			// A browser names only the button that was pressed.
			if submitted {
				continue
			}
			submitted = true
		case "radio", "checkbox":
			_, checked := htmlAttrValue(control.node, "checked")
			if answered {
				checked = slices.Contains(answer, control.value)
			}
			if !checked {
				continue
			}
		case "file":
			var file CapabilityRequestFile // without a file, a browser sends an empty one
			if index := slices.IndexFunc(files, func(file CapabilityRequestFile) bool { return file.Field == control.name }); index >= 0 {
				file = files[index]
			}
			header := make(textproto.MIMEHeader)
			header.Set("Content-Disposition", multipart.FileContentDisposition(control.name, file.Name))
			header.Set("Content-Type", capabilityRequestFileType(file.Name))
			part, err := writer.CreatePart(header)
			if err != nil {
				return nil, "", err
			}
			if _, err := part.Write(file.Data); err != nil {
				return nil, "", err
			}
			continue
		case "hidden", "readonly":
			if control.name == capabilityRequestTeamField {
				values = []string{teamID}
			}
		default:
			if control.name == capabilityRequestTeamField {
				values = []string{teamID}
			} else if _, multiple := htmlAttrValue(control.node, "multiple"); control.kind == "select" && multiple {
				if values = control.selected; answered {
					values = slices.DeleteFunc(slices.Clone(answer), func(value string) bool { return value == "" })
				}
			} else if answered {
				values = answer
				if len(values) == 0 {
					values = []string{""}
				}
			} else if control.kind == "select" {
				values = control.selected
			}
		}
		for _, value := range values {
			if err := writer.WriteField(control.name, normalizeNewlines(value, "\r\n")); err != nil {
				return nil, "", err
			}
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

// postCapabilityRequest sends the form once and records Apple's verdict. It
// returns an error only if the request did not reach Apple.
func (c *Client) postCapabilityRequest(ctx context.Context, page *capabilityRequestPage, body []byte, contentType string, result *asc.WebCapabilityRequestResult) error {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	formURL := c.capabilityRequestURL(page.form.Form)
	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(formURL)); err != nil {
		return err
	}
	if err := c.waitForRateLimit(ctx); err != nil {
		return err
	}
	var connecting, connected atomic.Bool
	request, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { connecting.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	}), http.MethodPost, formURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create the capability request: %w", err)
	}
	request.GetBody = nil // without it, no transport can send the body again
	request.Header = capabilityRequestHeaders(formURL)
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Origin", c.developerPortalOrigin())

	result.Outcome = CapabilityRequestUnknown
	unknown := func(format string, args ...any) error {
		result.Message = "The request may have been sent. " + fmt.Sprintf(format, args...) + " Check your email for Apple's confirmation before sending it again."
		return nil
	}
	// Redirects are followed by hand: a client would repeat the POST for some.
	// ctx has the time limit, which is longer when files are sent.
	httpClient := transactionTaxNoRetryHTTPClient(c.httpClient)
	httpClient.Timeout = 0
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := httpClient.Do(request)
	logWebAuthHTTP("capability_request", request, response, nil, err)
	if err != nil {
		if refusal, ok := errors.AsType[*BrokerError](err); ok {
			// A server error can follow a request the broker has passed on.
			if refusal.Status >= http.StatusInternalServerError {
				return unknown("The web session broker answered with HTTP status %d.", refusal.Status)
			}
			return err
		}
		if errors.Is(err, ErrWebBrokerRequest) || (connecting.Load() && !connected.Load()) {
			return fmt.Errorf("%w: %w", ErrRequestNotSent, err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return unknown("Apple did not answer in time.")
		}
		return unknown("The connection to Apple failed.")
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return unknown("Apple's answer was cut off.")
	}
	final, status := request.URL, response.StatusCode
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
		target, err := response.Location()
		if err != nil {
			return unknown("Apple redirected without an address.")
		}
		if !sameURLOrigin(request.URL, target) {
			return unknown("Apple redirected to %s, which usually means that the web session expired.", target.Host)
		}
		// The response is nil when the page cannot be read.
		next, landed, err := c.doDeveloperPortalHTTP(ctx, http.MethodGet, target.String(), nil, capabilityRequestHeaders(formURL))
		if err != nil {
			return unknown("The page after it could not be read.")
		}
		answer, final, status = next, target, landed.StatusCode
		if landed.Request != nil && landed.Request.URL != nil {
			final = landed.Request.URL
		}
	}
	if status < 200 || status >= 300 {
		return unknown("Apple answered with HTTP status %d.", status)
	}
	verdict := judgeCapabilityRequestAnswer(page, final, answer)
	if verdict.outcome == CapabilityRequestUnknown {
		return unknown("%s", verdict.message)
	}
	result.Outcome, result.Message, result.Errors = verdict.outcome, verdict.message, verdict.errors
	return nil
}

// Apple's confirmation reads "Thank you for your submission. We'll review your
// request and contact you soon with a status update." Only a whole sentence of
// these shapes confirms a request; a question or an instruction does not.
var (
	capabilityRequestThanks   = &lazyregexp.Regexp{Expr: `(?i)^(thank(s| you) for (your (submission|request|application)|submitting your (request|application))|your (request|submission|application) (has been|was) (successfully )?(received|submitted|sent)|we(['’]ve| have) received your (request|submission|application))[.!]?$`}
	capabilityRequestFailed   = &lazyregexp.Regexp{Expr: `(?i)\b(errors?|problems?|unable|unavailable|try again|went wrong|fail(ed|s|ures?)?|den(y|ied)|declined|reject(ed)?|refused|invalid|incomplete|missing|unsuccessful(ly)?|neither|no (\w+ ){0,2}(request|submission|application|form)s?|unauthori[sz]ed|sorry|unfortunately|cannot|not|never|sign in|expired|maintenance|be back)\b|n['’]t\b`}
	capabilityRequestSentence = &lazyregexp.Regexp{Expr: `[^.!?]+[.!?]*`}
	capabilityErrorClass      = regexp.MustCompile(`(?i)^(text-red|color-red|invalid|(.*[-_])?(error|errors|alert|warning)([-_].*)?)$`)
)

type capabilityRequestVerdict struct {
	outcome string
	message string
	errors  []asc.WebCapabilityRequestIssue
}

// judgeCapabilityRequestAnswer decides what the page after the POST means.
// "sent" needs a page of Apple's contact section without a form that confirms
// it in words and says nothing about a failure; "rejected" needs the form again
// with errors that were not on it before. Anything else is unknown.
func judgeCapabilityRequestAnswer(page *capabilityRequestPage, final *url.URL, body []byte) capabilityRequestVerdict {
	unknown := capabilityRequestVerdict{outcome: CapabilityRequestUnknown, message: "Apple's page did not say what happened."}
	// Other pages, such as the account's, can show personal details.
	if !strings.HasPrefix(final.Path, "/contact/") {
		return unknown
	}
	document, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return unknown
	}
	var texts []string
	for _, block := range htmlBlocks(htmlMain(document), final, htmlHidden) {
		if !page.visible[block.text] {
			texts = append(texts, block.text)
		}
	}
	message := strings.Join(texts, " ")
	confirmed := !capabilityRequestFailed.MatchString(message) &&
		slices.ContainsFunc(texts, func(text string) bool {
			return slices.ContainsFunc(capabilityRequestSentence.FindAllString(text, -1), func(sentence string) bool {
				return capabilityRequestThanks.MatchString(strings.TrimSpace(sentence))
			})
		})
	if runes := []rune(message); len(runes) > 1000 {
		message = string(runes[:1000]) + "…"
	}
	if message != "" {
		unknown.message = fmt.Sprintf("Apple's page says: %q.", message)
	}

	if form := findCapabilityRequestForm(document); form != nil {
		if issues := capabilityRequestErrors(page, document, final); len(issues) > 0 {
			return capabilityRequestVerdict{
				outcome: CapabilityRequestRejected, errors: issues,
				message: "Apple showed the form again with errors.",
			}
		}
		unknown.message = "Apple showed the form again without an error. " + unknown.message
		return unknown
	}
	if !confirmed {
		return unknown
	}
	return capabilityRequestVerdict{outcome: CapabilityRequestSent, message: message}
}

func capabilityRequestErrors(page *capabilityRequestPage, document *html.Node, base *url.URL) []asc.WebCapabilityRequestIssue {
	names := map[string]bool{}
	for _, field := range page.form.Fields {
		names[field.Name] = true
	}
	var issues []asc.WebCapabilityRequestIssue
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if htmlHidden(node) || node.DataAtom == atom.Nav {
			return
		}
		if htmlMarkedAsError(node) {
			field := ""
			for near := node; near != nil && field == ""; near = near.Parent {
				if name := htmlAttr(near, "for"); names[name] {
					field = name
				}
			}
			name := htmlAttr(node, "name")
			text := htmlText(node, base, htmlHidden)
			switch {
			case names[name] && !page.markedFields[name]:
				issues = append(issues, asc.WebCapabilityRequestIssue{Field: name, Message: "Apple marked this field."})
				return
			// A marked question holds its own label; look inside for the error.
			case text != "" && !page.visible[text] && !page.markedTexts[text] && !htmlHasControl(node):
				issues = append(issues, asc.WebCapabilityRequestIssue{Field: field, Message: text})
				return
			}
		}
		for child := range node.ChildNodes() {
			walk(child)
		}
	}
	walk(htmlMain(document))
	return issues
}

func htmlMarkedAsError(node *html.Node) bool {
	return node.Type == html.ElementNode && (htmlAttr(node, "role") == "alert" ||
		slices.ContainsFunc(strings.Fields(htmlAttr(node, "class")), capabilityErrorClass.MatchString))
}

func htmlHasControl(node *html.Node) bool {
	for child := range node.Descendants() {
		switch child.DataAtom {
		case atom.Input, atom.Select, atom.Textarea:
			return true
		}
	}
	return false
}
