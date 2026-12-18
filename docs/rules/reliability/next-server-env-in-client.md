---
id: next-server-env-in-client
title: next-server-env-in-client
description: "A 'use client' file reads a process.env variable without the NEXT_PUBLIC_ prefix, so it is unavailable in the browser by default."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A file starting with `'use client'` reads `process.env.X` where `X` does not start with `NEXT_PUBLIC_` (`NODE_ENV` is exempt), so the value is `undefined` in the browser. The rule handles optional access and static bracket notation such as `process['env'].X`. Reads guarded by short-circuit evaluation or inside a `typeof window === 'undefined'` branch are not reported, including when the guard carries a type or non-null assertion.

For plain dot access, the rule can also verify a string value explicitly published through the owning project's static Next.js `env` configuration. It reads the config as source and never executes it. Sensitive-looking config entries, destructured and computed reads, and unverified dynamic config are still reported. Publication makes values available to the client and is only appropriate for public data.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "next-server-env-in-client": "off" }
}
```
