# JSON error types now say whether input was invalid, conflicting, or blocked by local state

With `--error-format json`, several validation errors that used to report
`"type": "usage_error"` or `"type": "invalid_input"` now report a more specific
type. Exit codes are unchanged except for `asc metadata init`, described
below. Each listed error now also carries a recovery `hint` in the JSON
envelope. In text output, `asc subscriptions pricing prices list --resolved`
conflicts now print a `Hint:` line, and `--resolved` with `--next` no longer
prints the full usage page.

| Command | Error | Before | Now |
| --- | --- | --- | --- |
| `asc localizations list` | `--version` without `--type version`, `--app-info` without `--type app-info`, `--platform` or `--include` without `--type version`, `--platform` with a version ID or with `--next`, `--next` with `--include` or `--app-info-fields`, `--app-info-fields` without `--type app-info` | `usage_error` | `conflicting_input` |
| `asc localizations list` | an unknown `--type` or `--platform`, an empty or unknown `--app-info-fields` value | `usage_error` | `invalid_input` |
| `asc subscriptions pricing prices list` | `--resolved` with `--next` or with any flag it cannot be combined with | `usage_error` | `conflicting_input` |
| `asc subscriptions pricing prices list` | an empty or unknown `--plan-type`, `--territory`, `--price-point-id`, `--fields`, `--territory-fields`, `--price-point-fields`, `--price-tier-fields` or `--include` value, or `--additional-price-tiers-limit` outside 1 to 50 | `usage_error` | `invalid_input` |
| Every command with included-resource field flags, such as `asc builds list --build-beta-detail-fields` | a `--<resource>-fields` flag without the `--include` it needs | `invalid_input` | `conflicting_input` |
| `asc metadata init` | a target file already exists under `--dir` and `--force` was not passed | `usage_error`, exit `2` | `state_not_ready`, exit `1` |

```text
$ asc --error-format json subscriptions pricing prices list --subscription-id SUB_ID --resolved --next "$NEXT_URL"
{"schema_version":1,"error":{"type":"conflicting_input","exit_code":2,...}}
```

`asc metadata init` now matches the other commands that refuse because of
existing state. It exits with code `1` and prints a hint instead of
`(use --force)`:

```text
Error: metadata init: refusing to overwrite existing file ./metadata/app-info/en-US.json
Hint: Target metadata files already exist under --dir. Pass --force to overwrite them, edit the existing files, or pull live metadata into a separate directory with asc metadata pull --app APP_ID --version VERSION --dir DIR.
```

A script that matched `usage_error` for these cases should accept the new
types, and a script that checked `asc metadata init` for exit code `2` should
check for `1`.
