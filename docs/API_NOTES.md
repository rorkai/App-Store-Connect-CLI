# API Notes

Operational contracts, endpoint quirks, filter/include rules, and live-verification status for App Store Connect, Apple Ads, and Developer Portal surfaces.

Dated maintainer canary transcripts, authenticated browser/source captures, and disposable test fixture records live in the repository at [API_CANARY_LOG.md](API_CANARY_LOG.md) and are intentionally excluded from the embedded `asc docs show api-notes` guide to keep CLI output concise.

## Creative video assignment readiness

- A processed `CREATIVE_ASSETS` video can return an explicit `videoAsset: null` while `state` is `PREPARE_FOR_SUBMISSION`, `specId` is populated, and its requested poster is `COMPLETE`. Assignment and exact readback were live-verified for a draft app-version header placement in this state. The frozen schema types `videoAsset` as an optional URI string; the observed null is a provider extension.
- `asset-library manifest apply` accepts this explicit null only with a complete, dimensioned poster and an observable time code matching the requested or retained frame. Missing or empty-string URI fields do not qualify. Standalone video uploads and native preview uploads retain their existing URI-based readiness.
- The library does not expose an original upload checksum. Manifest source keys describe local bytes and poster choices. Remote reuse requires an acknowledged-transfer checkpoint in the retained journal, owned library, generated transaction reference, processing metadata, and observed poster; filename or size matches alone cannot establish content identity.

- Placement lists accept only `PENDING`, `ACTIVE`, `INACTIVE` and `INVALID` for `filter[state]` (live-verified 2026-12-30 on a version localization). The states in the published schema, such as `FAILED` and `PARENT_IN_REVIEW`, are refused with HTTP 400, and Apple's error lists the accepted ones. Finished placements read `ACTIVE`, and replaced placements of a live version read `INACTIVE` (seen live 2027-01-01).
- Manifest apply requires native identity-checked atomic journal replacement. Windows is currently unsupported and fails before provider mutations.

## Enterprise Program API

- `asc auth login --key-type enterprise` (or `ASC_KEY_TYPE=enterprise`) sends requests to `https://api.enterprise.developer.apple.com` with the JWT audience `apple-developer-enterprise-v1`. Enterprise keys are created at developer.apple.com under Users and Access > Integrations, and they work only with this API.
- The API has 40 operations covering bundle IDs, capabilities, certificates, devices, profiles, pass type IDs, users, and user invitations. Other requests fail before any network call with `not available on the Enterprise Program API`, as do notarization and `asc xcode validate`, which use other Apple services. `asc api` skips that check.
- Compared with App Store Connect: no `UNIVERSAL` platform, no G2 Developer ID or Apple Pay certificate types, no `activated` certificate attribute, no `/relationships/` reads, and no app visibility or provisioning access on users or invitations. `asc users invite` takes none of `--all-apps`, `--visible-app`, or `--provisioning-allowed` on an Enterprise key, and `asc users update` takes neither `--visible-app` nor `--provisioning-allowed`. `asc certificates links pass-type-id` is unavailable there; use `asc certificates view --include passTypeId`. The client does not follow redirects on this API.
- Built from Apple's Enterprise Program API 1.0 OpenAPI document and not yet live-verified against an Enterprise account.

## Web App Privacy Data Usage Updates

- `PATCH /iris/v1/appDataUsages/{usageID}` supports only a same-category, same-purpose identity flip between `DATA_LINKED_TO_YOU` and `DATA_NOT_LINKED_TO_YOU` using the `appDataUsages` JSON:API resource and its `dataProtection` relationship (live-verified).
- Tracking, `DATA_NOT_COLLECTED`, and scope changes must use `DELETE` (`204`) + `POST` (`201`); direct `POST` or `PATCH` to `DATA_NOT_COLLECTED` fails with `409 STATE_ERROR`.
- Direct mutations advance `lastPublished` while `published` remains `true` without calling a publish endpoint. Treat `asc web privacy apply` as a published-state mutation.

## Apple Ads Profile Context Isolation

- Named Apple Ads profiles use only the context stored on that profile and never inherit `ads.org_id` or `ads.ad_account_id` from root config or another profile. Profile-less access-token and environment authentication can still use matching root context.

## Public App Store Ranking

- `asc apps public rank` is an unauthenticated storefront read: iOS inspects up to 200 results from the public iTunes `/search` endpoint, while Apple TV uses the undocumented MZStore search endpoint with `X-Apple-Store-Front: <numeric-storefront-id>,33` (available only for countries with a known numeric storefront ID).
- `found: false` means only that the app was absent from the returned result window.

## Analytics & Sales Reports

- Sales Reports require `YYYY-MM` for monthly reports and `YYYY` for yearly reports on the wire; the CLI accepts `YYYY-MM-DD` and reduces it to the live period identifier before sending.
- Vendor number comes from Sales and Trends → Reports URL (`vendorNumber=...`).
- `GET /v1/salesReports` answers 404 when Apple has no file for the period: either it is not published yet (daily reports the next day, weekly on the Monday after, monthly five days after the month ends, yearly six days after the year ends, by about 8 a.m. PT) or the published period had no qualifying sales. Apple's detail does not always tell these apart: an unfinished month returns "There were no sales for the date specified." The CLI keeps the 404 (exit 4) and its hint names the case by the availability schedule plus the latest published period. On 2026-12-28 an unfinished day, week, month, and year all returned "Report is not available yet." instead. Because the monthly answer has varied, `asc analytics compare` counts only a published day or week without sales as zero and keeps a month or year without a report missing. A wrong vendor number returns 500, not 404.
- Summary Sales Report `Developer Proceeds` and `Customer Price` are per unit. `insights` and `analytics compare` use `Units × |per-unit amount|` with `--by-currency` so documented refund rows reduce totals. The commands round each currency total to two decimal places after summing the row amounts. A nonzero amount with zero units may be a partial refund and leaves that currency's total unavailable for the affected period. [Apple’s Summary Sales Report (2026-11-24)](https://developer.apple.com/help/app-store-connect/reference/reporting/summary-sales-report/).
- Sales Reports validates the report type/subtype/frequency/version tuple against Apple's endpoint table. Both `SUBSCRIPTION` `1_3` and `1_4` are accepted (`1_4` is the default and live-verified).
- Use `--paginate` with `asc analytics view --processing-date` (`filter[processingDate]`) to search every report page, or `--next <links.next> --paginate` to resume. Use `--granularity "DAILY,WEEKLY,MONTHLY"` to filter by granularity. Raise `ASC_TIMEOUT` for long runs.

## Finance Reports

Finance reports use Apple fiscal months (`YYYY-MM`), not calendar months. `YYYY` is the fiscal year and `MM` the period within it, and Apple's fiscal year starts in late September, so a published period can be numbered after the current calendar month: on 2026-12-12, `--date 2027-02` returned the report covering 11/01/2026 to 11/28/2026 and `2027-01` the one covering 09/27/2026 to 10/31/2026. Do not validate `--date` against the calendar.

| API `--report-type` | UI Option | `--region` Code(s) |
|---|---|---|
| `FINANCIAL` | All Countries or Regions (Single File) | `ZZ` (consolidated) |
| `FINANCIAL` | All Countries or Regions (Multiple Files) | `US`, `EU`, `JP`, etc. |
| `FINANCE_DETAIL` | All Countries or Regions (Detailed) | `Z1` (required) |
| Not available | Transaction Tax (Single File) | N/A |

- `FINANCE_DETAIL` requires region code `Z1`.
- Transaction Tax reports are not exposed in `/v1/financeReports` or `/v1/salesReports`; use `asc web finance transaction-tax download` or App Store Connect.
- Region codes: `asc finance regions` or https://developer.apple.com/help/app-store-connect/reference/financial-report-regions-and-currencies/.

## Tax Categories and Transaction Tax Reports

- The public API has no tax-category resource or attribute on `apps`, `appInfos`, or `inAppPurchases`. `asc capabilities --area monetization` reports App Information and IAP tax categories as web-session coverage.
- **App Information (`asc web apps tax-category list|view|set`)**:
  - Catalog read: `GET /iris/v1/taxCategories?filter[productType]=APPLICATION&include=subcategories,conditions&limit[subcategories]=100&limit[conditions]=100`.
  - App read: `GET /iris/v1/appTaxCategories/{appId}?include=category,enabledConditions&limit[enabledConditions]=100`. A missing resource means unconfigured (UI default: App Store Software).
  - `set` requires `--confirm`, validates category and condition IDs against the catalog, sends the complete condition set (`enabledConditions.data=[]` when `--condition` is omitted), and verifies via read-back without retrying ambiguous writes. Explicit creation/readback is live-verified; PATCH, condition changes, and account-specific errors remain unverified.
- **In-App Purchases (`asc web iap tax-category list|view|set|reset`)**:
  - Catalog read uses `filter[productType]=ADDON` and preserves the raw JSON:API envelope.
  - `view` reads `GET /iris/v2/inAppPurchases/{iapId}?include=inAppPurchaseTaxCategoryInfo`. Explicit `inAppPurchaseTaxCategoryInfo.data: null` means inherited from the parent app (raw discovery envelope preserved). When configured, the CLI reads `GET /iris/v1/inAppPurchaseTaxCategoryInfos/{taxInfoId}?include=category,enabledConditions,inAppPurchaseV2&limit[enabledConditions]=100` and verifies the owner IAP ID.
  - `set` (`--confirm`) validates against the `ADDON` catalog, creates when inherited or patches when configured, sends at most one write plus one verification read, and skips matching state as a no-op.
  - `reset` (`--confirm`) deletes only the `inAppPurchaseTaxCategoryInfos` override and verifies an explicit-null relationship (no-op when already inherited). Browser contract is verified; final CLI live execution remains unverified.

## Sandbox Testers

- List, view, update, and clear-history use the public v2 API through `asc sandbox`.
- `asc web sandbox create` requires `--first-name`, `--last-name`, `--email`, `--password` (8+ chars with uppercase, lowercase, and digit), and `--territory`. Territory inputs accept alpha-2, alpha-3, or exact English country names and normalize to 3-letter ASC territory codes (limited to verified ASC alpha-3 surfaces).
- Web create runs two `POST /sandbox/v2/account/validateFields` requests followed by `POST /sandbox/v2/account/create` with `firstName`, `lastName`, `acAccountName`, `acAccountPassword`, and `storeFront` (source-backed; live create acceptance is unverified).
- Web list uses `GET /sandbox/v2/provider/account/list?limit=50` (no pagination contract captured; rows include `id` and `isInFamily`).
- `asc web sandbox delete` (`--confirm`) sends `POST /sandbox/v2/account/delete` with `{"ids":[...]}`, refuses family members and incomplete list snapshots, sends one request, and verifies a fresh list. Delete status/body and post-delete disappearance remain unverified against live data.

## App Store Regulations & Permits declarations

- The public OpenAPI snapshot has no medical-device, personal-service, trader, or DSA declaration endpoints (`TerritoryAvailability.contentStatuses` exposes only read-only trader status consequence codes).
- Declarations use the web-session `ppm/complianceform/v1` service with UI headers (`X-Csrf-Itc: itc`, `Origin`, and `/apps/{id}/distribution/info` `Referer`):
  - `asc web apps declarations list`: `GET /ppm/complianceform/v1/accounts/{accountId}/requirements?contentId={appId}`. Prefers `requirementData` matching `contentId`, falling back to empty `contentId`.
  - `asc web apps medical-device view`: `GET /ppm/complianceform/v1/accounts/{accountId}/requirements/{requirementId}/forms?contentId={appId}`, reading `medicalDeviceData.declaration` (`no`, `yes`, or absent) alongside `$[*]`-rooted `constraints`.
  - `asc web apps medical-device set`: uses `POST .../contents/{appId}/requirements/{requirementId}/forms` when `medicalDeviceData.declaration` is absent and `PUT` when present. `--declared false` derives regions from form constraints, preserves existing regional rows, and skips writing when already `no` + `COLLECTED`. `--declared true [--countries-or-regions EEA,GBR,USA] --confirm` limits regions to `EEA`, `GBR`, `USA` (defaulting to all three), updates `registrationInfo` rows, and verifies readback.
  - `asc web apps medical-device region set --app APP_ID --region REGION --input PATH --confirm`: sends `PUT .../forms` with rootfs-anchored `declaration`, localized `supportInfo`, and `registrationNumber` (for `USA`/`EEA`). Requires app-level declaration `yes` and region availability in `$[*].countriesOrRegions`. Performs contact preflight (legal entity, region coverage, non-empty phone/email/address, no missing constraint legal-entity candidates), sends one PUT, and verifies readback. Negative regional and restore paths are live-verified; arbitrary affirmative legal/contact values remain provider-dependent.
