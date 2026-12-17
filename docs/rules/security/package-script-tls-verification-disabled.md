---
id: package-script-tls-verification-disabled
title: package-script-tls-verification-disabled
description: "A package.json script turns off TLS certificate verification, for example NODE_TLS_REJECT_UNAUTHORIZED=0 or strict-ssl false."
checker: security
group: "Rules"
impact: medium
fixable: manual
related: [tls-verification-disabled]
---

## What it flags

A `package.json` script that turns off TLS certificate verification: `NODE_TLS_REJECT_UNAUTHORIZED=0`, `strict-ssl false` or `--strict-ssl=false`, `--no-strict-ssl`, Yarn `strictSSL false`, Git `http.sslVerify false` or `GIT_SSL_NO_VERIFY`, and `--insecure`, curl `-k` (also in a flag group such as `-fsSLk`) or `--no-check-certificate` downloads. Anyone on the network path can then impersonate the registry or server the script contacts. Commands that only `echo` or `printf` these words are not reported unless their output is piped or redirected, as in `echo strict-ssl=false >> .npmrc`.

Trust a corporate or development certificate authority with `NODE_EXTRA_CA_CERTS` or the npm `cafile` setting instead.

```json
"build": "NODE_EXTRA_CA_CERTS=./certs/corp-ca.pem next build"
```

No automatic fix: a human decides.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "package-script-tls-verification-disabled": "off" }
}
```
