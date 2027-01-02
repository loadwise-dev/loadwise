---
id: react-missing-cleanup
title: react-missing-cleanup
description: "An effect starts a global listener, interval, socket or endless subscription and returns no cleanup, so it leaks on every remount."
checker: performance
group: "Source checks"
impact: medium
fixable: inline
---

## What it flags

An effect starts a global listener, interval, socket or endless subscription and returns no cleanup, so it leaks on every remount.

In React Native, where `setInterval` is declared by the React Native types instead of the DOM library, a file that imports `react-native` has its global `setInterval` and `clearInterval` read the same way. React Native emitters such as `AppState`, `Keyboard`, `Dimensions`, `Linking` and `BackHandler` are covered by `node-event-listener-leak`, which accepts `subscription.remove()` as their cleanup.

The same concern in other frameworks has its own rule: `vue-watch-missing-cleanup`, `angular-missing-cleanup`, `svelte-missing-cleanup`, `solid-missing-cleanup` and `lit-missing-cleanup`.

This rule is hidden by default except when Loadwise confirms the following behavior. The cleanup removes the listener from a different global target, so the original listener survives unmount. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

For a direct window or document listener with a stable local handler, Loadwise can suggest a cleanup callback. Review the handler, capture flag and intended lifetime before applying the edit. For timers, sockets and subscriptions, return a cleanup function that releases the resource created during this run of the effect.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-missing-cleanup": "off" }
}
```
