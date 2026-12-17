---
id: react-unthrottled-input-fetch
title: react-unthrottled-input-fetch
description: "A text input change handler calls fetch directly, so every keystroke sends a request."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

An `onChange` or `onInput` handler on a JSX `<textarea>` or text-like `<input>` (no `type`, or `text`, `search`, `email`, `url`, `tel`, `number` or `password`), or an `onChangeText` or `onChange` handler on a React Native `TextInput` imported from `react-native`, that calls the global `fetch()` itself. The handler can be inline, a function declared in the same file, or a `useCallback` callback. Typing a word sends one request per character, multiplying the load on the endpoint, and the responses can arrive out of order.

A `fetch()` inside a timer or another nested callback is not reported, because it no longer runs per keystroke. Neither are checkboxes, radios and other inputs that change once per deliberate action, other events such as `onBlur` or `onSubmitEditing`, handlers passed to custom components, elements with spread attributes, and handlers that read `Date.now()`, `performance.now()` or `event.timeStamp`, which is how a hand-written rate limit looks.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Debounce the request (about 300 ms is common), or keep the text in state and fetch from an effect that aborts the previous request with an `AbortController`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-unthrottled-input-fetch": "off" }
}
```
