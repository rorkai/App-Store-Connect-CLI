# Game Center lists return an empty list for an app without a Game Center detail

When the app passed with `--app` has no Game Center detail yet, these commands
now print a warning on stderr and an empty list on stdout, and exit `0`
without sending any request after the detail lookup. This is what
`asc game-center leaderboards list` and `asc game-center achievements list`
already did.

| Command | Before | Now |
| --- | --- | --- |
| `asc game-center activities list` | Exit `1`: `API path contains empty segment (//)` | Warning, empty list, exit `0` |
| `asc game-center activities releases list` | Exit `1`: `API path contains empty segment (//)` | Warning, empty list, exit `0` |
| `asc game-center challenges list` | Exit `1`: `API path contains empty segment (//)` | Warning, empty list, exit `0` |
| `asc game-center challenges releases list` | Exit `1`: `API path contains empty segment (//)` | Warning, empty list, exit `0` |
| `asc game-center leaderboard-sets list` | Exit `1`: `API path contains empty segment (//)` | Warning, empty list, exit `0` |
| `asc game-center app-versions list` | Exit `1`: `detailID is required` | Warning, empty list, exit `0` |
| `asc game-center groups list` | Exit `0`, after an unfiltered `GET /v1/gameCenterGroups` whose groups were not limited to the app | Warning, empty list, exit `0` |

```text
$ asc game-center challenges list --app "APP_ID"
Warning: no Game Center detail exists for this app. Run "asc game-center details create --app <APP_ID>" to create one.
{"data":[],"links":{}}
```

With `--output table` or `--output markdown`, stdout is the command's table
header with no rows. Apps that have a Game Center detail, and `--next` runs,
behave as before.

A script that treated exit `1` from these commands as "no Game Center detail"
should check for the warning on stderr instead, because an empty `data` list
can also mean the detail exists and has no items. A script that read
`groups list --app` output should no longer expect groups from other apps
when the app has no detail.
