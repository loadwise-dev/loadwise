---
id: vite-env-missing-prefix
title: vite-env-missing-prefix
description: "Code reads an import.meta.env variable without the VITE_ prefix, so Vite leaves it undefined."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

Code in a Vite project reads `import.meta.env.X` (dot, constant bracket or destructuring) where `X` does not start with `VITE_`, or with the prefixes the project's `vite.config` sets in `envPrefix`. Vite fills `import.meta.env` only with those variables and its built-ins (`MODE`, `DEV`, `PROD`, `SSR`, `BASE_URL`), in client and SSR code alike, so the read is always `undefined`. This covers Vue, Svelte and SvelteKit, Solid, Preact, Lit, React Router and any other app Vite builds.

The rule stays quiet when it cannot tell what Vite publishes:

- the nearest `package.json` does not declare `vite`;
- the project uses a framework that fills `import.meta.env` itself or adds its own prefix: Astro, Nuxt, Qwik, SolidStart and vinxi, Waku, electron-vite, Vike;
- a dependency is an env plugin (`vite-plugin-*env*`, `unplugin-*env*`, `import-meta-env`);
- `vite.config` computes `envPrefix` or sets it more than once, defines the whole `import.meta.env`, or mentions the variable's name (for example in `define`);
- the file is a test, a config file, or vendored or generated code.

`LEGACY` (`@vitejs/plugin-legacy`), `VITEST*` and `STORYBOOK_*` names are not reported.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vite-env-missing-prefix": "off" }
}
```
