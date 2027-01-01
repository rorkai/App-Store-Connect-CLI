# Workflow Patterns

Use the high-level workflow surfaces deliberately:

- `asc publish appstore`: canonical App Store shipping path
- `asc publish testflight`: canonical high-level TestFlight publish path
- `asc workflow`: user-defined orchestration for repo-specific pipelines

`asc publish appstore` and `asc release stage` can set how the version goes live
before it is submitted. Both create a missing version with these settings, change
an existing one only where it differs, and check the settings again when a run
resumes:

```bash
asc publish appstore --app "APP_ID" --ipa app.ipa --version "1.2.3" --release-type MANUAL --phased-release --submit --dry-run
asc publish appstore --app "APP_ID" --ipa app.ipa --version "1.2.3" --release-type MANUAL --phased-release --submit --confirm
asc release stage --app "APP_ID" --version "1.2.3" --build-id "BUILD_ID" --copy-metadata-from "1.2.2" --release-type SCHEDULED --earliest-release-date "YYYY-MM-DDT08:00:00+00:00" --confirm
```

If App Store Connect refuses a setting, the command stops before the review
submission. The earliest release date must be a full hour in
the future. Without these flags the version keeps the release settings it has.

To include store assets in a canonical metadata round-trip, select the asset scopes explicitly:

```bash
asc metadata pull --app "APP_ID" --version "1.2.3" --dir ./metadata --include localizations,app-clip,previews
asc metadata push --app "APP_ID" --version "1.2.3" --dir ./metadata --include localizations,app-clip,previews --dry-run
asc metadata push --app "APP_ID" --version "1.2.3" --dir ./metadata --include localizations,app-clip,previews --confirm
```

App Clip files are stored at `app_clip/action.txt` and `<locale>/app_clip/` beneath
`--dir`; previews use `app_previews/<locale>/<device_type>/`. `asc migrate` uses the
same App Clip layout beneath its resolved `metadata/` directory and previews
beneath the selected Fastlane directory. Existing JSON and Fastlane text metadata
formats are unchanged. Preview validation needs `ffprobe` on `PATH`. Exported media
is Apple's delivered rendition, which may differ from the original upload bytes;
previews are exported as `.m3u8` playlists that only reference existing remote
previews; importing them where that preview does not exist requires the original videos.

`asc workflow` lets you compose existing `asc` commands and shell commands into
repeatable release pipelines once you know which top-level path you want.

On Windows, workflow environment names are case-insensitive: a later workflow or
step layer overrides an earlier layer even when the spelling uses different case.
A single `env` or `with` object cannot contain differently cased forms of the same
name; validation rejects that ambiguity. Ordered parameters and environment-file
entries retain their last-value precedence. On Unix, differently cased names stay
separate. Read-only mode still takes precedence over a step's declared environment,
also in a step's `if`: `ASC_READ_ONLY` is `1` there unless its own value already turns
the mode on, such as `true`. Prefer `"if": "ASC_READ_ONLY"`, which accepts every such value.
`asc --profile NAME workflow run ...` selects the profile for the `asc` commands in
steps and hooks, also when `ASC_PROFILE` is exported. A workflow or step that sets
`ASC_PROFILE` itself keeps its own value, and one that sets
`ASC_KEY_ID`, `ASC_BEARER_TOKEN`, or `ASC_BEARER_TOKEN_COMMAND` runs with those
credentials and no profile. A complete key that a workflow or step sets also comes
before the config file when `ASC_BYPASS_KEYCHAIN` is on. If asc cannot decode that
key, the command fails instead of using stored credentials.
Saved runs with case-ambiguous parameter names cannot resume on Windows; resolve
the conflicting names and start a new run.

## Verified local Xcode -> TestFlight workflow

This pattern was validated against a real app using:

- `asc builds next-build-number` to choose the next build number for a version
- `asc xcode inject` to materialize deployment metadata into generated Xcode
  plist/config files and asset paths before archiving
- `asc xcode build` to compile a scheme for an explicit simulator or device
  destination before the archive/export path
- `asc xcode archive` to create a deterministic `.xcarchive`
- `asc xcode export` to create a deterministic `.ipa`
- `asc publish testflight --group ... --wait` to upload, wait for processing,
  and add the build to a TestFlight group
