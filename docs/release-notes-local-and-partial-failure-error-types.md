# Local file and partial failures report a type instead of `command_failed`

These failures used to end with the JSON error type `command_failed`. They
now carry the type that names the cause. The message and the exit code (`1`)
are unchanged in every row.

| Command and case | Now |
| --- | --- |
| `asc workflow validate` on a workflow with validation errors | `invalid_input` |
| `asc status --all-apps` when some apps could not be read | `request_failed` with the HTTP status of the first failed read, or `rate_limited` for a 429 |
| `asc metadata pull` when `--dir` is missing or cannot be written | `file_not_found` or `file_permission_denied` |
| `asc metadata pull` and `asc migrate export` when some assets could not be exported | `request_failed` with the HTTP status, or a `file_*` type for a local write failure |
| `asc analytics download` when the output directory is missing or cannot be written | `file_not_found` or `file_permission_denied` |
| `asc analytics download --decompress` on data that is not gzip | `file_invalid_format` |
| `asc analytics download` on a size or checksum mismatch, or a download host that is not trusted | `request_failed` |
| `asc metadata approve` and `asc metadata apply` with an `approved.json` that is corrupt or cannot be read | `file_invalid_format`, `file_not_found` or `file_permission_denied` |

A script that matched `command_failed` for one of these cases should match
the new type.
