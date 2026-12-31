package asc

import (
	"bytes"
	"strings"
	"testing"
)

func TestWebCapabilityRequestResultTableNamesTheTeam(t *testing.T) {
	var out bytes.Buffer
	if err := PrintTableTo(&out, &WebCapabilityRequestResult{Form: "example", Outcome: "ready", TeamID: "TEAM123456"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "TEAM123456") {
		t.Errorf("table misses the team:\n%s", out.String())
	}
}

func TestWebCapabilityRequestFormTextOutputShowsWhatConfirmAccepts(t *testing.T) {
	form := WebCapabilityRequestForm{
		Form: "example", Version: "v1", Unsupported: "No button.", Text: []string{"These are the terms."},
	}
	withField := form
	withField.Fields = []WebCapabilityRequestField{{
		Name: "map", Label: "Map", Type: "file", Accept: []string{".jpg"}, MaxBytes: 2048, Help: "Show a route.",
		Options: []WebCapabilityRequestOption{{Value: "a", Label: "First"}}, Default: []string{"preset"},
	}}
	for _, test := range []struct {
		form *WebCapabilityRequestForm
		want []string
	}{
		{&form, []string{"v1", "No button.", "These are the terms."}},
		{&withField, []string{"v1", "These are the terms.", ".jpg, 2048 bytes", "map: Show a route.", "a (First)", "preset"}},
	} {
		for name, write := range map[string]func(*bytes.Buffer) error{
			"table":    func(out *bytes.Buffer) error { return PrintTableTo(out, test.form) },
			"markdown": func(out *bytes.Buffer) error { return PrintMarkdownTo(out, test.form) },
		} {
			var out bytes.Buffer
			if err := write(&out); err != nil {
				t.Fatal(err)
			}
			for _, want := range test.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("%s misses %q:\n%s", name, want, out.String())
				}
			}
		}
	}
}
