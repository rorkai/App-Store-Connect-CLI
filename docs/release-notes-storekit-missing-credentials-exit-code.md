# StoreKit commands without a stored credential exit with auth code 3

Changed in 7.11.0. An `asc storekit` command that finds no StoreKit credential
to use now exits with code `3` (authentication), the code `asc ads` commands
already return when no Apple Ads credential is configured. It exited with code
`1` before.

```text
$ asc storekit transactions history --transaction-id 2000000000000001 --environment sandbox
Error: storekit transactions history: configuration not found; run 'asc storekit auth login' to store StoreKit credentials, set ASC_STOREKIT_* environment credentials, or pass --storekit-profile
$ echo $?
3
```

| Case | Before | Now |
| --- | --- | --- |
| No config file and no `ASC_STOREKIT_*` environment credentials | `1` | `3` |
| A config file with no default StoreKit credential | `1` | `3` |
| `--storekit-profile` or `ASC_STOREKIT_PROFILE` names a profile that is not stored | `1` | `3` |
| `asc storekit auth status --validate` with no credential to validate | `1` | `3` |

Without a profile, the message now ends with how to add a credential. A named
profile keeps its message. With `--error-format json`, the error `type` is now
`authentication_required` instead of `command_failed`, `exit_code` is `3`, and
the hint points at `asc storekit auth status` and `asc storekit auth login`.

Unchanged: a malformed or unreadable config file, a missing private key file,
and keychain errors still exit with code `1`; incomplete `ASC_STOREKIT_*`
environment credentials still exit with code `2`; `asc storekit auth switch
--name` with an unknown name still exits with code `1`; and
`asc storekit auth status` without `--validate` still exits with code `0`.

A script that treated exit code `1` from a StoreKit command as "no credential
configured" should check for `3`.
