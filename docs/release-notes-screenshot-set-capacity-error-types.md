# Screenshot uploads explain full sets and version state conflicts

With `--error-format json`, `asc screenshots upload` now reports an append that
does not fit in the existing screenshot set with a specific type. Exit codes,
the text error message, and the recovery hint are unchanged.

| Error | Now |
| --- | --- |
| `screenshot set ... already has 10 screenshot(s), so no upload slots remain` | `resource_conflict` |
| `... uploading N more would exceed App Store screenshot set limit 10` | `resource_conflict` |
| `... --max-screenshots N leaves no upload slots` | `invalid_input` |

```text
$ asc --error-format json screenshots upload --version-localization LOC_ID --device-type IPHONE_65 --path ./shots
{"schema_version":1,"error":{"type":"resource_conflict","exit_code":1,"message":"The command could not finish.","hint":"..."}}
```

To fit the selection, upload fewer files, or preview a replacement with
`--replace --dry-run` and rerun it with `--replace --confirm`.

When App Store Connect refuses a screenshot upload with HTTP 409, the hint now
says to check the version's state with `asc versions view --version-id
VERSION_ID` and to inspect the current sets with `asc screenshots list
--version-localization VERSION_LOCALIZATION_ID` before retrying, instead of a
generic conflict hint.
