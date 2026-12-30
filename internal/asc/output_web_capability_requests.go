package asc

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// WebCapabilityRequestForm is one of Apple's request forms for a managed
// capability, reduced to what a person reads and answers. Account details and
// the form's CSRF token are never part of it.
type WebCapabilityRequestForm struct {
	Form  string `json:"form"`
	URL   string `json:"url"`
	Title string `json:"title"`
	// Version changes when the questions, their options or defaults, the page's
	// text or its hidden inputs change, so that answers are only sent to the form they were written for.
	Version string `json:"version"`
	// SubmitLabel is the button that sends the form, such as "Agree".
	SubmitLabel string `json:"submitLabel,omitempty"`
	// Unsupported says why asc can show this form but not send it.
	Unsupported string                      `json:"unsupported,omitempty"`
	Fields      []WebCapabilityRequestField `json:"fields"`
	Text        []string                    `json:"text"`
}

// WebCapabilityRequestField is one question of a capability request form.
type WebCapabilityRequestField struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	// Conditional fields start hidden; Apple's page shows them depending on
	// other answers, and Required then holds only once they are shown.
	Conditional bool                         `json:"conditional"`
	Multiple    bool                         `json:"multiple"`
	Options     []WebCapabilityRequestOption `json:"options,omitempty"`
	// Default is what the page fills in and an unanswered question sends.
	Default   []string `json:"default,omitempty"`
	MaxLength int      `json:"maxLength,omitempty"`
	// Accept and MaxBytes limit a file field: extensions such as ".jpg" or
	// media types, and the size.
	Accept   []string `json:"accept,omitempty"`
	MaxBytes int64    `json:"maxBytes,omitempty"`
	Help     string   `json:"help,omitempty"`
	Section  string   `json:"section,omitempty"`
}

// WebCapabilityRequestOption is one choice of a select, radio or checkbox field.
type WebCapabilityRequestOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// WebCapabilityRequestIssue is a problem with an answer or with the request.
type WebCapabilityRequestIssue struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// WebCapabilityRequestResult is the verdict of one capability request.
type WebCapabilityRequestResult struct {
	Form string `json:"form"`
	// Outcome is ready (dry run), sent, changed, invalid, rejected or unknown.
	Outcome  string                      `json:"outcome"`
	Message  string                      `json:"message"`
	TeamID   string                      `json:"teamId,omitempty"`
	Errors   []WebCapabilityRequestIssue `json:"errors,omitempty"`
	Warnings []WebCapabilityRequestIssue `json:"warnings,omitempty"`
	// Page is the current form when it changed.
	Page *WebCapabilityRequestForm `json:"page,omitempty"`
}

// webCapabilityRequestFormTables writes everything --confirm accepts. The long
// text goes below the tables, which would pad every row to its width.
func webCapabilityRequestFormTables(w io.Writer, form *WebCapabilityRequestForm, render func([]string, [][]string)) error {
	details := [][]string{{"Form", form.Form}, {"Title", form.Title}, {"URL", form.URL}, {"Version", form.Version}}
	if form.SubmitLabel != "" {
		details = append(details, []string{"Submit button", form.SubmitLabel})
	}
	if form.Unsupported != "" {
		details = append(details, []string{"Unsupported", form.Unsupported})
	}
	render([]string{"Item", "Value"}, details)

	var help []string
	if len(form.Fields) > 0 {
		rows := make([][]string, 0, len(form.Fields))
		for _, field := range form.Fields {
			options := make([]string, 0, len(field.Options))
			for _, option := range field.Options {
				if option.Label == option.Value || option.Label == field.Label {
					options = append(options, option.Value)
				} else {
					options = append(options, fmt.Sprintf("%s (%s)", option.Value, option.Label))
				}
			}
			limits := slices.Clone(field.Accept)
			if field.MaxLength > 0 {
				limits = append(limits, fmt.Sprintf("%d characters", field.MaxLength))
			}
			if field.MaxBytes > 0 {
				limits = append(limits, fmt.Sprintf("%d bytes", field.MaxBytes))
			}
			if field.Multiple {
				limits = append(limits, "several answers")
			}
			rows = append(rows, []string{
				field.Name, field.Label, field.Type,
				fmt.Sprintf("%t", field.Required), fmt.Sprintf("%t", field.Conditional),
				strings.Join(options, ", "), strings.Join(field.Default, ", "), strings.Join(limits, ", "),
			})
			if field.Help != "" {
				help = append(help, field.Name+": "+strings.ReplaceAll(field.Help, "\n", " "))
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		render([]string{"Name", "Label", "Type", "Required", "Conditional", "Options", "Default", "Limits"}, rows)
	}
	for _, part := range []struct {
		title string
		texts []string
	}{{"Help", help}, {"Text and terms", form.Text}} {
		if len(part.texts) == 0 {
			continue
		}
		for _, text := range append([]string{part.title + ":"}, part.texts...) {
			if _, err := fmt.Fprintf(w, "\n%s\n", SanitizeTerminalText(text)); err != nil {
				return err
			}
		}
	}
	return nil
}

func webCapabilityRequestResultRows(result *WebCapabilityRequestResult) ([]string, [][]string) {
	headers := []string{"Form", "Outcome", "Field", "Message"}
	if result == nil {
		return headers, nil
	}
	rows := [][]string{{result.Form, result.Outcome, "", result.Message}}
	for _, issue := range append(append([]WebCapabilityRequestIssue{}, result.Errors...), result.Warnings...) {
		rows = append(rows, []string{result.Form, result.Outcome, issue.Field, issue.Message})
	}
	return headers, rows
}
