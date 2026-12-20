# Game Center v2 lists return an empty list for an app with no Game Center detail

`asc game-center leaderboards v2 list`, `asc game-center achievements v2 list`
and `asc game-center leaderboard-sets v2 list` now handle an `--app` that has
no Game Center detail the way the non-v2 lists do. They print a warning to
stderr, print an empty list, and exit `0`.

Before, they failed with exit code `1` and an error about an empty API path
segment.

```text
$ asc game-center leaderboards v2 list --app "APP_ID"
Warning: no Game Center detail exists for this app. Run "asc game-center details create --app <APP_ID>" to create one.
{"data":[],"links":{}}
```

A script that treated a non-zero exit as "Game Center is not set up" should
check for an empty `data` list.
