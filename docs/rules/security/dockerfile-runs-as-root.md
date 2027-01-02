---
id: dockerfile-runs-as-root
title: dockerfile-runs-as-root
description: "The final image selects root or inherits an unverified base-image user."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

The final stage has no `USER` instruction, or its last `USER` is root. Builder stages are not checked.

By default only one proven form shows: the final image exposes a port and starts a server on an official image that runs as root (Node, Alpine, Ubuntu, Debian, Python, Go, Ruby, Caddy, a JDK or BusyBox), no stage behind it sets `USER`, and nothing switches account with `gosu`, `su-exec`, `su` or a similar tool. Development images are left out, and so are images started by a shell script, which may switch account, or by a server such as nginx that hands requests to workers of another account. A path that names local work, tests, benchmarks, demos or examples is left out. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. This image starts a server, no stage sets USER and the base image runs as root by default, so the server runs as root. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dockerfile-runs-as-root": "off" }
}
```
