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

- **Remix and React Router**: `createMemorySessionStorage()` imported from `@remix-run/node`, `@remix-run/cloudflare`, `@remix-run/deno` or `react-router`.
- **AdonisJS**: `defineConfig({ store: 'memory' })` from `@adonisjs/session`, where the active store is the literal `'memory'`. A store read from the environment, such as `env.get('SESSION_DRIVER')`, is skipped.

```ts
export const storage = createMemorySessionStorage({ cookie: { name: '__session' } });
```

Test files and calls behind an environment check (`NODE_ENV`, `import.meta.env`, `isDev`) are skipped, since demos and test setups pick the memory store on purpose. AdonisJS 5 (`@ioc:Adonis/Addons/Session`) is not covered: it is end-of-life.

## How to review or fix

Pass a shared store such as connect-redis or connect-pg-simple.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "session-memory-store": "off" }
}
```