- `--submit --confirm` on `asc publish testflight` when the target is an
  external group that should trigger beta app review submission

For a simulator compile check without modifying project files, use the typed
destination and explicit no-signing flag. For that invocation,
`--no-code-signing` overrides signing with `CODE_SIGNING_ALLOWED=NO`. Derived
data defaults to a stable asc cache path outside the checkout; use
`--derived-data-path` when the workflow needs a specific artifact directory.
Use `--result-bundle-path` to produce a new `.xcresult` bundle at an explicit
path; the destination must not already exist and asc does not overwrite it.

Replace the example destination below with a simulator installed on the host.

```bash
asc xcode build \
  --project App.xcodeproj \
  --scheme App \
  --configuration Debug \
  --destination 'platform=iOS Simulator,name=iPhone 17 Pro Max,OS=27.0' \
  --no-code-signing \
  --output json
```

For local unit or UI test execution, use the typed test command.
It keeps Xcode diagnostics on stderr, writes a structured result to stdout, and
retains the `.xcresult` bundle for inspection:

```bash
asc xcode test \
  --project App.xcodeproj \
  --scheme App \
  --destination 'platform=iOS Simulator,name=iPhone 17 Pro Max,OS=27.0' \
  --result-bundle-path .asc/artifacts/App-tests.xcresult \
  --output json
```

Use `--action build-for-testing` to produce test products, then pass the safely
discovered `.xctestrun` path to `--action test-without-building`. Each action
requires an explicit `--destination`; Xcode may boot or launch the selected
simulator or device. The command does not change project files, upload
artifacts, or call App Store Connect.

Device builds retain Xcode's signing behavior unless `--no-code-signing` is
provided explicitly.

`asc xcode export` generates archive-specific App Store Connect export options
automatically when `--export-options` is omitted. It chooses a unique
archive-adjacent path and never overwrites an existing file. The command result
reports the exact path used. To persist a plist at a deterministic path for
inspection or reuse, generate it after the archive:

```bash
asc xcode export-options generate \
  --archive-path .asc/artifacts/App.xcarchive \
  --output-path .asc/export-options-app-store.plist \
  --overwrite
```

The standalone command defaults to `.asc/export-options-app-store.plist` and
requires `--overwrite` if that file already exists. Automatic generation is
cross-platform and only reads archive metadata. Manual signing resolution is
Darwin-only because it inspects local Xcode signing identities and provisioning
profiles.

To export an IPA for registered devices, use the modern Xcode
method name `release-testing` (the older `ad-hoc` spelling is deprecated):

```bash
asc xcode export \
  --archive-path .asc/artifacts/App.xcarchive \
  --ipa-path .asc/artifacts/App.ipa \
  --method release-testing \
  --signing-style manual \
  --team-id TEAM_ID
```

The default remains `app-store-connect`; release-testing always produces a
local export and cannot be combined with `--wait`.

For a PCC-capable app, or another multi-target app that needs manual signing,
pass the signing policy directly to export. ASC reads the archive and matches
installed profiles for the app and its embedded targets, so the command does
not need profile UUID flags or a checked-in plist:

```bash
asc xcode export \
  --archive-path .asc/artifacts/App.xcarchive \
  --ipa-path .asc/artifacts/App.ipa \
  --signing-style manual \
  --team-id TEAM_ID
```

The same flags work when the archive and export are owned by a local publish
flow:

```bash
asc publish testflight \
  --app APP_ID \
  --workspace App.xcworkspace \
  --scheme App \
  --version 1.2.3 \
  --group GROUP_ID \
  --signing-style manual \
  --team-id TEAM_ID
```

An explicit `--export-options` plist cannot be combined with `--method`,
`--signing-style`, or `--team-id`. When supplied without those flags, the
plist is authoritative.

Create `.asc/deployment.json`:

