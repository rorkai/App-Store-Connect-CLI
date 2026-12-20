# `localizations download` and `upload` reject `--app-info` without `--type app-info`

`asc localizations download` and `asc localizations upload` read and write
version localizations by default. Both accepted `--app-info` (or its
`--app-info-id` spelling) with `--type version` and ignored it, so the command
ran against the version alone. They now refuse that combination before they
read files or call App Store Connect, as `asc localizations list` and
`asc localizations update` already do.

```text
$ asc localizations upload --version "VERSION_ID" --app-info "APP_INFO_ID" --path "./localizations"
Error: --app-info requires --type app-info
$ echo $?
2
```

With `--error-format json`, the error `type` is `conflicting_input`.

Pass `--type app-info` with `--app` to transfer app-info localizations, or omit
`--app-info` to transfer version localizations.
