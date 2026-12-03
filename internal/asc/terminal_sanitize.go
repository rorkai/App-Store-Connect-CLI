package asc

import (
	"strings"
	"unicode/utf8"
)

// SanitizeTerminalText removes characters that a terminal, pager, or CI log
// viewer interprets instead of displaying. Structured output (JSON) keeps the
// original values; only human-facing table, Markdown, stdout, and stderr text
// is sanitized.
//
// Removed or replaced characters:
//   - C0 controls (U+0000-U+001F) and DEL (U+007F), which include the ESC
//     introducer used by CSI/OSC sequences as well as BEL, CR, LF, and TAB
//   - C1 controls (U+0080-U+009F), which include the single-byte CSI (U+009B)
//     and OSC (U+009D) forms
//   - Bidirectional marks, embeddings, overrides, and isolates (U+061C, U+200E,
//     U+200F, U+202A-U+202E, U+2066-U+2069), which can visually reorder a
//     rendered cell
//   - Unicode line and paragraph separators (U+2028, U+2029), which
//     browser-backed log and Markdown viewers render as mandatory breaks
//   - Invisible Unicode Tag characters (U+E0000-U+E007F), except valid emoji
//     subdivision flag tag sequences anchored by U+1F3F4 and terminated by U+E007F
//
// Line breaks, tabs, and Unicode separators are replaced with ordinary spaces
// so a single value cannot forge extra rows or columns without concatenating
// the text on either side.
//
// Invalid UTF-8 bytes are replaced with U+FFFD. This preserves the fact that
// text was separated at that byte boundary while ensuring a raw 0x9B or 0x9D
// cannot act as a single-byte CSI or OSC introducer.
func SanitizeTerminalText(input string) string {
	return sanitizeTerminalText(input, false)
}

// SanitizeTerminalTextPreservingNewlines sanitizes terminal-interpreted control
// sequences, bidi overrides, and standalone Unicode Tag smuggling runes while
// preserving ASCII '\n' line breaks for multi-line diagnostics.
func SanitizeTerminalTextPreservingNewlines(input string) string {
	return sanitizeTerminalText(input, true)
}

func sanitizeTerminalText(input string, preserveNewlines bool) string {
	if input == "" || !hasInterpretedTerminalSequence(input, preserveNewlines) {
		return input
	}

	var b strings.Builder
	b.Grow(len(input))
	for i := 0; i < len(input); {
		r, size := utf8.DecodeRuneInString(input[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i += size
			continue
		}
		if r == 0x1F3F4 {
			if seqLen, ok := validEmojiTagSequenceLen(input[i:]); ok {
				b.WriteString(input[i : i+seqLen])
				i += seqLen
				continue
			}
		}
		if preserveNewlines && r == '\n' {
			b.WriteByte('\n')
			i += size
			continue
		}
		if isTerminalTextSeparator(r) {
			b.WriteByte(' ')
			i += size
			continue
		}
		if isInterpretedTerminalRune(r) {
			i += size
			continue
		}
		b.WriteString(input[i : i+size])
		i += size
	}
	return b.String()
}

// HasInterpretedTerminalSequence reports whether input contains any character
// that SanitizeTerminalText removes.
func HasInterpretedTerminalSequence(input string) bool {
	return hasInterpretedTerminalSequence(input, false)
}

func hasInterpretedTerminalSequence(input string, preserveNewlines bool) bool {
	for i := 0; i < len(input); {
		r, size := utf8.DecodeRuneInString(input[i:])
		if r == utf8.RuneError && size == 1 {
			return true
		}
		if r == 0x1F3F4 {
			if seqLen, ok := validEmojiTagSequenceLen(input[i:]); ok {
				i += seqLen
				continue
			}
		}
		if (!preserveNewlines || r != '\n') && isInterpretedTerminalRune(r) {
			return true
		}
		i += size
	}
	return false
}

// rgiEmojiTagSequences are the only RGI emoji tag sequences: the England,
// Scotland and Wales flags. Any other tag run can hide text, so it is stripped.
var rgiEmojiTagSequences = []string{
	"\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F",
	"\U0001F3F4\U000E0067\U000E0062\U000E0073\U000E0063\U000E0074\U000E007F",
	"\U0001F3F4\U000E0067\U000E0062\U000E0077\U000E006C\U000E0073\U000E007F",
}

// validEmojiTagSequenceLen reports the byte length of the RGI emoji tag
// sequence that s starts with.
func validEmojiTagSequenceLen(s string) (int, bool) {
	for _, seq := range rgiEmojiTagSequences {
		if strings.HasPrefix(s, seq) {
			return len(seq), true
		}
	}
	return 0, false
}

func isTerminalTextSeparator(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', '\u0085', '\u2028', '\u2029':
		return true
	default:
		return false
	}
}

func isInterpretedTerminalRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x061c:
		return true
	case r == 0x200e, r == 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r == 0x2028, r == 0x2029:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r >= 0xE0000 && r <= 0xE007F:
		return true
	default:
		return false
	}
}
