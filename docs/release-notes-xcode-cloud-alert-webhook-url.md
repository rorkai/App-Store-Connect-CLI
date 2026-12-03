# Xcode Cloud usage alert webhooks reject credentials in the URL and redirects

Changed in 7.12.0. `asc web xcode-cloud usage alert --webhook` changed in two
ways:

| Case | 7.11.0 | 7.12.0 |
| --- | --- | --- |
| URL with embedded credentials (`https://user:token@host/hook`) | Sent, with the credentials in the URL | Fails: `must not contain embedded credentials` |
| Endpoint answers with a redirect (3xx) | Followed to the new location | Fails with the 3xx status; the redirect is not followed |

Credentials in a URL end up in logs and error messages, and following a
redirect could send the alert to a host
you did not choose.

To keep authenticating, pass the credential as a header instead, for example
`--webhook-header "Authorization: Basic <base64 user:token>"`. If the endpoint
moved, point `--webhook` at the final URL.
