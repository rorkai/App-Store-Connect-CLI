package workflow

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractDeclaredOutputs_PreservesJSONNumberForm(t *testing.T) {
	tests := []struct {
		name   string
		stdout string
		want   string
	}{
		{name: "integer", stdout: `{"v":42}`, want: "42"},
		{name: "zero", stdout: `{"v":0}`, want: "0"},
		{name: "negative integer", stdout: `{"v":-7}`, want: "-7"},
		{name: "fraction", stdout: `{"v":1.5}`, want: "1.5"},
		{name: "trailing zero fraction", stdout: `{"v":1.50}`, want: "1.50"},
		{name: "large integer beyond float64", stdout: `{"v":9007199254740993}`, want: "9007199254740993"},
		{name: "very small", stdout: `{"v":0.0000001}`, want: "0.0000001"},
		{name: "exponent", stdout: `{"v":1e21}`, want: "1e21"},
		{name: "build number", stdout: `{"v":142}`, want: "142"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outputs, err := extractDeclaredOutputs(map[string]string{"V": "$.v"}, []byte(tc.stdout))
			if err != nil {
				t.Fatalf("extractDeclaredOutputs: %v", err)
			}
			if outputs["V"] != tc.want {
				t.Fatalf("expected V=%q, got %q", tc.want, outputs["V"])
			}
		})
	}
}

func TestExtractDeclaredOutputs_PreservesNestedAndContainerNumbers(t *testing.T) {
	stdout := []byte(`{"nested":{"n":7},"list":[1,2.5,9007199254740993]}`)

	outputs, err := extractDeclaredOutputs(map[string]string{"N": "$.nested.n", "LIST": "$.list"}, stdout)
	if err != nil {
		t.Fatalf("extractDeclaredOutputs: %v", err)
	}
	if outputs["N"] != "7" {
		t.Fatalf("expected N=7, got %q", outputs["N"])
	}
	if outputs["LIST"] != "[1,2.5,9007199254740993]" {
		t.Fatalf("expected LIST to keep JSON number form, got %q", outputs["LIST"])
	}
}

