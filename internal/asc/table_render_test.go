package asc

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing"
)

func TestHumanRenderersSanitizeEveryHeaderAndCell(t *testing.T) {
	renderers := []struct {
		name   string
		render func([]string, [][]string)
	}{
		{name: "table", render: RenderTable},
		{name: "markdown", render: RenderMarkdown},
	}

	for _, renderer := range renderers {
		t.Run(renderer.name, func(t *testing.T) {
			output := captureStdout(t, func() error {
				renderer.render(
					[]string{"unsafe\x1b]0;title\x07header"},
					[][]string{{"one\u2028two", "bad\xc2byte", "bidi\u202etext"}},
				)
				return nil
			})

			for _, unsafe := range []string{"\x1b", "\u2028", "\u202e", "\xc2"} {
				if strings.Contains(output, unsafe) {
					t.Fatalf("%s output still contains unsafe source bytes %q: %q", renderer.name, unsafe, output)
				}
			}
			for _, want := range []string{"unsafe]0;titleheader", "one two", "bad�byte", "biditext"} {
				if !strings.Contains(output, want) {
					t.Fatalf("%s output = %q, want sanitized value %q", renderer.name, output, want)
				}
			}
		})
	}
}

func TestCentralHumanSanitizationDoesNotChangeJSON(t *testing.T) {
	value := struct {
		Text string `json:"text"`
	}{Text: "raw\x1b\u202e\u2028value"}

	output := captureStdout(t, func() error {
		return PrintJSON(value)
	})

	var decoded struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(output), &decoded); err != nil {
		t.Fatalf("decode JSON output: %v", err)
	}
	if decoded.Text != value.Text {
		t.Fatalf("JSON text = %q, want exact original %q", decoded.Text, value.Text)
	}
}

func TestRenderMarkdownEscapesPipeCells(t *testing.T) {
	output := captureStdout(t, func() error {
		RenderMarkdown(
			[]string{"App|Name"},
			[][]string{{"one|two"}, {`a\|b`}},
		)
		return nil
	})
	if !strings.Contains(output, `App\|Name`) || !strings.Contains(output, `one\|two`) || !strings.Contains(output, `a\\\|b`) {
		t.Fatalf("expected escaped pipes in markdown table, got %q", output)
	}
}

func TestHumanTableLayout(t *testing.T) {
	t.Setenv("RUNEWIDTH_EASTASIAN", "0")

	tests := []struct {
		name     string
		headers  []string
		rows     [][]string
		table    string
		markdown string
	}{
		{name: "empty"},
		{
			name: "zero-column rows",
			rows: [][]string{nil, {}},
			table: "┌┐\n" +
				"└┘\n",
		},
		{
			name:    "empty cells and skipped empty row",
			headers: []string{""},
			rows:    [][]string{{""}, nil, {"x", ""}},
			table: "┌───┬──┐\n" +
				"│   │  │\n" +
				"├───┼──┤\n" +
				"│   │  │\n" +
				"│ x │  │\n" +
				"└───┴──┘\n",
			markdown: "|   |   |\n" +
				"|:--|:--|\n" +
				"|   |   |\n" +
				"| x |   |\n",
		},
		{
			name:    "headers only with spaces, tab and NBSP",
			headers: []string{" Name\t", "\u00a0", ""},
			table: "┌────────┬───┬──┐\n" +
				"│  Name  │ \u00a0 │  │\n" +
				"└────────┴───┴──┘\n",
			markdown: "|  Name  | \u00a0 |   |\n" +
				"|:-------|:--|:--|\n",
		},
		{
			name:    "header and a zero-column row",
			headers: []string{"Name"},
			rows:    [][]string{nil},
			table: "┌──────┐\n" +
				"│ Name │\n" +
				"├──────┤\n" +
				"└──────┘\n",
			markdown: "| Name |\n" +
				"|:-----|\n",
		},
		{
			name: "rows only",
			rows: [][]string{{"中", " x "}, {"a"}},
			table: "┌────┬─────┐\n" +
				"│ 中 │  x  │\n" +
				"│ a  │     │\n" +
				"└────┴─────┘\n",
			markdown: "| 中 |  x  |\n" +
				"| a  |     |\n",
		},
		{
			name:    "uneven rows, odd header centering and Markdown escapes",
			headers: []string{" A "},
			rows:    [][]string{{" 1234 ", ` |\ `}, {"e\u0301"}},
			table: "┌────────┬──────┐\n" +
				"│   A    │      │\n" +
				"├────────┼──────┤\n" +
				"│  1234  │  |\\  │\n" +
				"│ e\u0301      │      │\n" +
				"└────────┴──────┘\n",
			markdown: "|  A     |        |\n" +
				"|:-------|:-------|\n" +
				"|  1234  |  \\|\\\\  |\n" +
				"| e\u0301      |        |\n",
		},
		{
			name:    "leading and trailing whitespace in cells and headers",
			headers: []string{" Name ", "\u00a0NBSP\u00a0", "Tab\t Header", " "},
			rows: [][]string{
				{"  padded  ", " leading", "trailing ", ""},
				{"\t", "\u00a0", "a\tb", "   "},
				{" left", "right ", "in\u00a0side"},
				{" ", "\u00a0 both \u00a0", ` |\ `},
			},
			table: "┌────────────┬──────────┬─────────────┬─────┐\n" +
				"│    Name    │  \u00a0NBSP\u00a0  │ Tab  Header │     │\n" +
				"├────────────┼──────────┼─────────────┼─────┤\n" +
				"│   padded   │  leading │ trailing    │     │\n" +
				"│            │ \u00a0        │ a b         │     │\n" +
				"│  left      │ right    │ in\u00a0side     │     │\n" +
				"│            │ \u00a0 both \u00a0 │  |\\         │     │\n" +
				"└────────────┴──────────┴─────────────┴─────┘\n",
			markdown: "|  Name      | \u00a0NBSP\u00a0   | Tab  Header |     |\n" +
				"|:-----------|:---------|:------------|:----|\n" +
				"|   padded   |  leading | trailing    |     |\n" +
				"|            | \u00a0        | a b         |     |\n" +
				"|  left      | right    | in\u00a0side     |     |\n" +
				"|            | \u00a0 both \u00a0 |  \\|\\\\       |     |\n",
		},
		{
			name:    "CJK and emoji sequences",
			headers: []string{"全", "👩🏽‍💻", "🇺🇸", "가", "❤️", rgiEmojiTagSequences[0]},
			rows:    [][]string{{"xy", "xy", "xy", "xy", "xy", "xy"}, {"日本語アプリ", "🚀"}},
			table: "┌──────────────┬────────┬────┬─────┬────┬────┐\n" +
				"│      全      │ 👩🏽‍💻 │ 🇺🇸 │ 가 │ ❤️  │ " + rgiEmojiTagSequences[0] + " │\n" +
				"├──────────────┼────────┼────┼─────┼────┼────┤\n" +
				"│ xy           │ xy     │ xy │ xy  │ xy │ xy │\n" +
				"│ 日本語アプリ │ 🚀     │    │     │    │    │\n" +
				"└──────────────┴────────┴────┴─────┴────┴────┘\n",
			markdown: "| 全           | 👩🏽‍💻 | 🇺🇸 | 가 | ❤️  | " + rgiEmojiTagSequences[0] + " |\n" +
				"|:-------------|:-------|:---|:----|:---|:---|\n" +
				"| xy           | xy     | xy | xy  | xy | xy |\n" +
				"| 日本語アプリ | 🚀     |    |     |    |    |\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			formats := []struct {
				name  string
				write func(io.Writer, []string, [][]string) error
				want  string
			}{
				{"table", WriteTableTo, tt.table},
				{"markdown", WriteMarkdownTo, tt.markdown},
			}
			for _, format := range formats {
				t.Run(format.name, func(t *testing.T) {
					var got strings.Builder
					if err := format.write(&got, tt.headers, tt.rows); err != nil {
						t.Fatal(err)
					}
					if got.String() != format.want {
						t.Errorf("output = %q, want %q", got.String(), format.want)
					}
				})
			}
		})
	}
}

