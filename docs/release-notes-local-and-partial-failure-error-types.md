# Local file and partial failures report a type instead of `command_failed`

These failures used to end with the JSON error type `command_failed`. They
now carry the type that names the cause. The text error message and the exit
code (`1`) are unchanged in every row. In JSON output, a row that reports an
HTTP status also adds `http_status` and changes `message` from "The command
could not finish." to "The provider rejected the request.", or "The provider
rate-limited the request." for a 429.

| Command and case | Now |
| --- | --- |
| `asc workflow validate` on a workflow with validation errors | `invalid_input` |
| `asc status --all-apps` when some apps could not be read | `request_failed` with the `http_status` of the first failed read that has one, or `rate_limited` for a 429 |
| `asc metadata pull` when `--dir` or a file in it cannot be written | `file_permission_denied`, or `file_not_found` if a path under it disappears |
| `asc metadata pull` and `asc migrate export` when some assets could not be exported | `request_failed` (with `http_status` when there is one), `rate_limited` for a 429, or `file_not_found` / `file_permission_denied` when a local file is missing or not writable |
| `asc analytics download` when the new `--output-dir` or its staging files cannot be created or written | `file_permission_denied` or `file_not_found` |
| `asc analytics download --decompress` on data that is not gzip, when saving to `--output-dir` | `file_invalid_format` |
| `asc analytics download` on a size or checksum mismatch, or a download host that is not trusted | `request_failed` |
| `asc metadata approve`, `asc metadata apply` and `asc metadata status` with an `approved.json` that is corrupt or cannot be read | `file_invalid_format` or `file_permission_denied` |

A script that matched `command_failed` for one of these cases should match
the new type.
