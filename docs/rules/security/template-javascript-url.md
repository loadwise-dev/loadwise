---
id: template-javascript-url
title: template-javascript-url
description: "A Vue or Svelte template binds a value at the start of a link, form action or iframe src (javascript: XSS)."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A bound value starts the URL of a link, form action or frame in a Vue or Svelte component, so a `javascript:` URL runs script when the link or form is used. Neither framework rewrites these URLs.

- Vue: `:href` / `v-bind:href` on `a` and `area`, `:xlink:href` on SVG `a`, `:action` on `form`, `:formaction` on `button` and `input`, and `:src` on `iframe`, `frame` and `embed`. The `.href` spelling of the same binding (the `.prop` shorthand) sets the DOM property and is checked the same way.
- Svelte: the same attributes written as `href={url}`, `href="{url}/path"` or the `{href}` shorthand. The rule decodes character references in the literal text between interpolations.

A value read from the route query (`$route.query.next`, `route.query.next` after `const route = useRoute()`, SvelteKit `page.url.searchParams.get('next')` after importing `page` from `$app/state`, or `$page.url.searchParams.get('next')` after importing the legacy store from `$app/stores`, including aliases) is reported. Any other value is reported as contextual, because a template does not show where it comes from: review it, or mark it reviewed. A constant `javascript:` start followed by a bound value (`'javascript:open(' + id + ')'`) is reported the same way, as is a constant `vbscript:` or `data:text/html` start; other data URLs such as `data:text/csv,` downloads are not.

A single inline attribute spread can expose a URL binding through a literal object. For Vue, the spread property is checked when it has no competing explicit or dynamically named attribute, because Vue 2 and Vue 3 differ on precedence. For Svelte, source order decides: a later explicit attribute overrides the literal spread, and a later literal spread replaces an earlier explicit attribute, including when the spread defines the URL key as a method or a setter-only accessor, which copies as a function or `undefined` instead of a URL. Multiple spreads, unknown object keys, and computed spread values leave spread coverage inconclusive.

Both template kinds follow literal pieces until the first dynamic expression. An empty literal interpolation leaves subsequent expressions able to determine the URL scheme. The legacy SvelteKit base may also be empty, so the rule checks what follows it in concatenations and interpolations.

Not reported: literals; a constant start that settles the scheme (`/`, `#`, `?`, `./`, `https://`, `mailto:`) in a template string, a `+` concatenation or Svelte attribute text; values from SvelteKit `$app/paths` (`base`, `resolve()`); calls whose name starts with `sanitize` (`sanitizeUrl(link)`), nuxt-i18n `localePath()` and translation lookups with a literal key (`$t('links.docs')`); constant names such as `DOCS_URL`; `router.resolve(to).href`; static attributes; elements under `v-pre`.

Left out:

- Components such as `<RouterLink :to>` and `<NuxtLink :to>`: Vue Router resolves `to` as an in-app route, and whether a component forwards a URL to an anchor cannot be seen from the template.
- Angular templates: Angular sanitizes bound URLs and replaces a `javascript:` URL with `unsafe:`.
- JSX in `.tsx`/`.jsx` files is covered by [`jsx-javascript-url`](/rules/security/jsx-javascript-url).
- Component `<script>` code that assigns `location.href` or calls `window.open`.

[Vue security guide: URL injection](https://vuejs.org/guide/best-practices/security#potential-dangers)

Components larger than 1 MiB or whose URL-binding markup cannot be parsed appear in the scan's skipped-file coverage notes.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "template-javascript-url": "off" }
}
```