func TestHumanTableEastAsianWidths(t *testing.T) {
	for _, name := range []string{
		"TERM_PROGRAM", "TERM_PROGRAM_WSL", "WT_PROFILE_ID", "ConEmuANSI", "VTE_VERSION", "ALACRITTY_LOG",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("LC_ALL", "ja_JP.UTF-8")

	tests := []struct {
		name, terminal, override string
		table, markdown          string
	}{
		{
			name: "legacy terminal with CJK locale", terminal: "dumb",
			table:    "┌──┬──┐\n│ A  │ B  │\n├──┼──┤\n│ Ω │ ─ │\n│ x  │ y  │\n└──┴──┘\n",
			markdown: "| A  | B  |\n|:---|:---|\n| Ω | ─ |\n| x  | y  |\n",
		},
		{
			name: "modern terminal with explicit override", terminal: "xterm-kitty", override: "1",
			table:    "┌────┬───┐\n│ A  │ B │\n├────┼───┤\n│ Ω │ ─ │\n│ x  │ y │\n└────┴───┘\n",
			markdown: "| A  | B |\n|:---|:--|\n| Ω | ─ |\n| x  | y |\n",
		},
	}

	headers := []string{"A", "B"}
	rows := [][]string{{"Ω", "─"}, {"x", "y"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TERM", tt.terminal)
			t.Setenv("RUNEWIDTH_EASTASIAN", tt.override)
			var out strings.Builder
			if err := WriteTableTo(&out, headers, rows); err != nil {
				t.Fatal(err)
			}
			if out.String() != tt.table {
				t.Errorf("table output = %q, want %q", out.String(), tt.table)
			}
			out.Reset()
			if err := WriteMarkdownTo(&out, headers, rows); err != nil {
				t.Fatal(err)
			}
			if out.String() != tt.markdown {
				t.Errorf("markdown output = %q, want %q", out.String(), tt.markdown)
			}
		})
	}
}

func BenchmarkRenderTable(b *testing.B) {
	benchmarkHumanTable(b, WriteTableTo)
}

func BenchmarkRenderMarkdown(b *testing.B) {
	benchmarkHumanTable(b, WriteMarkdownTo)
}

func benchmarkHumanTable(b *testing.B, write func(io.Writer, []string, [][]string) error) {
	headers := []string{"ID", "App Name", "Platform", "Version"}
	rows := make([][]string, 1000)
	for i := range rows {
		rows[i] = []string{strconv.Itoa(i), `App | 東京`, "iOS", "1.0.0"}
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := write(io.Discard, headers, rows); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPrintMarkdownSeparatesTables(t *testing.T) {
	var output bytes.Buffer
	err := PrintMarkdownTo(&output, &AppScreenshotUploadResult{
		SetID:   "set-1",
		Results: []AssetUploadResultItem{{FileName: "home.png", AssetID: "shot-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Without a blank line, Markdown reads the second table as rows of the first.
	if tables := strings.Split(output.String(), "\n\n"); len(tables) != 2 || !strings.HasPrefix(tables[1], "|") {
		t.Fatalf("want two tables separated by one blank line, got:\n%s", &output)
	}
}
