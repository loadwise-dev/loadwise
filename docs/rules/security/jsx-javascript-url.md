---
id: jsx-javascript-url
title: jsx-javascript-url
description: "In React 18 and older, Preact or Solid, a URL search parameter or location hash starts a JSX href, action or iframe src (javascript: XSS)."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A URL search parameter, router query, location hash, form field or `postMessage` payload starts a JSX `href`, `action`, `formAction` or iframe `src`, so a `javascript:` URL runs script. Only React 18 and older or Preact, read from the nearest package.json, and Solid, which renders URLs as written; a file is Solid's when it has a `@jsxImportSource solid-js` pragma or a `solid-js` import, or when its nearest package.json declares `solid-js` and no React or Preact. Silent for React 19, which blocks these URLs, and when the version cannot be read. The `<A>` link of `@solidjs/router` is not read as a link. Constant prefixes, props and fetched data are not reported. Vue and Svelte templates are covered by [`template-javascript-url`](/rules/security/template-javascript-url).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "jsx-javascript-url": "off" }
}
```
