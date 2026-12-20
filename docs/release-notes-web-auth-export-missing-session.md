# `web auth export` reports a missing session like other web commands

`asc web auth export` without a cached Apple web session used to exit `1`
with the JSON error type `command_failed`. It now exits `2` with the type
`web_session_required`, the same as every other `asc web` command that needs
a session, and prints the sign-in hint.

```text
$ asc --error-format json web auth export --output-path "session.json"
{"schema_version":1,"error":{"type":"web_session_required","exit_code":2,"message":"An Apple web session is required.","hint":"..."}}
```

Two other refusals of the command keep exit `1` and gain a type:

| Refusal | Before | Now |
| --- | --- | --- |
| `--output-path` names a file that exists and `--overwrite` is not set | `command_failed` | `resource_conflict` |
| `--output-path` cannot be written, or its directory does not exist | `command_failed` | `file_permission_denied` or `file_not_found`; other write failures keep `command_failed` |

A script that matched exit `1` or `command_failed` for the missing-session
case should match exit `2` or `web_session_required`.
