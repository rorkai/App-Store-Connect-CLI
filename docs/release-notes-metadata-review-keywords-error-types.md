# Metadata plan and keyword import errors report file and input types

With `--error-format json`, these errors now report a more specific `type`.
Exit codes, stdout, and the text error message are unchanged.

| Command | Error | Before | Now |
| --- | --- | --- | --- |
| `asc metadata status`, `asc metadata approve` and `asc metadata apply --review-dir` | the plan in `--review-dir` has a `planHash` that does not match its contents, or has no `planHash` | `usage_error` | `file_invalid_format` |
| `asc metadata keywords import` and `asc metadata keywords sync` | the `--input` file produces keyword fields that fail validation (`found N issue(s)`) | `command_failed` | `invalid_input` |

Both plan errors now carry the same JSON `hint`, which says to generate a
fresh plan with `asc metadata plan`.

```text
$ asc --error-format json metadata status --review-dir ./review
{"schema_version":1,"error":{"type":"file_invalid_format","exit_code":2,"message":"The command input is incomplete or invalid.","hint":"Generate a fresh plan with asc metadata plan --app APP_ID --version VERSION --dir METADATA_DIR --review-dir REVIEW_DIR using the same target and options."}}
```

A script that matched `usage_error` or `command_failed` for these cases should
accept the new types.
