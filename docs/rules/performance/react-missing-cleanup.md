---
id: react-missing-cleanup
title: react-missing-cleanup
description: "An effect starts a global listener, interval, socket or endless subscription and returns no cleanup, so it leaks on every remount."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

An effect starts a global listener, interval, socket or endless subscription and returns no cleanup, so it leaks on every remount.

In React Native, where `setInterval` is declared by the React Native types instead of the DOM library, a file that imports `react-native` has its global `setInterval` and `clearInterval` read the same way. React Native emitters such as `AppState`, `Keyboard`, `Dimensions`, `Linking` and `BackHandler` are covered by `node-event-listener-leak`, which accepts `subscription.remove()` as their cleanup.

The same concern in other frameworks has its own rule: `vue-watch-missing-cleanup`, `angular-missing-cleanup`, `svelte-missing-cleanup`, `solid-missing-cleanup` and `lit-missing-cleanup`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "react-missing-cleanup": "off" }
}
```
