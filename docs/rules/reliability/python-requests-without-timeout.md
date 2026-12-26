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

This rule is hidden by default. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. It runs only with `--all-findings`, even when `rules` sets it to `"warn"` or `"error"`.
