---
id: server-action-missing-auth
title: server-action-missing-auth
description: "A Next.js Server Action or a Remix, React Router, or SvelteKit form action changes data without verifying authentication."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A server-side form handler that any visitor can call runs without an authentication or session check:

- **Next.js Server Actions**: an exported function in a `'use server'` file, or a function with its own `'use server'` directive, that calls no auth helper (`auth()`, `getServerSession()`, `requireAuth()` and similar) and is not wrapped in an auth higher-order function.
- **Remix and React Router**: an exported `action` (including `export { handler as action }`) in a route module (a file that imports `@remix-run/*`, `react-router`, `@react-router/*` or `./+types/*`, or sits under `app/routes/`) with an update or delete that can run before any recognized auth call, such as `requireUser(request)`, `getSession(...)` or `authenticator.isAuthenticated(request)`. A check in the route's `loader` does not protect the action: a POST reaches the action directly.
- **SvelteKit**: a form action in the `actions` object of a `+page.server.ts` file, written inline or as a reference to a top-level handler, with an update or delete that can run without first reading `locals.user`, `locals.session` or another auth value from `locals`, or calling an auth helper. When the project has a `hooks.server` file that reads a session or redirects, the finding is contextual, since `handle` may already reject the request.

A Remix, React Router, or SvelteKit action counts as writing when it calls Prisma or Sequelize `update`, `delete`, `upsert` or `destroy` with a `where` object, Drizzle `db.update(table).set(...)` or `db.delete(table).where(...)`, Knex `.where(...).update()` or the `.del()` and `.delete()` aliases on a recognized Knex builder, including a builder stored in a local constant, Kysely `updateTable` or `deleteFrom`, or a Mongoose or MongoDB `updateOne`, `updateMany`, `deleteOne`, `deleteMany` or `findBy...AndUpdate` style method.

```ts
// app/routes/notes.$noteId.ts
export async function action({ params }: ActionFunctionArgs) {
  await prisma.note.delete({ where: { id: params.noteId } });
  return redirect('/notes');
}
```

The route checks follow immutable handler aliases, project-file named and star re-exports, and identity wrappers. The rule follows unconditional replacements of module-level handlers. They inspect directly called project helpers in call order, including hoisted declarations and statically named methods on local objects with a single use. Checks carry forward when every path reaching the write has checked. A helper parameter default supplies evidence only when the call is known to use the default. A call to a known async helper must be awaited for its checks to carry forward. A read from a helper parameter counts as a locals check when the caller passes the framework locals. Nested function bodies are inspected only when their calls are resolved. React Router middleware may already reject the request, so the finding is contextual when middleware is exported.

Left out on purpose:

- Actions that only create records: sign-up, contact and newsletter forms create rows without a session by design.
- Routes whose leaf segment names a public flow (`login`, `signup` or `sign-up`, `signin` or `sign-in`, `register`, `reset`, `verify`, `confirm`, `invite`, `unsubscribe`, `callback`, `oauth`, `auth`) or a conventional webhook provider route. These flows often authenticate with a token or signature.
- Whether an earlier check actually controls the write. For example, the code may ignore its result.
- Opaque wrapper return values, dynamically dispatched calls, and helper chains beyond the bounded local analysis.
- TypeORM `repository.update(id, ...)` and `repository.delete(id)`: without a `where` object the call cannot be told apart from `Map#delete` and similar methods.
- Astro Actions (`defineAction`): their auth usually comes from `context.locals`, filled by middleware in another file, so most findings would only be guesses.
- Nuxt: it has no form-action convention; its server routes are API endpoints.

By default only one proven form shows: a Next.js Server Action that calls a model through the `ai` package, when nothing in it reads cookies or headers, calls a rate limiter, or runs an earlier step that could refuse the caller. An action that only clears a cache is not proven. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. This Server Action calls an AI model with no session check or rate limit in its code, so any visitor can run it at your expense. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "server-action-missing-auth": "off" }
}
```
