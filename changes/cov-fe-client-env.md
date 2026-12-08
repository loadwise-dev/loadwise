---
section: Changed
---

- Security rule `client-env-secret-exposed` now also reports secret-named keys in Nuxt `runtimeConfig.public` and `app.config`, in Angular `src/environments/environment*.ts` files, and `NG_APP_` variables in Angular projects using `@ngx-env/builder`.
- New reliability rules `vite-env-missing-prefix` and `expo-env-missing-prefix` flag env reads that the build leaves undefined: `import.meta.env.X` without `VITE_` (or the configured `envPrefix`) in Vite projects, and `process.env.X` without `EXPO_PUBLIC_` in Expo app code.