- Personal-service declarations (`personalServiceDeclaration`) are not implemented (no live fixture).
- `asc web business dsa status` reads `GET /v1/accounts/{accountId}/sellerInfo`, observed in App Compliance on 2026-11-25. `accountId` is the selected session's public provider ID. The summary contains `traderDeclaration` and each seller's `verificationStatus` and `isEuCovered`, excluding identity, contact, and address data. Missing EU coverage is reported as null. The Business enrollment dialog also requests `POST /ppm/v1/accounts/{accountId}/legalEntities/{legalEntityId}/sellerInfo/metadata`. Trader enrollment requires interactive contact and document verification in App Store Connect.

## App Compliance requirements

- `asc web apps compliance china-publication-permit view`: `GET /iris/v1/apps/{appId}?fields[apps]=appPublicationPermit&include=appPublicationPermit` reads the app and its publication-permit relationship. JSON output preserves the complete envelope, including any included permit data. An unconfigured app returns `data.relationships.appPublicationPermit.data: null`.

- The public OpenAPI snapshot has no App Compliance endpoints. The China mainland Security Assessment and AI Generated or Synthetic Content requirements use the web-session `ppm/compliancerequirements/v1` service, which is separate from `ppm/complianceform/v1` and returns none of its requirements.
- `asc web apps compliance list`: `GET /ppm/compliancerequirements/v1/accounts/{accountId}/requirements?entity_id={appId}` (the app is the snake-case `entity_id` query parameter). `accountId` is the session's public provider ID.
  - Every requirement is returned, answered or not. An unanswered one has `status: PENDING_COLLECT` and no `formId`, `dateSigned`, `lastUpdatedDate`, or `requiredActions`; the service omits empty fields, including `data` itself.
  - `formName` is the only kind key (`SECURITYASF395E`, `AIGENERATEFD1DE`); the CLI maps those two to `SECURITY_ASSESSMENT` and `AI_GENERATED_CONTENT` and reports any other code as-is.
  - `countries` holds ISO 3166-1 alpha-3 codes (`CHN`). Requirement IDs are the same for every app of an account.
  - Live-verified read-only on 2026-11-22 with the same UI headers as the declarations service.
- `asc web apps compliance set` fills the requirement's form the way the website does:
  - `POST .../entities/{appId}/requirements/{requirementId}/metadata` with `{accountId, entityId, requirementId, form: {fields}}` computes the form for a draft and saves nothing. Its `constraints` map is keyed by field ID; each answer that opens more fields is posted again until the form asks for nothing new.
  - Fields are recognized by the key inside `presentation.label` (`PPM.compliance.form.{formName}.field.{key}.label`), never by ID. A field with an unknown key, without `validation.editable`, or a file outside `validation.allowedFileTypes` stops the command before any save.
  - A text or choice field is `{id, sValue}` (`YES`/`NO`; filing type `LARGE` for an LLM, `ALGOR` for an algorithm). A file is `{id, fileContent: {fileData, fileName, fileType}}` with base64 `fileData`; there is no separate upload.
  - A first answer is `POST .../entities/{appId}/forms` with `{accountId, entityId, requirementId, fields}`; a later one is `PUT .../entities/{appId}/forms/{formId}` with `formId` added. The response `data` carries the declaration's `id` and `status`.
  - A requirement at `COLLECTED_VERIFY_PENDING` is refused locally; the website shows it read-only.
  - Every metadata request carries the draft answer, and the last one carries the evidence files, so none of them is a read. `--dry-run` sends only the requirements `GET`, checks the requirement's state and the files' types locally, and never walks the form. Read-only mode (`ASC_READ_ONLY` or `--read-only`) refuses the first metadata request.
  - Files are sent twice: in the last metadata request of the walk and again in the save. An answer with files therefore runs under the upload timeout (`ASC_UPLOAD_TIMEOUT`), and those requests are bounded by it rather than by the per-request web client timeout. A save that fails without an HTTP response is reported as an unknown outcome to check with `compliance list`.
  - The form walk for every answer was live-verified on 2026-11-22 (2 metadata requests for No, 3 for an affirmative Security Assessment, 4 for an affirmative AI Generated or Synthetic Content answer), through a `--dry-run` that still walked the form then; a dry run no longer does.
  - Both save requests were live-verified on 2026-11-22 with a No on the Security Assessment: the first answer was a `POST` (200) that moved the requirement from `PENDING_COLLECT` to `COLLECTED_VERIFY_NOT_NECESSARY` and gave it a `formId`, `dateSigned`, and `lastUpdatedDate`; saving No again was a `PUT` (200) that kept the `formId` and `dateSigned` and advanced `lastUpdatedDate`. A No leaves no `requiredActions`. Saving an affirmative answer with evidence has not been sent live.

- `asc web apps compliance vietnam-license view --app APP_ID` reads `GET /iris/v1/apps/{appId}/vietnamGameLicenseDetail` without query parameters and preserves the Apple JSON envelope. The November 25, 2026 browser capture returned a `vietnamGameLicenseDetails` resource with `license: null` and `licenseUrl: null`. Populated values and write requests have not been captured.

## Web-session API keys

- `asc web api-keys list` combines iris v1 team keys (`GET /iris/v1/apiKeys?include=createdBy,revokedBy,provider&sort=-isActive,-revokingDate&limit=2000`) and iris v2 individual keys (`GET /iris/v2/apiKeys?include=visibleApps,createdByActor,revokedByActor&limit[visibleApps]=3&limit=2000`), following `links.next` internally (no `--paginate`). Use `asc web auth capabilities --key-id` to resolve actor-backed roles when an individual key's `roles` array is empty.
- `asc web api-keys view --key-id` reads `GET /iris/v1/apiKeys/{id}?include=provider` (team keys only). Creation dates are absent from the payload and private key material is never printed.
- `asc web api-keys create-individual --user-id USER_UUID --output-dir DIR --confirm` checks `GET /iris/v1/apiAccesses` (`APPROVED`) plus fail-closed `GET /iris/v1/users/{userUUID}` and session-email preflight, stages a local `0600` PKCS#8 P-256 private key under `--output-dir`, sends `POST /iris/v2/apiKeys` (`{data:{type:"apiKeys"}}`), resolves the single new active key from the actor-filtered v2 list (`filter[createdByActor]=USER:{actorID}`), atomically renames the key to `ApiKey_<KEY_ID>.p8` without replacing existing files, registers the SPKI public key via `PATCH /iris/v2/apiKeys/{KEY_ID}`, and verifies active readback. Uncertain steps retain the local artifact and never retry automatically. Source-backed; live individual key creation remains unverified.
- `asc web api-keys revoke --key-id KEY_ID --type team|individual --confirm` sends `PATCH /iris/{v1|v2}/apiKeys/{id}` with `{"data":{"id":"<id>","type":"apiKeys","attributes":{"isActive":false}}}` after pre-listing the requested family, and verifies inactive post-state without retrying 5xx/transport failures. Team create/revoke is live-verified; individual revoke remains unverified.

## Web app availability (iris)

- `GET /iris/v1/apps/{id}/appAvailabilityV2` returns `availableInNewTerritories` and links-only `relationships.territoryAvailabilities`; `?include=availableTerritories&limit[availableTerritories]=200` fails with 400 `PARAMETER_ERROR.INVALID`. When unconfigured, it can return `data: null` (treated as absent by `asc web apps availability create`).
- Territory availability reads use `GET /iris/v2/appAvailabilities/{id}/territoryAvailabilities?include=territory&limit=200` (follow `links.next`; `filter[available]=true` returns 400 `PARAMETER_ERROR.ILLEGAL`, so filter client-side). `asc web apps delete` uses this collection for its removed-from-sale preflight.
- On the public API, `GET /v1/apps/{id}/appAvailabilityV2` and `GET /v2/inAppPurchases/{id}/inAppPurchaseAvailability` return 404 `NOT_FOUND` naming `type 'appAvailabilities'` or `'inAppPurchaseAvailabilities'` when unconfigured (vs `'apps'` / `'inAppPurchases'` when the parent is missing); `asc pricing availability view` treats the unconfigured shape as an expected negative (exit 1, `state_not_ready`).
- `POST /v2/appAvailabilities` with `releaseDate` but no `preOrderEnabled` on a territory returns 409 "The attribute 'releaseDate' can only be modified when 'preOrderEnabled' is set to true." (live-verified 2026-12-28 on an app that already has availability, next to the already-exists error). `PATCH /v1/territoryAvailabilities/{id}` with `preOrderEnabled: true` and no `releaseDate` returns "releaseDate must be set to a non-null value when preOrderEnabled is true".
- When an app has never had a price schedule, `GET /v1/apps/{id}/appPriceSchedule` returns a synthetic schedule resource, and `GET /v1/appPriceSchedules/{id}/manualPrices` returns 404 `There is no resource of type 'null' with id '{appId}'`. `asc pricing current` treats that (and a direct schedule 404 or missing current base price) as an expected negative (`configured: false` or `reason: no_current_base_price`).
- App bundles have no public API: `GET /v1/appBundles` answers that the resource does not exist. `GET /iris/v1/appBundles?include=appBundleVersions` lists them, but `GET /iris/v1/appBundles/{id}/appBundleVersions` returns 403, so read versions through `include`. Member apps and sale state only come from the legacy `GET /WebObjects/iTunesConnect.woa/ra/appbundles/metadetail/{id}`, whose failures can arrive as HTTP 200 with `statusCode` and `messages.error` set.
- `POST /WebObjects/iTunesConnect.woa/ra/appbundles/createOrUpdate` takes the whole bundle (`adamId`, `vendorIdentifier`, `primaryLocaleCode`, `priceTierStem`, `clearedForSale`, `details`, `memberApps`, `userBundleIcon`) and needs `X-Csrf-Itc: itc`. `memberApps` order is the display order. A current member is `{adamId, priceTier}`; an added app is its `approvedForBundles` row minus the display fields, and that row's `priceTier` is `null`. `inFlightState` can show a pending review while `stateKey` stays `readyForSale`. The website posts a row for all 19 locales, but `details` in `metadetail` holds only stored localizations; `asc web app-bundles apps set` sends those back so a reorder can't add one. Moving the first app changes the primary app: a live swap also changed `copyright` in `metadetail`, and the original order restored it.
- Creating a bundle is the same `createOrUpdate` without `adamId`; the response's `data.adamId` is the new bundle. The website first reads `GET .../ra/appbundles/metareference?adamIds=A,B` for the primary locale, the locales with Apple's default details, and price tiers split into `validPriceTiers` and `invalidPriceTiers` (the page falls back to an invalid one; the CLI asks for `--price-tier` instead), then sends one `details` row per offered locale, `clearedForSale: false`, and `userBundleIcon: {"value": null}`. There is no delete endpoint. Refusals in `messages.error` contain HTML links to the apps.
- Bundle review actions are bodyless `POST .../ra/appbundles/submit/{id}` and `POST .../ra/appbundles/devreject/{id}`. The website only offers them when `metadetail` reports `canSubmit` or `canDevReject`.
- `asc web removed-apps restore` patches `/iris/v1/apps/{id}` with `removed:false`, verifies restoration, and only then POSTs `/iris/v1/userAppPermissions` (`GRANT` or `REVOKE` for `ALL_SILOABLE_USERS`).

## App price schedules (`POST /v1/appPriceSchedules`)

- `POST /v1/appPriceSchedules` replaces the whole schedule. Known HTTP 409 conflict shapes (fixtures in `internal/cli/cmdtest/testdata/pricing_schedule_create_409/`):
  - Past `startDate`: `ENTITY_ERROR.INVALID_START_DATE` (`Interval can not have a start date in the past`).
  - Single future `startDate` without covering today: `ENTITY_ERROR.INVALID_START_DATE` (`Entire timeline must be covered for USA...`).
  - Manual price territory mismatching `baseTerritory`: `ENTITY_ERROR.BASE_TERRITORY_INTERVAL_REQUIRED`.
  - Unknown or cross-app price point ID: `ENTITY_ERROR.NOT_FOUND`.
- A temporary price (`asc pricing schedule create --end-date`) is sent as a contiguous base territory timeline: an optional entry with no `startDate` that ends at the sale start, the sale, and an entry from the sale end with no `endDate`. This follows Apple's `POST /v1/appPriceSchedules` example, where one base territory entry ends on the date the next starts. No live capture exists yet.
- App Store Connect evaluates "today" and schedule interval boundaries at **US Pacific midnight** (`America/Los_Angeles`) with exclusive end dates, and stores an accepted today `startDate` as `null` (also for in-app purchase price schedules, live-verified 2026-12-23). `asc pricing`, `asc app-setup pricing`, `asc iap pricing`, `asc subscriptions pricing`, and `asc validate` all evaluate current/resolved prices and default start dates using the US Pacific date.

## Developer Portal iCloud containers

- `asc web icloud-containers list` sends `POST /services-account/v1/cloudContainers?filter[AND][hidden]=false` (or `true` with `--hidden`) with `X-HTTP-Method-Override: GET`, `teamId`, and `urlEncodedQueryParams=limit=1000&offset=0&sort=name` (bounded first page, no `--paginate`; warns on stderr if continuation/total indicates truncation).
- `asc web icloud-containers create --identifier iCloud.ID --name NAME --confirm` requires the exact `iCloud.` prefix, preflights both visible and hidden collections (failing closed on truncation or existing matches), sends `POST /services-account/v1/cloudContainers` with `{"data":{"type":"cloudContainers","attributes":{"identifier":...,"name":...,"teamId":...}}}` (no root `teamId`), and verifies the new container across both collections without ever retrying (iCloud containers cannot be deleted; live-verified).

