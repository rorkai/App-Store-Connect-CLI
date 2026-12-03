# SIGTERM stops asc the same way Ctrl-C does

Changed in 7.11.1. `asc` now treats SIGTERM like Ctrl-C: the running command's
context is cancelled and the command shuts down through its normal cleanup.
Before, SIGTERM ended the process at once with exit status 143.

SIGTERM is what service managers (systemd, launchd) and container runtimes
(`docker stop`, Kubernetes) send to stop a process, so the main effect is on
long-running listeners:

| Command | Before | Now |
| --- | --- | --- |
| `asc webhooks serve --exec` | Queued events, already answered 202, were lost | Queued events run their `--exec`, then `serve` exits `0` |
| `asc storekit notifications listen` | Killed mid-request | Stops accepting requests and finishes in-flight ones |
| Other commands | Killed with no cleanup | Cancel and clean up, as on Ctrl-C |

On Windows, closing the console or shutting down is reported to `asc` as
SIGTERM and gets the same handling.

A supervisor that needs `asc` to stop at once should send SIGKILL, or rely on
its stop timeout escalating to it.
