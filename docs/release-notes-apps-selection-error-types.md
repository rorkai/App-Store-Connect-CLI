# apps view and apps list report invalid selection values as invalid_input

With `--error-format json`, an empty or unknown value for a selection flag on
`asc apps view` or `asc apps list` now reports `"type": "invalid_input"`
instead of `"type": "usage_error"`. The JSON `hint` now lists the values the
flag accepts. Exit codes and the text error message are unchanged.

| Command | Flags | Before | Now |
| --- | --- | --- | --- |
| `asc apps view` | `--fields`, `--include`, `--app-info-fields`, `--iap-fields`, `--subscription-group-fields`, `--retention-message-fields` | `usage_error` | `invalid_input` |
| `asc apps list` | `--app-info-fields`, `--iap-fields`, `--subscription-group-fields`, `--retention-message-fields` | `usage_error` | `invalid_input` |

```text
$ asc --error-format json apps view --id APP_ID --fields ""
{"schema_version":1,"error":{"type":"invalid_input","exit_code":2,"message":"The command input is incomplete or invalid.","hint":"Pass a comma-separated --fields list from: name, bundleId, sku, ..."}}
```

A script that matched `usage_error` for these cases should accept
`invalid_input`.

`asc apps view --fields` also accepts `isOrEverWasMadeForKids` and
`streamlinedPurchasingEnabled`.

`asc review submissions-get`, `submissions-update`, `submissions-items-ids`,
`submissions-cancel` and `submissions-submit` accept `--submission`,
`--submission-id` and `--review-submission-id` as other spellings of `--id`.
`submissions-cancel` and
`submissions-submit` still require `--confirm`.
