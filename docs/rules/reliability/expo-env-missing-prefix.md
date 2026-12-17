---
id: expo-env-missing-prefix
title: expo-env-missing-prefix
description: "Expo app code reads an env variable Expo does not inline, such as a custom EXPO_ variable or a destructured EXPO_PUBLIC_ variable."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A file in an Expo project that imports `react-native`, `expo`, an `expo-*` package or an `@expo/*` package reads `process.env.X` (dot, constant bracket or destructuring) where `X` does not start with `EXPO_PUBLIC_`. Expo's Babel preset (babel-preset-expo 58) inlines `EXPO_PUBLIC_` variables and its own build settings (`EXPO_OS`, `EXPO_SERVER`, `EXPO_BASE_URL`, `EXPO_ROUTER_*`). Destructuring does not read these injected build settings. Metro initializes `NODE_ENV` on the runtime `process.env` object. Names outside the public prefix and those built-ins, including custom `EXPO_` names, are unavailable on the device and on the web.

An `EXPO_PUBLIC_` variable is inlined only where the code reads it as a member (`process.env.EXPO_PUBLIC_X` or `process.env['EXPO_PUBLIC_X']`). Destructuring it from `process.env` works in development, where the dev server fills `process.env`, and is reported because it is `undefined` in production builds. A destructured variable with a literal fallback, such as a string, signed or unsigned number, boolean, null, array or object, is left quiet because the fallback supplies a defined value. A template key is not reported.

The rule stays quiet for code that runs in Node with the full environment: Expo Router API routes (`+api`), `+middleware` and `+html` files, `.server.*` files, `'use server'` files, config files and tests. It also stays quiet when the nearest `package.json` does not declare `expo`, declares `next` (a shared Next.js package), or has an env plugin, and when any Babel config Babel loads for the project (`babel.config.*`, `.babelrc*` or the `babel` key of `package.json`) uses an inline-environment-variables or dotenv plugin.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "expo-env-missing-prefix": "off" }
}
```
