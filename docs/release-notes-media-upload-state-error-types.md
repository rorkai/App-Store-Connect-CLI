# Screenshot and preview uploads report state changes as resource_conflict or state_not_ready

With `--error-format json`, the upload consistency checks below now report a
specific type instead of `"type": "command_failed"`. Exit codes and the text
error message are unchanged.

| Command | Error | Before | Now |
| --- | --- | --- | --- |
| `asc screenshots upload` | `pending screenshot source checksum does not match`, `pending screenshot file changed after upload`, `screenshot set changed during --skip-existing`, `screenshot membership changed during resume`, `replacement source changed after failure` | `command_failed` | `resource_conflict` |
| `asc screenshots upload` | `upload commit not confirmed` | `command_failed` | `state_not_ready` |
| `asc video-previews upload` | `upload commit not confirmed` | `command_failed` | `state_not_ready` |
| `asc screenshots upload --resume` | `resume artifact contains multiple in-flight screenshot assets`, `pending screenshot asset does not match the first pending file`, `resume receipts do not authorize screenshot deletion` | `command_failed` | `resource_conflict` |
| `asc screenshots upload --resume` | `has unrecognized delivery state` | `command_failed` | `state_not_ready` |
| `asc screenshots upload`, `asc video-previews upload` | `no upload operations returned` | `command_failed` | `request_failed` |

```text
$ asc --error-format json screenshots upload --version-localization LOC_ID --device-type IPHONE_65 --path ./shots --no-wait
{"schema_version":1,"error":{"type":"resource_conflict","exit_code":1,"message":"The command could not finish.","hint":"A screenshot file or the screenshot set changed during the upload and no longer matches this receipt. ..."}}
```

A changed screenshot file or checksum now gets a hint to inspect the set and
upload the missing files with `--skip-existing`, instead of a hint to resume
the receipt, which would fail the same check. An unconfirmed preview commit
now gets a hint to check the set with `asc video-previews list`.

When a screenshot reservation never receives its bytes, because App Store
Connect returned no upload operations or the transfer failed,
`asc screenshots upload` now deletes that reservation, reports
`Deleted reserved screenshot SCREENSHOT_ID`, and keeps the file in the resume
receipt. It never deletes after trying to commit. If the delete fails, the
reservation cannot be resumed, so the hint names `asc screenshots list` to
inspect the set and `asc screenshots delete --id SCREENSHOT_ID --confirm`,
instead of a `--resume` command that would refuse it.

A script that matched `command_failed` for these cases should accept the new
types.
