# Error-type and exit-code changes in 7.20.0

Changed in 7.20.0. Scripts that branch on the `--error-format json` error
`type` or on these exit codes need a look.

## Exit code

| Command and case | 7.19.x | 7.20.0 |
|---|---|---|
| `asc web finance transaction-tax download` when the web session broker refuses the request (403) | `1` | `3`, like the other web commands that use a brokered session |
| `asc subscriptions offers introductory create --all-territories` on a subscription with no availability yet | `4` | `1`, like `asc subscriptions pricing availability view` |
| Any error typed `resource_not_found` that App Store Connect did not answer with a 404, such as an in-app purchase or subscription ID, product ID or name that matches nothing in the selected app, a `--version` that matches no App Store version, or a `--locale` with no localization | `1` | `4`, like Apple's 404 |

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
| A value outside a flag's allowed list on any command that validates it against that list, such as `--platform`, `--state`, `--include`, `--fields` or `--sort` (for example `asc status --platform FOO` or `asc versions list --platform FOO`); the JSON hint lists the allowed values | `usage_error` | `invalid_input` |
| A version or app info that belongs to a different app than the selected one | `command_failed` | `invalid_input` |
| `asc auth login --network` when App Store Connect answers the check with 401, or with 403 for a key whose role cannot list apps | `authentication_rejected` (401), `request_failed` (403) | `authentication_required`, like the same response on any other command |
| `asc auth login --network` when App Store Connect answers the check with 404 | `request_failed` | `resource_not_found` |
| `asc web auth export` without `--apple-id`, other last-web-session lookups, and `asc cloudkit auth status`, when the keychain holding the web session cannot be read | no cached web session | the keychain access error, with the step that grants access |
| `asc builds wait` when `--timeout` expires before the build is ready | `command_failed` | `state_not_ready` |
| `asc iap import`, `asc iap versions localizations import` and `asc subscriptions versions localizations import` with a description over 55 characters | App Store Connect's 409, after earlier writes | a usage error (exit `2`) before any request |
| `asc screenshots upload` when time runs out while App Store Connect is still processing a screenshot | `command_failed` | `state_not_ready` |
| `asc metadata validate` on a `--dir` that holds no metadata files | `state_not_ready` | `invalid_input` |
| `asc metadata push` and `asc metadata plan` with a `--dir` that does not exist, whatever `--include` selects | `invalid_input` | `file_not_found` |
| A bare value where a flag-only command needs a flag, such as `asc apps view 123` | `usage_error` | `invalid_input` |
| An unknown or repeated command, or a bare value on a flag-only command, run with `--report junit` when the report file cannot be written | `command_failed` (some cases crashed) | `resource_conflict` when the file already exists, exit code `1` as before |
| `asc asset-library manifest apply` when a placement target changed after planning, and `asc asset-library manifest plan`, `manifest apply` and `videos upload` when the source file changed while being read | `command_failed` | `resource_conflict` |
| `asc ads` spend-risk commands such as `asc ads ad-groups create` and `asc ads keywords create`, and `asc ads ad-accounts update` with a `delegations` payload, run without `--confirm` | `usage_error` | `required_input_missing` |
| `asc subscriptions offers introductory create --all-territories` on a subscription with no availability yet | `resource_not_found` | `state_not_ready`, with the `asc subscriptions pricing availability edit` next step |
| `asc web apps create` with a `--primary-locale` outside the App Store locale list, such as `xx-ZZ` | Apple's error, after sign-in and the Bundle ID check | `invalid_input`, a usage error (exit `2`) before sign-in; `en_us` is sent as `en-US` |
| Any `asc web` command when the web session broker refuses a request (403), including the read that opens the brokered session | varies (`authentication_required` where the command did not handle it) | `dependency_failed`, with a hint not to retry or sign in again |
| `asc storekit` commands with an invalid `--environment` or `ASC_STOREKIT_ENVIRONMENT`, and `asc storekit retention-messaging performance` commands outside `sandbox` | `usage_error` | `invalid_input`, with the accepted environments in the hint |
| `asc storekit` commands with only some of the `ASC_STOREKIT_*` key credentials set | `usage_error` | `required_input_missing` |
| `asc storekit` commands with `--storekit-profile` or `ASC_STOREKIT_PROFILE` while `ASC_STOREKIT_STRICT_AUTH` is set and `ASC_STOREKIT_*` key credentials are present | `usage_error` | `conflicting_input` |

A missing required flag whose error names the command first, such as
`Error: screenshots reorder: --set-id is required`, now reports
`required_input_missing`. See
[release-notes-required-flag-error-type.md](release-notes-required-flag-error-type.md).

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
  the command stops before any write and lists them.
