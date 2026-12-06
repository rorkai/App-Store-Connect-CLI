package asc

import (
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

type renderErrorWriter struct {
	writer io.Writer
	err    error
}

func (w *renderErrorWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}

	written, err := w.writer.Write(data)
	if err != nil {
		w.err = err
		return written, err
	}
	if written != len(data) {
		w.err = io.ErrShortWrite
		return written, w.err
	}
	return written, nil
}

// RenderTable writes a bordered Unicode table to stdout.
// Headers preserve their original casing and are center-aligned.
// Data rows are left-aligned for readability.
func RenderTable(headers []string, rows [][]string) {
	RenderTableTo(os.Stdout, headers, rows)
}

// RenderTableTo is RenderTable writing to w.
func RenderTableTo(w io.Writer, headers []string, rows [][]string) {
	_ = WriteTableTo(w, headers, rows)
}

// WriteTable is RenderTable that reports stdout write failures.
func WriteTable(headers []string, rows [][]string) error {
	return WriteTableTo(os.Stdout, headers, rows)
}

// WriteTableTo is WriteTable writing to w.
func WriteTableTo(w io.Writer, headers []string, rows [][]string) error {
	return renderTable(w, headers, rows)
}

func renderTable(w io.Writer, headers []string, rows [][]string) error {
	return writeHumanTable(w, headers, rows, false)
}

// RenderMarkdown writes a Markdown-formatted table to stdout.
// Headers preserve their original casing. Data rows are left-aligned.
// Backslashes and pipe characters in cell values are escaped.
func RenderMarkdown(headers []string, rows [][]string) {
	RenderMarkdownTo(os.Stdout, headers, rows)
}

// RenderMarkdownTo is RenderMarkdown writing to w.
func RenderMarkdownTo(w io.Writer, headers []string, rows [][]string) {
	_ = WriteMarkdownTo(w, headers, rows)
}

// WriteMarkdown is RenderMarkdown that reports stdout write failures.
func WriteMarkdown(headers []string, rows [][]string) error {
	return WriteMarkdownTo(os.Stdout, headers, rows)
}

// WriteMarkdownTo is WriteMarkdown writing to w.
func WriteMarkdownTo(w io.Writer, headers []string, rows [][]string) error {
	return renderMarkdown(w, headers, rows)
}

func renderMarkdown(w io.Writer, headers []string, rows [][]string) error {
	return writeHumanTable(w, headers, rows, true)
}

type humanTableCell struct {
	text  string
	width int
}

func writeHumanTable(w io.Writer, headers []string, rows [][]string, markdown bool) error {
	if len(headers) == 0 && len(rows) == 0 {
		return nil
	}

	numCols, numCells := len(headers), len(headers)
	for _, row := range rows {
		numCols = max(numCols, len(row))
		numCells += len(row)
	}
	widths := make([]int, numCols)
	if markdown {
		for col := range widths {
			widths[col] = 1 // The separator needs room for a colon and two dashes.
		}
	}

	cells := make([]humanTableCell, 0, numCells)
	prepare := func(row []string) {
		for col, value := range row {
			value = SanitizeTerminalText(value)
			if markdown {
				value = escapeMarkdownTableCell(value)
			}
			value = strings.TrimSpace(value)
			cellWidth := tableDisplayWidth(value)
			widths[col] = max(widths[col], cellWidth)
			cells = append(cells, humanTableCell{text: value, width: cellWidth})
		}
	}
	prepare(headers)
	for _, row := range rows {
		prepare(row)
	}

	output := &renderErrorWriter{writer: w}
	var line []byte
	writeLine := func() {
		line = append(line, '\n')
		_, _ = output.Write(line)
		line = line[:0]
	}
	vertical := "│"
	if markdown {
		vertical = "|"
	} else {
		line = appendTableBorder(line, widths, "┌", "┬", "┐")
		writeLine()
	}
	if len(headers) > 0 {
		line = appendTableRow(line, widths, cells[:len(headers)], vertical, !markdown)
		writeLine()
		cells = cells[len(headers):]
		if markdown {
			for _, colWidth := range widths {
				line = append(line, '|', ':')
				for range colWidth + 1 {
					line = append(line, '-')
				}
			}
			line = append(line, '|')
			writeLine()
		} else if len(rows) > 0 {
			line = appendTableBorder(line, widths, "├", "┼", "┤")
			writeLine()
		}
	}
	for _, row := range rows {
		if output.err != nil {
			return output.err
		}
		line = appendTableRow(line, widths, cells[:len(row)], vertical, false)
		writeLine()
		cells = cells[len(row):]
	}
	if !markdown && output.err == nil {
		line = appendTableBorder(line, widths, "└", "┴", "┘")
		writeLine()
	}
	return output.err
}

