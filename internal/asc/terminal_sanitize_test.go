package asc

import "testing"

func TestSanitizeTerminalTextRemovesInterpretedSequences(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "plain text is unchanged",
			input: "screenshot-6.5-inch.png",
			want:  "screenshot-6.5-inch.png",
		},
		{
			name:  "escape introducer",
			input: "before\x1b[31mafter",
			want:  "before[31mafter",
		},
		{
			name:  "osc window title with bell terminator",
			input: "shot\x1b]0;pwned\x07.png",
			want:  "shot]0;pwned.png",
		},
		{
			name:  "c1 control sequence introducer",
			input: "state\u009b2Kdone",
			want:  "state2Kdone",
		},
		{
			name:  "c1 operating system command",
			input: "state\u009d0;pwned\u009cdone",
			want:  "state0;pwneddone",
		},
		{
			name:  "carriage return and del",
			input: "visible\rhidden\u007f",
			want:  "visible hidden",
		},
		{
			name:  "bidi override",
			input: "gpj.\u202egnp.exe",
			want:  "gpj.gnp.exe",
		},
		{
			name:  "bidi isolates",
			input: "a\u2066b\u2067c\u2068d\u2069e",
			want:  "abcde",
		},
		{
			name:  "bidi marks",
			input: "a\u200eb\u200fc",
			want:  "abc",
		},
		{
			name:  "arabic letter mark",
			input: "total\u061c123",
			want:  "total123",
		},
		{
			name:  "unicode line and paragraph separators",
			input: "row one\u0085row two\u2028row three\u2029row four",
			want:  "row one row two row three row four",
		},
		{
			name:  "raw single-byte c1 controls in invalid utf-8",
			input: "state\x9b2K\x9d0;pwned",
			want:  "state�2K�0;pwned",
		},
		{
			name:  "invalid utf-8 continuation byte",
			input: "name\xc2suffix",
			want:  "name�suffix",
		},
		{
			name:  "newline and tab",
			input: "line one\nline\ttwo",
			want:  "line one line two",
		},
		{
			name:  "non-latin text is preserved",
			input: "スクリーンショット.png",
			want:  "スクリーンショット.png",
		},
		{
			name:  "standalone unicode tag smuggling stripped",
			input: "Review\U000E0001\U000E0049\U000E0047\U000E004E\U000E007Fok",
			want:  "Reviewok",
		},
		{
			name:  "unterminated emoji black flag tag stripped",
			input: "Flag \U0001F3F4\U000E0067\U000E0062test",
			want:  "Flag \U0001F3F4test",
		},
		{
			name:  "hidden ASCII in black flag tag sequence stripped",
			input: "Flag \U0001F3F4\U000E0049\U000E0047\U000E004E\U000E004F\U000E0052\U000E0045\U000E007Fok",
			want:  "Flag \U0001F3F4ok",
		},
		{
			name:  "subdivision flag emoji sequences preserved",
			input: "England \U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F Scotland \U0001F3F4\U000E0067\U000E0062\U000E0073\U000E0063\U000E0074\U000E007F",
			want:  "England \U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F Scotland \U0001F3F4\U000E0067\U000E0062\U000E0073\U000E0063\U000E0074\U000E007F",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeTerminalText(tc.input)
			if got != tc.want {
				t.Fatalf("SanitizeTerminalText(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if HasInterpretedTerminalSequence(got) {
				t.Fatalf("SanitizeTerminalText(%q) left interpreted sequences in %q", tc.input, got)
			}
		})
	}
}

func TestSanitizeTerminalTextPreservingNewlines(t *testing.T) {
	input := "Error line 1\x1b[31m\nHint:\U000E0001 check \u202efoo\tbar"
	want := "Error line 1[31m\nHint: check foo bar"
	if got := SanitizeTerminalTextPreservingNewlines(input); got != want {
		t.Fatalf("SanitizeTerminalTextPreservingNewlines() = %q, want %q", got, want)
	}
}

func TestHasInterpretedTerminalSequenceDetectsControls(t *testing.T) {
	unsafe := []string{"\x1b[0m", "\u0085", "\u009b0m", "\u202e", "\u2069", "\u061c", "\u2028", "\u2029", "\x7f", "\r", "\n", "\x9b", "\x9d", "\U000E0001", "\U0001F3F4\U000E0041\U000E007F"}
	for _, value := range unsafe {
		if !HasInterpretedTerminalSequence(value) {
			t.Fatalf("HasInterpretedTerminalSequence(%q) = false, want true", value)
		}
	}

	safe := []string{"", "plain", "6.5-inch", "スクリーンショット", "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"}
	for _, value := range safe {
		if HasInterpretedTerminalSequence(value) {
			t.Fatalf("HasInterpretedTerminalSequence(%q) = true, want false", value)
		}
	}
}
