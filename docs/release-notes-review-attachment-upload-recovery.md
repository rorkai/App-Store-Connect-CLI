# Review attachment uploads name the list and delete commands on failure

`asc review attachments-upload` now adds a next step when App Store Connect
answers the attachment create or upload commit with 409, or reserves the
attachment without upload operations:

```text
Hint: List the review detail's attachments with `asc review attachments-list --review-detail REVIEW_DETAIL_ID`. Delete an attachment you no longer need, or one this upload left unfinished, with `asc review attachments-delete --id ATTACHMENT_ID --confirm`, then retry the upload.
```

With `--error-format json`, the same text is the error `hint`. A reservation
without upload operations now reports `"type": "request_failed"` instead of
`"type": "command_failed"`. Exit codes and error messages are unchanged.
