# A StoreKit key that Apple refuses exits with auth code 3

Changed in 7.25.0. When Apple answers an `asc storekit` request with HTTP `401`,
the command now exits with code `3` (authentication). It exited with code `1`
before, although the error-handling guide lists `401` as `3` and a missing
StoreKit credential already exits with `3`.

| Case | Before | Now |
| --- | --- | --- |
| Exit code for an HTTP `401` from a StoreKit API | `1` | `3` |
| `--error-format json` error `type` | `request_failed` | `authentication_required` |

The message, the hint about the In-App Purchase key, and `http_status` stay the
same. Every other HTTP status from the StoreKit APIs, `403` and `404` included,
still exits with code `1`.

A script that only checks for a non-zero exit code needs no change. A script that
treated exit code `1` from a StoreKit command as a refused key should check for
`3`.
