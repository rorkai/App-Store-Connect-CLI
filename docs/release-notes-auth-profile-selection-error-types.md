# Credential setups that select no profile report their own error type

When credentials are saved but none is selected, App Store Connect commands
now name the saved profiles and how to pick one. Before, they printed the same
"missing authentication. Run 'asc auth login'" error as a machine with no
credentials at all.

```text
$ asc apps list
Error: apps: missing authentication: no default profile is selected; available profiles: client, personal
Hint: Pass --profile NAME, or run `asc auth switch --name NAME` to set the default profile.
```

With `--error-format json`, these setups now report a specific `type`. The
exit code stays `3`.

| Setup | Before | Now |
| --- | --- | --- |
| Several saved profiles and no default, or a default that names no saved profile | `authentication_required` | `required_input_missing` |
| `--profile` or `ASC_PROFILE` names a profile that is not saved | `authentication_required` | `invalid_input` |
| Config file that is not valid JSON | `authentication_required` | `file_invalid_format` |

A machine with no credentials configured still reports
`authentication_required`. A script that matched `authentication_required` for
the setups above should accept the new types.
