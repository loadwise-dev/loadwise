---
id: json-roundtrip-clone
title: json-roundtrip-clone
description: "A value is deep-cloned with JSON.parse(JSON.stringify(...)) on a request path."
checker: performance
group: "Source checks"
impact: low
fixable: inline
---

## What it flags

A value is deep-copied with `JSON.parse(JSON.stringify(...))` in a request handler or repeated work. One-off data migrations and module initialization are outside the hot path. Known custom `toJSON` methods and BSON wire conversions preserve their serialization behavior. A local MongoDB group-key projection remains outside the rule when its result has an unknown or unchecked type. A known plain-data projection can still report a finding.

Flagged:

```typescript
for (const item of items) copies.push(JSON.parse(JSON.stringify(item)));
```

Not flagged:

```typescript
for (const item of items) copies.push(structuredClone(item));
```

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

The review edit substitutes `structuredClone` for a literal plain JSON value. Review other reported cases by copying only the fields you change or confirming the original serialization behavior is unnecessary.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "json-roundtrip-clone": "off" }
}
```
