# `versions localizations import` types its `--file` errors

`asc iap versions localizations import` and
`asc subscriptions versions localizations import` refuse a bad `--file`
before any request. With `--error-format json` those refusals used to carry
the type `usage_error`. They now name the cause and point at `--file`. The
text error message and the exit code (`2`) are unchanged.

| Case | Before | Now |
| --- | --- | --- |
| `--file` does not exist | `usage_error` | `file_not_found` |
| `--file` cannot be read | `usage_error` | `file_permission_denied` |
| The file is not valid JSON, is not an object of locales, or `--file` is a directory | `usage_error` | `invalid_input` |
| A locale, field or value in the file is refused, such as an empty value or a description over 55 characters | `usage_error` | `invalid_input` |
| A locale that does not exist on the version yet has no `name` | `usage_error` | `invalid_input` |

A script that matched `usage_error` for these cases should match the new
type, or the exit code.
