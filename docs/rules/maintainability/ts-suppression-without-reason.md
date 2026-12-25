---
id: ts-suppression-without-reason
title: ts-suppression-without-reason
description: "A @ts-ignore, @ts-expect-error or @ts-nocheck directive has no explanation."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
---

## What it flags

`@ts-ignore`, `@ts-expect-error` or `@ts-nocheck` with no explanation. A reason can follow the directive, appear earlier in the same block comment or describe the type problem in a comment directly above it.

For `@ts-ignore` and `@ts-expect-error`, Loadwise also recognizes specific `TODO` and `FIXME` notes immediately above the directive. For example, `// TODO: displayName is missing` explains a suppression on `user.displayName`. A generic `// TODO: fix later` still triggers a finding. A `FIXME: type ...` note and a comment that quotes the compiler error count too, also when a lint directive stands between the comment and the suppression.

In tests, a `// invalid: <reason>` comment immediately above `@ts-expect-error` also explains an intentionally invalid case. In a test file, `@ts-expect-error` above a call of `expectType`, `expectTypeOf` or `assertType`, such as `expectType<number>('text')`, is only shown with `--all-findings`, because the expected error is the test. A directive nested in a commented-out line is ignored. Declaration files, fixtures, docs, examples, generated and vendored code are skipped.

In `type-tests/`, one note can explain adjacent `@ts-expect-error` cases. For example, `// Fetch may yield an undefined payload` can precede `const result = Fetch<Record<string, string>>()`, then the directive and a write to `result.payload.id` on consecutive lines. The note must name the API, the member and `undefined`. A blank line or unrelated statement breaks the sequence.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "ts-suppression-without-reason": "off" }
}
```
