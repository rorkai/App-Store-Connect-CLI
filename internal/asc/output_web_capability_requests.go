package asc

import (
	"fmt"
	"strings"
)

// WebCapabilityRequestForm is one of Apple's request forms for a managed
// capability, reduced to what a person reads and answers. Account details and
// the form's CSRF token are never part of it.
type WebCapabilityRequestForm struct {
	Form  string `json:"form"`
	URL   string `json:"url"`
	Title string `json:"title"`
	// Version changes when the questions, their options or the page's text
	// change, so that answers are only sent to the form they were written for.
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
	MaxLength   int                          `json:"maxLength,omitempty"`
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

func webCapabilityRequestFormRows(form *WebCapabilityRequestForm) ([]string, [][]string) {
	headers := []string{"Name", "Label", "Type", "Required", "Conditional", "Options"}
	if form == nil {
		return headers, nil
	}
	rows := make([][]string, 0, len(form.Fields))
	for _, field := range form.Fields {
		values := make([]string, 0, len(field.Options))
		for _, option := range field.Options {
			values = append(values, option.Value)
		}
		rows = append(rows, []string{
			field.Name, field.Label, field.Type,
			fmt.Sprintf("%t", field.Required), fmt.Sprintf("%t", field.Conditional), strings.Join(values, ", "),
		})
	}
	return headers, rows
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
