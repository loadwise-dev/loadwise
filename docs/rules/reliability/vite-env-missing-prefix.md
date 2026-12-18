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

Code in a Vite project reads `import.meta.env.X` (dot, constant bracket or destructuring) where `X` does not start with `VITE_`, or with the prefixes the project's `vite.config` (`.js`, `.mjs`, `.ts`, `.cjs`, `.mts` or `.cts`) sets in its top-level `envPrefix`. An `envPrefix` inside `plugins` or a nested option object configures something else and is ignored. Vite fills `import.meta.env` only with those variables and its built-ins (`MODE`, `DEV`, `PROD`, `SSR`, `BASE_URL`), in client and SSR code alike, so the read is always `undefined`. This covers Vue, Svelte and SvelteKit, Solid, Preact, Lit, React Router and any other app Vite builds.

The rule can read a statically selected local config property exported directly or passed to an imported Vite `defineConfig` helper.

The rule stays quiet when it cannot tell what Vite publishes:

- the nearest `package.json` does not declare `vite`;
- the project uses a framework that fills `import.meta.env` itself or adds its own prefix: Astro, Nuxt, Qwik, SolidStart and vinxi, Waku, electron-vite, Vike;
- a dependency is an env plugin (`vite-plugin-*env*`, `unplugin-*env*`, `import-meta-env`);
- `vite.config` exports a property of an object whose chosen configuration cannot be determined statically;
- the exported `vite.config` object cannot be resolved, `envPrefix` or `define` uses a computed value or accessor, or `define` replaces the whole `import.meta.env`;
- a `define` key publishes the variable (`'import.meta.env.API_URL'`). Other mentions of the name in the config do not count;
- the file is a test, a config file, or vendored or generated code.

`LEGACY`, `VITEST*` and `STORYBOOK_*` names are not reported when the project or its workspace installs the tool that sets them: `@vitejs/plugin-legacy`, `vitest`, and `storybook` or an `@storybook/*` package. Without the tool they are reported like any other name.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vite-env-missing-prefix": "off" }
}
```