## Web-session Resolution Center

- Resolution Center has no public OpenAPI surface; all calls use `/iris/v1` with Apple ID web-session auth and follow `links.next` internally (no `--paginate`).
- Submission scope (`GET /iris/v1/resolutionCenterThreads?filter[reviewSubmission]={id}&include=reviewSubmission`, used by `asc web review show`) and app scope (`GET /iris/v1/apps/{appId}/resolutionCenterThreads?include=appStoreVersions,app,appMessageThreadDetail,build,betaBackgroundAssetReviewSubmission&limit[appStoreVersions]=2000&filter[threadType]=REJECTION_BINARY,REJECTION_METADATA,REJECTION_REVIEW_SUBMISSION,APP_MESSAGE_ARC,APP_MESSAGE_ARB,APP_MESSAGE_COMM,APP_MESSAGE_INFORMATIONAL`, used by `asc web review threads --app`) are distinct; send the exact known-good query shapes because narrowed/modified includes return 400.
- Unsent draft replies live at `GET /iris/v1/resolutionCenterThreads/{threadId}/resolutionCenterDraftMessage?include=resolutionCenterMessageAttachments,fromActor&limit[resolutionCenterMessageAttachments]=1000`. Explicit `data: null` or HTTP 404 means no draft; a response missing `data` is malformed and fails closed. `asc web review threads --drafts` omits signed attachment download URLs.
- Mutations (`POST /iris/v1/resolutionCenterDraftMessages`, `PATCH`/`DELETE` on the draft resource, and `POST /iris/v1/resolutionCenterMessages` with `createFromDraftMessage` for `asc web review reply` and `asc web review drafts create|update|delete`) require `--confirm`, never upload attachments, never retry ambiguous writes, and remain unverified against a live fixture.

## Web-session app create conflicts (`POST /iris/v1/apps`)

- Re-creating an existing app returns HTTP 409 with three `errors[]` entries whose codes are, in order, `ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE`, `ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE`, and `ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.SAME_ACCOUNT` (captured live on 2026-09-29; `detail`, `title`, and `source` were not captured), so `APIError.AllCodes()` must inspect every entry in `errors[]` rather than only the first. `asc web apps create --if-exists skip` keys on either code and resolves the existing app via the public API (`GET /v1/apps?filter[bundleId]=`, then `filter[sku]=`).

## Web-session app distribution method

- `distributionType` (`APP_STORE` or `CUSTOM`) and `educationDiscountType` (`DISCOUNTED`, `NOT_DISCOUNTED`, `NOT_APPLICABLE`) exist only on `/iris/v1/apps/{id}` (no sparse fieldset). Missing `distributionType` is rendered as `unknown` in tables and omitted in JSON.
- `asc web apps distribution set --app APP_ID --method public|private --confirm` preflights `GET /iris/v1/apps/{id}`, rejects `DIRECT_URL` or unknown methods, sends one `PATCH /iris/v1/apps/{id}` with `educationDiscountType` and conditional `distributionType`, and verifies via read-back without retries (uncertain outcomes return `status: "uncertain"`). Source-backed; live mutation remains unverified. Unlisted App Store distribution has no captured endpoint.

## Web-session custom-distribution Apple Account recipients

- Private JSON:API under `/iris/v1` (`customAppUsers` only; `customAppOrganizations` is unsupported):
  - `asc web apps distribution users list --app APP_ID [--paginate]`: reads `GET /iris/v1/apps/{appId}/customAppUsers?limit=100` and validates pagination invariants strictly.
  - `create --app APP_ID --recipient-apple-id APPLE_ACCOUNT --confirm` (`POST /iris/v1/customAppUsers` -> `201`) and `delete --app APP_ID --id RECIPIENT_ID --confirm` (`DELETE /iris/v1/customAppUsers/{recipientID}` -> `204`) require the app to be in `distributionType: CUSTOM` (never switching distribution implicitly), send at most one write without retry, and verify against a fresh complete collection read. Browser contract is live-verified; final CLI live execution remains unverified.

## App transfer status (web session)

- `asc web apps transfer status --app APP_ID` reads `GET /iris/v1/apps/{appId}?include=appTransferRequest` (live-verified for `data: null`). Do not call `/iris/v1/apps/{appId}/appTransferRequest` directly (returns HTTP 409 `ENTITY_ERROR.RELATIONSHIP.INVALID` when no transfer exists). Transfer initiation/acceptance actions have no captured API contract.

## Age-rating location and relationship answers