```json
{
  "values": {
    "bundle_id": "com.example.app",
    "app_name": "Example",
    "version": "",
    "build_number": ""
  },
  "outputs": [
    {
      "type": "plist",
      "path": "../Generated/Info.generated.plist",
      "values": {
        "CFBundleIdentifier": "${bundle_id}",
        "CFBundleDisplayName": "${app_name}",
        "CFBundleShortVersionString": "${version}",
        "CFBundleVersion": "${build_number}"
      }
    },
    {
      "type": "text",
      "path": "../Generated/Deployment.xcconfig",
      "contents": "PRODUCT_BUNDLE_IDENTIFIER = ${bundle_id}\nMARKETING_VERSION = ${version}\nCURRENT_PROJECT_VERSION = ${build_number}\n"
    },
    {
      "type": "copy",
      "source": "../Assets/AppIcon.appiconset/Contents.json",
      "path": "../Generated/Assets.xcassets/AppIcon.appiconset/Contents.json"
    }
  ]
}
```

Point your Xcode project at generated files such as `Generated/Info.generated.plist`
or include `Generated/Deployment.xcconfig` from the build configuration. Then run
`asc xcode inject` before archive time to fill in the release-specific values
that previously came from Fastlane scripts.

Create `.asc/workflow.json`:

```json
{
  "env": {
    "APP_ID": "1234567890",
    "PROJECT_PATH": "App.xcodeproj",
    "SCHEME": "App",
    "CONFIGURATION": "Release",
    "TESTFLIGHT_GROUP": "Beta",
    "VERSION": ""
  },
  "workflows": {
    "testflight_beta": {
      "description": "Archive, export, upload, and distribute an app to a TestFlight group.",
      "steps": [
        {
          "name": "validate_version",
          "run": "if [ -z \"$VERSION\" ]; then echo \"VERSION is required\" >&2; exit 1; fi"
        },
        {
          "name": "resolve_next_build",
          "run": "asc builds next-build-number --app \"$APP_ID\" --version \"$VERSION\" --platform IOS --initial-build-number 1 --output json",
          "outputs": {
            "BUILD_NUMBER": "$.nextBuildNumber"
          }
        },
        {
          "name": "inject_metadata",
          "run": "asc xcode inject --manifest .asc/deployment.json --set version=\"$VERSION\" --set build_number=${steps.resolve_next_build.BUILD_NUMBER} --overwrite --output json",
          "outputs": {
            "GENERATED_FILES": "$.outputs"
          }
        },
        {
          "name": "archive",
          "run": "asc xcode archive --project \"$PROJECT_PATH\" --scheme \"$SCHEME\" --configuration \"$CONFIGURATION\" --archive-path \".asc/artifacts/App-$VERSION-${steps.resolve_next_build.BUILD_NUMBER}.xcarchive\" --clean --overwrite --destination generic/platform=iOS --xcodebuild-flag=-allowProvisioningUpdates --xcodebuild-flag=MARKETING_VERSION=$VERSION --xcodebuild-flag=CURRENT_PROJECT_VERSION=${steps.resolve_next_build.BUILD_NUMBER} --output json",
          "outputs": {
            "ARCHIVE_PATH": "$.archive_path",
            "VERSION": "$.version",
            "BUILD_NUMBER": "$.build_number"
          }
        },
        {
          "name": "export",
          "run": "asc xcode export --archive-path ${steps.archive.ARCHIVE_PATH} --ipa-path \".asc/artifacts/App-$VERSION-${steps.archive.BUILD_NUMBER}.ipa\" --overwrite --timeout 10m --xcodebuild-flag=-allowProvisioningUpdates --output json",
          "outputs": {
            "IPA_PATH": "$.ipa_path",
            "VERSION": "$.version",
            "BUILD_NUMBER": "$.build_number"
          }
        },
        {
          "name": "publish",
          "run": "asc publish testflight --app \"$APP_ID\" --ipa ${steps.export.IPA_PATH} --group \"$TESTFLIGHT_GROUP\" --wait --poll-interval 10s --output json",
          "outputs": {
            "BUILD_ID": "$.buildId",
            "BUILD_NUMBER": "$.buildNumber"
          }
        }
      ]
    }
  }
}
```

Run it:

```bash
asc workflow validate --output json
asc workflow run --dry-run testflight_beta VERSION:1.2.3
asc workflow run testflight_beta VERSION:1.2.3
```

