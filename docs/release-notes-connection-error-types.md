# Connection failures are reported as request_failed

With `--error-format json`, a request that got no answer now reports
`"type": "request_failed"` instead of `"type": "command_failed"`. This covers a
refused or dropped connection, a proxy or TLS failure, and a request that ran
out of time. It applies to every command that uses the network, including the
download that `asc install-skills` makes. Exit codes are unchanged, and there is
still no `http_status`.

When a change was sent and the connection or the time limit ended before the
answer, the change may already be applied. The error now says so, and the hint
is to check the current state instead of only to retry.

A script that matched `command_failed` for connection failures should accept
`request_failed`.
