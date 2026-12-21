# `asc nominations list` takes one `--status`

`asc nominations list` now refuses several `--status` values before
authentication or any request. As observed on 2026-12-22, Apple accepts exactly
one `filter[state]` value for nominations, so `--status DRAFT,SUBMITTED` always
failed, although the help and the missing-flag error suggested it.

| Command and case | Before | Now |
| --- | --- | --- |
| `asc nominations list --status DRAFT,SUBMITTED` | Apple's 400, exit `10`, `request_failed` (exit `3`, `authentication_required` without credentials) | exit `2`, `invalid_input` |

To list several statuses, run the command once per status. A single `--status`,
several `--type` or `--app` values, and `--next` are unchanged.
