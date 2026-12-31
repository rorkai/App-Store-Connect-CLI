# Build wait timeouts report state_not_ready

With `--error-format json`, these timeouts now report `"type": "state_not_ready"` instead of `"type": "command_failed"`, like `asc builds wait`:

- `asc builds upload --wait` or `--test-notes` when the upload is committed but the build is not ready in time
- `asc xcode-cloud run --wait`, `asc xcode-cloud status --wait`, and `asc xcode-cloud doctor --wait` when `--timeout` expires while Apple still reports the run as unfinished

Exit codes and text error messages are unchanged.

`asc builds upload` also takes `--timeout` to limit `--wait` and `--test-notes`. Without it, those waits still last up to 30m, or `ASC_TIMEOUT` when it is longer.