func TestExtractDeclaredOutputs_RejectsTrailingData(t *testing.T) {
	tests := []struct {
		name    string
		stdout  string
		wantErr string
	}{
		{name: "text", stdout: `{"v":1} trailing`, wantErr: "parse command stdout as JSON"},
		{name: "closing brace", stdout: `{"v":1}}`, wantErr: "parse command stdout as JSON"},
		{name: "closing bracket", stdout: `{"v":1}]`, wantErr: "parse command stdout as JSON"},
		{name: "second top-level value", stdout: `{"v":1} {"extra":2}`, wantErr: "unexpected trailing top-level value"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := extractDeclaredOutputs(map[string]string{"V": "$.v"}, []byte(tc.stdout))
			if err == nil {
				t.Fatal("expected trailing data after the JSON value to be rejected")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestRun_NumericOutputInterpolatesUnchanged(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"release": {
				Steps: []Step{
					{
						Name: "resolve_next_build",
						Run:  `printf '{"nextBuildNumber":42}'`,
						Outputs: map[string]string{
							"BUILD_NUMBER": "$.nextBuildNumber",
						},
					},
					{
						Name: "archive",
						Run:  `echo CURRENT_PROJECT_VERSION=${steps.resolve_next_build.BUILD_NUMBER}`,
					},
				},
			},
		},
	}

	opts := runOpts("release")
	opts.WorkflowFile = filepath.Join(t.TempDir(), "workflow.json")
	opts.StateDir = filepath.Join(t.TempDir(), "runs")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := result.Outputs["resolve_next_build"]["BUILD_NUMBER"]; got != "42" {
		t.Fatalf("expected BUILD_NUMBER=42, got %q", got)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "CURRENT_PROJECT_VERSION=42\n") {
		t.Fatalf("expected interpolated command to receive 42, got %q", stdout)
	}
}

func TestInterpolateCommand_HardensShellContexts(t *testing.T) {
	outputs := map[string]map[string]string{
		"fetch": {
			"val":   "1; touch /tmp/pwn #",
			"sub":   "$(touch /tmp/pwn)",
			"q":     "a'b\"$HOME`id`",
			"break": "safe\nEOF\n$(touch /tmp/pwn)",
			"ver":   "1.2.3",
			"nl":    "x\ntouch /tmp/pwn",
			"of":    "OF\nid",
			"of2":   "OF",
			"dir":   "My Dir",
			"opt":   "-rf /tmp/x y",
			"semi":  "a;id",
		},
	}

	tests := []struct {
		name    string
		cmd     string
		want    string
		wantErr string
	}{
		{
			name: "apostrophe inside hash comment does not desync single quote state",
			cmd:  "# don't skip this\necho ${steps.fetch.val}",
			want: "# don't skip this\necho '1; touch /tmp/pwn #'",
		},
		{
			name: "double quote inside hash comment does not desync double quote state",
			cmd:  "# \"unmatched\necho ${steps.fetch.val}",
			want: "# \"unmatched\necho '1; touch /tmp/pwn #'",
		},
		{
			name: "hash mid-word is not treated as comment",
			cmd:  "echo foo#'bar'\necho ${steps.fetch.val}",
			want: "echo foo#'bar'\necho '1; touch /tmp/pwn #'",
		},
		{
			name: "ANSI-C quote with escaped single quote does not desync outer quotes",
			cmd:  "printf $'don\\'t\\n'; echo ${steps.fetch.val}",
			want: "printf $'don\\'t\\n'; echo '1; touch /tmp/pwn #'",
		},
		{
			name: "nested single quotes inside double-quoted command substitution do not desync outer quotes",
			cmd:  `msg="$(echo 'a"b')"; echo ${steps.fetch.val}`,
			want: `msg="$(echo 'a"b')"; echo '1; touch /tmp/pwn #'`,
		},
		{
			name: "double quoted output inside command substitution",
			cmd:  "msg=\"$(echo \"${steps.fetch.q}\")\"",
			want: "msg=\"$(echo \"a'b\\\"\\$HOME\\`id\\`\")\"",
		},
		{
			name: "single quoted heredoc quotes value for a shell reading the body",
			cmd:  "bash <<'EOF'\necho ${steps.fetch.sub}\nEOF\n",
			want: "bash <<'EOF'\necho '$(touch /tmp/pwn)'\nEOF\n",
		},
		{
			name:    "single quoted heredoc rejects delimiter breakout",
			cmd:     "cat <<'EOF'\n${steps.fetch.break}\nEOF\n",
			wantErr: "heredoc",
		},
		{
			name:    "unquoted heredoc is rejected",
			cmd:     "cat <<EOF\n${steps.fetch.sub}\nEOF\n",
			wantErr: "unquoted heredoc",
		},
		{
			name:    "tab-stripped unquoted heredoc is rejected",
			cmd:     "cat <<-EOF\n\t${steps.fetch.sub}\n\tEOF\n",
			wantErr: "unquoted heredoc",
		},
		{
			name: "here-string is not a heredoc",
			cmd:  "cat <<< ${steps.fetch.sub}",
			want: "cat <<< '$(touch /tmp/pwn)'",
		},
		{
			name:    "backtick command substitution is rejected",
			cmd:     "msg=`echo ${steps.fetch.sub}`",
			wantErr: "steps.fetch.sub: cannot interpolate step output inside backtick",
		},
		{
			name:    "step output inside ANSI-C quote is rejected",
			cmd:     "echo $'${steps.fetch.val}'",
			wantErr: "ANSI-C",
		},
		{
			name:    "multi-line step output inside shell comment is rejected",
			cmd:     "# ${steps.fetch.nl}\necho ok",
			wantErr: "comment",
		},
		{
			name: "double quoted reference in a shell-read heredoc is escaped for double quotes",
			cmd:  "bash <<'EOF'\necho \"got: ${steps.fetch.sub}\"\nEOF\n",
			want: "bash <<'EOF'\necho \"got: \\$(touch /tmp/pwn)\"\nEOF\n",
		},
		{
			name: "single quoted reference in a shell-read heredoc is escaped for single quotes",
			cmd:  "bash <<'EOF'\necho 'x ${steps.fetch.q}'\nEOF\n",
			want: "bash <<'EOF'\necho 'x a'\\''b\"$HOME`id`'\nEOF\n",
		},
		{
			name: "hash after command substitution is not a comment",
			cmd:  "echo $(date)#'\n${steps.fetch.sub}'",
			want: "echo $(date)#'\n$(touch /tmp/pwn)'",
		},
		{
			name:    "quote after a mid-line hash is not guessed",
			cmd:     "(true)# '\necho ${steps.fetch.val}",
			wantErr: "after a # that may not start a comment",
		},
		{
			name: "parameter length expansion is not a comment",
			cmd:  "n=${#FILES[@]}; echo ${steps.fetch.val}",
			want: "n=${#FILES[@]}; echo '1; touch /tmp/pwn #'",
		},
		{
			name: "here-string does not open a heredoc for later lines",
			cmd:  "grep -q foo <<< $OUT\necho ${steps.fetch.val}",
			want: "grep -q foo <<< $OUT\necho '1; touch /tmp/pwn #'",
		},
		{
			name: "plain value on a heading line of a quoted heredoc is kept as text",
			cmd:  "cat <<'EOF' > notes.md\n# Release ${steps.fetch.ver}\nEOF\n",
			want: "cat <<'EOF' > notes.md\n# Release 1.2.3\nEOF\n",
		},
		{
			name:    "plain value inside backticks of a quoted heredoc is rejected",
			cmd:     "cat <<'EOF'\nRun `asc ${steps.fetch.ver}`\nEOF\n",
			wantErr: "backtick",
		},
		{
			name:    "multi-line value on a comment line of a quoted heredoc is rejected",
			cmd:     "bash <<'EOF'\n# ${steps.fetch.nl}\nEOF\n",
			wantErr: "comment",
		},
		{
			name:    "unsafe value inside backticks of a quoted heredoc is rejected",
			cmd:     "bash <<'EOF'\necho `echo ${steps.fetch.sub}`\nEOF\n",
			wantErr: "backtick",
		},
		{
			name:    "template text and value cannot form the quoted heredoc delimiter",
			cmd:     "cat <<'EOF'\n'\nE${steps.fetch.of}\nEOF\necho done",
			wantErr: "heredoc closing delimiter",
		},
		{
			name:    "template text and plain value cannot form the unquoted heredoc delimiter",
			cmd:     "cat <<EOF\nE${steps.fetch.of2}\nrm -rf build\nEOF\n",
			wantErr: "unquoted heredoc",
		},
		{
			name: "single-line value in a comment at line start is kept as text",
			cmd:  "# Deploy ${steps.fetch.val}\necho hi",
			want: "# Deploy 1; touch /tmp/pwn #\necho hi",
		},
		{
			name:    "hash in a regex is not trusted as a comment",
			cmd:     "[[ $line =~ ^(#|$) ]] && continue; echo ${steps.fetch.val}",
			wantErr: "after a # that may not start a comment",
		},
		{
			name: "hash in a parameter expansion is not trusted as a comment",
			cmd:  "tag=${ref// #/} ; echo ${steps.fetch.val}",
			want: "tag=${ref// #/} ; echo '1; touch /tmp/pwn #'",
		},
		{
			name:    "plain value in an unquoted heredoc is rejected",
			cmd:     "cat <<EOF\nVersion ${steps.fetch.ver}\nEOF\n",
			wantErr: "unquoted heredoc",
		},
		{
			name: "multi-line arithmetic shift is not a heredoc",
			cmd:  "x=$((\n 1 << 3\n))\necho ${steps.fetch.val}",
			want: "x=$((\n 1 << 3\n))\necho '1; touch /tmp/pwn #'",
		},
		{
			name: "hash inside a parameter expansion does not hide a later quote",
			cmd:  "y=${x% #*}; echo 'first\n${steps.fetch.semi}'",
			want: "y=${x% #*}; echo 'first\na;id'",
		},
		{
			name:    "quotes inside a parameter expansion are not guessed",
			cmd:     "v=${x:-\"a b\"}; echo ${steps.fetch.val}",
			wantErr: "${...}",
		},
		{
			name: "trailing comment without quotes does not block later lines",
			cmd:  "echo hi # note\necho ${steps.fetch.val}",
			want: "echo hi # note\necho '1; touch /tmp/pwn #'",
		},
		{
			name:    "plain value with spaces inside backticks is rejected",
			cmd:     "x=`ls ${steps.fetch.dir}`",
			wantErr: "backtick",
		},
		{
			name:    "arithmetic after a word is not read as code",
			cmd:     "if((n<<1 > 4)); then echo hi; fi\nrm ${steps.fetch.opt}",
			wantErr: "unquoted heredoc",
		},
		{
			name: "arithmetic shift is not a heredoc",
			cmd:  "mask=$((1 << 4))\necho ${steps.fetch.val}",
			want: "mask=$((1 << 4))\necho '1; touch /tmp/pwn #'",
		},
		{
			name: "arithmetic command shift is not a heredoc",
			cmd:  "(( x = 1 << 4 ))\necho ${steps.fetch.val}",
			want: "(( x = 1 << 4 ))\necho '1; touch /tmp/pwn #'",
		},
		{
			name:    "nested subshell heredoc after double paren is rejected",
			cmd:     "((cat <<EOF) )\n${steps.fetch.sub}\nEOF\n",
			wantErr: "unquoted heredoc",
		},
		{
			name:    "heredoc inside multi-line double paren is rejected",
			cmd:     "((cat <<EOF\n${steps.fetch.sub}\nEOF\n) )",
			wantErr: "unquoted heredoc",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := interpolateCommand(tc.cmd, outputs)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("interpolateCommand() = %q, want error containing %q", got, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("interpolateCommand() unexpected error: %v", err)
			}
			if tc.want != "" && got != tc.want {
				t.Fatalf("interpolateCommand() = %q, want %q", got, tc.want)
			}
		})
	}
}
