# Selectors that match nothing exit with not-found code 4

An `--app` bundle ID or app name that matches no app, and a `--group` name that
matches none of the app's beta groups, now exit with code `4` (not found), the
code App Store Connect's own not-found answers already return. They exited with
code `1` before.

```text
$ asc builds list --app "com.example.missing"
Error: app "com.example.missing" not found (expected app ID, exact bundle ID, or exact app name); use asc apps list to discover apps
$ echo $?
4
```

| Case | Before | Now |
| --- | --- | --- |
| `--app`, `ASC_APP_ID`, or the configured app names a bundle ID or app name that matches no app, in every command that accepts an app bundle ID or name | `1` | `4` |
| `asc web apps delete --app BUNDLE_ID` when no app has that exact bundle ID | `1` | `4` |
| `asc builds add-groups` and `asc publish testflight` with a `--group` name that matches none of the app's beta groups | `1` | `4` |

Error messages are unchanged, except that a `--latest` build selection no
longer puts `failed to fetch latest build:` in front of the app lookup message,
matching `--build-number` selection. With `--error-format json`, the error `type`
stays `resource_not_found` and `exit_code` is `4`.

A selector that matches several apps or groups still exits with code `1` and
lists the matches. A numeric app ID is not looked up locally, so an unknown ID
keeps the exit code App Store Connect's answer gives it.

A script that treated exit code `1` from a lookup as "nothing matched" should
check for `4`.
