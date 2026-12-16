# Asset Library video uploads report an unconfirmed commit as state_not_ready

With `--error-format json`, `asc asset-library videos upload --no-wait` now reports `upload commit not confirmed` as `"type": "state_not_ready"` instead of `"type": "command_failed"`, and `asc asset-library manifest apply` reports `source changed during snapshot` as `"type": "resource_conflict"`. Exit codes and the text error message are unchanged.
