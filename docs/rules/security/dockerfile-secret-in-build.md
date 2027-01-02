---
id: dockerfile-secret-in-build
title: dockerfile-secret-in-build
description: "A Dockerfile exposes a secret through a build argument or environment variable."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

An `ARG` or `ENV` with a secret-looking name has a literal default, or `COPY`/`ADD` puts an env file or private key into the image.

By default only one proven form shows: a `.env` file or an SSH private key copied into the final stage or a stage it builds on, in an image that is not named as a development one. A path that names local work, tests, benchmarks, demos or examples is left out. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. An env file or private key is copied into a stage the final image is built from, so the image ships it in a layer. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "dockerfile-secret-in-build": "off" }
}
```
