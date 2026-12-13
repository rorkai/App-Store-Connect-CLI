# `asc webhooks deliveries` requires one `--created-after` timestamp

`asc webhooks deliveries` now refuses a first-page request that App Store
Connect would refuse, before authentication or any request. As observed on
2026-12-13, Apple lists deliveries only with exactly one
`filter[createdDateGreaterThanOrEqualTo]` value. Before, these requests went
on to authentication and the request.

| Command and case | Before | Now |
| --- | --- | --- |
| `asc webhooks deliveries --webhook-id WEBHOOK_ID` with no date flag | Apple's 400, exit `10`, `request_failed` (exit `3`, `authentication_required` without credentials) | exit `2`, `required_input_missing` |
| the same with only `--created-before` | Apple's 400, exit `10`, `request_failed` (exit `3` without credentials) | exit `2`, `required_input_missing` |
| the same with two comma-separated `--created-after` values | Apple's 400, exit `10`, `request_failed` (exit `3` without credentials) | exit `2`, `invalid_input` |

```text
$ asc --error-format json webhooks deliveries --webhook-id WEBHOOK_ID
{"schema_version":1,"error":{"type":"required_input_missing","exit_code":2,"message":"The command input is incomplete or invalid.","hint":"Pass --created-after with one RFC3339 timestamp from the last 10 days, or --next to continue a listing."}}
```

A script or agent that listed deliveries with only `--webhook-id` should pass
one `--created-after` timestamp from the last 10 days, or continue a listing
with `--next`. Apple also refuses a `--created-after` more than 10 days ago and
either date in the future; those still reach Apple and return its own message.

`--next` alone, `--created-after` alone, and `--created-after` with
`--created-before` are unchanged. A `links.next` URL already carries the
filter, so it needs no date flag.
