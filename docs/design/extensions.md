# Extensions

## Why

`asc` ships every feature in one binary. Features that most people never use
still cost every user download size, disk space and start time. Measured on
darwin/arm64 stripped builds at `0e925ad8d`:

| Feature | Binary cost | How measured |
| --- | --- | --- |
| AWS S3 and Secrets Manager stores (`signing sync`, private distribution) | 3.86 MB | Built with the three AWS files stubbed out |
| Private Apple web-session API (`asc web ...`) | about 3 MB | Symbol attribution (estimate) |
| cloudkit, ads, snitch, migrate | 0.3 to 0.6 MB each | Symbol attribution (estimate) |

Extensions let these features live in separate executables that install on
demand. The same mechanism lets other people add commands without forking `asc`.

## Goals

- An installed extension feels like a built-in command. It shows up in help,
  `asc commands`, `asc search` and completion, and its exit codes pass through.
- Extensions never see the user's private key or keychain items.
- A broken or missing extension never breaks a built-in command.
- First-party extensions come from the same release, with the same version,
  signing and notarization as `asc`.

## Non-goals

- In-process plugins (Go `plugin`, RPC frameworks). Every `asc` command runs
  once and exits, so running a separate executable per command is enough.
- Letting an extension replace or shadow a built-in command.

## Contract

### Naming and discovery

An extension is an executable named `asc-<name>` (`asc-<name>.exe` on Windows).
Built-in commands are resolved first. Only when the first argument matches no
built-in command does `asc` look up `asc-<name>`, in this order:

1. `<config dir>/extensions/<name>/`, written by `asc extensions install`.
2. The directory that holds the running `asc` binary. This covers Homebrew,
   WinGet and tarball installs that put extensions next to `asc`.
3. `PATH`, through `exec.LookPath`. That handles `PATHEXT`, and `ErrDot` stops a
   match in the current directory.

The lookup happens before the "unknown command" path in `cmd/run.go`, so a typo
still gets the existing did-you-mean help when no extension matches.

### Metadata handshake

`asc-<name> __asc-extension-metadata` prints one JSON object and exits 0:

```json
{
  "schemaVersion": 1,
  "name": "aws",
  "vendor": "rorkai",
  "version": "7.14.0",
  "shortHelp": "Store signing assets and builds in Amazon S3 and Secrets Manager",
  "minAscVersion": "7.14.0",
  "commands": [{"path": "aws s3 publish", "shortHelp": "..."}]
}
```

`asc` caches the result, keyed by the binary's path, size and modification
time, so `asc --help` never spawns every extension. Help, `asc commands` and
`asc search` list cached extensions with an `(extension)` tag. An extension
whose metadata fails or carries an unknown major schema is listed as broken,
with the reason, and is never run implicitly.

### Running an extension

`asc` runs the extension with the remaining arguments, the same stdin, stdout and
stderr, and the same working directory, and exits with the extension's exit code
unchanged. A child killed by a signal exits `asc` with 128 plus the signal number.
On Unix, a terminal Ctrl-C already reaches the extension through the foreground
process group, so `asc` drops its own SIGINT and forwards only SIGTERM and SIGHUP.
On Windows, the console delivers Ctrl-C to both, and `asc` waits for the child.
An extension whose metadata is broken never runs implicitly, only through
`asc extensions exec`.

### Environment passed to the extension

| Variable | Value |
| --- | --- |
| `ASC_PATH` | Absolute path of the running `asc`, so the extension can call back |
| `ASC_EXTENSION` | `1` |
| `ASC_BEARER_TOKEN_COMMAND` | `<ASC_PATH> auth token --confirm`, plus `--name <profile>` when a profile was selected, shell-quoted |

Authentication goes through the existing `ASC_BEARER_TOKEN_COMMAND` contract. The
extension gets short-lived App Store Connect tokens from the parent's own auth
resolution. It never reads the `.p8` key or the keychain: keychain items trust
the `asc` binary only, so another executable would prompt or fail. `asc` removes
`ASC_KEY_ID`, `ASC_ISSUER_ID` and `ASC_PRIVATE_KEY*` from the extension's
environment. It also removes `ASC_PROFILE`, because `asc` rejects a profile
combined with a token command; the profile travels in `--name` instead. If the
user already set `ASC_BEARER_TOKEN` or `ASC_BEARER_TOKEN_COMMAND`, `asc` leaves
them as they are. Read-only mode and telemetry opt-outs pass through as
environment variables.

