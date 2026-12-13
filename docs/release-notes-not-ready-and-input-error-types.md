# Blocking findings report state_not_ready, and more input errors name their type

With `--error-format json`, the validators below now report
`"type": "state_not_ready"` instead of `"type": "command_failed"` when they
find blocking issues. This matches `asc validate` and `asc metadata validate`.
Exit codes, stdout reports and the text error message are unchanged.

| Command | Before | Now |
| --- | --- | --- |
| `asc validate testflight`, `asc validate iap`, `asc validate subscriptions` | `command_failed` | `state_not_ready` |
| `asc screenshots validate`, `asc screenshots plan`, `asc screenshots apply`, `asc screenshots coverage --strict` | `command_failed` | `state_not_ready` |

Missing, invalid and conflicting flag values on `asc web bundle-ids`,
`asc web sign-in-keys`, `asc web push-keys`, `asc versions` and
`asc builds test-notes` now report `required_input_missing`, `invalid_input`
or `conflicting_input` instead of `usage_error`. Exit codes and the text error
message are unchanged. An invalid `--copy-fields` or `--exclude-fields` on
`asc versions create`, or a pair of them that selects no field, no longer
prints the command's full help page after the error.

```text
$ asc --error-format json versions view --version-id VERSION_ID --app APP_ID
{"schema_version":1,"error":{"type":"conflicting_input","exit_code":2,"message":"The command input is incomplete or invalid.","hint":"Check the command's --help for required inputs."}}
```

A script that matched `command_failed` or `usage_error` for these cases should
accept the new types.

`--format` on a command whose `--output` selects the output format now
suggests `--output`. Unknown `asc subscriptions pricing list`,
`asc app-events screenshots upload`, `asc app-events video-clips upload`,
`asc bundle-ids capabilities create` and `asc review info` now suggest the
commands that do those tasks.

Usage errors at the root command, such as an unknown top-level command or root
flag, now send a telemetry event with `command_path` `asc unknown` and
`command_family` `unknown`. Before, they sent nothing.
