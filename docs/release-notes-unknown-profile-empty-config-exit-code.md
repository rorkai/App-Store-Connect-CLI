# Unknown profiles in a config without credentials exit with auth code 3

Changed in 7.11.0. Selecting a profile with `--profile` or `ASC_PROFILE` when
the active config file holds no credentials, and no global config can supply
them, now reports that profile as not found and exits with code `3`
(authentication required), the code an unknown profile already returned when
the config holds other profiles or no config file exists. It exited with code
`1` and reported `default credentials not found` before.

```text
$ ASC_CONFIG_PATH=./config.json asc --profile nope apps list   # config.json is {}
Error: apps: credentials not found for profile "nope"; no profiles are configured (config file: ./config.json)
$ echo $?
3
```

| Case | Before | Now |
| --- | --- | --- |
| `--profile NAME` or `ASC_PROFILE=NAME` with a config that holds no credentials, in every command that authenticates | `1`, `default credentials not found` | `3`, `credentials not found for profile "NAME"; no profiles are configured` |
| `asc auth token --name NAME --confirm` with the same config | `1`, `default credentials not found` | `3`, same message |

With `--error-format json`, the error `type` changes from `command_failed` to
`authentication_required` and `exit_code` is `3`. A named profile still never
falls back to `ASC_KEY_ID`, `ASC_ISSUER_ID`, and `ASC_PRIVATE_KEY_PATH`.

Lookups without a profile are unchanged. With the keychain enabled, a
`default_key_name` that names no stored credential in a config without
credentials now reports `credentials not found for profile "NAME"` instead of
`default credentials not found`.

A script that treated exit code `1` as "this profile is not configured" should
check for `3`.
