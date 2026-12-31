# Build wait timeouts report state_not_ready

With `--error-format json`, these timeouts now report `"type": "state_not_ready"` instead of `"type": "command_failed"`, like `asc builds wait`:

- `asc builds upload` with `--wait`, `--test-notes`, or `--from-dir` when the upload is committed, App Store Connect has answered for it, and the build is not ready in time
- `asc xcode-cloud run --wait`, `asc xcode-cloud status --wait`, and `asc xcode-cloud doctor --wait` when `--timeout` expires while Apple reports the run as pending or running

Exit codes and text error messages are unchanged.

`asc builds upload` also takes `--timeout` to limit `--wait`, `--test-notes`, and `--from-dir`. Without it, those waits still last up to 30m, or `ASC_TIMEOUT` when it is longer.
