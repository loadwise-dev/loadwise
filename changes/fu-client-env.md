---
section: Fixed
---

- Security rule `client-env-secret-exposed` now reports `process.env['EXPO_PUBLIC_*']` reads, which babel-preset-expo inlines like the dot form, shorthand secret keys (`{ stripeSecretKey }`) in Nuxt and Angular config objects, Angular environment objects exported through `export { environment }`, and acronym keys such as `clientIDSecret`. Signed numbers such as `-1` no longer count as secret values, and a custom `ngxEnv.prefix` is read from the Angular project that owns the file.
- Reliability rule `vite-env-missing-prefix` now reads `vite.config.cts`, takes only the top-level `envPrefix` (not plugin options), counts a name as published only when a `define` key publishes it, and allows `LEGACY`, `VITEST*` and `STORYBOOK_*` only when the tool that sets them is installed. It also reads the custom prefix when Vite exports a statically resolvable property of a local config object, directly or through Vite’s imported `defineConfig` helper.
- Reliability rule `expo-env-missing-prefix` now reports custom `EXPO_*` names and destructured `EXPO_PUBLIC_*` reads that can be undefined in production. Literal fallbacks and Expo's own built-ins stay quiet. The rule also reads every Babel config file and the `babel` key of `package.json`.
