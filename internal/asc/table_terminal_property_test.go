package asc

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzSanitizeTerminalText(f *testing.F) {
	f.Add([]byte("plain text"))
	f.Add([]byte("\x1b[31mred\x1b[0m\x07\r\n\t"))
	f.Add([]byte{0x9b, '3', '1', 'm', 0x9d, 0xff, 0xfe})
	f.Add([]byte("abc\u202Edef\u2028ghi\u2029jkl"))
	f.Add([]byte("flag \U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F ok"))
	f.Add([]byte("hidden \U000E0061\U000E0062\U000E007F smuggle"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		input := string(raw)

		out := SanitizeTerminalText(input)
		if !utf8.ValidString(out) {
			t.Fatalf("SanitizeTerminalText produced invalid UTF-8: %q", out)
		}
		if SanitizeTerminalText(out) != out {
			t.Fatalf("SanitizeTerminalText not idempotent: first=%q second=%q", out, SanitizeTerminalText(out))
		}
		if HasInterpretedTerminalSequence(out) {
			t.Fatalf("SanitizeTerminalText left interpreted terminal sequence in %q", out)
		}

		outNL := SanitizeTerminalTextPreservingNewlines(input)
		if !utf8.ValidString(outNL) {
			t.Fatalf("SanitizeTerminalTextPreservingNewlines produced invalid UTF-8: %q", outNL)
		}
		if SanitizeTerminalTextPreservingNewlines(outNL) != outNL {
			t.Fatalf("SanitizeTerminalTextPreservingNewlines not idempotent: first=%q second=%q", outNL, SanitizeTerminalTextPreservingNewlines(outNL))
		}
		if hasInterpretedTerminalSequence(outNL, true) {
			t.Fatalf("SanitizeTerminalTextPreservingNewlines left interpreted terminal sequence in %q", outNL)
		}

		for _, rgi := range rgiEmojiTagSequences {
			withRGI := "a" + rgi + "b"
			if got := SanitizeTerminalText(withRGI); !strings.Contains(got, rgi) {
				t.Fatalf("SanitizeTerminalText stripped valid RGI flag sequence %q -> %q", withRGI, got)
			}
		}
	})
}

func FuzzWriteTableAndMarkdown(f *testing.F) {
	f.Add("ID", "Name", "1", "App | Test \\ \x1b[31mRed\x1b[0m", "2", "🇯🇵 👨‍👩‍👧‍👦 日本語")
	f.Add("", "", "a", "b", "c", "d")
	f.Add("Col1", "Col2", "x\\|", "y|z\\", "\u202Ertl", "plain")

	f.Fuzz(func(t *testing.T, h1, h2, r1c1, r1c2, r2c1, r2c2 string) {
		headers := []string{h1, h2}
		rows := [][]string{{r1c1, r1c2}, {r2c1, r2c2}, {r1c1}}

		var tableBuf bytes.Buffer
		if err := WriteTableTo(&tableBuf, headers, rows); err != nil {
			t.Fatalf("WriteTableTo error: %v", err)
		}
		tableText := tableBuf.String()
		if hasInterpretedTerminalSequence(tableText, true) {
			t.Fatalf("WriteTableTo emitted interpreted terminal sequence: %q", tableText)
		}

		display := detectTableWidth()
		lines := strings.Split(strings.TrimSuffix(tableText, "\n"), "\n")
		wantWidth := -1
		for idx, line := range lines {
			w := display.measure(line)
			if wantWidth < 0 {
				wantWidth = w
			} else if w != wantWidth {
				t.Fatalf("table row %d width=%d != header/border width=%d\nline: %q\nfull:\n%s", idx, w, wantWidth, line, tableText)
			}
		}

		var mdBuf bytes.Buffer
		if err := WriteMarkdownTo(&mdBuf, headers, rows); err != nil {
			t.Fatalf("WriteMarkdownTo error: %v", err)
		}
		mdText := mdBuf.String()
		if hasInterpretedTerminalSequence(mdText, true) {
			t.Fatalf("WriteMarkdownTo emitted interpreted terminal sequence: %q", mdText)
		}
		for idx, line := range strings.Split(strings.TrimSuffix(mdText, "\n"), "\n") {
			cols := countUnescapedMarkdownPipes(line)
			if cols != 3 {
				t.Fatalf("markdown row %d has %d unescaped pipes, want 3 (2 columns)\nline: %q", idx, cols, line)
			}
		}
	})
}

func countUnescapedMarkdownPipes(line string) int {
	count := 0
	escaped := false
	for i := 0; i < len(line); i++ {
		if escaped {
			escaped = false
			continue
		}
		if line[i] == '\\' {
			escaped = true
			continue
		}
		if line[i] == '|' {
			count++
		}
	}
	return count
}
