# `optimize keywords discover` without a usable Apple Ads credential exits with auth code 3

`asc optimize keywords discover` reads its suggestions from Apple Ads. When it
finds no usable Apple Ads credential, it now exits with code `3`
(authentication), the code `asc ads` commands already return for the same
credential problem. It exited with code `1` before. The text error message is
unchanged.

```text
$ asc optimize keywords discover --app 1234567890 --country US
Error: optimize keywords discover: Apple Ads keyword suggestions are unavailable: configuration not found; run 'asc ads auth login' to store Apple Ads credentials, set ASC_ADS_* environment credentials, or pass --ads-profile. Check Apple Ads authentication, ad-account access, and service/network availability, then retry. Diagnose access with `asc ads auth status --validate`; select credentials with --ad-account or --ads-profile
$ echo $?
3
```

With `--error-format json`, the error `type` was `command_failed` in every
case below. It now names the problem, as it does for `asc ads` commands.

| Case | Exit before | Exit now | JSON `type` now |
| --- | --- | --- | --- |
| No config file and no `ASC_ADS_*` environment credentials | `1` | `3` | `authentication_required` |
| `--ads-profile` names a profile that is not stored | `1` | `3` | `authentication_required` |
| Incomplete `ASC_ADS_*` key credentials in the environment | `1` | `3` | `required_input_missing` |
| `ASC_ADS_PRIVATE_KEY_B64` is not valid base64 | `1` | `3` | `invalid_input` |
| A config file that cannot be parsed | `1` | `3` | `file_invalid_format` |
| `ASC_ADS_STRICT_AUTH=1` with more than one credential source | `1` | `3` | `conflicting_input` |
| A credential with no ad account (`--ad-account is required`) | `1` | `1` | `required_input_missing` |

For the cases that exit with `3`, the JSON hint points at `asc ads auth status`
and `asc ads auth login`.

Unchanged: a run where Apple Ads answers but both suggestion sources fail
still exits with code `1` and reports `command_failed`.

A script that treated exit code `1` from this command as "no Apple Ads
credential" should check for `3`.
