# `optimize keywords discover` without Apple Ads credentials exits with auth code 3

`asc optimize keywords discover` reads its suggestions from Apple Ads. When it
finds no Apple Ads credential to use, it now exits with code `3`
(authentication), the code `asc ads` commands already return for the same
missing credential. It exited with code `1` before. The text error message is
unchanged.

```text
$ asc optimize keywords discover --app 1234567890 --country US
Error: optimize keywords discover: Apple Ads keyword suggestions are unavailable: configuration not found; run 'asc ads auth login' to store Apple Ads credentials, set ASC_ADS_* environment credentials, or pass --ads-profile. Check Apple Ads authentication, ad-account access, and service/network availability, then retry. Diagnose access with `asc ads auth status --validate`; select credentials with --ad-account or --ads-profile
$ echo $?
3
```

| Case | Before | Now |
| --- | --- | --- |
| No config file and no `ASC_ADS_*` environment credentials | `1` | `3` |
| `--ads-profile` names a profile that is not stored | `1` | `3` |

With `--error-format json`, the error `type` is now `authentication_required`
instead of `command_failed`, `exit_code` is `3`, and the hint points at
`asc ads auth status` and `asc ads auth login`.

Unchanged: a credential with no ad account (`--ad-account is required`) still
exits with code `1`, and so does a run where Apple Ads answers but both
suggestion sources fail.

A script that treated exit code `1` from this command as "no Apple Ads
credential" should check for `3`.
