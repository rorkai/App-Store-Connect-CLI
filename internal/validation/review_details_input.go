package validation

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// NANPNationalNumberDigits is the length of every North American Numbering
// Plan number after the +1 country code: a 3-digit area code and a 7-digit
// subscriber number.
const NANPNationalNumberDigits = 10

// ReviewNotesLength counts App Review notes in Unicode characters, not bytes,
// and counts a CRLF line break once. Both choices give the lower of the
// plausible counts, so a local check built on it never rejects notes that App
// Store Connect would accept under another counting rule; App Store Connect
// stays the authority for notes the CLI lets through.
func ReviewNotesLength(notes string) int {
	return utf8.RuneCountInString(notes) - strings.Count(notes, "\r\n")
}

// ReviewNotesOverLimit returns "" when notes fit LimitReviewNotes, and
// otherwise a message naming field, its length and how much to remove.
func ReviewNotesOverLimit(field, notes string) string {
	length := ReviewNotesLength(notes)
	if length <= LimitReviewNotes {
		return ""
	}
	over := length - LimitReviewNotes
	unit := "characters"
	if over == 1 {
		unit = "character"
	}
	return fmt.Sprintf("%s is %s characters; App Store review notes allow at most %s. Remove at least %s %s.",
		field, formatCount(length), formatCount(LimitReviewNotes), formatCount(over), unit)
}

// formatCount formats a non-negative count with thousands separators.
func formatCount(value int) string {
	digits := strconv.Itoa(value)
	var formatted strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			formatted.WriteByte(',')
		}
		formatted.WriteRune(digit)
	}
	return formatted.String()
}

// NANPNationalDigitCount returns the number of digits after the +1 country
// code when phone is written as "+1" followed only by digits and the common
// separators space, hyphen, dot, and parentheses. ok is false for any other
// value, including other country codes, numbers without a plus sign, and
// numbers with extension text, so callers leave those to App Store Connect.
func NANPNationalDigitCount(phone string) (count int, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(phone), "+")
	if !found {
		return 0, false
	}
	var digits strings.Builder
	for _, r := range rest {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return 0, false
		}
	}
	national, found := strings.CutPrefix(digits.String(), "1")
	if !found {
		return 0, false
	}
	return len(national), true
}

// LimitProductReviewNote is the review note limit on in-app purchases and
// subscriptions. Unlike App Review notes it counts UTF-8 bytes, and App Store
// Connect answers a longer note with a 500 instead of naming the limit.
const LimitProductReviewNote = 4000

// ProductReviewNoteOverLimit returns "" when note fits LimitProductReviewNote,
// and otherwise a message naming field, its size and how much to remove.
func ProductReviewNoteOverLimit(field, note string) string {
	over := len(note) - LimitProductReviewNote
	if over <= 0 {
		return ""
	}
	return fmt.Sprintf("%s is %d bytes, over the limit of %d for an in-app purchase or subscription; remove at least %d (accented letters, emoji and non-Latin text take 2 to 4 bytes each)", field, len(note), LimitProductReviewNote, over)
}
