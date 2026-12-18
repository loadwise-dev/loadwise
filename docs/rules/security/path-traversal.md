---
id: path-traversal
title: path-traversal
description: "Request data controls a filesystem path without a recognized containment check."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

A file path built from request data reaches `fs`, `res.sendFile` without `root`, `res.download` or `res.render`. `path.basename` and a containment check clear it. An anchored filename allowlist also clears it when the checker can prove the allowed characters and the validated value reaches the file operation unchanged.

Exact `Map.has(value)` membership can establish a filename allowlist when the map has only portable literal keys and stays local and read-only. The value checked by `has` must be the component used in the path.

Membership in a list of string literals, such as `ALLOWED.includes(name) ? name : 'index'` or `if (!ALLOWED.has(name)) return`, also clears the value. A named list, declared in the same file or imported, counts only when it is a `const` array or built-in `Set` that its own file never modifies. Reading or exporting it is fine: calling a read method such as `includes`, `map`, `join` or `toSorted`, iterating it with `for…of`, spreading it, reading `length`, `size` or an element by number, putting it in a string, or passing it to the built-in `String`, `JSON.stringify` or `Array.from`. In its own file, the check no longer counts once the list is assigned to another name, passed to another function, written through an index or `length`, or used through any other member, such as `push`, `add`, `valueOf`, `constructor` or a computed key, or through `call`, `apply` or `bind`. A change made in a file that imports the list is not detected. A top-level list in a browser script, which other scripts on the page share, does not count either.

A ternary allowlist also clears the value it returns: `ALLOWED.includes(ext) ? ext : 'jpg'`, or the negated form `!ALLOWED.includes(ext) ? 'jpg' : ext`. `includes` and `has` are matched by name. `ALLOWED` must be a non-empty array literal of strings, or `new Set([...])` of one, written inline or held in a named list that meets the rules above. Every entry must be non-empty, not `.`, and free of `/`, `\`, NUL and `..`. The returned branch must repeat the checked expression exactly. The other branch is still traced, so a fallback from request data is reported. So is a list taken from request data, a list with an unsafe entry such as `'../evil'`, or a branch that returns a different expression than the one checked.

The containment check compares paths lexically, including when an immutable local copy reaches the file operation. Filesystem identity also depends on directory entries such as symbolic links. Filesystem-aware evidence for shared writable directories is tracked separately in [issue #683](https://github.com/loadwise-dev/loadwise/issues/683).

Request data comes from Express, Fastify, Koa, Hono, NestJS, Next.js, Remix, tRPC, GraphQL resolver, Socket.IO, Elysia, hapi, Oak, SvelteKit, Nuxt/h3 and AdonisJS handlers. SvelteKit handlers count without a `RequestEvent` annotation only in server modules: the exported verb handlers (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`) and `fallback` in `+server` files, `load` in `+page.server` and `+layout.server` files, and each entry of `export const actions` in `+page.server` files. A value export such as `export { handle as GET }` counts like the `export` keyword. An `actions` entry may name a function declared elsewhere in the module, including through TypeScript expression wrappers. The rule traces `url.href`. It leaves out `url.origin` and `url.host` because their source depends on the deployment's origin and proxy settings. A `load` in a universal `+page.ts` or `+layout.ts` does not count: it is also bundled for the browser, so it cannot use server-only modules such as `fs`. Nuxt's auto-imported h3 helpers, such as `getQuery`, `readBody`, `getRouterParam` and `readMultipartFormData`, count inside `defineEventHandler`, `eventHandler` or `defineCachedEventHandler`, or inside a function of the same file passed to one by name, including through TypeScript expression wrappers, in files under `server/api/`, `server/routes/` or `server/middleware/`. Imports from `#imports` count the same way, and imports from `h3` or `nitropack` count anywhere, also through a namespace import such as `h3.getQuery(event)`; `getRequestURL(event)` is request data for its path, query and `href`, not its `origin` or `host`; a helper of that name the project declares itself, or imports from any other module, does not count. AdonisJS counts through a parameter typed `HttpContext` from `@adonisjs/core/http` (`HttpContextContract` from `@ioc:Adonis/Core/HttpContext` in v5), or through a destructured `{ request }` or `{ params }` first parameter of a class method under `app/controllers/` when that parameter has no type annotation or is typed `any`. `request.only([...])` is an explicit field pick, so its result is request text but not the whole body. `readValidatedBody`, `getValidatedQuery` and Adonis `request.validateUsing` are not supported as sources yet: their results still hold request data, but they are not traced.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "path-traversal": "off" }
}
```
