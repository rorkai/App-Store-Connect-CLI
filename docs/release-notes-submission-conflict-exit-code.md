# Submissions held by another submission exit with conflict code 5

Changed in 7.11.0. `asc review submit` and `asc publish appstore --submit`
refuse to submit when another review submission already holds the version.
These refusals are about the version's current state, so they now exit with
code `5` (conflict), the code an App Store Connect `409` for the same situation
already returned. They exited with code `1` before.

| Case | Before | Now |
| --- | --- | --- |
| The version is already submitted, or waiting for or in review, with another build | `1` | `5` |
| The version is still in a review submission that App Review returned with unresolved issues (`UNRESOLVED_ISSUES`) | `1` | `5` |

Error messages and hints are unchanged. With `--error-format json`, the error
`type` stays `resource_conflict` and `exit_code` is `5`.

A script that treated exit code `1` from these commands as "another submission
holds this version" should check for `5`.
