# Missing required flags report required_input_missing

With `--error-format json`, a command that stops because one required flag is
missing now reports `"type": "required_input_missing"` instead of
`"type": "usage_error"`. This covers errors whose text is
`Error: --FLAG is required`, alone or followed by a note in parentheses, with or
without the command name in front, such as `asc web privacy plan` without
`--file`, `asc subscriptions versions images update` without `--uploaded`,
`Error: screenshots reorder: --set-id is required`, a command that
stops with `Error: --app is required (or set ASC_APP_ID)`, or
`asc subscriptions offers offer-codes create` without `--offer-eligibility`,
which also prints the command's usage. Errors that name more than one flag, or
add a condition after `is required`, keep `usage_error`. The exit code stays
`2`, and the text error message is unchanged.

```text
$ asc --error-format json web privacy plan --app APP_ID
{"schema_version":1,"error":{"type":"required_input_missing","exit_code":2,"message":"The command input is incomplete or invalid.","hint":"Pass --file. The command's --help lists its value and any alternative flags."}}
```

A missing `--app` on `asc web apps delete`, `asc web removed-apps restore`, and
the `asc web analytics` commands that take `--app` now gets a hint that says
where to find the app's ID.

A script that matched `usage_error` for a missing flag should also accept
`required_input_missing`.
