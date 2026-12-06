package shared

import (
	"errors"
	"flag"
	"io"
	"strings"
	"testing"
)

func TestAskPrompt(t *testing.T) {
	selection := &PromptSelect{
		Message: "Platform:",
		Default: "IOS",
		Options: []string{"IOS", "MAC_OS"},
	}
	tests := []struct {
		name      string
		prompt    any
		input     string
		validator PromptValidator
		want      string
		wantErr   error
		shown     []string
		hidden    string
	}{
		{
			name: "input default", prompt: &PromptInput{Message: "Locale:", Help: "Primary language", Default: "en-US"},
			input: "\n", want: "en-US", shown: []string{"Primary language", "Locale: [en-US]"},
		},
		{
			name: "input retries", prompt: &PromptInput{Message: "App name:"},
			input: "\nMy App\n", validator: PromptRequired, want: "My App",
			shown: []string{"App name:", "value is required", "App name:"},
		},
		{
			name: "input EOF", prompt: &PromptInput{Message: "Locale:", Default: "en-US"},
			input: "", wantErr: io.EOF,
		},
		{
			name: "input interrupt", prompt: &PromptInput{Message: "App name:"},
			input: "unfinished\x03", wantErr: io.EOF,
		},
		{
			name: "password preserves spaces without echo", prompt: &PromptPassword{Message: "Password:"},
			input: "  my-password  \n", validator: PromptRequired, want: "  my-password  ", hidden: "my-password",
		},
		{
			name: "password retries empty and accepts whitespace", prompt: &PromptPassword{Message: "Password:"},
			input: "\n   \n", validator: PromptRequired, want: "   ",
			shown: []string{"Password:", "value is required", "Password:"},
		},
		{
			name: "password interrupt", prompt: &PromptPassword{Message: "Password:"},
			input: "unfinished\x03", wantErr: io.EOF, hidden: "unfinished",
		},
		{
			name: "select default", prompt: selection, input: "\n", want: "IOS",
			shown: []string{"1) IOS [default]", "2) MAC_OS", "Platform:"},
		},
		{name: "select index", prompt: selection, input: "2\n", want: "MAC_OS"},
		{name: "select name", prompt: selection, input: "mac_os\n", want: "MAC_OS"},
		{
			name: "select retries", prompt: selection, input: "3\nIOS\n", want: "IOS",
			shown: []string{"Platform:", "choose an option by number or name", "Platform:"},
		},
		{
			name: "input filters U+FFFD and invalid UTF-8 without wedging", prompt: &PromptInput{Message: "App name:"},
			input: "bad\uFFFD\xffapp\n", want: "badapp",
		},
		{
			name: "invalid UTF-8 before interrupt still interrupts", prompt: &PromptInput{Message: "App name:"},
			input: "\uFFFD\xff\x03", wantErr: io.EOF,
		},
		{name: "select EOF key", prompt: selection, input: "\x04", wantErr: io.EOF},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer := "unchanged"
			var output strings.Builder
			err := askPrompt(strings.NewReader(tt.input), &output, tt.prompt, &answer, tt.validator)
			if errors.Is(err, flag.ErrHelp) || !errors.Is(err, tt.wantErr) {
				t.Fatalf("askPrompt error = %v, want %v", err, tt.wantErr)
			}
			want := tt.want
			if tt.wantErr != nil {
				want = "unchanged"
			}
			if answer != want {
				t.Errorf("answer = %q, want %q", answer, want)
			}
			rendered := output.String()
			if tt.hidden != "" && strings.Contains(rendered, tt.hidden) {
				t.Error("prompt output exposed the password")
			}
			for _, fragment := range tt.shown {
				_, remaining, found := strings.Cut(rendered, fragment)
				if !found {
					t.Fatalf("missing %q in remaining output %q", fragment, rendered)
				}
				rendered = remaining
			}
		})
	}
}

func TestAskOneRejectsInvalidInputsBeforeTerminal(t *testing.T) {
	var target string
	for _, tc := range []struct {
		name   string
		prompt any
		target *string
	}{
		{name: "nil target", prompt: &PromptInput{Message: "Name:"}, target: nil},
		{name: "typed nil input", prompt: (*PromptInput)(nil), target: &target},
		{name: "typed nil password", prompt: (*PromptPassword)(nil), target: &target},
		{name: "typed nil select", prompt: (*PromptSelect)(nil), target: &target},
		{name: "empty select options", prompt: &PromptSelect{Message: "Platform:"}, target: &target},
		{name: "unknown select default", prompt: &PromptSelect{Message: "Platform:", Default: "WATCH", Options: []string{"IOS"}}, target: &target},
		{name: "unsupported prompt type", prompt: "raw", target: &target},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := AskOne(tc.prompt, tc.target); err == nil {
				t.Fatalf("AskOne(%s) = nil, want error", tc.name)
			}
		})
	}
}
