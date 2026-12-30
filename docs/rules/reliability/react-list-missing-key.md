---
id: react-list-missing-key
title: react-list-missing-key
description: "An element or fragment returned from .map() has no key prop, so React cannot track items when the list changes."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

An element or `<>...</>` fragment returned from `.map()` on an array has no `key` prop, so React cannot track items when the list changes. An explicitly undefined key or a spread such as `{...{name: row.name}}` still leaves the item without a key. The check skips `Children.map`, Solid, Vue and Qwik files, and spreads that may supply a key.

For classic JSX, Loadwise skips this check when it can trace the configured `jsxFactory` to an imported function that directly returns a call to `jsx` from `snabbdom`. An unresolved factory or a React import in the same file prevents this exemption.

An array can hold cells that a component reads one at a time. When Loadwise can trace that use to indexed reads inside individually keyed elements, it keeps the finding in `--all-findings`. The same applies when the receiving component maps each item directly into its own keyed wrapper. Rendering the array itself still needs keys. Loadwise also follows the array through constants, private helpers and component props, and gives this context when every use puts each item in its own keyed element. If it cannot see one of the uses, it reports the finding.

Loadwise also keeps a finding in `--all-findings` when a local `const` array supplies only individual JSX children or props, such as `{items[0]}`. Another example is an array used only as suggestion data through `getSectionSuggestions` in `react-autosuggest`. The component wraps each suggestion in its own keyed element.

When the pragma or TypeScript configuration takes JSX from another library and the project does not depend on React, the finding is only shown with `--all-findings`. JSX that a Vue project compiles in plain script files is still reported, without naming React, because Vue also matches items without a key by position.

This rule is shown by default: labelled sites from projects Loadwise was not tuned on admitted it. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-list-missing-key": "off" }
}
```
