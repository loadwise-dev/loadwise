---
id: expo-env-missing-prefix
title: expo-env-missing-prefix
description: "Expo app code reads a process.env variable without the EXPO_PUBLIC_ prefix, so it is undefined in the app."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A file in an Expo project that imports `react-native`, `expo`, an `expo-*` package or an `@expo/*` package reads `process.env.X` (dot, constant bracket or destructuring) where `X` does not start with `EXPO_`. Expo's Babel preset inlines only `EXPO_PUBLIC_` variables, `NODE_ENV` and its own `EXPO_*` built-ins into the app bundle, so every other name is `undefined` on the device and on the web.

The rule stays quiet for code that runs in Node with the full environment: Expo Router API routes (`+api`), `+middleware` and `+html` files, `.server.*` files, `'use server'` files, config files and tests. It also stays quiet when the nearest `package.json` does not declare `expo`, declares `next` (a shared Next.js package), or has an env plugin, and when the Babel config loads an inline-environment-variables or dotenv plugin.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "expo-env-missing-prefix": "off" }
}
```
