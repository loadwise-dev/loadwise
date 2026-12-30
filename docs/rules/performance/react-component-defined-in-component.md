---
id: react-component-defined-in-component
title: react-component-defined-in-component
description: "A component is declared inside another component and rendered as an element, so it remounts on every render and loses its state and DOM."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

Declaring a component inside another component gives it a new identity on each render. When React updates an interactive tree, it can remount the nested subtree and lose its state. Move the nested component to module scope and pass its inputs as props.

Components inside a function with the `'widget'` directive are not flagged: the widget host runs that function on its own, so it has to hold everything it renders.

When a nested component returns only a decorative marker such as an empty status dot, the finding is contextual. Hooks, controls, refs, event handlers and custom children keep the warning active because remounting may affect their state or behavior.

Static email HTML has no mounted tree to update. In a project scan, Loadwise keeps a contextual finding when it can trace an exported `*Email` constant in an `*Email.tsx` or `*Email.jsx` file through a single registry to React's `renderToStaticMarkup`. Multiple projects can use the same renderer. A separate runtime import, such as a browser preview, keeps the warning active. Check for consumers outside the scanned project before dismissing the risk.

The React remount warning does not apply when the TypeScript configuration or JSX pragma selects `solid-js`. Files that also import React or Preact still receive the check.

A component that only renders on the server is only shown with `--all-findings`, because nothing is remounted there. The same applies to a component declared in the `setup` function of a Vue component, which runs once for each instance, and when the pragma or TypeScript configuration takes JSX from another library and the project does not depend on React. It also applies to JSX that a Vue 2 project compiles, and to a component that is only used inside `useMemo` with an empty dependency list.

This rule is shown by default: labelled sites from projects Loadwise was not tuned on admitted it. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-component-defined-in-component": "off" }
}
```
