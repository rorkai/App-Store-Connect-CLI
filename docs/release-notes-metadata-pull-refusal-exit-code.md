# `asc metadata pull` refusals exit 1, and `asc metadata validate` findings carry a type

`asc metadata pull` refuses to replace local files whose values differ from
App Store Connect unless `--force` is passed. That refusal now matches
`asc metadata init` and the other commands that stop because of existing
state. `asc metadata validate` findings now report the same JSON error type
as `asc validate`.

| Command and case | Before | Now |
| --- | --- | --- |
| `asc metadata pull` when local files differ and `--force` was not passed | exit `2`, JSON hint pointing at `--help` | exit `1`, `state_not_ready`, JSON hint naming `asc metadata push` and `--force` |
| `asc metadata validate` when the report has errors | exit `1`, `command_failed` | exit `1`, `state_not_ready` |

In text output the pull refusal still names every differing file, and the
recovery line now prints as a `Hint:`:

```text
Error: refusing to overwrite 2 files that differ from App Store Connect: ./metadata/app-info/en-US.json, ./metadata/version/1.2.0/en-US.json
Hint: Push local edits first with `asc metadata push`, or rerun with --force to replace them with the App Store Connect values.
```

A script that checked `asc metadata pull` for exit code `2` on this refusal
should check for `1`. A script that matched `command_failed` for
`asc metadata validate` findings should accept `state_not_ready`.
