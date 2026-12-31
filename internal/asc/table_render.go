package asc

import (
	"cmp"
	"io"
	"os"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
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

// WriteTableTo is RenderTableTo that reports write failures.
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

// MarkdownTables returns a RenderMarkdownTo for several tables in a row. It
// writes a blank line before every table after the first, because Markdown
// reads tables without one as a single table.
func MarkdownTables() func(w io.Writer, headers []string, rows [][]string) {
	first := true
	return func(w io.Writer, headers []string, rows [][]string) {
		if !first {
			_, _ = io.WriteString(w, "\n")
		}
		first = false
		RenderMarkdownTo(w, headers, rows)
	}
}

// WriteMarkdownTo is RenderMarkdownTo that reports write failures.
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
	display := detectTableWidth()
	if os.Getenv("TERM_PROGRAM") == "Apple_Terminal" {
		display.joiner = 1 // Terminal.app draws each zero width joiner as a cell.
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
			cellWidth := display.measure(value)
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
		line = appendTableBorder(line, widths, display.border, "┌", "┬", "┐")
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
			line = appendTableBorder(line, widths, display.border, "├", "┼", "┤")
			writeLine()
		}
	}
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		if output.err != nil {
			return output.err
		}
		line = appendTableRow(line, widths, cells[:len(row)], vertical, false)
		writeLine()
		cells = cells[len(row):]
	}
	if !markdown && output.err == nil {
		line = appendTableBorder(line, widths, display.border, "└", "┴", "┘")
		writeLine()
	}
	return output.err
}

func appendTableBorder(line []byte, widths []int, borderWidth int, left, middle, right string) []byte {
	line = append(line, left...)
	for col, colWidth := range widths {
		if col > 0 {
			line = append(line, middle...)
		}
		for range (colWidth + 2) / borderWidth {
			line = append(line, "─"...)
		}
		if (colWidth+2)%borderWidth != 0 {
			line = append(line, ' ')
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
	return append(line, vertical...)
}

type tableWidth struct {
	options displaywidth.Options
	border  int
	joiner  int
}

// Measure each rune separately, as Terminal.app and Warp draw the parts of
// ZWJ and skin tone sequences side by side.
func (display tableWidth) measure(value string) int {
	total := 0
	for _, r := range value {
		switch {
		case r < utf8.RuneSelf:
			total++ // The sanitizer has already removed ASCII control characters.
		case display.border == 1 && r >= 0x2500 && r <= 0x257F:
			total++ // Modern terminals keep box drawing characters narrow.
		case r >= 0x1F1E6 && r <= 0x1F1FF:
			total++ // A flag's two regional indicators draw two cells together.
		case r == 0x200D:
			total += display.joiner
		default:
			total += display.options.Rune(r)
		}
	}
	return total
}

// Preserve the width override and locale fallback used by the original renderer.
func detectTableWidth() tableWidth {
	narrow := tableWidth{border: 1}
	wide := tableWidth{options: displaywidth.Options{EastAsianWidth: true}, border: 2}
	switch strings.ToLower(os.Getenv("RUNEWIDTH_EASTASIAN")) {
	case "0", "off", "false", "no":
		return narrow
	case "1", "on", "true", "yes":
		if modernTableTerminal() {
			narrow.options.EastAsianWidth = true
			return narrow
		}
		return wide
	}

	if modernTableTerminal() {
		return narrow
	}
	locale := strings.ToLower(cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_CTYPE"), os.Getenv("LANG")))
	if end := strings.IndexAny(locale, ".@"); end >= 0 {
		locale = locale[:end]
	}
	for _, prefix := range []string{"zh", "ja", "ko", "chi", "jpn"} {
		if strings.HasPrefix(locale, prefix) {
			return wide
		}
	}
	_, regions, _ := strings.Cut(locale, "_")
	for region := range strings.SplitSeq(regions, "_") {
		switch region {
		case "cn", "tw", "hk", "mo", "jp", "kr", "kp", "sg":
			return wide
		}
	}
	return narrow
}

func modernTableTerminal() bool {
	term := strings.ToLower(os.Getenv("TERM"))
	for _, name := range []string{term, strings.ToLower(os.Getenv("TERM_PROGRAM"))} {
		switch name {
		case "vscode", "visual studio code", "iterm.app", "iterm2",
			"windows terminal", "windowsterminal", "alacritty", "kitty", "hyper", "tabby",
			"terminus", "fluentterminal", "warp", "ghostty", "rio", "jetbrains-jediterm",
			"xterm-kitty", "xterm-ghostty", "wezterm":
			return true
		}
	}
	if runtime.GOOS == "windows" {
		if os.Getenv("WT_PROFILE_ID") != "" || os.Getenv("ConEmuANSI") == "ON" ||
			strings.Contains(term, "xterm") || strings.Contains(term, "vt") {
			return true
		}
	}
	return (strings.Contains(term, "xterm") && !strings.Contains(term, "xterm-mono")) ||
		strings.Contains(term, "screen") || strings.Contains(term, "tmux") ||
		cmp.Or(os.Getenv("TERM_PROGRAM_WSL"), os.Getenv("VTE_VERSION"), os.Getenv("ALACRITTY_LOG")) != ""
}

func escapeMarkdownTableCell(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), "|", `\|`)
}
