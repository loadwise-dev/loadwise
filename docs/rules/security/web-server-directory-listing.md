---
id: web-server-directory-listing
title: web-server-directory-listing
description: "An Nginx or Apache config turns on directory listing (autoindex on or Options Indexes)."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

Nginx `autoindex on;` and Apache `Options Indexes`, `Options +Indexes` or `Options All` without `-Indexes`. Folder listings reveal backups, build artifacts and files nobody linked to. Read from `nginx.conf`, `httpd.conf`, `apache2.conf`, `.htaccess` and `*.conf` files under `nginx/`, `conf.d/`, `sites-available/`, `sites-enabled/`, `apache2/` or `httpd/`.

Review folders that are meant to be browsed, such as a public download mirror, and keep the listing when it is intended.

```nginx
location /files/ {
  autoindex off;
}
```

No automatic fix: a human decides.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "web-server-directory-listing": "off" }
}
```
