# Routing coverage deprecation

Apple's [App Store Connect release notes](https://developer.apple.com/help/app-store-connect/release-notes/)
for December 10, 2026 say: "Starting today, App Store Connect will deprecate
support for geographic coverage files." Apple names no replacement and no
removal date.

`asc routing-coverage view`, `info`, `create`, and `delete`, and
`asc release stage --routing-coverage-file`, now print one warning on stderr.
Requests, JSON on stdout, and exit codes are unchanged, and no command or flag
is removed.

If your release script uploads a coverage file, plan to drop the step. In
`asc release stage`, omit `--routing-coverage-file`. An existing file can be
removed with:

```bash
asc routing-coverage view --version-id "VERSION_ID"
asc routing-coverage delete --id "COVERAGE_ID" --confirm
```
