# Error-type and exit-code changes in 7.20.0

Changed in 7.20.0. Scripts that branch on the `--error-format json` error
`type` or on these exit codes need a look.

## Exit code

| Command and case | 7.19.x | 7.20.0 |
|---|---|---|
| `asc web finance transaction-tax download` when the web session broker refuses the request (403) | `1` | `3`, like the other web commands that use a brokered session |
| `asc subscriptions offers introductory create --all-territories` on a subscription with no availability yet | `4` | `1`, like `asc subscriptions pricing availability view` |
| Any error typed `resource_not_found` that App Store Connect did not answer with a 404, such as an in-app purchase or subscription ID, product ID or name that matches nothing in the selected app, a `--version` that matches no App Store version, or a `--locale` with no localization | `1` | `4`, like Apple's 404 |
| `asc review status` and `asc review doctor` with a `--version` that matches no App Store version | `1` (`command_failed`) | `4` (`resource_not_found`), naming `--version` and listing the app's versions |

## JSON error types

The exit code and the text error are unchanged unless the table says so.

| Command and case | 7.19.x | 7.20.0 |
|---|---|---|
| `asc metadata pull`, `asc metadata push` and `asc metadata plan` with an unsupported `--include` or `--platform` | `usage_error` | `invalid_input` |
| `asc apps info view` with an invalid `--include`, `--fields`, `--age-rating-fields`, `--platform` or `--state`; `asc apps info edit` with an invalid `--platform` or `--state` | `usage_error` | `invalid_input` |
| `asc iap setup --price-point-id` with a price point from a territory other than `--base-territory` | `resource_conflict` (exit `5`) on a rerun | `invalid_input` (exit `2`) before any request |
| `asc subscriptions setup --price-point-id` with a price point from a territory other than `--price-territory` | App Store Connect's error, after the subscription is created | `invalid_input` (exit `2`) before any request |
| `asc subscriptions setup --price-point-id` with a price point from another subscription at a price this subscription lacks | a `set_price` failure after earlier writes | `invalid_input` at `resolve_price_point`, before any price write |
| An invalid or empty `--include` on `asc localizations list` and `view`, and on the `list` and `view` commands under `asc app-events localizations`, `asc product-pages custom-pages localizations` and `asc product-pages experiments treatments localizations` | `usage_error` | `invalid_input` |
| A value outside a flag's allowed list, or separators with no value such as `--include ,`, on any command that validates it against that list, such as `--platform`, `--state`, `--include`, `--fields`, `--sort` or `--output` (for example `asc status --platform FOO`, `asc versions list --platform FOO` or `asc api GET /v1/apps --output yaml`); the JSON hint lists the allowed values | `usage_error` | `invalid_input` |
| A version or app info that belongs to a different app than the selected one | `command_failed` | `invalid_input` |
| `asc web review` subscription and subscription group lookups that fail for a reason other than a missing or ambiguous match, such as a network error or an unexpected response | `resource_not_found` or `invalid_input` when the message happened to contain words such as "not found" or "selector" | the error's own type |
| `asc auth login --network` when App Store Connect answers the check with 401, or with 403 for a key whose role cannot list apps | `authentication_rejected` (401), `request_failed` (403) | `authentication_required`, like the same response on any other command |
| `asc auth login --network` when App Store Connect answers the check with 404 | `request_failed` | `resource_not_found` |
| `asc web auth export` without `--apple-id`, other last-web-session lookups, and `asc cloudkit auth status`, when the keychain holding the web session cannot be read | no cached web session | the keychain access error, with the step that grants access |
| `asc builds wait` when `--timeout` expires before the build is ready | `command_failed` | `state_not_ready` |
| `asc iap import`, `asc iap versions localizations import` and `asc subscriptions versions localizations import` with a description longer than 55 UTF-16 code units (an emoji such as 😀 counts as two) | App Store Connect's 409, after earlier writes | a usage error (exit `2`) before any request |
| `asc screenshots upload` when time runs out while App Store Connect is still processing a screenshot | `command_failed` | `state_not_ready` |
| `asc metadata validate` on a `--dir` that holds no metadata files | `state_not_ready` | `invalid_input` |
| `asc metadata push` and `asc metadata plan` with a `--dir` that does not exist, whatever `--include` selects | `invalid_input` | `file_not_found` |
| A bare value where a flag-only command needs a flag, such as `asc apps view 123` | `usage_error` | `invalid_input` |
| An unknown or repeated command, or a bare value on a flag-only command, run with `--report junit` when the report file cannot be written | `command_failed` (some cases crashed) | `resource_conflict` when the file already exists, exit code `1` as before |
| `asc asset-library manifest apply` when a placement target changed after planning, and `asc asset-library manifest plan`, `manifest apply` and `videos upload` when the source file changed while being read | `command_failed` | `resource_conflict` |
| `asc ads` spend-risk commands such as `asc ads ad-groups create` and `asc ads keywords create`, and `asc ads ad-accounts update` with a `delegations` payload, run without `--confirm` | `usage_error` | `required_input_missing` |
| `asc subscriptions offers introductory create --all-territories` on a subscription with no availability yet | `resource_not_found` | `state_not_ready`, with the `asc subscriptions pricing availability edit` next step |
| `asc subscriptions pricing ppp --territory` with a territory that has no current price | `resource_not_found` (exit `4`) | `state_not_ready` (exit `1`), like `asc pricing ppp` and `asc iap pricing ppp` |
| `asc web apps create` with a `--primary-locale` outside the App Store locale list, such as `xx-ZZ` | Apple's error, after sign-in and the Bundle ID check | `invalid_input`, a usage error (exit `2`) before sign-in; `en_us` is sent as `en-US` |
| Any `asc web` command when the web session broker refuses a request (403), including the read that opens the brokered session | varies (`authentication_required` where the command did not handle it) | `dependency_failed`, with a hint not to retry or sign in again |
| `asc storekit` commands with an invalid `--environment` or `ASC_STOREKIT_ENVIRONMENT`, and `asc storekit retention-messaging performance` commands outside `sandbox` | `usage_error` | `invalid_input`, with the accepted environments in the hint |
| `asc storekit` commands with only some of the `ASC_STOREKIT_*` key credentials set | `usage_error` | `required_input_missing` |
| `asc storekit` commands with `--storekit-profile` or `ASC_STOREKIT_PROFILE` while `ASC_STOREKIT_STRICT_AUTH` is set and `ASC_STOREKIT_*` key credentials are present | `usage_error` | `conflicting_input` |
| `asc pricing current --territory` with a territory that has no current price | `command_failed` | `state_not_ready`, with the `asc pricing current --all-territories` next step |
| `asc localizations update --type app-info --id` with an app info localization that belongs to a different app than the selected one | `command_failed` | `invalid_input`, with a hint to pass `--app` for the app that owns it |
| `asc apps info edit` when one or more locales fail | `command_failed`, without the failed locale's HTTP status | the first failed locale's error type, such as `request_failed` with `http_status`; exit code `1` as before |
| Two flags that cannot be given together: `--name` and `--all` on `asc storekit auth logout`; `--signed-payload` and `--file` on `asc storekit notifications decode`; `--refund-amount` with a `--refund-type` other than `CUSTOM` on `asc storekit advanced-commerce refund`; `--territory` and `--all-territories` on `asc subscriptions offers introductory create`, `update` and `delete`; `--workspace` and `--project` on `asc publish testflight` and `asc publish appstore`; `--metadata-dir` and `--copy-metadata-from` on `asc release stage`; `--legacy` with a v2-only flag on `asc iap list` and `asc iap view`; `--fail-on-breaking` with a development target on `asc cloudkit schema diff` | `usage_error` | `conflicting_input` |

