---
id: python-requests-without-timeout
title: python-requests-without-timeout
description: "A direct Python requests call has no visible timeout or streaming policy."
checker: reliability
group: "Source rules"
impact: low
fixable: manual
---

## What it flags

The requests package has no default timeout on direct calls. Review the caller's request and retry policy before choosing a timeout. Calls with explicit timeout or streaming options, dynamic keyword arguments, and customized session receivers stay outside this advisory.

This rule runs only with `loadwise rel polyglot <paths...> --all-findings`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).
