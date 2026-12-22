# `apps wall submit` reports a GitHub rate limit as a rate limit

GitHub answers `403` or `429` when a primary or secondary rate limit is
reached. `asc apps wall submit` now treats both as a rate limit instead of
reporting the `403` as an authentication failure, and the error says when to
retry if GitHub said so. A `403` for missing permissions is unchanged.

| GitHub `403` rate limit | Before | Now |
| --- | --- | --- |
| Exit code | `3` | `39`, the exit code for HTTP `429` |
| `--error-format json` type | `authentication_required`, or `authentication_rejected` when only the headers showed the limit | `rate_limited` |
| `http_status` | `403` | `429` |
| `retry_after_seconds` | absent | GitHub's delay, when it sent one |

A script that treated exit `3` from this command as a sign-in problem should
treat exit `39` as a rate limit and retry later.
