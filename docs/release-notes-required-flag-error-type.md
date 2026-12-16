# Missing required flags report required_input_missing

With `--error-format json`, a command that stops because one required flag is
missing now reports `"type": "required_input_missing"` instead of
`"type": "usage_error"` on every command, not only the ones that already did.
This covers errors whose text is exactly `Error: --FLAG is required`, such as
`asc web privacy plan` without `--file` or `asc subscriptions versions images
update` without `--uploaded`. The exit code stays `2`, and the text error
message is unchanged.

```text
$ asc --error-format json web privacy plan --app APP_ID
{"schema_version":1,"error":{"type":"required_input_missing","exit_code":2,"message":"The command input is incomplete or invalid.","hint":"Check the command's --help for required inputs."}}
```

A missing `--app` on `asc web apps delete`, `asc web removed-apps restore`, and
the `asc web analytics` commands that take `--app` now gets a hint that says
where to find the app's ID.

A script that matched `usage_error` for a missing flag should also accept
`required_input_missing`.
