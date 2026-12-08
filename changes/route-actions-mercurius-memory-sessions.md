---
section: Changed
---

- Security rule `server-action-missing-auth` also checks Remix and React Router route `action` exports and SvelteKit form `actions` that update or delete data without an auth or session check. A SvelteKit project with a `hooks.server` file gets these findings as contextual.
- Security rule `graphql-batching-unbounded` covers Mercurius `allowBatchedQueries: true` without `queryDepth`, a depth or cost validation rule, or persisted queries only.
- Performance rule `session-memory-store` flags Remix and React Router `createMemorySessionStorage()` and an AdonisJS session config whose store is `'memory'`, outside tests and environment checks.
