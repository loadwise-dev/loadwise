---
id: session-memory-store
title: session-memory-store
description: "Session middleware or session storage keeps sessions in process memory instead of a shared store."
checker: performance
group: "Source checks"
impact: high
fixable: manual
---

## What it flags

`express-session` or `@fastify/session` is set up without a `store`, or with an explicit `store: new session.MemoryStore()`, so sessions live in process memory: they leak, are lost on restart and are not shared across instances.

```js
session({ secret: 's' });
session({ secret: 's', store: new session.MemoryStore() });
```

Options that may be mutated after creation or may inherit a store through `__proto__` are skipped.

It also flags framework session storage that keeps sessions in memory:

- **Remix and React Router**: `createMemorySessionStorage()` imported from `@remix-run/node`, `@remix-run/cloudflare`, `@remix-run/deno` or `react-router`, including calls through a `const` alias.
- **AdonisJS**: `defineConfig({ store: 'memory' })` from `@adonisjs/session`, including factory aliases, a local `const` alias of the `'memory'` value, and local `const` options used only by this call. The check reads quoted keys and respects object property order, including overrides through spreads. It skips unknown stores and options that can be changed elsewhere. The check also reads a spread from a local const object used only once. Option objects with getters stay quiet because reading a getter can change the active store.

```ts
export const storage = createMemorySessionStorage({ cookie: { name: '__session' } });
```

Test files are skipped, and so are calls on the non-production branch of an environment check (the `NODE_ENV === 'test'` side, the else side of `NODE_ENV === 'production'`, `isDev && ...`, `import.meta.env.DEV`), since demos and test setups pick the memory store on purpose. A memory store on the production side is still reported. AdonisJS 5 (`@ioc:Adonis/Addons/Session`) is not covered: it is end-of-life.

For AdonisJS, a local const options object can be inspected when its binding stays within the config call. Only exports of that binding make it externally mutable.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Pass a shared store such as connect-redis or connect-pg-simple.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "session-memory-store": "off" }
}
```