### Resumable upload and distribution steps

When upload and external distribution need separate retry boundaries, the
upload-only flag can make the upload its own output-producing
step. The successful upload step is persisted with `BUILD_ID`; if the later
processing wait or distribution step fails, `--resume` skips the upload and
reuses that exact build ID.

```json
{
  "env": {
    "APP_ID": "1234567890",
    "IPA_PATH": ".asc/artifacts/App.ipa",
    "TESTFLIGHT_GROUP": "External Testers"
  },
  "workflows": {
    "testflight_external": {
      "steps": [
        {
          "name": "upload",
          "run": "asc publish testflight --app \"$APP_ID\" --ipa \"$IPA_PATH\" --upload-only --output json",
          "outputs": {
            "BUILD_ID": "$.buildId",
            "BUILD_VERSION": "$.buildVersion",
            "BUILD_NUMBER": "$.buildNumber"
          }
        },
        {
          "name": "wait",
          "run": "asc builds wait --build-id ${steps.upload.BUILD_ID} --fail-on-invalid --output json"
        },
        {
          "name": "distribute",
          "run": "asc builds add-groups --build-id ${steps.upload.BUILD_ID} --group \"$TESTFLIGHT_GROUP\" --submit --confirm --output json"
        }
      ]
    }
  }
}
```

After a failed wait or distribution step, use the run ID printed by
`asc workflow`:

```bash
asc workflow run testflight_external --resume RUN_ID
```

Keep the original workflow name. If the run used `--file`, repeat that flag with
the same path when resuming.

The upload step is not executed again because its declared outputs were already
persisted in the run-state file.

A run that finished successfully cannot be resumed: a step whose `if` was false
could otherwise run after `after_all`. Start a new run instead.

Notes:

- `VERSION` must be a valid next marketing version for your app. If the latest
  App Store version is already `READY_FOR_DISTRIBUTION`, reusing that same
  version can cause App Store Connect to reject the upload.
- `TESTFLIGHT_GROUP` accepts either a beta group name or group ID.
- Add `"ASC_BYPASS_KEYCHAIN": "1"` to the top-level `env` block if you want the
  workflow to resolve credentials from environment variables or config instead
  of the macOS keychain.
- Output-producing step names only need to stay unique within workflows that
  can execute together in the same run graph. Independent workflows can reuse
  names like `archive` or `publish`.
- Declared outputs keep the exact JSON value the command printed. A numeric
  `$.nextBuildNumber` of `42` is stored and interpolated as `42`, so it can be
  passed straight to `CURRENT_PROJECT_VERSION` or another build-number flag.
- Step `env` and workflow-call `with` values can also reference
  `${steps.<name>.<output>}`. The value is set as is, without shell quoting, so
  read it as `"$NAME"` in `run`. This works wherever inline interpolation is
  refused. `--dry-run` runs no steps, so it leaves these references unresolved.
  A step's `if` sees its step `env` with every reference that resolves already
  substituted.
- A resume evaluates each `if` again. A failure that `continue_on_error` tolerated is
  replayed whatever the `if` says now, also when it happened inside a call to another
  workflow, so the steps that it kept from running stay unrun.

### Apple-hosted asset packs for external testers

External testers get an Apple-hosted asset pack version only after Apple
reviews it for external testing, a review separate from the build's. App Store
Connect Help asks for the build to be submitted first. Internal testers get
every `COMPLETE` version without review.

```bash
asc builds add-groups --build-id "BUILD_ID" --group "External Testers" --submit --confirm
asc background-assets versions list --background-asset-id "ASSET_ID" --external-beta-state READY_FOR_BETA_SUBMISSION
asc background-assets external-beta-releases submit --version-id "VERSION_ID" --confirm
asc background-assets versions view --version-id "VERSION_ID" --include externalBetaRelease
```

`submit` sends nothing for a version already waiting for review, in review, or
ready for testing, so a rerun is safe.

### Credentials as parameters

Parameters are saved in the run file, except the values of secrets that asc
itself reads, such as `ASC_BEARER_TOKEN:...`, `ASC_PRIVATE_KEY:...`, or a password.
Only their names are saved. To resume such a run, pass the parameter again, export
the variable, or load it from a file:

