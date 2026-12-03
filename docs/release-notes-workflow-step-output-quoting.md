# Workflow step outputs are quoted for where they appear

Changed in 7.12.0. `asc workflow run` already quoted `${steps.<name>.<output>}`
values for single-quoted, double-quoted and plain shell text. It now also
handles the places where quoting alone could not keep a value from running as
shell code.

| Where the step output appears | 7.11.0 | 7.12.0 |
| --- | --- | --- |
| Plain, single-quoted, or double-quoted shell text | Quoted for that context | Unchanged |
| Inside `$(...)`, `$((...))`, or `${#var}` on the same line | Quoted | Unchanged |
| Body of a quoted heredoc (`<<'EOF'`) | Quoted, but the quotes were literal inside the body's own double quotes | Escaped for its place in the body read as shell, so a script fed to `bash` or `ssh` stays safe |
| Body of an unquoted heredoc (`<<EOF`) | Quoted, but the shell still expanded `$(...)` in it | Plain text is inserted as is; anything else fails: quote the delimiter or pass the value through step `env` |
| Inside backticks or `$'...'` | Quoted, but a backtick or backslash in the value could end the quoting | Plain text is inserted as is; anything else fails: use `$(...)` or pass the value through step `env` |
| After `#` in a comment | Quoted | A single-line value is inserted as is; a multi-line value fails |

Plain text means letters, digits, spaces and `._+,:/@=%-`; the same rules apply inside a quoted heredoc body. A value that would end its heredoc early, alone or together with the text around it, fails. A run that now fails names the step output and the context. Passing the value
through step `env` and reading `"$NAME"` works in every case.

`BASH_ENV`, `SHELLOPTS`, `BASHOPTS`, `PS4`, and names starting with
`BASH_FUNC_` let a non-interactive shell run code at startup. A workflow
parameter or a workflow or step `env` key with one of these names now fails.
Before, `asc workflow run` dropped the parameter without saying so. Other names,
including `ENV` and names with hyphens such as `build-number`, are accepted as
before.
