# `--exec` hooks no longer inherit asc credentials

Changed in 7.11.1. The command that `asc webhooks serve --exec` runs for each
event and that `asc storekit notifications listen --exec` runs for each
notification now starts without asc credential environment variables. These
listeners run the command when a network request arrives, so the command no
longer sees secrets it did not ask for.

The command no longer receives:

| Variables | Credential |
| --- | --- |
| `ASC_KEY_ID`, `ASC_ISSUER_ID`, `ASC_PRIVATE_KEY*` | App Store Connect API key |
| `ASC_BEARER_TOKEN*` | App Store Connect bearer token |
| `ASC_WEB_*` | Apple ID web session, password, and security-key PIN |
| `ASC_STOREKIT_*` | App Store Server API credentials |
| `ASC_ADS_*` | Apple Ads credentials |
| `ASC_S3_*` | S3 credentials for distribution uploads |
| `ASC_DEMO_ACCOUNT_PASSWORD` | App Review demo account password |
| `ASC_SLACK_WEBHOOK`, `ASC_DISCORD_WEBHOOK`, `ASC_TEAMS_WEBHOOK`, `ASC_NOTIFY_WEBHOOK` | Notification webhook URLs, which carry their own token |
| `ASC_SIGNING_SYNC_PASSWORD`, `ASC_ENCRYPTION_KEY` | Signing sync and config encryption secrets |
| The variable named by `webhooks serve --secret-env` | Webhook signing secret |

Other environment variables, including `PATH`, `ASC_PROFILE`, and `ASC_APP_ID`,
are passed through unchanged.

A hook that runs `asc` and authenticated through these variables now fails
authentication. Use a stored profile instead, which `asc` reads from its
config, or export the variables inside the hook script itself:

```bash
asc auth login --name hooks --key-id KEY_ID --issuer-id ISSUER_ID --private-key ./AuthKey.p8
ASC_PROFILE=hooks asc webhooks serve --exec ./hook.sh
```