```bash
asc workflow run testflight_external --resume RUN_ID ASC_BEARER_TOKEN:"$TOKEN"
asc workflow run testflight_external --env-file ./release.env --resume RUN_ID
```

Without the value the resume stops before any step, because the remaining steps
could run with another account. If the environment had another value for the
variable when the parameter was given, only the parameter is accepted. Key IDs, issuer IDs,
and file paths are saved, so the key must belong to the saved key ID. A run file
from an earlier version that still holds a secret resumes with it, unless the
parameter is passed again. That removes the saved value, so the next resume needs the
parameter as well.

## Bounded retry and timeout

Long-form `run` steps can opt into a fixed-delay retry policy and a per-attempt
timeout. This replaces shell retry loops for operations such as Apple's
eventually consistent build-to-beta-group relationship:

```jsonc
{
  "name": "add_build_to_group",
  "run": "asc builds add-groups --build-id $BUILD_ID --group $GROUP_ID",
  "retry": {
    "max_attempts": 6,
    "delay": "10s"
  },
  "timeout": "2m"
}
```

`max_attempts` includes the initial execution and must be between 2 and 100.
`delay` and `timeout` use positive Go duration strings up to `24h`; examples
include `250ms`, `10s`, and `2m`. The delay is fixed and has no jitter. Timeout
applies separately to each attempt. With the example above, the total policy is
bounded by six two-minute attempts plus five ten-second delays.

Retry and timeout are supported only on `run` steps. Workflow-call steps and the
`before_all`, `after_all`, and `error` string hooks remain single-execution.
Caller cancellation stops a running process tree or retry delay immediately.
The error hook runs only after the final attempt fails; `after_all` still runs
only after success.

The error hook's environment also carries `ASC_WORKFLOW_NAME`,
`ASC_WORKFLOW_FAILED_STEP` (the result's `failed_step`), and `ASC_WORKFLOW_ERROR`
(the result's `error`). They are set only for that hook and replace any `env`
entry or run parameter with the same name, for example
`"error": "asc notify slack --message \"$ASC_WORKFLOW_NAME failed at $ASC_WORKFLOW_FAILED_STEP: $ASC_WORKFLOW_ERROR\""`.

Use retry only when you have explicitly decided the command is safe to repeat.
The runner does not infer whether a shell command is read-only, idempotent, or a
mutation. A successful command with invalid declared output is not retried,
because its side effect may already have happened. That failure is terminal:
the structured result sets `terminal: true`, the run state records the terminal
reason, and `--resume` rejects the run instead of executing the command again.
A run whose state file can no longer be written, for example on a full disk, is
terminal too: do not resume it, because finished steps may be missing from the file.
A timeout-only failure is terminal for the same replay-safety reason: local
termination cannot prove that a remote mutation was not accepted. A step that
configures both `retry` and `timeout` remains resumable because `retry` is the
explicit repeat-safety opt-in.
Failed-attempt diagnostics from `timeout` alone do not create a resume checkpoint.
Recovery requires a previously successful step or hook, or a retry-enabled
failed step. Omit `retry` or `timeout` to disable it; explicit `null` is invalid.

Attempt numbers and retry delays are written to stderr. stdout remains the one
machine-readable workflow result. Each attempt gets a fresh output buffer, and
declared outputs are extracted and persisted only from the successful attempt.
Persisted attempt diagnostics remain available across `--resume`; already
successful steps are never rerun.

Example:

```json
{
  "workflows": {
    "testflight_beta": {
      "steps": [
        {
          "name": "archive",
          "run": "printf '{\"buildId\":\"beta\"}'",
          "outputs": {
            "BUILD_ID": "$.buildId"
          }
        }
      ]
    },
    "appstore_release": {
      "steps": [
        {
          "name": "archive",
          "run": "printf '{\"buildId\":\"release\"}'",
          "outputs": {
            "BUILD_ID": "$.buildId"
          }
        }
      ]
    }
  }
}
```

This is valid because those workflows are independent. If a third workflow can
call both of them in the same run, the duplicate `archive` producers still need
to be renamed.
