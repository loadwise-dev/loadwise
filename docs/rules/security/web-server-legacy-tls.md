---
id: web-server-legacy-tls
title: web-server-legacy-tls
description: "An Nginx or Apache config enables SSLv3, TLSv1 or TLSv1.1."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

Nginx `ssl_protocols` and Apache `SSLProtocol` values that enable `SSLv2`, `SSLv3`, `TLSv1` or `TLSv1.1`. These versions are deprecated by RFC 8996 and open to downgrade and padding attacks. Apache `all` counts as enabling TLSv1 and TLSv1.1 unless a later `-TLSv1` and `-TLSv1.1` remove them; values removed with `-` are not reported.

OpenSSL 3 at its default security level already refuses TLS 1.0 and 1.1, so the practical exposure depends on the TLS library the server is built with. [RFC 8996](https://www.rfc-editor.org/rfc/rfc8996)

```nginx
ssl_protocols TLSv1.2 TLSv1.3;
```

No automatic fix: a human decides.

By default the rule shows every finding that has no other reason to be hidden. The rest, such as test and example files, appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. The server configuration allows a protocol version older than TLS 1.2. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "web-server-legacy-tls": "off" }
}
```
