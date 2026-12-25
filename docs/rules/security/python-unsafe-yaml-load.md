---
id: python-unsafe-yaml-load
title: python-unsafe-yaml-load
description: "yaml.load or yaml.load_all without SafeLoader or BaseLoader can construct arbitrary Python objects."
checker: security
group: "Polyglot source checks"
impact: high
fixable: manual
---

## What it flags

`yaml.unsafe_load` and `yaml.unsafe_load_all` can construct arbitrary objects. The rule also flags `yaml.load` and `yaml.load_all` without a recognized safe loader. It checks the second positional argument or the `Loader` keyword for imported `SafeLoader` and `BaseLoader` variants, including their LibYAML equivalents. The import can come from `yaml`, `yaml.loader` or `yaml.cyaml`, and can sit in a `try` statement whose `except ImportError` falls back to another safe loader.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use `yaml.safe_load` or `yaml.safe_load_all` for standard YAML values. `BaseLoader` loads basic strings, lists and mappings.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "python-unsafe-yaml-load": "off" }
}
```
