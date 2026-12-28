---
id: large-module
title: large-module
description: "A file has more lines of code than the configured limit."
checker: maintainability
group: "What gets checked"
impact: low
fixable: inline
---

## What it flags

A JS/TS file has more lines of code than the configured limit (600 by default), not counting comments and blank lines. Generated, bundled and test files are skipped.

With the default limit, three kinds of file are only shown with `--all-findings`:

- a file that exports one table of fixed data. Negative numbers and texts joined with `+` count as fixed data;
- a migration in a `migrations/` folder with `up` and `down` that is only over the limit because of a table of fixed data;
- a Storybook file (`*.stories.*`) that is long because of its many separate examples, while the rest of the file stays within the limit.

## How to review or fix

Split the file by responsibility.

When a `.ts` file has a private record type of 20 to 80 lines, Loadwise can move it into a new `<name>.types.ts` file and import it, if that brings the file within the limit. This fix needs review.

To change the limit, set it in `loadwise.config.json`:

```json
{
  "maintainability": { "limits": { "largeModuleLines": 800 } }
}
```

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "large-module": "off" }
}
```

This rule checks JavaScript and TypeScript files only; other languages are not checked. An object with a `level` and `options` sets the rule's threshold. It takes a `maxLines` option, a positive integer. The rule then reports a file with more than `maxLines` lines of code, not counting comments and blank lines. Without the option, the limit comes from the maintainability policy's `limits.largeModuleLines`, or 600 when the policy does not set it.

```json
{
  "rules": {
    "large-module": { "level": "warn", "options": { "maxLines": 800 } }
  }
}
```

`level` is required: `"warn"` reports findings without changing the exit code. An `overrides` entry can set different options for the files it matches, and its options win over the top-level ones.