A missing required flag whose error names the command first, such as
`Error: screenshots reorder: --set-id is required`, now reports
`required_input_missing`. See
[release-notes-required-flag-error-type.md](release-notes-required-flag-error-type.md).

## Flags checked before any request

These inputs used to be sent to App Store Connect, or ignored. They now stop
with a usage error (exit `2`) before any request, unless the table says
otherwise.

| Command and case | 7.19.x | 7.20.0 |
|---|---|---|
| `asc review history` with `--version` and `--limit` | `--limit` ignored, because `--version` reads every page | `conflicting_input` |
| `asc testflight review submissions list` with `--build-id` (or its alias `--build`) and `--next` | the build's app looked up, then the page read | `conflicting_input` |
| `asc testflight review submissions list` with only `--next` | a usage error asking for `--build-id` | accepted; reads the page `--next` names |
| `asc apps info view` and `asc build-localizations list` with `--next` and `--locale` | sent | `conflicting_input` |
| `asc testflight beta-groups list --build-id` with `--paginate` | `conflicting_input` | accepted, because the lookup reads every page; only `--paginate=false` is rejected |
| `asc product-pages experiments list` and `create` with `--v2` and `--version-id` | `--version-id` ignored | `usage_error`, naming the `--v2 --app` form |
| `asc product-pages experiments list` and `create` with `--app` but without `--v2` | `--app` ignored | `required_input_missing` for `--v2`, naming the `--v2 --app` form |
| `asc product-pages experiments create` with `--platform` and without `--v2` | `--platform` ignored; a v1 experiment created | `usage_error` |
| `asc iap offer-codes one-time-codes create` with a `--quantity` outside 500 to 25,000 (10 to 10,000 for `SANDBOX`), or an `--expiration-date` that is not after today | App Store Connect's 409 | `invalid_input` |
| `asc iap versions localizations create` and `update`, and `asc subscriptions versions localizations create` and `update`, with a `--description` longer than 55 UTF-16 code units (an emoji such as 😀 counts as two) | sent | `invalid_input` |
| `asc apps update --primary-locale` outside the App Store locale list, such as `xx-ZZ` | sent | `usage_error` |
| `asc migrate export` when reading the app's app info fails | exported without the app info localizations | fails with the read error and writes nothing |

## Retries and suggestions

- A `429` from App Store Connect that says the API key's hourly request limit
  is used up is no longer retried. It fails on the first attempt with the
  hourly-limit guidance, because retrying within seconds only sends more
  requests that App Store Connect rejects.
