---
id: java-objectinputstream-request-deserialization
title: java-objectinputstream-request-deserialization
description: "Java ObjectInputStream.readObject consumes a servlet request body."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

Matches an explicitly imported servlet request parameter with an object stream opened on that request and read by the next statement. Local fixture streams and lookalikes stay quiet. A stream with intervening configuration, such as an object filter, requires broader analysis than this adjacent-use check. Opening a stream alone does not produce a finding.

Review the boundary's supported formats and any explicit class filters. No automatic replacement is offered. [Java ObjectInputFilter](https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/io/ObjectInputFilter.html)

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{ "rules": { "java-objectinputstream-request-deserialization": "off" } }
```
