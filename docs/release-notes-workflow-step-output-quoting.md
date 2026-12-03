# Workflow step outputs are quoted for where they appear

Changed in 7.12.0. `asc workflow run` already quoted `${steps.<name>.<output>}`
values for single-quoted, double-quoted and plain shell text. It now also
handles the places where quoting alone could not keep a value from running as
shell code.

| Where the step output appears | 7.11.0 | 7.12.0 |
| --- | --- | --- |
| Plain, single-quoted, or double-quoted shell text | Quoted for that context | Unchanged |
| Inside `$(...)` or `$((...))` | Quoted | Unchanged |
| Body of a quoted heredoc (`<<'EOF'`) | Quoted, but the quotes were literal inside the body's own double quotes | Escaped for its place in the body read as shell, so a script fed to `bash` or `ssh` stays safe; the rules below apply inside the body too |
| Body of an unquoted heredoc (`<<EOF`) | Quoted, but the shell still expanded `$(...)` in it | Fails: quote the delimiter or pass the value through step `env` |
| Inside backticks or `$'...'` | Quoted, but a backtick or backslash in the value could end the quoting | Fails: use `$(...)` or pass the value through step `env` |
| In a comment that starts its line (`# Release ${steps.a.v}`) | Quoted | Inserted as is; a multi-line value fails |
| After a `#` later in a line, on that line | Quoted | Fails: bash may read that `#` as text, for example in `[[ $x =~ ^(#) ]]` |
| On a later line, when the text after a mid-line `#` holds quotes, `$`, `\`, parentheses, braces, or `<` | Quoted | Fails, for the same reason |
| After a `${...}` that holds quotes, a backslash, a newline, or a nested `$(`, `${`, or `$'` | Quoted | Fails |

These checks fail closed: where `asc` cannot be sure how bash reads the text
around a step output, it refuses the run instead of guessing. A value that
would end its heredoc early, alone or together with the text around it, also
fails. A run that fails names the step output and the reason. Passing the value
through step `env` and reading `"$NAME"` works in every case.

`BASH_ENV`, `SHELLOPTS`, `BASHOPTS`, `PS4`, and names starting with
`BASH_FUNC_` let a non-interactive shell run code at startup. A workflow
parameter or a workflow or step `env` key with one of these names now fails.
Before, `asc workflow run` dropped the parameter without saying so. Other names,
including `ENV` and names with hyphens such as `build-number`, are accepted as
before.