func appendTableBorder(line []byte, widths []int, left, middle, right string) []byte {
	line = append(line, left...)
	for col, colWidth := range widths {
		if col > 0 {
			line = append(line, middle...)
		}
		for range colWidth + 2 {
			line = append(line, "─"...)
		}
	}
	return append(line, right...)
}

func appendTableRow(line []byte, widths []int, cells []humanTableCell, vertical string, center bool) []byte {
	for col, colWidth := range widths {
		var cell humanTableCell
		if col < len(cells) {
			cell = cells[col]
		}
		extra := colWidth - cell.width
		left := 0
		if center {
			left = extra / 2
		}
		line = append(line, vertical...)
		for range left + 1 {
			line = append(line, ' ')
		}
		line = append(line, cell.text...)
		for range extra - left + 1 {
			line = append(line, ' ')
		}
	}
	if len(widths) == 0 {
		line = append(line, vertical...)
	}
	return append(line, vertical...)
}

func tableDisplayWidth(value string) int {
	ascii := 0
	for ascii < len(value) && value[ascii] >= 0x20 && value[ascii] <= 0x7e {
		ascii++
	}
	if ascii == len(value) {
		return ascii
	}
	// The last ASCII rune can be the base of a keycap or variation sequence.
	total := max(0, ascii-1)
	value = value[total:]
	var emojiWidth int
	var joined, regional bool
	for value != "" {
		r, size := utf8.DecodeRuneInString(value)
		if r == 0x1F3F4 {
			if tagLen, ok := validEmojiTagSequenceLen(value); ok {
				size = tagLen
			}
		}
		value = value[size:]

		switch {
		case r == 0x200D:
			joined = emojiWidth > 0 && !joined
			regional = false
			continue
		case r >= 0x1F1E6 && r <= 0x1F1FF:
			// Adjacent regional indicators form pairs, each two cells wide.
			if !regional {
				total += 2
			}
			regional = !regional
			emojiWidth, joined = 0, false
			continue
		case r >= 0x1F3FB && r <= 0x1F3FF && emojiWidth > 0 && !joined:
			continue
		}
		regional = false

		switch {
		case r >= 0x1160 && r <= 0x11FF, r >= 0xD7B0 && r <= 0xD7FF,
			unicode.Is(unicode.Mn, r), unicode.Is(unicode.Me, r), unicode.Is(unicode.Cf, r):
			joined = false
			continue
		}

		cellWidth := 1
		emoji := false
		if r >= utf8.RuneSelf {
			kind := width.LookupRune(r).Kind()
			emoji = r >= 0x1F300 && r <= 0x1FAFF
			if emoji || kind == width.EastAsianWide || kind == width.EastAsianFullwidth {
				cellWidth = 2
			}
			// Text-default symbols can participate in emoji ZWJ sequences.
			emoji = emoji || r >= 0x2600 && r <= 0x27BF
		}
		if rest, ok := strings.CutPrefix(value, "\uFE0F"); ok {
			value = rest
			cellWidth, emoji = 2, true
		}
		if joined && emoji {
			total += max(0, cellWidth-emojiWidth)
			emojiWidth = max(emojiWidth, cellWidth)
		} else {
			total += cellWidth
			emojiWidth = 0
			if emoji {
				emojiWidth = cellWidth
			}
		}
		joined = false
	}
	return total
}

func escapeMarkdownTableCell(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), "|", `\|`)
}
