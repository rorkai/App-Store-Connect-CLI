package asc

import (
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
	tests := []struct {
		name     string
		headers  []string
		rows     [][]string
		table    string
		markdown string
	}{
		{name: "empty"},
		{
			name:     "headers only",
			headers:  []string{" Name\t", "\u00a0"},
			table:    "┌──────┬──┐\n│ Name │  │\n└──────┴──┘\n",
			markdown: "| Name |   |\n|:-----|:--|\n",
		},
		{
			name:     "rows only",
			rows:     [][]string{{"中", " x "}, {"a"}},
			table:    "┌────┬───┐\n│ 中 │ x │\n│ a  │   │\n└────┴───┘\n",
			markdown: "| 中 | x |\n| a  |   |\n",
		},
		{
			name:     "uneven rows and odd header centering",
			headers:  []string{" A "},
			rows:     [][]string{{" 1234 ", ` |\ `}, {"e\u0301"}},
			table:    "┌──────┬────┐\n│  A   │    │\n├──────┼────┤\n│ 1234 │ |\\ │\n│ e\u0301    │    │\n└──────┴────┘\n",
			markdown: "| A    |      |\n|:-----|:-----|\n| 1234 | \\|\\\\ |\n| e\u0301    |      |\n",
		},
		{
			name:     "wide graphemes",
			rows:     [][]string{{"Ａ", "👩🏽‍💻", "🇺🇸", "가", "❤️", rgiEmojiTagSequences[0]}, {"xy", "xy", "xy", "xy", "xy", "xy"}},
			table:    "┌────┬────┬────┬────┬────┬────┐\n│ Ａ │ 👩🏽‍💻 │ 🇺🇸 │ 가 │ ❤️ │ " + rgiEmojiTagSequences[0] + " │\n│ xy │ xy │ xy │ xy │ xy │ xy │\n└────┴────┴────┴────┴────┴────┘\n",
			markdown: "| Ａ | 👩🏽‍💻 | 🇺🇸 | 가 | ❤️ | " + rgiEmojiTagSequences[0] + " |\n| xy | xy | xy | xy | xy | xy |\n",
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
