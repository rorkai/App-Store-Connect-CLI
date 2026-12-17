# Review attachment uploads clean up their own reservation

When `asc review attachments-upload` reserves an attachment and the upload
fails before the commit, because App Store Connect returned no upload
operations or the file transfer failed, the command now deletes that
reservation and reports it:

```text
Deleted reserved attachment ATTACHMENT_ID
```

If that delete fails, the error names the attachment to delete with
`asc review attachments-delete --id ATTACHMENT_ID --confirm`. The command
never deletes an attachment after it tries to commit it.

A 409 on create now suggests checking the review detail's attachments with
`asc review attachments-list --review-detail REVIEW_DETAIL_ID`. A 409 on commit
suggests checking the attachment with `asc review attachments-get`, and
deleting it only if it is not complete.

With `--error-format json`, a reservation without upload operations reports
`"type": "request_failed"` instead of `"type": "command_failed"`. Exit codes
are unchanged.
