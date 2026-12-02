# Telemetry records which request App Store Connect rejected

An `asc` command that fails because App Store Connect rejected a request now
says which request and which error code, without any identifier, message or
value. Events move to schema version 10:

| Field | Value |
| --- | --- |
| `api_method` | `GET`, `POST`, `PATCH`, or `DELETE`; before, only `asc api` set it |
| `api_path_template` | The rejected request's path matched against the path templates of the API schema embedded in the CLI, with every path parameter written `{id}`, or `other`; before, only `asc api` set it |
| `api_error_code` | New. The `code` of the first error Apple returned, such as `ENTITY_ERROR.RELATIONSHIP.INVALID`, or `other` when it is not upper-case words joined by dots and underscores |

For example, a `builds add-groups` run that App Store Connect answers with 422
sends `POST`, `/v1/builds/{id}/relationships/betaGroups` and Apple's code. The
build ID, the group IDs, Apple's error message and detail, and query values are
never sent. This covers every request a command makes, including the lookups
behind `--app --latest` and `--build-number`.

Apart from `asc api`, which records its own request as before, a successful
run, and a run that fails before App Store Connect answers, send all three
fields as `null`. `api_error_code` is also `null` when Apple's response carried
no error code. `asc telemetry disable`, `ASC_TELEMETRY_DISABLED`,
and `DO_NOT_TRACK` work as before. Events queued by an earlier version are sent
as they were written.
