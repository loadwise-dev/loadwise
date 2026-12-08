---
id: client-env-secret-exposed
title: client-env-secret-exposed
description: "A secret-named env variable is read under a browser prefix (NEXT_PUBLIC_, VITE_, REACT_APP_...), so the build ships it to every visitor."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

A secret-named env variable (`SECRET`, `PASSWORD`, `PRIVATE_KEY`, `SERVICE_ROLE`, `DATABASE_URL`) is read under a browser prefix (`NEXT_PUBLIC_`, `REACT_APP_`, `EXPO_PUBLIC_`, Vite `VITE_`, `PUBLIC_` in Astro projects only, SvelteKit public env, `NG_APP_` in Angular projects that declare `@ngx-env/builder`). Publishable, anon and public keys are clean. No fix.

The rule also reports secret-named keys (`stripeSecretKey`, `clientSecret`, `dbPassword`) in config objects the build ships to the browser whole:

- Nuxt: keys under `runtimeConfig.public` in `nuxt.config`, including environment overrides such as `$production`. An empty value is still reported, because Nuxt fills it from `NUXT_PUBLIC_*` at runtime.
- Nuxt: any key in `app.config` (`defineAppConfig` or a default export).
- Angular: any key in the exported object of `src/environments/environment*.ts`.

Keys that hold a section, a flag, a number or, in `app.config` and Angular environment files, an empty string are not reported. Only the name is printed, never the value. When `angular.json` sets a custom `ngxEnv.prefix`, `NG_APP_` reads are reported only if that pattern still matches them, and variables under the custom prefix itself are not checked.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "client-env-secret-exposed": "off" }
}
```
