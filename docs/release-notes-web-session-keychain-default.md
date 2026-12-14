# Web sessions are saved in the Keychain by default

`asc web` sessions now default to the native credential store (macOS Keychain,
Windows Credential Manager, or a Linux secret service), the same place the saved
Apple Account password already lives. Earlier releases saved the session cookies
as plaintext JSON in `~/.asc/web`. Those cookies include Apple's trusted-browser
cookie that skips two-factor verification, and a session can create App Store
Connect API keys, APNs keys, and Sign in with Apple keys, so any process running
as the user could copy long-lived access from that file.

Existing sessions keep working without a new sign-in. A session already in
`~/.asc/web` is still read, and moves to the Keychain the next time `asc` saves
it (a login, a refreshed session, or an import). The plaintext file and its
`last.json` pointer are removed at that point.

When no credential store is available, as on most CI runners, or when
`ASC_BYPASS_KEYCHAIN=1` is set, sessions are saved to the cache directory as
before.

To keep the previous behavior, set `ASC_WEB_SESSION_CACHE_BACKEND=file`.

`asc validate --deep` now also reads sessions from the Keychain. It still never
shows a macOS Keychain prompt: an item that needs approval is reported as an
unavailable session.

`asc web auth export` still writes the session to a file when asked; treat that
bundle as a live credential.
