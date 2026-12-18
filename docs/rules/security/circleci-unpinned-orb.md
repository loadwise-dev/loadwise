---
id: circleci-unpinned-orb
title: circleci-unpinned-orb
description: "A CircleCI orb is used at the moving @volatile or a dev: version."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

An entry under `orbs:` at `@volatile` (the latest published version) or at a `@dev:` version, which the orb's publishers can replace at any time. Orb commands and jobs run with the project's environment variables and contexts. [CircleCI docs](https://circleci.com/docs/orb-intro/)

Not flagged: orbs in the `circleci` namespace, inline orbs, and released versions. A major or minor version such as `@4` or `@4.1` also floats to new releases but is not reported, because published orb versions themselves cannot change.

```yaml
orbs:
  slack: example/slack@4.13.3
```

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "circleci-unpinned-orb": "off" }
}
```
