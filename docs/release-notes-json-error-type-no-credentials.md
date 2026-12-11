# JSON error type for missing credentials is now `required_input_missing`

With `--error-format json`, a command that finds no App Store Connect
credentials at all (no stored profile, no config file credentials, and no
`ASC_KEY_ID`, `ASC_ISSUER_ID`, or private key environment variables) now
reports `"type": "required_input_missing"` instead of
`"type": "authentication_required"`. This matches the type already reported
when only some of those environment variables are set. The exit code (`3`),
the text error, and the recovery `hint` are unchanged.

```text
$ asc --error-format json apps list
{"schema_version":1,"error":{"type":"required_input_missing","exit_code":3,...}}
```

A script that matched `authentication_required` to detect missing credentials
should also accept `required_input_missing`, or check for exit code `3`.
