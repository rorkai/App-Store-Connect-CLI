# Screenshot resume, replace, and sync checks report specific error types

With `--error-format json`, the checks below now report a specific type and a
next step instead of `"type": "command_failed"`. Exit codes and the text error
message are unchanged.

| Command | Error | Before | Now |
| --- | --- | --- | --- |
| `asc screenshots upload --resume` | the receipt's set, order, or pending screenshots no longer match the selected set | `command_failed` | `resource_conflict` |
| `asc screenshots upload --resume` | `not yet visible` | `command_failed` | `state_not_ready` |
| `asc screenshots upload --resume` | the receipt was written for another localization or device type | `command_failed` | `conflicting_input` |
| `asc screenshots upload --replace` | a failed or unfinished reservation, a screenshot that appeared, or `membership changed` | `command_failed` | `resource_conflict` |
| `asc screenshots upload --replace` | `still processing`, `requires COMPLETE assets`, `order was not confirmed` | `command_failed` | `state_not_ready` |
| `asc screenshots upload --replace --resume` | `cannot verify legacy replacement scope` or `source` | `command_failed` | `file_invalid_format` |
| screenshot set `sync` commands | `screenshot set changed`, `new screenshot set is no longer empty` | `command_failed` | `resource_conflict` |
| screenshot set `sync` commands | `requires COMPLETE assets`, `order was not confirmed` | `command_failed` | `state_not_ready` |
| screenshot set `sync` commands | `screenshot set limit`, `requires distinct source checksums` | `command_failed` | `invalid_input` |
| `asc video-previews upload`, `asc video-previews set-poster-frame`, `asc subscriptions review-screenshots create` and `update`, `asc app-events screenshots create`, `asc app-events video-clips create` | a delivery wait that times out while App Store Connect is still processing the media | `command_failed` | `state_not_ready` |

A response that cannot be verified, such as a reservation without an ID,
reports `request_failed`. Each error names the command that inspects the set
and, where it applies, the command that deletes a stuck reservation or
previews a fresh replacement.

A script that matched `command_failed` for these cases should accept the new
types.
