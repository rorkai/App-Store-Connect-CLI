# `versions attach-build` and `review submit` report build refusals with a type

Two kinds of refusal that the CLI decides locally were reported as an
internal error. They now carry the reason. The message and the exit code
(`1`) are unchanged.

| Refusal | Before | Now |
| --- | --- | --- |
| `asc versions attach-build --build-id BUILD_ID` with `--app`, `--version` or `--platform`, where the build belongs to another app, another version or another platform | `command_failed` | `invalid_input` on `--build-id` |
| `asc versions attach-build` or `asc review submit` selecting a build that is still processing, or that did not reach `VALID` | `command_failed` | `state_not_ready` |

With `--error-format json` the error used to carry no reason, only that the
command could not finish and a general hint to check the inputs. It now
carries a hint for the case:

```text
$ asc --error-format json versions attach-build --app "APP_ID" --version "1.2.0" --build-id "BUILD_ID"
{"schema_version":1,"error":{"type":"invalid_input","exit_code":1,"message":"The command could not finish.","hint":"The build passed with --build-id does not belong to the selected app, version, or platform. List the builds of the version with asc builds list --app APP_ID --version VERSION --platform PLATFORM and pass one of those, or select the version that matches the build."}}
```

A script that matched `command_failed` for these cases should match the new
types.
