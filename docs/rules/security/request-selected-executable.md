---
id: request-selected-executable
title: request-selected-executable
description: "Request input selects the program at a resolved process-launch API."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Reports when a traced request value reaches the executable position of a recognized `node:child_process` or execa call. A fixed executable with request data passed only in its argument array is outside the executable-selection check. The `command-injection` rule handles arguments passed to a shell when the checker can establish that a shell is enabled. An unresolved options spread can make the effective `shell` setting unknown, leaving argument-only input unreported. [Node.js child process API](https://nodejs.org/api/child_process.html)

Resolve external choices to fixed executable names or paths through an explicit approved mapping. Trusted constants, finite mappings and untraced configuration stay quiet where the scanner can distinguish them. The finding is contextual and has no automatic edit.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{ "rules": { "request-selected-executable": "off" } }
```
