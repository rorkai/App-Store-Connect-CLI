# Distribute IPA refusals report file and input types

With `--error-format json`, these errors from `asc distribute inspect` and
`asc distribute prepare` now report a more specific `type`.
Exit codes, stdout, and the text error message are unchanged.

| Command | Error | Before | Now |
| --- | --- | --- | --- |
| `asc distribute inspect` and `asc distribute prepare` | the `--ipa` file is not a readable iOS app archive, such as a file that is not a ZIP archive or an app whose Info.plist has no iOS platform metadata | `command_failed` | `file_invalid_format` |
| `asc distribute prepare` | the `--ipa` file is readable but not eligible for release-testing preparation, such as an app with no embedded provisioning profile or with a profile not issued by Apple | `command_failed` | `invalid_input` |
| `asc distribute prepare` | the `--output-dir` bundle already exists with different contents | `command_failed` | `resource_conflict` |

When complete signature verification could not run, the error stays
`command_failed`.

```text
$ asc --error-format json distribute inspect --ipa ./App.ipa
{"schema_version":1,"error":{"type":"file_invalid_format","exit_code":1,"message":"The command could not finish.","hint":"Check the command inputs and verify any reported changes before retrying."}}
```

A script that matched `command_failed` for these cases should accept the new
types.
