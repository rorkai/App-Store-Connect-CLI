# `screenshots reorder` reports a mismatched `--ids` list as invalid input

`asc screenshots reorder` reads the set before it changes anything and stops
when `--ids` leaves out a screenshot that is in the set or names one that is
not. With `--error-format json`, that error now reports `invalid_input` and a
hint. It reported `command_failed` with a generic hint before. The exit code,
stdout, and the text error message are unchanged.

| Case | Before | Now |
| --- | --- | --- |
| `--ids` leaves out a screenshot that is in the set | `command_failed` | `invalid_input` |
| `--ids` names a screenshot that is not in the set | `command_failed` | `invalid_input` |

```text
$ asc --error-format json screenshots reorder --set-id SET_ID --ids "THIRD_ID,FIRST_ID"
{"schema_version":1,"error":{"type":"invalid_input","exit_code":1,"message":"The command could not finish.","hint":"List the set with asc screenshots list --set-id SET_ID, then pass every screenshot ID in it exactly once in --ids, in the new order."}}
```

A script that matched `command_failed` for this case should accept
`invalid_input`.
