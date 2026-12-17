---
id: client-env-secret-exposed
title: client-env-secret-exposed
description: "A secret-named env variable under a browser prefix (NEXT_PUBLIC_, VITE_...) or a key in a client config object ships to every visitor."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

A secret-named env variable (`SECRET`, `PASSWORD`, `PRIVATE_KEY`, `SERVICE_ROLE`, `DATABASE_URL`) is read under a browser prefix (`NEXT_PUBLIC_`, `REACT_APP_`, `EXPO_PUBLIC_`, Vite `VITE_`, `PUBLIC_` in Astro projects only, SvelteKit public env, `NG_APP_` in Angular projects that declare `@ngx-env/builder`). Expo inlines both `process.env.EXPO_PUBLIC_X` and `process.env['EXPO_PUBLIC_X']`, so both are reported; a template key and destructuring are not inlined in production builds and stay quiet. Publishable, anon and public keys are clean. No fix.

The rule also reports secret-named keys (`stripeSecretKey`, `clientSecret`, `clientIDSecret`, `dbPassword`), written out or as shorthand (`{ stripeSecretKey }`), in config objects the build ships to the browser whole:

- Nuxt: keys under `runtimeConfig.public` in `nuxt.config`, including environment overrides such as `$production`. An empty value is still reported, because Nuxt fills it from `NUXT_PUBLIC_*` at runtime.
- Nuxt: any key in `app.config` (`defineAppConfig` or a default export).
- Angular: any key in the exported object of `src/environments/environment*.ts`, exported in its declaration or through an `export { environment }` list.

Keys that hold a section, a flag, a number (`-1` included) or, in `app.config` and Angular environment files, an empty string are not reported. Only the name is printed, never the value. A shorthand key is judged by the value of the variable it copies when the variable is declared in the same file, including straightforward assignments before the capture. When `angular.json` sets a custom `ngxEnv.prefix`, `NG_APP_` reads are reported only if that pattern still matches them, and variables under the custom prefix itself are not checked. A read matches when any configured build of the project whose `root` holds the file embeds it. The rule checks build options and configurations. A file outside every project root is held to every build prefix in the workspace. The matcher supports literal prefixes, flat alternatives and a single group of literal alternatives. Other regex syntax produces a coverage note when the rule cannot confirm exposure.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "client-env-secret-exposed": "off" }
}
```