- OpenAPI 4.6.1 adds `sharedLocation` and `datingAndRelationships` to age-rating declarations. Public `PATCH /v1/ageRatingDeclarations/{id}` accepted boolean values, and an independent GET confirmed persistence on 2026-11-25. Explicit null returned `value cannot be null` even though the update schema marks both attributes nullable.
- Submission readiness requires both answers. Apple requires them for app updates and questionnaire edits from November 19, 2026, with January 12, 2027 as the deadline for every app. [Apple release notes](https://developer.apple.com/help/app-store-connect/release-notes/)
- `asc age-rating edit --shared-location true|false --dating-and-relationships true|false` and canonical `age-rating.json` use boolean values. Omitted fields leave existing answers unchanged. `--all-none` defaults both answers to false and permits explicit overrides.

## Last-compatible version settings (`downloadable`)

- Last-compatible version settings use the nullable boolean `downloadable` attribute on public `appStoreVersions` (`asc versions list/view --output json` and `asc versions update --downloadable true|false`; `--downloadable false` requires `--confirm`). Absent `downloadable` is never defaulted to `true`.
- Live-version lookups query `filter[appStoreState]` and `filter[appVersionState]` in separate requests (Apple combines them with AND) and prefer `appVersionState` (`READY_FOR_DISTRIBUTION`) over `appStoreState` (`READY_FOR_SALE`), while checking `appStoreState` for `PREORDER_READY_FOR_SALE`, `DEVELOPER_REMOVED_FROM_SALE`, and `REMOVED_FROM_SALE`.

## App Store version creation conflicts (`POST /v1/appStoreVersions`)

- Apple returns HTTP 409 `ENTITY_ERROR.RELATIONSHIP.INVALID` ("You cannot create a new version of the App in the current state.") both when an unreleased version already exists for the platform and (with `ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE`) when the version string is already used.
- On an unhandled 409, `asc versions create`, `asc release stage` and `asc publish appstore` make a best-effort 5s paginated read of `GET /v1/apps/{id}/appStoreVersions?filter[platform]=...&limit=200` (which has no `sort` parameter, so pages are sorted client-side by `createdDate`) to name existing/unreleased versions in the diagnostic. `asc release stage --dry-run` makes the same read before planning a create, and refuses the plan when it lists an unreleased version.

## App Store version release settings

- `earliestReleaseDate` takes full hours only. A PATCH with `2027-03-10T14:37:21+01:00` is refused with "The attribute 'earliestReleaseDate' only allows hour precision" (seen live 2026-12-31). It looks at the time as written, not in UTC: `2027-03-11T13:30:00+05:30` is refused, and `2027-03-11T13:00:00+05:30` is accepted and read back as `2027-03-10T23:30:00-08:00`. Changing `SCHEDULED` to `MANUAL` or `AFTER_APPROVAL` clears the date.
- `POST /v1/appStoreVersionPhasedReleases` accepted the first version of an app in `PREPARE_FOR_SUBMISSION` and returned `INACTIVE` with `currentDayNumber` 0 (seen live 2026-12-31), although Apple's API reference says that the resource is not available for a first version.

## Web-session app status history

- `asc web apps history --app APP_ID [--version-id VERSION_ID]` lists versions via `GET /iris/v1/apps/{id}/appStoreVersions` and serially reads `GET /iris/v1/appStoreVersions/{appStoreVersionId}/appStoreVersionStateChanges` (`appStoreState`, `date`, `initiator`), following `links.next` internally. Requires the `AppStatusHistory` role capability; use `--version-id` or raise `ASC_TIMEOUT` for apps with long histories.

## Web-session review submissions (iris)

- `GET /iris/v1/reviewSubmissions/{id}/items` rejects `include=appStoreVersionExperimentV2` with HTTP 400 `PARAMETER_ERROR.INVALID` (live-verified); `asc web review show` omits it and keeps iris-accepted includes (`inAppPurchaseVersion`, `subscriptionVersion`, `subscriptionGroupVersion`).
- The public `GET /v1/reviewSubmissions/{id}/items` accepts `include=appStoreVersionExperiment` alone and `include=appStoreVersionExperimentV2` alone, but answers HTTP 400 for both together: "You cannot include appStoreVersionExperiment and appStoreVersionExperimentV2 at the same time because they reference different versions of the same type." (live-verified 2026-12-23). `asc review history` reads a submission's items again with only the V2 include when an item is still unidentified.

## TestFlight Distribution

- `externalBuildState` cannot be patched on build beta details (`--external-testing` was removed in 5.0.0); manage external distribution via `asc builds add-groups ... --submit --confirm` and `asc builds remove-groups ... --confirm`.
- `POST /v1/builds/{id}/relationships/betaGroups` can briefly return a build-specific 404 right after upload; `asc publish testflight` confirms `GET /v1/builds/{id}` (stopping on `FAILED`/`INVALID`) and retries only that propagation 404 with bounded backoff.
- `asc builds add-groups` preflights build state (and external build beta detail when assigning external groups), failing closed on blockers. On HTTP 422, it performs best-effort diagnostic reads of the build and beta detail. `--dry-run` performs the read-only resolution/preflight without mutating or submitting (`--submit` conflicts with `--dry-run`).
- `GET /v1/apps/{id}/betaFeedbackCrashSubmissions` and `/betaFeedbackScreenshotSubmissions` accept one `filter[build]` value, although the schema types it as an array. Two values are refused with `Too many filters for this type. Only 1 supported.`; `filter[deviceModel]` and `filter[osVersion]` accept several (live-verified 2027-01-01).
- `GET /v1/betaGroups/{id}/betaRecruitmentCriteria` answers a group without criteria with HTTP 200 and `{"data":null,"links":{"self":"..."}}`, not with 404 (live-verified 2027-01-01). `asc testflight recruitment set` then creates the first criteria. `POST /v1/betaRecruitmentCriteria` needs an external group with its public link on; any other group is refused with `betaGroup is required to be external and have public link enabled for this operation` (live-verified 2027-01-01).

## TestFlight beta review submissions

- `GET /v1/betaAppReviewSubmissions` takes a comma-separated `filter[build]`. `asc testflight review submissions list --app` puts the app's 200 most recently uploaded builds in one value: 7,881 bytes of URL, and the next link with `--paginate` is 7,891. Both were answered live on 2026-11-23. The same request answered at 8,271 bytes (210 build IDs) and returned HTTP 500 `An unexpected error occurred.` at 8,466 bytes (215 IDs) and above, not a 414. Keep the `--app` request below 8,192 bytes; `TestTestFlightReviewSubmissionsListAppFullPageOfBuildsFitsOneRequest` pins it. The 3,900-byte bundle ID filter cap (`internal/asc/client_signing.go`) is the CLI's own split threshold, not this limit.
- App Store Connect refuses a submission while another build of the same version waits for or is in beta review (`ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW`), and the API has no request that withdraws one. Besides waiting, `asc` names `asc builds expire` for the other build, and never runs it. Apple documents that an expired build is unavailable for testing, and that only one build of each version can be in review at a time. It does not document that expiring a build in review unblocks the next submission, and that has not been checked live, so the message says so and offers it only for a build nobody needs any more.

## TestFlight asset pack review (`betaBackgroundAssetReviewSubmissions`)

- A `COMPLETE` background asset version has an internal beta release (`READY_FOR_TESTING` at once), an external beta release, and an App Store release. External testers get the version only after Apple reviews its external beta release, which starts in `READY_FOR_BETA_SUBMISSION`. `GET /v1/backgroundAssetVersions/{id}?include=internalBetaRelease,externalBetaRelease,appStoreRelease` returns the three linkages and states in one read (`asc background-assets versions view --include`).
- App Store Connect's "Submit for Review" button, in the pack's External Testing section of the TestFlight tab, sends `POST /iris/v1/betaBackgroundAssetReviewSubmissions` (201). The public API serves the same resource although OpenAPI 4.6.1 omits it:
  - `GET /v1/betaBackgroundAssetReviewSubmissions` is refused with "Allowed operations are: CREATE, DELETE, GET_INSTANCE". The submission ID is neither the version ID nor the release ID. `GET /v1/backgroundAssetVersions/{id}/betaBackgroundAssetReviewSubmission` is refused ("has no allowed operations"), and `include=betaBackgroundAssetReviewSubmission` returned HTTP 500 on a version with an approved submission.
  - A `POST` without relationships returns `ENTITY_ERROR.RELATIONSHIP.REQUIRED` for `backgroundAssetVersion`. With an unknown version ID it returns `ENTITY_ERROR.RELATIONSHIP.INVALID`.
  - With a `READY_FOR_BETA_SUBMISSION` version, the `POST` returns 201 and the external beta release moves to `WAITING_FOR_REVIEW`. A read right after the `POST` may still return `READY_FOR_BETA_SUBMISSION`: once it did, and seven seconds later both the release and the submission read `WAITING_FOR_REVIEW`. `GET /v1/betaBackgroundAssetReviewSubmissions/{id}` returns the submission with `submittedDate` and `state` attributes and `backgroundAssetVersion` and `backgroundAsset` relationships (links only). The submission's `state` goes from `WAITING_FOR_REVIEW` to `APPROVED`; the release's goes to `READY_FOR_TESTING`, and the version that was in external testing before becomes `SUPERSEDED`. The `POST` response is that same document.
  - While one version of a pack is `WAITING_FOR_REVIEW`, a `POST` for another version of the same pack returns HTTP 409 `ENTITY_ERROR.RELATIONSHIP.INVALID` ("backgroundAssetPack is already submitted for beta submission", pointer `/data/relationships/backgroundAssetVersion`), and that version stays `READY_FOR_BETA_SUBMISSION`.
- `asc background-assets external-beta-releases submit` reads the external beta release, then sends `{"data":{"type":"betaBackgroundAssetReviewSubmissions","relationships":{"backgroundAssetVersion":{"data":{"type":"backgroundAssetVersions","id":VERSION_ID}}}}}` only from `READY_FOR_BETA_SUBMISSION`, and reads the release back. It reports `WAITING_FOR_REVIEW`, `IN_REVIEW`, `PROCESSING_FOR_TESTING` and `READY_FOR_TESTING` as unchanged, and refuses any other state, or a version without an external beta release, before any write. After the `POST`, it reads the release back up to eight times, two seconds apart, until it leaves `READY_FOR_BETA_SUBMISSION`, and warns on stderr if it never does.
- App Store Connect Help asks for a build to be submitted for TestFlight review before any asset pack version. For a `READY_FOR_BETA_SUBMISSION` version of an app with no build, the `POST` returned HTTP 500 `An unexpected error occurred.` and created nothing: the release stayed `READY_FOR_BETA_SUBMISSION`. Once a build of the app was waiting for TestFlight review, the same request returned 201.

## TestFlight text validation (What to Test)

- `betaAppLocalizations.description` and `betaBuildLocalizations.whatsNew` reject `<`, uncomposed generic combining marks, supplementary-plane characters (`U+10000`–`U+10FFFF`, including all emoji), Variation Selectors (`U+FE00`–`U+FE0F`), enclosing/keycap marks (`U+20D0`–`U+20FF`), and symbol/dingbat/box/braille/private-use ranges (`U+2400`–`U+245F`, `U+2500`–`U+259F`, `U+2600`–`U+27EF`, `U+2800`–`U+28FF`, `U+2980`–`U+2BFF`, `U+E000`–`U+F8FF`, `U+FFFD`) with 409 invalid-character errors (`Text for whatsNew contains invalid characters` / `Text contains invalid characters/formats`). Representative live probes across these blocks (including `U+1F600`, `U+10330`, `U+20000`, `U+FE00`/`U+FE0E`/`U+FE0F`, `U+20DD`/`U+20E3`, `U+2400`/`U+2440`, `U+2500`/`U+257F`/`U+2588`/`U+2591`, `U+2600`–`U+26FF`, `U+2701`–`U+27BF`, `U+27C2`, `U+2801`, `U+2980`, `U+2A00`, `U+2B00`–`U+2BFF`, `U+E000`/`U+F8FF`, and `U+FFFD`) were rejected, while sampled code points in neighboring blocks (`Arrows`, `Letterlike Symbols`, `Miscellaneous Technical`, `Enclosed Alphanumerics`, `Geometric Shapes`) and script-specific marks (Devanagari, Thai, Hebrew, Arabic, Cyrillic) were accepted (full probe log in [API_CANARY_LOG.md](API_CANARY_LOG.md)).
- `asc builds test-notes create|update`, `asc builds upload --test-notes`, and `asc publish testflight --test-notes` validate before any HTTP call: they NFC-normalize, strip `<` and uncomposed generic combining marks (`U+0300`–`036F`, `U+1AB0`–`1AFF`, `U+1DC0`–`1DFF`, `U+20D0`–`20FF`, `U+FE20`–`FE2F`) with a stderr notice, and exit 2 on rejected symbol/emoji code points without echoing the text.
- `--from-dir` on `asc publish testflight`, `asc builds upload`, and `asc builds test-notes create` reads one UTF-8 `<locale>.txt` file per App Store language and applies the same checks to every file first. It also refuses notes over 4000 characters. That is the limit Apple documents for What's New; Apple's API reference names none for What to Test, and the refusal of a longer text has not been checked live.
- `asc builds test-notes create --from BUILD_ID` copies the notes of another build in every language. It keeps a language that already has other notes in the target build unless `--overwrite` is set; a language without text counts as having no notes. `--dry-run` prints the text and the action for each language without writing.
- Before writing What to Test, the CLI ensures `betaAppLocalizations` exists for the locale (`filter[app]` + case-insensitive `filter[locale]`), creating it if absent and re-checking on `POST /v1/betaAppLocalizations` HTTP 409 (which can mean either duplicate or invalid locale).

## App encryption declarations (`appEncryptionDeclarations`)

- `POST /v1/appEncryptionDeclarations` answers 409 `ENTITY_ERROR.ATTRIBUTE.INVALID` with `Cannot create appEncryptionDeclarations unless either containsProprietaryCryptography is True or containsThirdPartyCryptography and availableOnFrenchStore are both True`. Live-verified on 2026-12-28 without proprietary cryptography for all three refused combinations: no third-party cryptography without and with the French store, and third-party cryptography without the French store. `asc encryption declarations create` refuses them before any request.

## App Store version text (`appStoreVersionLocalizations`)

- `GET /v1/apps/{id}/searchKeywords` refuses a request unless it has exactly one `filter[platform]` and one `filter[locale]` value ("Filter 'locale' is required for this operation", "must have exactly one value"), although the OpenAPI schema marks both optional and types them as arrays. A bare language such as `en` returns an empty list (live-verified 2026-12-28).
- An update whose `whatsNew` contains an HTML comment (`<!-- … -->`) is refused: `An attribute value has invalid characters.: What's New In This Version in English (U.S.) must not contain markup language (for example, HTML tags).` Seen on 2026-12-19 through `asc release stage --metadata-dir`, which had already created the version. App Store Connect Help says of the description that "HTML format isn't supported"; no API refusal of description markup has been recorded. `asc metadata validate` reports markup in `whatsNew` as an error and in `description` as a warning.

- `marketingUrl` is refused with "does not match the uri pattern must be a valid RFC 3986 URI" when it contains one of `|`, `"`, `<`, `>`, `\`, `^`, `{`, `}`, a backtick, a non-ASCII letter in the path, a non-ASCII host, `[`, or a `%` that escapes nothing, such as `https://example.com/100%`. `supportUrl` answers the same. The percent-encoded form and the `xn--` host are accepted (live-verified 2026-12-28).
- `privacyPolicyUrl` and `privacyChoicesUrl` of an app info localization (`appInfoLocalizations`) follow another rule. `https://example.com/ü`, `https://exämple.com/`, `ftp://example.com/x`, the percent-encoded form, and a `%` that escapes nothing (`https://example.com/100%`) are accepted. A URL without a scheme, a `mailto:` address, U+FFFD, and each of `|`, `"`, `<`, `>`, `\`, `^`, `{`, `}`, and the backtick are refused with "'privacyPolicyUrl' is invalid. Check the URL and try again." (live-verified 2026-12-28).

## App Store review details (`appStoreReviewDetails`)

- `notes`: rejected over 4000 characters; `asc review details-create` and `details-update` count Unicode characters of trimmed text with CRLF as 1 (`validation.ReviewNotesLength`) and exit 2 before sending when over 4000.
- Contact fields: `details-create` with default `--if-exists fail` requires non-blank `--contact-first-name` and `--contact-phone` before `POST /v1/appStoreReviewDetails` (`--if-exists skip|update` and `details-update` are exempt).
- `demoAccountRequired`: `asc review details-create` sends `false` when no demo flag is given, as its help says; a detail created without the attribute has been read back as `true`. `--if-exists update` does not add it to an existing detail.
- `contactEmail`: an update that sets it to an empty string or null answers 409 `ENTITY_ERROR.ATTRIBUTE.REQUIRED`, `You must provide a value for the attribute 'contactEmail' with this request` (live-verified 2026-12-28). A create without it was not checked: a new version copies the review details of the app's existing version, so a create there answers `STATE_ERROR.ALREADY_EXISTS`. The CLI leaves it to App Store Connect.
- `contactPhone`: `+1` numbers written with digits and standard separators must have exactly 10 digits after `+1`; other country codes and numbers without `+` are left to App Store Connect.

## Web-session App Sandbox Information (`appSandboxEntitlementUsages`)

- The App Sandbox Information rows of a macOS version are `appSandboxEntitlementUsages` resources related to the version's `appStoreReviewDetails`; the public API rejects both `/v1/appSandboxEntitlements` and the `appSandboxEntitlementUsages` relationship. `asc web review sandbox-entitlements` uses `/iris/v1` with the `X-CSRF-ITC: [asc-ui]` header App Store Connect's web client sends:
  - `GET /iris/v1/appStoreVersions/{id}?fields[appStoreVersions]=platform,appStoreReviewDetail&include=appStoreReviewDetail` gives the platform and the review detail ID in one read (unknown version: 404 `NOT_FOUND`). Commands refuse non-`MAC_OS` versions and versions without review details.
  - `catalog` reads `GET /iris/v1/appSandboxEntitlements?limit=200` (96 keys with an `optional` boolean when captured). `list` reads `GET /iris/v1/appStoreReviewDetails/{id}/appSandboxEntitlementUsages?include=appSandboxEntitlement&limit=200`; without the include, rows carry no entitlement linkage. Both reads fail closed when `links.next` or `meta.paging.total` reports another page.
  - `set` sends `POST /iris/v1/appSandboxEntitlementUsages` with `attributes.justification` and `appStoreReviewDetail` plus `appSandboxEntitlement` relationships, or `PATCH /iris/v1/appSandboxEntitlementUsages/{id}` with `attributes.justification` only; `delete` sends `DELETE /iris/v1/appSandboxEntitlementUsages/{id}`. App Store Connect's server validation codes include `justification_empty`, `justification_length_not_met`, and `justification_length_exceeded`.
  - Live-verified on 2026-10-27: a built-CLI canary read the catalog and rows, then created, left unchanged, updated, and deleted one row on a macOS version in `PREPARE_FOR_SUBMISSION`, verifying each step with a fresh read and restoring the original rows. A non-`MAC_OS` version is refused before any write.

## Web-session App Motion Information (`hasHighMotionLabel`)

- A visionOS version's App Motion Information is the `hasHighMotionLabel` attribute of `appStoreVersions` (`null` until answered, then `true` or `false`). App Store Connect shows the section only on `VISION_OS` versions and blocks submission while it is missing (`ITC.apps.validation.hasHighMotionLabel.missing`). The public API rejects it: `fields[appStoreVersions]=hasHighMotionLabel` returns "'hasHighMotionLabel' is not a valid field name", and the default attributes omit it.
- `asc web apps motion` uses `/iris/v1` with the `X-CSRF-ITC: [asc-ui]` header App Store Connect's web client sends:
  - `view` and the preflight of `set` read `GET /iris/v1/appStoreVersions/{id}?fields[appStoreVersions]=platform,hasHighMotionLabel`. Commands refuse non-`VISION_OS` versions, a response missing `hasHighMotionLabel`, or a value that is neither null nor a boolean.
  - `set` sends `PATCH /iris/v1/appStoreVersions/{id}` with `{"data":{"type":"appStoreVersions","id":ID,"attributes":{"hasHighMotionLabel":BOOL}}}`, the request of the web client's Edit App Motion Information dialog, then verifies the value with a fresh read. The web client offers no way to clear an answer.
  - Live-verified on 2026-11-29: a built-CLI canary answered `false` on a visionOS version in `PREPARE_FOR_SUBMISSION` (`updated`, then `unchanged`), confirmed by a fresh read and the App Store Connect version page. A non-`VISION_OS` version is refused before any write.

## Game Center

- Endpoints resolve Game Center detail via `/v1/apps/{id}/gameCenterDetail` (404 when disabled; `asc game-center details list` has no pagination flags).
- Achievements, leaderboards, and leaderboard sets require creating a release resource to go live; image uploads use reserve → upload → commit.
- `challengesMinimumPlatformVersions` on `gameCenterDetails` is a replace-only `PATCH` relationship (GET is rejected) that requires live `appStoreVersions` linkages (rejects `gameCenterAppVersions` and non-live versions with `ENTITY_ERROR.RELATIONSHIP.INVALID.MIN_CHALLENGES_VERSION_MUST_BE_LIVE`).
- On `gameCenterDetails`, `defaultLeaderboard` and `defaultLeaderboardV2` are one value seen through two relationships: setting either changes both on read-back, and a `PATCH` with both returns 200 but keeps only the V2 value. `asc game-center details update` rejects passing a V1 flag with its V2 counterpart, and treats `defaultGroupLeaderboard`/`defaultGroupLeaderboardV2` the same way.
- Leaderboard-set member localizations have no direct GET; `view --id` resolves the parent leaderboard and set, then scans the filtered collection. Group challenge relationships are read-only; use `asc game-center challenges create --group-id`.

## Apple Ads Platform API v1

- Platform API v1 (`https://api.ads.apple.com/v1/`) is the only `asc ads` transport. Release 6.0.0 removes `asc ads v5` ahead of Apple's scheduled Campaign Management API v5 retirement on January 26, 2027; any `asc ads v5 ...` invocation exits 2 with a removal error that names the v1 replacement from the ledger in `internal/cli/ads/v5_removal.go` (see `docs/release-notes-apple-ads-v5-removal.md`).
- Account-scoped v1 calls send `X-AP-Context: adAccountId=<AD_ACCOUNT_ID>;` resolved from `--ad-account`, `ASC_ADS_AD_ACCOUNT_ID`, profile `ad_account_id`, or root `ads.ad_account_id` when no profile is selected (`--org` / `ASC_ADS_ORG_ID` are never fallbacks).
- `POST /v1/ad-accounts` omits `X-AP-Context`, whereas `GET`/`PUT /v1/ad-accounts/{id}` require `X-AP-Context: adAccountId=<id>;` matching `{id}`.
- `asc ads auth login --network`, `asc ads auth status --validate`, and `asc ads auth discover` call `GET /v1/me` (and `GET /v1/acls` for `discover`) without `X-AP-Context` (`ASC_ADS_ACCESS_TOKEN` skips OAuth token exchange).
- V1 report pagination belongs in the JSON request body (no `--paginate` flag). Negative keywords use a single v1 resource. Apple supports [keyword and negative-keyword bulk-delete endpoints](https://developer.apple.com/documentation/Apple-Ads-Platform-API/bulk-operations-endpoints); the CLI currently exposes per-ID deletes and no dedicated bulk-delete command. Product-page countries/devices and custom impression-share report list/view have no one-command v1 replacement. The removed `asc ads v5 reports preset` maps to the `asc ads reports apps` command for its former `--level`; the two ad-group-specific keyword levels map to v1's consolidated `keywords` or `search-terms` report.
- `--org`, `ASC_ADS_ORG_ID`, and profile `org_id` only feed the selected organization that `asc ads auth status` and `asc ads auth discover` report; no request sends an `orgId` context.
- 2026-12-28: `asc` refuses recommendation queries and keyword and target CPA suggestion queries without both `promotedObjectId` and `promotedObjectType` filters, and phrase and category suggestion queries of `queryType` `SUGGESTION` without them. Apple's reference documents HTTP 400 for a missing required filter; not checked against a live answer.
- 2026-12-30: Apple's reference also documents these limits, which `asc` does not check: it sends the file, and names the rule in the command help and after an HTTP 400. Not checked against a live answer. A `promotedObjectId` or `promotedObjectType` filter takes only `EQUALS` (daily budget recommendations take `promotedObjectId` `IN` too). A `campaignId` filter takes only `EQUALS` in keyword and negative keyword queries. An `adGroupId` filter in keyword queries takes no null check and no `NOT_EQUALS`. Search term reports take no `EMPTY_METRICS` and no sorting by `id` or `creationTime`.
- 2026-12-28: `asc ads change-history find` refuses a query without both `eventTime` and `entityType` filters. Apple's reference documents HTTP 400 for it; not checked against a live answer.
- 2026-12-30: `asc ads insights low-volume-search-terms find` refuses a query without a `promotedObjectId` filter, which Apple's reference marks as mandatory. Its reference says `sorting[].order`, but so does the one of Search Term Popularity, which accepts only `sortOrder`. No live answer is recorded yet, so asc sends either key as written.

## Authentication & Rate Limiting

- App Store Connect JWTs are valid for 10 minutes. `--api-debug` / `ASC_DEBUG=api` logs `X-Rate-Limit` to stderr. A 429 whose `X-Rate-Limit` reports `user-hour-rem:0` names the hourly limit in the error and tells the caller to stop parallel `asc` calls on that key and wait, because backoff retries cannot outlast an hourly quota. A 429 with a `Retry-After` says to wait at least that long. The advice to raise `ASC_MAX_RETRIES` is added only when the automatic retries ran out, not when `ASC_MAX_RETRIES=0` turns them off, nor when the wait exceeds `ASC_MAX_DELAY` or the time left for the request. Any other 429 that reaches the caller says to wait, or to raise `ASC_MAX_RETRIES` or `ASC_BASE_DELAY` for a longer backoff, and points to `--retry-log`.
- Retries (`ASC_MAX_RETRIES`, `ASC_BASE_DELAY`, `ASC_MAX_DELAY`, `ASC_RETRY_LOG`; `ASC_MAX_RETRIES=0` disables):
  - HTTP 401 for an API key that was accepted earlier in the same run is retried with a newly signed token, for reads and writes (a 401 means that the request was not applied: RFC 9110, section 15.5.2). A valid key can get this answer in the middle of a long run; the cause on Apple's side is not known. A 401 on the first request fails at once, and so does every 401 after the retries or the time ran out until a request succeeds again. Tokens from `ASC_BEARER_TOKEN` are not retried.
  - GET/HEAD retry transient 408/429/5xx and transport errors.
  - Ordinary POST/PATCH/PUT/DELETE replay only on 429 (ambiguous 408/5xx and transport errors are not replayed); explicitly idempotent mutations retry transient failures.
  - `asc subscriptions pricing equalize`, `derive`, and `ppp`, `prices import` and bulk `prices delete` in the same group, `asc subscriptions offers introductory import` and bulk `create`, `update`, and `delete`, `asc analytics view`, and `asc analytics download` pause all workers when those retries run out on a 429: 30 seconds, then up to three times 60 seconds. A `Retry-After` over 60 seconds or over a changed `ASC_MAX_DELAY`, or a used-up hourly limit, ends the wait at once.
  - Presigned `uploadOperations` PUT parts retry per part on 408/429/500/502/503/504 and transient transport errors within `ASC_UPLOAD_TIMEOUT`.
  - Unauthenticated public storefront GET commands retry 429/5xx and honor seconds or HTTP-date `Retry-After` up to `ASC_MAX_DELAY`.
- Concurrency: clients cap ordinary mutating requests at 8, with an opt-in bulk ceiling of 16 (`asc.WithBulkMutatingRequestLimit`) used by per-territory availability PATCH fan-out (`PATCH /v1/territoryAvailabilities/{id}`; bulk `POST /v2/appAvailabilities` on already-configured apps is unverified).

## Profiles and certificates list filters

- Bundle IDs have no `app` relationship, although the published schema lists one (checked live on 2026-12-28): `GET /v1/bundleIds/{id}/app` answers 404 "The relationship 'app' does not exist on resource 'bundleIds'", and `include=app`, `fields[bundleIds]=app` and `fields[apps]` on `GET /v1/bundleIds` answer 400. `asc bundle-ids app view` finds the app by its identifier instead.
- Apps have no `appEncryptionDeclarations` relationship path, although the published schema lists one (checked live on 2027-01-01): `GET /v1/apps/{id}/appEncryptionDeclarations` answers 404 `PATH_ERROR` "The relationship 'appEncryptionDeclarations' does not exist". `asc encryption declarations list --app APP_ID` reads the same declarations through `/v1/appEncryptionDeclarations`.
- `GET /v1/profiles` and `GET /v1/certificates` reject `filter[platform]`; only Bundle ID list accepts `filter[platform]` (including `UNIVERSAL`).
- Provisioning profile names generated by `signing fetch` / `signing sync` and explicit `profiles create --name` values are capped at 64 Unicode code points.
- Provisioning profile names are unique across the account, and an `INVALID` profile keeps its name until it is deleted. `POST /v1/profiles` rejects a held name with "Multiple profiles found with the name '...'. Please remove the duplicate profiles and try again." (captured live on 2026-10-30; both rejections used `IOS_APP_STORE`, so whether the rule also spans profile types is unverified). Default names therefore carry the bundle ID, and a create rejected for a held default name retries with a numbered name, as in `IOS_APP_STORE-20261030-2-com.example.app`.

## Builds

- `GET /v1/apps/{id}/builds` has no defined order and rejects `sort` with 400 `PARAMETER_ERROR.ILLEGAL`; always query latest builds via `GET /v1/builds?filter[app]={id}&sort=-uploadedDate&limit=1`. Relationship endpoints and top-level collections frequently accept different `sort`/`filter` parameters.
- Build resources and `GET /v1/buildBundles/{id}/buildBundleFileSizes` do not identify `UIDeviceFamily` (iPhone-only builds still list iPad `deviceModel` rows); `asc validate` reads `UIDeviceFamily` from `--ipa` when checking required iPad screenshots.
- Build Upload API reads (`/v1/buildUploads*`, `/v1/buildUploadFiles*`, `/v1/apps/{id}/buildUploads`, `/v1/apps/{id}/relationships/buildUploads`) intermittently return a false 404 `There is no resource of type 'apps' with id '…'`. Top-level reads retry that `type 'apps'` 404 directly; app-scoped reads first verify `GET /v1/apps/{id}` once and retry only when the app exists.
- `GET /v1/builds/{id}/diagnosticSignatures` accepts one `filter[diagnosticType]` value, although the schema types it as an array. Two values return HTTP 400 `A parameter has an invalid value: filter[diagnosticType] contains more than one value` (live-verified 2027-01-01).

## Xcode Cloud workflows

- **Public `/v1/ciWorkflows` quirks**:
  - `GET /v1/ciWorkflows/{id}` omits `data` linkages on relationships unless `?include=product,repository,xcodeVersion,macOsVersion` is requested (all four are required by `POST /v1/ciWorkflows`), and emits `null` for optional non-nullable create properties (`destination`, `testConfiguration`, `filesAndFoldersRule`) that `workflows duplicate` must strip.
  - TestFlight post-actions (`post_actions[].deployment_config.testflight_deployment_ids`, whose `beta_group_ids` match public `betaGroups` IDs; `beta_tester_ids` equivalence is unverified) and workflow-scoped env vars/secrets exist only on private `/ci/api/` payloads (`asc web xcode-cloud env-vars`).
- **Private `/ci/api` web-session surfaces**:
  - `asc web xcode-cloud scm providers list` (`GET /ci/api/teams/{teamID}/scm-providers-v2`) and `connection-status` (`GET .../scm-providers/{providerID}/connection-v2`): read-only, no pagination; provider contract is browser-verified, CLI live execution unverified.
  - `asc web xcode-cloud settings next-build-number show|set`: `GET` and bodyless `PUT .../products/{productID}/next-build-number?next_build_number=N` (`--confirm`; requires `N` > current, verifies read-back, and redacts any returned TestFlight URL).
  - `asc web xcode-cloud settings version-aliases list|view|create|update|delete`: uses `/ci/api/teams/{publicProviderID}/products/{productID}/configuration-options/version-aliases-v3` (`?limit=100` on list, no `--paginate`; detail `GET`/`PUT`/`DELETE` on `.../{versionAliasID}`). Saves `{name,type,build,locked}` with trimmed `name` (1–40 UTF-16 code units) and `type` in `macos_version|xcode_version`. Mutations require `--confirm`, never retry 408/5xx, and reconcile via read-back (or 404 on delete). Source-captured; live alias mutations remain unverified.

## Devices

- Devices have no DELETE endpoint; enable or disable via `PATCH`. Registration requires a UDID (iOS) or Hardware UUID (macOS). Resetting the device list is portal-only once per membership year, and disabling does not free slots.

## In-app events

- Live-verified on a draft event: the schedule must follow `publishStart <= eventStart < eventEnd`. A `publishStart` after `eventStart` answers 409 `ENTITY_ERROR.ATTRIBUTE.INVALID.TERRITORY_SCHEDULES_TIMESTAMPS_OUT_OF_ORDER` at `/data/attributes/territorySchedules[0]/eventStart`, even when all dates are in the future.
- Live-verified on a clip whose `videoDeliveryState` was `COMPLETE`: `PATCH /v1/appEventVideoClips/{id}` with a valid `previewFrameTimeCode` answered 500 and left the time code unchanged, also when it repeated the stored value. Sending `uploaded: true` with it answered `STATE_ERROR.APP_EVENT_ASSET_UPLOAD_NOT_ALLOWED`. Whether another clip state accepts the change is not known.

## Video poster frame times

Live-verified on 2026-12-28 on a test app:

- Times with milliseconds (`00:00:02.500`) are refused. Asset Library videos answer "is not a valid timecode. Use the 'HH:MM:SS:FF' format", app previews answer "Invalid format!", and in-app event clips refuse them too.
- Asset Library videos accept a time after the end of the video (`00:00:40:00` for 16 seconds) and a frame number at or above the frame rate (`00:00:03:45` at 30 frames per second) at the upload, and the asset fails after processing.
- In-app event clips with 24 frames per second were refused after processing with every poster frame tried, and accepted with 30.

## Featuring nominations

- `GET /v1/nominations` accepts exactly one `filter[state]` value, although the OpenAPI schema types it as an array: several values fail with 400 "Expect one of DRAFT,SUBMITTED,ARCHIVED" (observed live on 2026-12-22). `filter[type]` and `filter[relatedApps]` accept several.

## Including availability in purchase reads

- A read of `/v1/apps/{id}/inAppPurchasesV2`, `/v2/inAppPurchases/{id}`, `/v1/subscriptionGroups/{id}/subscriptions` or `/v1/subscriptions/{id}` that includes `inAppPurchaseAvailability` or `subscriptionAvailability` is answered with 404 as a whole when one item has no availability yet, and the detail names the ID from the path (live-verified 2026-12-28). `/v1/apps/{id}?include=gameCenterDetail` is answered normally for an app without Game Center.

## In-app purchase and subscription review notes

- `reviewNote` on `/v2/inAppPurchases` and `/v1/subscriptions` holds at most 4000 UTF-8 bytes. A longer note is answered with a bare 500 `UNEXPECTED_ERROR` on create and update, and nothing is saved (live-verified 2026-12-28: 2000 two-byte characters are accepted and 2001 are not). `asc` checks this before sending (`validation.ProductReviewNoteOverLimit`).

## Subscription Offer Codes

- `POST /v1/subscriptionOfferCodes` requires the `prices` relationship for all modes: `FREE_TRIAL` must omit `subscriptionPricePoint` (`--prices "DEU,FRA"`, otherwise 409 `ENTITY_ERROR.RELATIONSHIP.INVALID`), while paid modes require `--prices "DEU:PRICE_POINT_ID"`.
- Apple enforces one-time use code batch sizes server-side (`POST /v1/subscriptionOfferCodeOneTimeUseCodes`, `numberOfCodes`): production batches must be 500–25,000 codes and `environment=SANDBOX` batches 10–10,000. Smaller production batches fail with `Invalid number of codes`.
- Apple's App Store offer code redemption URL format is `https://apps.apple.com/redeem?ctx=offercodes&id=<APP_ID>&code=<CODE>`.

## Introductory, Promotional, and Win-Back Offers

- `POST /v1/subscriptionIntroductoryOffers` refuses `PAY_AS_YOU_GO` and `PAY_UP_FRONT` without `subscriptionPricePoint` (`ENTITY_ERROR.RELATIONSHIP.REQUIRED`), with or without a territory. `FREE_TRIAL` accepts a price point (live-verified 2026-12-23).
- `POST /v1/subscriptionPromotionalOffers` refuses inline `FREE_TRIAL` prices that have a `subscriptionPricePoint`, and inline paid prices that lack one (live-verified 2026-12-23).
- `POST /v1/winBackOffers` refuses `customerEligibilityTimeSinceLastSubscribedInMonths` unless both `minimum` and `maximum` are set. It also refuses every offer for a subscription that was never approved (`STATE_ERROR.NON_APPROVED_SUBSCRIPTION`), so no accepted create was seen (checked live 2026-12-23).

## Monthly Subscriptions with a 12-Month Commitment

- Exposed via `subscriptionPlanAvailabilities` (`/v1/subscriptions/{id}/planAvailabilities`) with `planType=MONTHLY` (upfront availability stays on `subscriptionAvailability`).
- `/v1/subscriptionPricePoints/{id}/adjustedEqualizations` accepts only `filter[planType]=MONTHLY` (rejects `UPFRONT`).
- Unavailable in `USA` and `SGP`; the CLI strips both territories before writing monthly-commitment plan availability. A `MONTHLY` plan that names `SGP` is refused with a 409 (`The provided territory is not supported for your subscription and planType. (Territory: SGP)`), and the other 173 territories are accepted (live-verified 2026-12-28).

## Introductory Offer End Dates

- `subscriptionIntroductoryOffers` accepts only `null` or a future date as `endDate`; Apple refuses past dates and today (checked live 2026-12-23). How it answers a new end date on an offer that has already ended was not tested. Bulk `introductory update` skips those offers.
- The end date itself is free: in one territory, an offer may start on the day another one ends, whichever of the two is created first. An offer that starts a day earlier, or ends a day later, gets a 409 `STATE_ERROR` (`overlaps with existing offer's DateRange`; checked live 2027-01-01). An existing offer whose end date is today was not tested.
- A territory holds one future offer. A second one that starts after today gets a 409 `STATE_ERROR` (`There is an future intro offer with same country`), even when the dates are far apart or only share a day. With one running and one future offer, a third one between them gets a 409 too (`Create new introductory offer is not allowed for given territory USA.`; checked live 2027-01-01).

## Review screenshot transparency

- A subscription App Review screenshot (`POST /v1/subscriptionAppStoreReviewScreenshots`) with translucent pixels fails delivery with `assetDeliveryState.errors` `[{"code":"IMAGE_INCORRECT_DIMENSIONS","description":"IMAGE_INCORRECT_DIMENSIONS"}]` even at a documented size: a translucent RGBA 1242x2688 PNG failed, while the same size as RGB, and as RGBA with every pixel opaque, reached `COMPLETE` (observed 2026-12-04). The failed screenshot stays attached until it is deleted. The review screenshot create and update commands name transparency as the likely cause when the uploaded file has translucent pixels.
- Images far below the documented screenshot sizes, such as 402x874 and 638x1386, fail delivery with `IMAGE_INCORRECT_DIMENSIONS` as well. asc refuses an image that is under two thirds of every documented size of its shape, and only warns about other undocumented sizes.

## Subscription Plan Availability

- `POST /v1/subscriptionPrices` accepts a price for a territory where the subscription is not available. With only `USA` and `CAN` available, prices were set in all 175 territories and the availability did not change (live-verified 2027-01-01).
- `GET /v1/subscriptions/{id}/planAvailabilities?include=availableTerritories` caps `limit[availableTerritories]` at 50; complete territory lists require `GET /v1/subscriptionPlanAvailabilities/{id}/relationships/availableTerritories` or `GET /v1/subscriptionPlanAvailabilities/{id}/availableTerritories` (`limit=200`, cursor-paginated; the latter backs `plan-availability available-territories`).
- `PATCH /v1/subscriptionPlanAvailabilities/{id}` replaces `availableTerritories` wholesale and allows only `availableInNewTerritories` as a mutable attribute (`planType` is create-only, and `availableInNewTerritories` is unsupported for `MONTHLY`). `set` verifies territories via the paginated relationship endpoint and `availableInNewTerritories` via a fresh resource GET.
- Removing an approved subscription from sale (emptying `availableTerritories`) requires the Account Holder web session (`asc web subscriptions availability remove-from-sale` on `/iris/v1`).
- `POST /v1/subscriptionPlanAvailabilities` with `planType=UPFRONT` returns `409` `ATTRIBUTE.REQUIRED` when `availableInNewTerritories` is missing, although the OpenAPI schema marks only `planType` as required. `MONTHLY` creates omit the attribute.

## Developer Portal session (web session)

- Bundle IDs, Services IDs, Website Push IDs, App Groups, iCloud containers, and agreements bootstrap CSRF and team context via `POST /services-account/QH65B2/account/listTeams.action`. Same-origin HTTPS redirects are enforced, and cookies/CSRF tokens are never logged.
- `--developer-team` (ID or exact name) is accepted only on Developer Portal commands (`web bundle-ids`, `web service-ids`, `web website-push-ids`, `web app-groups`, `web icloud-containers`, `web agreements`). An explicit selector overrides the cached team; without one, the cached team is reused if available, otherwise the selected App Store Connect provider is matched to a team. A single remaining team is used; multiple unmatched teams require `--developer-team`. There is no team-selection environment-variable fallback.
- `asc web bundle-ids capabilities list --bundle-id ID` reads Apple’s catalog for the selected team and App ID. The portal sends a logical GET as `POST /services-account/v1/capabilities` with `filter[capabilityType]=capability,service` and `filter[includeRequestable]=true` in the URL. The JSON body contains `teamId` and `urlEncodedQueryParams` with `filter[bundleId]=ID` and `filter[platform]=IOS,MACOS`. Requestable capabilities can appear before Apple grants access.
- The portal saves CarPlay Audio with `PATCH /services-account/v1/bundleIds/{id}`. Within `data.relationships.bundleIdCapabilities.data`, it adds a `bundleIdCapabilities` resource with `attributes: {"enabled":true,"settings":[]}` and a `capability` relationship pointing to `CARPLAY_PLAYABLE_CONTENT`. Apple’s catalog maps this ID to the provisioning entitlement `com.apple.developer.carplay-audio`.
- `asc web bundle-ids capabilities enable` and `disable` take a catalog ID and require `--confirm`. They load the exact App ID, send only the capability they change, and verify by reading back that it was saved and that the others stayed. Regenerate affected profiles after changing an App ID.
- The portal keeps the capabilities a `PATCH` does not name. It answers in a shorter form than it accepts: a capability that is off has no record, `settings` is `null` when nothing is on, and an option that is on is listed without `enabled`, which it also reads as on in a request. It answers 409 to links on a capability that is turned off, and, after saving the capability, to an empty `cloudContainers` list when no container is linked, because it reads that as a container named `[]`.
- `asc bundle-ids capabilities reconcile` compares portal-only capabilities with the types `GET /v1/bundleIds/{id}/bundleIdCapabilities` reports. Read on real App IDs on 2026-12-28: `EXTENDED_VIRTUAL_ADDRESSING`, `FAMILY_CONTROLS`, `GROUP_ACTIVITIES`, `INCREASED_MEMORY_LIMIT`, `INCREASED_MEMORY_LIMIT_DEBUGGING`, `JOURNALING_SUGGESTIONS`, `PRIVATE_CLOUD_COMPUTE`, `USERNOTIFICATIONS_COMMUNICATION`, `USERNOTIFICATIONS_TIMESENSITIVE` and `WEATHERKIT`. Known only from the portal catalog, not yet read on an App ID: `APP_ATTEST`, `FAMILY_CONTROLS_DISTRIBUTION`, `FILEPROVIDER_TESTINGMODE`, `FONT_INSTALLATION`, `HEALTHKIT_RECALIBRATE_ESTIMATES`, `MEDIA_DEVICE_DISCOVERY`, `PUSH_TO_TALK` and `SHARED_WITH_YOU`.
- Apple's catalog lists no association for `ICLOUD`, but the portal links containers in the `cloudContainers` relationship of that capability, by the `id` that `GET /services-account/v1/cloudContainers` returns. The list replaces the current links, and an empty one removes the last link. An App Store profile created afterwards lists the containers.

## Developer Portal Bundle ID reads (web session)

- `asc web bundle-ids list` sends `POST /services-account/v1/bundleIds` (`X-HTTP-Method-Override: GET`) with `teamId` and `urlEncodedQueryParams` (`limit=1000`, `sort=name`, `filter[platform]=IOS,MACOS`). Preserves the JSON:API envelope and warns on stderr if more pages are indicated (no `--paginate`).
- `asc web bundle-ids view --bundle-id ID` sends `POST /services-account/v1/bundleIds/{id}` (`X-HTTP-Method-Override: GET`, body `{teamId}`) with `fields[bundleIds]=name,identifier,platform,seedId,wildcard,~permissions.delete,~permissions.edit` and the full capability/app-group/merchant/cloud-container/certificate/consent include graph.

## Developer Portal Services IDs (web session)

- Public OpenAPI `BundleIdPlatform` omits `SERVICES`; Services IDs use the private `/services-account/v1/bundleIds` proxy (`X-HTTP-Method-Override` for `GET`/`DELETE`, direct `POST`/`PATCH` for writes) and verify `attributes.platform=SERVICES`:
  - `list`: `POST /services-account/v1/bundleIds` (`X-HTTP-Method-Override: GET`, `limit=1000`, `sort=name`, `filter[platform]=SERVICES`, body `{urlEncodedQueryParams, teamId}`).
  - `view --service-id ID`: `POST /services-account/v1/bundleIds/{id}` (`X-HTTP-Method-Override: GET`, body `{teamId}`) with `include=bundleIdCapabilities,bundleIdCapabilities.capability,bundleIdCapabilities.appConsentBundleId`.
  - `create --identifier ID --name NAME --confirm`: `POST /services-account/v1/bundleIds` with `data.type=bundleIds`, `attributes.{identifier,name,platform:"SERVICES",seedId,teamId}`, and empty `bundleIdCapabilities.data` (**must omit root-level `teamId`**, which Apple rejects on non-override `POST`). Verifies via detail read-back.
  - `rename --service-id ID --name NAME --confirm` and `domains set`: preflight and post-write reads enforce `bundleIdCapabilities` completeness (no `next` link, and either exact `paging.total` or the captured `paging.total=0, limit=2147483647` placeholder with resolved references; known navigation-only links like `appGroups`/`bundleId` without `data` are omitted from `PATCH`). `domains set` updates `APPLE_ID_AUTH` (`APPLE_ID_AUTH_WEB_DOMAIN`, `APPLE_ID_AUTH_WEB_RETURN_URL`) on an already enabled Services ID and is live-verified.
  - `delete --service-id ID --confirm`: sends `POST /services-account/v1/bundleIds/{id}` with `X-HTTP-Method-Override: DELETE` and **root-level `teamId`** (omitting it returns HTTP 403 `Please select a team.`), expects 204, and verifies a follow-up detail 404. No Services ID mutation retries automatically.

## Developer Portal Website Push IDs (web session)

- `asc web website-push-ids list` calls legacy `POST /services-account/QH65B2/account/ios/identifiers/listWebsitePushIds.action` (`onlyCountLists=true`, `pageSize=1000`, `pageNumber=1`, `sort=name=asc`, `teamId`, no `sidx`; no `--paginate`) and preserves the root `websitePushIdList` response.
- `view`, `create`, and `delete` use modern `/services-account/v1/websitepushIds` (live-verified):
  - `view`: `POST /services-account/v1/websitepushIds/{id}?include=websitepushIdCapabilities` (`X-HTTP-Method-Override: GET`, body `{teamId}`).
  - `create` (`--confirm`): requires legacy list preflight to be non-full (`pageNumber=1`, rows < `pageSize`) with no matching identifier and an empty capability catalog, sends `POST /services-account/v1/websitepushIds` (`data.type=websitepushIds`, `name`, `identifier`, `teamId`, empty `websitepushIdCapabilities`), and settles via detail/legacy-list read-back without retry.
  - `delete` (`--confirm`): preflights modern detail (`canDelete=true` and proven empty capability relationship), sends `POST /services-account/v1/websitepushIds/{id}` (`X-HTTP-Method-Override: DELETE`, body `{teamId}`), expects 204, and verifies absence in both detail and legacy list without retry. Rename and non-empty capability configuration are unsupported.

## Developer Portal APNs keys (web session)

- `asc web push-keys create` uses the Sign in with Apple key endpoints (`/services-account/QH65B2/account/auth/key/{list,get,v2/create,download}`) with service ID `U27F4V844T`. The create request entry is `{isNew: true, serviceId: "U27F4V844T", identifiers: {}, environment: "all", scope: "team"}`, the same entry two maintained open-source portal clients send to v2 create (checked 2026-11-22). Apple's v2 create requires `scope` for APNs.
- The live key list (2026-11-22) reports APNs keys as `services: [{name: "APNs", id: "U27F4V844T", configurations: []}]`; a team-scoped key has no bundle configuration, so creation verifies only the service.
- `--bundle-id` (repeatable) with `--environment production|sandbox` creates a topic-specific key: `{isNew: true, serviceId: "U27F4V844T", identifiers: {bundle: ["BUNDLE_RESOURCE_ID"]}, environment: "prod"|"sandbox", scope: "topic"}`. `identifiers.bundle` holds the `id` from `GET /v1/bundleIds`, not the reverse-DNS identifier; an empty `identifiers` answers result code 29126. A key read reports `environment`, `scope`, and one `{id, type: "bundle"}` configuration per Bundle ID, and creation verifies all three before the one-time download. The refusal, the sandbox request, and several Bundle IDs in one key are not live-verified. Live-verified on 2026-12-28 for one Bundle ID with `--environment production`: the key read reported `prod`, `topic`, and `{type: "bundle", id: "BUNDLE_RESOURCE_ID", identifier: "TEAMID.<bundle ID>"}`. With that key, APNs' `GET /1/apps/<bundle ID>/all-channels` got past authentication for that app and answered `403 TopicMismatch` for another app and for an extension's Bundle ID.

## Developer Portal key revoke (web session)

- `asc web sign-in-keys revoke` and `asc web push-keys revoke` send `POST /services-account/QH65B2/account/auth/key/revoke` (form `teamId`, `keyId`) and expect `resultCode: 0`. Detail is read first to refuse another service's key, a key that also serves another service (revoking it would stop that service too), or `canRevoke: false`; the key list is then called immediately before the revoke because the detail read re-establishes the team CSRF and the revoke needs the key-family CSRF. A revoked key disappears from the key list, which is the verification; APNs answered `403 InvalidProviderToken` for a revoked key on 2026-11-22.

## Capability request forms (web session)

- `asc web capability-requests` reads and sends the HTML forms at `https://developer.apple.com/contact/request/<form>/`. A plain GET with the web session's cookies returns the page, without the Developer Portal team bootstrap. Signed out, it redirects to `idmsa.apple.com`; a form for organizations only redirects other teams to `/unauthorized/org-account-holder/` (checked on 43 forms on 2026-12-29).
- Every page has one `<form id="contactForm" action="" method="post" enctype="multipart/form-data">` with a hidden CSRF `token`, read-only `contact_name` and `contact_email`, and `contact_team_id`, hidden or, for an account with several teams, a select. A label is the `.label` or first paragraph inside the question's outer `<label>`, or the paragraph right before it. Elements with class `hidden` are shown by a public script or by the page's `#request-rules` JSON; `asc` does not evaluate either.
- `web-browser-engine`, `sirikit-media-intent-for-homepod` and `default-browser-entitlement` have scripts that add answers to the form, so `asc` shows them but does not send them. The last one adds `on_list=yes` for a Bundle ID Apple already knows. `asc` also refuses a form that names another address, method or encoding, or that has inputs `asc` cannot show. A page without a submit button no longer accepts requests.
- `carplay`, `id-verifier`, `financekit` and `upi-device-validation` have file inputs. Files travel in the form's own POST; no script on those pages uploads them separately (scripts read on 2026-12-29). The page checks the extension and the size in `data-error-message-file-extension` and `data-error-message-file-size`, with 1 MB as 1024 * 1024 bytes. The CarPlay script refuses `.jpeg` although `accept` is `image/jpeg`, so `asc` takes the extension the message names.
- The page after a POST reads "Thank you for your submission. We'll review your request and contact you soon with a status update." with a request ID (Family Controls form, 2026-12-29). `sent` therefore needs a page under `/contact/` without the form that confirms the request in such words and has no word of failure; the form with new error texts is `rejected`, and everything else is `unknown`.

## Developer Portal Agreements (web session)

- App Store Connect contract alerts can coexist with Developer Portal history in which every returned agreement is accepted. `status` also reads `POST /services-account/QH65B2/account/getNotifications` with `{"teamId":"TEAM_ID"}` and merges `notifications.agreementsOutstanding` into the agreement list. Outstanding membership establishes pending status even when dates are absent; IDs are deduplicated and existing history metadata is preserved. The compatibility `pending` field still includes alerts; `pendingAgreementIds` includes IDs identified by history or notifications. An alert without either source identifying a pending agreement produces a warning. Notification failures return an error rather than silently reporting a complete status. When the failure is a web session broker refusing a Developer Portal read (403) after the contract alerts were read, `status` prints what it read with `partial: true` before returning that error, so the exit code stays `3`.

- `asc web agreements status|accept|download` uses `POST /services-account/QH65B2/account/getAgreementHistory` and `POST /services-account/QH65B2/account/acceptAgreements` (HTTP 200 with `resultCode=0` on success). `accept` re-reads `getAgreementHistory` to verify `dateAccepted >= dateEffective`. `download` resolves root-relative `agreementDownloadUrl` paths against the Developer Portal origin (same-origin HTTPS only, non-empty/non-HTML) and redacts the URL from download receipts and errors.

- Outstanding notifications may omit dates, version, license classification, and download URL; `status` does not infer those fields. Pending records whose classification is absent from both history and notifications include `programLicenseClassificationUnknown: true`; this additive field is omitted when classification is known. Deep validation treats unknown classification as unverified; a known pending program license remains actionable without an effective date and is not hidden by dated history. `download` remains history-only, so an ID found only in notifications may require review in the Apple Developer account.

## App Store Connect Business agreements (web session)

- `asc web business agreements list` reads `GET /WebObjects/iTunesConnect.woa/ra/v1/contentProviders/{publicProviderId}/agreements` and preserves Apple's full envelope. This uses the selected session's public provider GUID, not its numeric provider ID or a Developer Portal team ID. An in-effect agreement can still have `configIsLatestVersion=false` and an `availableNewContractConfigId`; `configVersion` describes the current configuration, not the pending replacement.
- `accept --contract-config-id ID --confirm` resolves one outstanding configuration and its assigned `legalEntity.legalEntityId`, then reads `/agreementTerms/{ID}/locales/{locale}`. It validates provider, configuration, locale, and supported consent constraints before one non-redirecting `POST /legalEntities/{legalEntityId}/agreementTerms/{ID}/locales/{locale}` under the same provider prefix. The Business form initializes both `agreeToTerms` and `agreeToFamilyShare` to true at submission even when the Family Sharing checkbox is hidden; `--confirm` acknowledges both fields. Unknown outcomes are never retried automatically.
- Acceptance succeeds only when a fresh agreements read shows the requested configuration current, latest, and in effect for the same legal entity, with no replacement pending. Failed or inconclusive verification returns an error without a success receipt. The pending list, terms reads, and consent POST contract are live-verified. The captured POST was rejected with HTTP 401 and `NOT_AUTHORIZED.FRESH_2FA_REQUIRED`; follow-up state remained pending. Successful acceptance remains live-unverified.
- The consent POST includes `Origin: https://appstoreconnect.apple.com`, matching the captured Business request. An exact HTTP 401 with `NOT_AUTHORIZED.FRESH_2FA_REQUIRED` produces safe fresh-2FA guidance and preserves the authentication exit code. `asc web auth login` can resume a valid cache, so recovery requires `asc web auth logout --apple-id EMAIL`, then `asc web auth login --apple-id EMAIL --public-provider-id PROVIDER_ID` and completion of 2FA for the same account and provider. The CLI does not perform this recovery or retry acceptance automatically.

## Transaction Tax reports (web session)

- `asc web finance transaction-tax download` reads `/WebObjects/iTunesConnect.woa/ra/paymentConsolidation/providers/{providerId}/sapVendorNumbers/{sapVendorNumber}?year={YYYY}&month={M}` (requiring `hasVendorTaxReport=true`), derives `regionCurrencyIds` from `reportSummaries[].proceedsByRegion[]`, triggers generation via `GET .../reports?...&isVendorTaxReportReq=true`, polls `/reports/{uuid}/status` for `readyForDownload`, and streams the same-origin HTTPS ZIP under a bounded workflow context into a new `0600` file without retries or leaking sensitive identifiers/URLs.

## Pass Type IDs

- `/v1/passTypeIds/{id}/certificates` rejects `include=passTypeId` and `fields[passTypeIds]` on the live API despite the OpenAPI spec; `asc pass-type-ids certificates list` omits both.

## Webhook deliveries

- `GET /v1/webhooks/{id}/deliveries` marks every filter optional in OpenAPI 4.4.1, but the live API requires exactly one `filter[createdDateGreaterThanOrEqualTo]` value. A request with no filter, with only `filter[createdDateLessThan]`, or with two lower-bound values gets 400 `PARAMETER_ERROR.INVALID` "Filter is required and only one must be provided". The lower bound may be at most 10 days ago ("Filter can be at most 10 days ago") and neither bound may be in the future ("Filter cannot be in the future"). `filter[createdDateLessThan]` combines with the lower bound and narrows the results. `links.next` URLs carry the lower bound, so a next-page request needs no filter. Apple checks the webhook ID before the filters. `asc webhooks deliveries` refuses a first-page request without exactly one `--created-after` value and leaves the date limits to Apple (observed live on 2026-12-13 on a webhook with deliveries).

## Sparse Fieldsets Combined with Includes

- `GET /v1/profiles` with `fields[profiles]=name&include=devices` populates `included` even though `devices` is omitted from the primary fieldset; `fields[devices]=...` still sparse-filters included devices. Apple omits per-profile `relationships` unless `devices` is also in `fields[profiles]` (live-verified).
- `GET /v1/certificates` accepts `fields[certificates]=displayName&include=passTypeId`. The probed team had no `PASS_TYPE_ID` certificates, so `included` was absent with and without the sparse fieldset; population of related pass types remains unverified. Non-pass certificates expose `relationships.passTypeId.data=null` only when `passTypeId` is in the fieldset or no certificate fieldset is sent (live-verified; see [the canary record](API_CANARY_LOG.md#sparse-fieldsets-combined-with-includes)).

## App Store Connect API 4.4.1

- Apple added discrete versions for in-app purchases, subscriptions, and subscription groups. Their v2 localizations and images are version-scoped; pass a version ID rather than the legacy product, subscription, or group ID.
- Review submissions accept `inAppPurchaseVersions`, `subscriptionVersions`, and `subscriptionGroupVersions` through `reviewSubmissionItems`. The CLI preserves both relationship data and `included` resources in JSON output.
- `asc web review iaps attach` stages the single editable IAP version in an existing `READY_FOR_REVIEW` draft through the web-session `reviewSubmissionItems` endpoint. Pass `--submission "SUBMISSION_ID"` when multiple drafts exist. It does not create a draft or submit it to Apple. The receipt preserves its existing keys and adds `reviewSubmissionItemId`, `reviewSubmissionId`, and `inAppPurchaseVersionId`. The legacy `submission.id` remains the legacy IAP-submission resource ID and is empty in this flow, which creates no such resource; `submission.reviewSubmissionItemId` identifies the actual draft item. Its legacy `submitWithNextAppStoreVersion` flag is true only when the chosen draft already has an associated App Store version. Repeated calls verify active membership in that exact draft before returning `changed: false`.
- `asc web review subscriptions attach|attach-group --review-items` adds the subscription version to a `READY_FOR_REVIEW` review submission through the public API (`POST /v1/reviewSubmissionItems`), not the web session. Until the app has had a subscription approved (any subscription group version `ACCEPTED`/`APPROVED`/`REPLACED_WITH_NEW_VERSION`, or a subscription `APPROVED`/`DEVELOPER_REMOVED_FROM_SALE`/`REMOVED_FROM_SALE`), it also adds the app's one submittable App Store version on the draft's platform; Apple validates that version's metadata on `POST /v1/reviewSubmissionItems` and answers 409 with associated errors when it is incomplete. Whenever the subscription's group has no approved version, it also adds the group's submittable `subscriptionGroupVersions` version. Live-verified: App Store Connect accepts the app version, the group version and the subscription version on one draft. If a later item fails, the command deletes the items it added in that run. A draft it created stays and is reported for reuse, because App Store Connect refuses to cancel an unsubmitted (`READY_FOR_REVIEW`) draft. Its receipt is a new shape (`reviewSubmissionId`, `reviewSubmissionCreated`, `items[]`). `asc review submit` reuses a draft whose extra items are only subscription or subscription group versions and submits them with the version; it names each one on stderr before submitting (and with `--dry-run`), and its receipt lists every submitted item in `reviewItems` with `named: false` for those. `asc review submit --subscription-id` and `--subscription-group-id` (repeatable) reuse the same public-API staging, group-version, idempotency, and rollback logic directly alongside the app version, marking command-line-named items `named: true` in `reviewItems`. Without `--review-items` the `asc web review subscriptions attach|attach-group` commands keep the web-session `POST /iris/v1/subscriptionSubmissions` flow, which `list`, `remove` and `asc validate` match.
- API 4.4.1 has no item-detail GET operation (`asc review items view` and `asc review items-get` were removed in 4.0.0); list a parent submission's items with `asc review items list --submission "SUBMISSION_ID"`.
- API 4.4.1 has no marketplace-webhook instance GET operation; `asc marketplace webhooks view` selects the exact ID across all pages of the collection GET.
- Review-item updates accept only nullable `resolved` and `removed` attributes (`--state` was removed in 4.0.0; use `--resolved`, `--removed`, or their matching `--clear-*` flags, with `--confirm` for `removed=true`).
- `asc review submit --replace-in-review --confirm` handles a version already waiting for or in review with another build (or Apple's 409 that the version is in another review submission still in progress): it cancels that submission (`PATCH /v1/reviewSubmissions/{id}` with `canceled: true`; a refusal while it is already `CANCELING` counts as canceled), polls `GET /v1/reviewSubmissions/{id}` every 10 seconds for up to 10 minutes until it is no longer `CANCELING`, then runs the normal submit once and reports the canceled submission in `replacedSubmissionId`. It first reads that submission and cancels nothing unless it is `WAITING_FOR_REVIEW` or `IN_REVIEW` (a `CANCELING` one is only waited on) and holds no review item other than the version, because canceling would withdraw those items from review too. Without the flag those conflicts name the rerun with the flag. With `--dry-run` it makes the same reads and checks, sends no write, and names the submission it would cancel in `wouldReplaceSubmissionId`.
- Review-submission updates expose nullable `platform`, `submitted`, and `canceled` values plus matching `--clear-*` flags (`--confirm` required for `submitted=true` or `canceled=true`; false, null, and platform-only updates do not).
- Canceling a review submission in a non-cancellable state returns HTTP 409 `Resource state is invalid.: Resource is not in cancellable state`. On that error path, `asc review submissions-cancel`, `asc review submissions-update --canceled=true`, and `asc submit cancel` read `GET /v1/reviewSubmissions/{id}` once to explain its state and next step while preserving the conflict exit code. The exceptions are `asc submit cancel` and `asc review submissions-cancel`: when that read shows `CANCELING`, they exit 0; `asc submit cancel` prints the receipt with `"state":"CANCELING"` and `asc review submissions-cancel` prints the submission it read. When `asc submit cancel --version-id` finds only a `COMPLETE` or `COMPLETING` review submission for the version and no legacy submission, it names that submission and its state and exits with the conflict code.
- The create schema names its second experiment relationship `appStoreVersionExperimentV2`, while its linked resource type remains `appStoreVersionExperiments`; the CLI selector is `appStoreVersionExperimentsV2` (the 3.x `--item-type appStoreVersionExperimentV2` alias was removed in 4.0.0, and experiment treatments are not valid review-item create relationships). Review items require `appCustomProductPageVersions` (`appCustomProductPages` is rejected).
- An in-app purchase version with an item in an unsubmitted review submission reads `READY_FOR_REVIEW` and refuses edits with 409 `STATE_ERROR.IAP_VERSION_UNMODIFIABLE`. After `DELETE /v1/reviewSubmissionItems/{id}` it reads `PREPARE_FOR_SUBMISSION` again and accepts the edit (live-verified 2027-01-01). The same is not tested for subscription and subscription group versions.
- The product-scoped v1 localization, image, submission, and `sync` command families (`asc iap localizations|images|submit`, `asc subscriptions localizations|images|submit`, `asc subscriptions groups localizations|submit`, `asc subscriptions review submit|submit-group`) were removed in 5.0.0. `asc iap setup` creates the in-app purchase version (reusing one App Store Connect already provisioned), reports it as `versionId`, and writes its localization flags to that version. A newly created in-app purchase has no version until one is created; a v1 localization create provisions one implicitly (live-verified). `asc subscriptions setup` remains supported and warns only when localization flags request legacy v1 localization steps.
- Migration mapping:
  - IAP localizations/images → create or resolve an IAP version, then use `asc iap versions localizations ...` / `asc iap versions images ...`.
  - Subscription localizations/images → create or resolve a subscription version, then use `asc subscriptions versions localizations ...` / `asc subscriptions versions images ...`.
  - Subscription group localizations → create or resolve a group version, then use `asc subscriptions groups versions localizations ...`.
  - IAP / subscription / subscription-group submissions → `asc review items add --submission "SUBMISSION_ID" --item-type <inAppPurchaseVersions|subscriptionVersions|subscriptionGroupVersions> --item-id "<VERSION_ID>"`.
- There is no one-command version-scoped replacement for the removed legacy localization `sync` leaves; reconcile entries through the matching version-localization `list`/`create`/`update`/`delete` commands.
- A legacy IAP image file re-upload has no one-to-one v2 update: create the replacement version image, then delete the old version image if needed. Subscription v2 image updates do not expose the legacy checksum flag; use the version image upload workflow for a new file.
- Exported `internal/asc.Client` methods targeting these legacy resources remain callable during the transition window, with `Deprecated:` comments on legacy submission and IAP localization/image entrypoints naming their version-scoped or review-item replacements.
- Nullable v2 localization updates distinguish omitted, value, and JSON `null`; use the corresponding `--clear-*` flag for explicit clears. App Store Connect can still refuse the clear: for a subscription localization it has answered that the attribute is required, that a name needs at least 2 characters and a description at least 1.

## Developer Portal App Groups (web session)

- `asc web app-groups` combines legacy form endpoints under `/services-account/QH65B2/account/ios/identifiers/` (`listApplicationGroups.action`, `addApplicationGroup.action`, `deleteApplicationGroup.action`; `application/x-www-form-urlencoded` with `teamId` and scoped `csrf`/`csrf_ts` headers, returning `resultCode=0`) with `/services-account/v1/bundleIds`:
  - `delete` (`deleteApplicationGroup.action`, inferred and live-unverified) first scans all team Bundle IDs via proxied `POST /services-account/v1/bundleIds` (`X-HTTP-Method-Override: GET`, `fields[bundleIds]=bundleIdCapabilities`, `limit=200`, `limit[bundleIdCapabilities]=50`, following `links.next`) and refuses if any `APP_GROUPS` capability (even disabled) references the group. After delete, it verifies absence across the strictly paginated App Group list.
  - `assign`, `unassign`, and `set` read the Bundle ID with `fields[bundleIds]=bundleIdCapabilities` and `limit[bundleIdCapabilities]=50`, fail closed on incomplete/ambiguous capability or nested `appGroups` pagination, and send only `APP_GROUPS` with `PATCH /services-account/v1/bundleIds/{id}`. An enabled `APP_GROUPS` with an empty `appGroups` list removes the last group and turns the capability off. `assign` rejects a `group.*` identifier with exit 2 when the team listing proves an opaque resource ID is required. Ambiguous writes settle via read-back without retry and return `DeveloperAppGroupUnverifiedError` when unverified.

## Offline signature verification: Apple leaf certificate types

The offline verifier uses Go's certificate-chain policy, not macOS's platform trust policy. SHA-1-signed leaf or intermediate certificates report `untrusted-chain`, even when `codesign --verify --strict` accepts the binary. The receipt still reports successful CMS and code-page integrity checks when those checks pass. Recognizing an Apple leaf type does not override certificate-chain policy, expiry, or trust anchors.

`asc ipa-info --verify-signature` accepts only code-signing leaves and `asc pkg-info --verify-signature` accepts only installer leaves (`internal/artifacts/verify_leaf.go`). Leaves are matched most-specific-first by Apple OID markers (`1.2.840.113635.100.…`, treated as handled critical extensions) and required EKU; unrecognized or dual-use leaves report `untrusted-chain`:

| Type | Apple markers (`1.2.840.113635.100.…`) | EKU | Artifact | Observed on |
|---|---|---|---|---|
| Apple Development | `6.1.2` + `6.1.12` | codeSigning | IPA / Mach-O | keychain; profiles; Apple docs |
| Apple Distribution | `6.1.4` + `6.1.7` | codeSigning | IPA / Mach-O | keychain; profiles; Apple docs |
| iPhone Developer (legacy) | `6.1.2` | codeSigning | IPA / Mach-O | keychain; profiles |
| iPhone Distribution (legacy) | `6.1.4` | codeSigning | IPA / Mach-O | keychain; profiles; App Store export IPA executable |
| Mac App Distribution | `6.1.7` | codeSigning | IPA / Mach-O | Mac half of Apple Distribution |
| Mac Development | `6.1.12` | codeSigning | IPA / Mach-O | Mac half of Apple Development; Apple docs |
| Developer ID Application | `6.1.13` | codeSigning | IPA / Mach-O | keychain; third-party `/Applications` apps; Apple docs |
| Mac App Store application signing | `6.1.9` | codeSigning | IPA / Mach-O | Mac App Store app in `/Applications`; Apple docs |
| Apple platform signing | `6.22` | codeSigning | IPA / Mach-O | `/bin/ls`, Safari |
| Developer ID Installer | `6.1.14` | `1.2.840.113635.100.4.13` | pkg | notarized third-party pkg |
| Mac Installer Distribution | `6.1.8` | `1.2.840.113635.100.4.9` | pkg | Xcode-exported Mac App Store pkgs |
| Apple package signing (Software Update) | `6.1.29.2` | `1.2.840.113635.100.4.1` | pkg | Xcode's bundled `CoreTypes`, `MobileDevice`, `MobileDeviceDevelopment`, and `XcodeSystemResources` pkgs |

- iOS App Store re-signing and TestFlight (`6.1.25.x`) leaves lack local certificate fixtures and report `untrusted-chain`. CMS-only `x-signature` Mac App Store pkgs report `unsupported`.

## Offline signature verification: xar member payload checksums

- `asc pkg-info --verify-signature` (`internal/artifacts/verify_xar.go`) validates all `<file><data>` heap ranges in the xar table of contents (including component packages) before hashing and verifies each distinct range's `archived-checksum` (`sha1`, `sha256`, `sha384`, `sha512`, `md5`; other algorithms report `unsupported` unless another member is `invalid`).
- Missing checksums on heap data, malformed hex, out-of-heap ranges, or partially overlapping ranges report `invalid`. Extended-attribute (`<ea>`) checksums are intentionally not enforced because `pkgutil --check-signature` accepts modified `<ea>` heap bytes.
