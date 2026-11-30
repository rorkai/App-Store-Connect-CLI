# Asset Library placements move to `asc asset-library placements`

Placing Asset Library media now has one home, `asc asset-library placements`,
with `list`, `view`, `create`, `swap`, `reorder`, and `delete`. Each `list`,
`create`, `swap`, and `reorder` call names its parent with exactly one flag:

| Parent | Flag |
| --- | --- |
| App Store version localization | `--version-localization-id` |
| Custom product page localization | `--custom-page-localization-id` |
| Product page optimization treatment localization | `--treatment-localization-id` |
| In-app event localization | `--event-localization-id` (not `reorder`) |
| Retention message version | `--retention-message-version-id` (`list` and `create`) |
| Asset Library image or video, "where is this asset placed" | `--image-id` / `--video-id` (`list`) |

Zero or two parent flags exit with status 2 and list every option. An invalid
`--placement-type` names the values allowed for the chosen parent.

## Deprecated commands

These commands keep working with unchanged requests, stdout, and exit codes,
but print a one-line warning on stderr and are hidden from help listings:

| Deprecated | Use |
| --- | --- |
| `asc localizations placements <cmd> --localization-id ID` | `asc asset-library placements <cmd> --version-localization-id ID` |
| `asc product-pages custom-pages localizations placements <cmd> --localization-id ID` | `asc asset-library placements <cmd> --custom-page-localization-id ID` |
| `asc product-pages experiments treatments localizations placements <cmd> --localization-id ID` | `asc asset-library placements <cmd> --treatment-localization-id ID` |
| `asc app-events localizations placements <cmd> --localization-id ID` | `asc asset-library placements <cmd> --event-localization-id ID` |
| `asc asset-library images placements --id ID` | `asc asset-library placements list --image-id ID` |
| `asc asset-library videos placements --id ID` | `asc asset-library placements list --video-id ID` |

`view` and `delete` keep their flags. For example:

```text
Warning: `asc localizations placements list` is deprecated. Use `asc asset-library placements list --version-localization-id ID`.
```

## Migration

```bash
# Before
asc localizations placements list --localization-id "LOCALIZATION_ID" --paginate
asc product-pages custom-pages localizations placements create --localization-id "LOCALIZATION_ID" \
  --image-id "IMAGE_ID" --placement-type PRODUCT_PAGE_HEADER_ASSET
asc asset-library images placements --id "IMAGE_ID"

# After
asc asset-library placements list --version-localization-id "LOCALIZATION_ID" --paginate
asc asset-library placements create --custom-page-localization-id "LOCALIZATION_ID" \
  --image-id "IMAGE_ID" --placement-type PRODUCT_PAGE_HEADER_ASSET
asc asset-library placements list --image-id "IMAGE_ID"
```

Replace the parent flag and keep the others: `list` sends the same request.
Cross-parent filters such as `--event-localization` carry over, and next to a
localization parent `--image-id` and `--video-id` take comma-separated IDs and
may be combined:

```bash
asc asset-library placements list --version-localization-id "LOCALIZATION_ID" \
  --image-id "IMAGE_ID,OTHER_IMAGE_ID" --event-localization "EVENT_LOCALIZATION_ID"
asc asset-library placements list --image-id "IMAGE_ID" --version-localization "LOCALIZATION_ID"
```

One filter has no replacement: `--video-id` on `asc asset-library images
placements`, and `--image-id` on `asc asset-library videos placements`. An
image's placements never hold a video, so that filter matches nothing; drop it.