- An App Store Connect API resource name typed as a command, such as
  `asc ci-build-runs` or `asc subscriptionPrices`, now suggests the `asc`
  commands that manage it instead of only pointing at `asc --help`.
- `asc signing fetch` and `asc signing sync push` with a `--bundle-id` (or
  `--targets-file` identifier) registered on more than one platform now use
  the bundle ID that `--profile-type` can sign: `IOS` or `UNIVERSAL` for iOS,
  tvOS and Mac Catalyst profiles, `MAC_OS` or `UNIVERSAL` for macOS profiles.
  They used the first match, which could create or replace the profile for
  the other platform's bundle ID. When more than one bundle ID still fits,
  the command stops before any write and lists them. An identifier
  registered only on a platform the profile type cannot sign now stops
  before any write with an error naming both platforms, and
  `--match-extensions` skips extensions registered only on such a platform.
- `asc bundle-ids create` no longer answers Apple's 409 by pointing at a
  bundle ID this team registered for another platform. It now says the
  identifier is registered only for that platform and points to
  `asc bundle-ids list --identifier` before choosing a different `--identifier`.
- `asc ads` requests and Apple Ads token requests now wait as long as Apple's
  `Retry-After` or `RateLimit-Reset` header asks. When that is longer than
  `ASC_MAX_DELAY` (30 seconds by default), the command fails at once instead
  of retrying early, like App Store Connect requests. Raise `ASC_MAX_DELAY` to
  wait longer.
- Suggestions that repeat your command line now hide flag values. The one for
  a redundant read verb (`asc cloudkit records view get ...`) and the one for a
  repeated program name (`asc asc ...`) replace every value with the flag's
  placeholder, such as `--webhook WEBHOOK --header HEADER`, because any flag
  can carry a credential. Earlier releases repeated the values.
- `asc iap offer-codes one-time-codes create`, `asc iap offer-codes custom-codes create`
  and `asc subscriptions offers offer-codes generate` report a missing
  `--expiration-date` as `required_input_missing` and an `--environment` other
  than `PRODUCTION` or `SANDBOX` as `invalid_input`. An omitted `--quantity` on
  `asc iap offer-codes custom-codes create` now says `--quantity is required`.

## Other changes

- `asc pre-orders enable` now updates territories concurrently and tries every
  territory even when one fails. It then exits non-zero and lists the updated
  and failed territories. 7.19.2 stopped at the first failure.
- In workflow step `env` values, `${steps.NAME.OUTPUT}` is now replaced with
  that step's output. 7.19.2 passed the text through unchanged. The value
  reaches the step as an environment variable, not as shell text.
- `asc auth export-to-config` now checks that the destination config can be
  read and written before it exports any key. If a later step fails, it keeps
  the private key files it already wrote and lists them in the error, instead
  of deleting key material.
- When App Store Connect rejects the start date of an auto-scheduled
  `asc subscriptions pricing derive` or `asc subscriptions pricing ppp` run,
  the command now plans again for the date Apple names, including which
  territories PPP selects, and writes nothing before that. If Apple moves the
  date a second time, it stops with an error saying no prices were written.
- `asc web auth login` now signs in to Apple Accounts whose first sign-in
  request Apple refuses with `-900007`. It sends that request once more, as
  the browser does.

- Concurrent `asc` processes that write the same config file, such as
  `asc auth switch` while another run records keychain metadata, no longer
  lose each other's changes. Writers now take a lock on a `config.json.lock`
  file beside the config.
- A run without a terminal on a Mac desktop session, such as a script or an
  editor task, now shows the keychain approval dialog when a keychain item
  needs approval. 7.19.x turned prompts off for every run without a terminal.
  Runs started together wait for one dialog, and a read not approved
  within 2 minutes fails with the keychain approval error. Runs in CI, over
  SSH, or without access to the screen still never prompt.
- When `asc screenshots upload` gets no upload operations for a screenshot it
  reserved, or the byte transfer fails, it now deletes that reservation and
  keeps the file pending in the resume receipt, so `--resume` can upload it.
  It never deletes after a commit attempt. See
  [release-notes-media-upload-state-error-types.md](release-notes-media-upload-state-error-types.md).
- `asc auth logout --all` now exits non-zero with the keychain approval hint
  when the current or legacy keychain is locked or refuses access, after it has
  already removed the config credentials. 7.19.2 reported success and left the
  keychain entries in place.
- In `asc submit status`, `asc submit cancel --version-id`, `asc validate`,
  `asc validate subscriptions`, and `asc pricing availability view`, an error
  from page 2 onward of a paged read now starts its message with `page N:`,
  such as `page 2: ...`, like other paged reads. The exit code and the JSON
  error type are unchanged.
- In `asc commands`, the `--description` `maxLength` rule of `asc iap setup`
  and `asc subscriptions setup` now has `unit` `utf16CodeUnits`, replacing
  `graphemeClusters` and `unicodeCodePoints`, because App Store Connect counts
  UTF-16 code units. The `create` and `update` commands under
  `asc iap versions localizations` and `asc subscriptions versions localizations`
  now report the same rule.
