# `analytics download` explains a refused segment link

`asc analytics download` fetches each report segment from a signed, expiring
link that carries no App Store Connect credentials. When the report storage
refuses that link with `401` or `403`, the command now exits `1` instead of
`3`, and its hint says the link was refused instead of asking you to check
the API key's role. A refused link can happen when it expires during a long
download; rerunning the command fetches fresh links. A `404` or `410` from the
storage gets the same hint and keeps its exit code.

| Case | Before | Now |
| --- | --- | --- |
| Exit code for a `401` or `403` segment link | `3` | `1` |
| `--error-format json` type | `authentication_required` | `request_failed` |
| Hint | Check the API key's role | Rerun to get fresh links |

```text
$ asc analytics download --request-id REQUEST_ID --instance-id INSTANCE_ID --all-segments --output-dir report
Error: analytics download: segment "SEGMENT_ID": failed to download report: download request failed with status 403
Hint: App Store Connect's report storage refused the segment download link, which can happen when the signed link expired during a long download; rerun the command to get fresh links.
```

A script that treated exit `3` from `analytics download` as an API key
failure should treat exit `1` with this hint as a refused segment link.