Open question: a user whose key exists only in environment variables (common in
CI) has no stored profile, so the token command cannot sign once the key
variables are removed. The options are to keep the key variables for
first-party extensions only, or to pre-mint `ASC_BEARER_TOKEN` (valid for at
most 20 minutes) before running the extension.

Operations that need the private key itself, such as notarization, stay in the
core binary.

### Telemetry

The core records one event per extension run: the extension name, version and
exit code. It never records the extension's arguments. Extensions do not send
telemetry of their own through `asc`.

## Managing extensions

```text
asc extensions install <name | owner/repo | ./path> [--pin <version>]
asc extensions list [--output json|table|markdown]
asc extensions upgrade [<name> | --all]
asc extensions remove <name>
asc extensions exec <name> [args...]   # run even when a built-in has the same name
```

Each install writes `<config dir>/extensions/<name>/manifest.json`:
`{source, version, sha256, pinned, installedAt}`. `upgrade` skips pinned
extensions. In a non-interactive session or CI, `asc` never installs or upgrades
anything on its own.

### Verification

- **First-party**: an index file in this repository maps each extension and
  version to per-platform download URLs and SHA-256 digests. The release
  workflow writes the index after it signs, notarizes and attests the binaries.
  Installation refuses a digest mismatch.
- **Third-party**: GitHub release assets named
  `asc-<name>_<version>_<os>_<arch>[.exe]`, the same scheme as `asc` itself,
  with a checksums file. `asc` verifies the digest. When the repository has no
  checksums file, installing requires `--allow-unverified` and prints who
  published the code.

## First-party extensions

A first-party extension is another `main` package in this module (for example
`cmd/asc-aws`). It can import `internal/*` directly, so moving a feature does not
duplicate code. The release workflow builds it for every platform with the same
version, Developer ID signature, hardened runtime, notarization and checksums as
`asc`, and publishes it as its own Homebrew formula and WinGet portable package.

Moving an existing feature out of the core is a user-facing change and follows
the deprecation rules:

1. Ship the extension alongside the built-in command for one release.
2. The built-in command keeps a stub with the same name and flags. When the
   extension is missing, the stub exits with `ExitUsage` and prints
   `Install it with: asc extensions install aws`.
3. Release notes and the command docs describe the move.

## Rollout

Each step is its own pull request.

1. Discovery, metadata, dispatch, environment hand-off, and `asc extensions
   list` and `exec`. A test extension built in `cmdtest` covers dispatch,
   built-in precedence, exit codes and the auth environment.
2. `install`, `upgrade` and `remove` with the manifest and digest checks.
3. A public `pkg/ascext` package: the metadata types and a token helper for
   third-party extensions written in Go.
4. `asc-aws`: move the S3 and Secrets Manager stores, with the stub and release
   pipeline changes.
5. Measure the next candidates (`web`, then cloudkit, ads, snitch, migrate) and
   move only the ones with a clear size win and little cross-package coupling.
   `internal/web` is also imported by `account`, `cloudkit`, `validate` and
   `shared/errfmt`, which has to be untangled first.

## Risks

- **Keychain access**: only tokens cross the process boundary; an extension that
  needs its own secret (for example a web session) owns its own keychain item.
- **macOS Gatekeeper**: first-party binaries are notarized; third-party binaries
  downloaded by `asc` carry no quarantine attribute, and `asc` does not remove one
  that is there.
- **Help latency**: metadata is cached; a cache miss runs one extension, never all.
- **Version skew**: first-party extensions pin `minAscVersion` to their own
  release, and `asc` refuses a newer major schema with an upgrade hint.
- **Windows**: `.exe` lookup, `PATHEXT`, and WinGet aliases outside the `asc`
  directory, which `PATH` lookup covers.
