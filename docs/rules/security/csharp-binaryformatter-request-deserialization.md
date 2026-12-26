---
id: csharp-binaryformatter-request-deserialization
title: csharp-binaryformatter-request-deserialization
description: "Legacy BinaryFormatter.Deserialize consumes an ASP.NET Core request stream."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

Matches an imported BinaryFormatter constructed immediately before deserializing the Body of a typed ASP.NET Core HttpRequest parameter. A local fixture stream and unrelated formatter types stay quiet.

The built-in implementation throws on .NET 9 and later. A compatibility package can provide a working legacy implementation. Review the deployed framework and package configuration before assessing reachability. No automatic replacement is offered. [.NET migration guide](https://learn.microsoft.com/en-us/dotnet/standard/serialization/binaryformatter-migration-guide/)

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{ "rules": { "csharp-binaryformatter-request-deserialization": "off" } }
```
