---
section: Changed
---

- `open-redirect` and `ssrf-request-url` share one model of URL prefixes, after CodeQL's URL concatenation barriers: a value appended after a literal `?` or `#` is query or fragment and cannot choose the host, even after a runtime base such as `${baseUrl}?next=`.
- Request sources now carry their kind, after CodeQL's third-party-controllable inputs. A redirect target or request host from the URL, a query or route parameter, or the body, with nothing clearing it, is marked `confidence: "confirmed"`; headers, cookies, a configured redirect predicate and, for `ssrf-request-url`, the raw request target (`req.url`) keep a finding unconfirmed. Hono `c.req.valid(target)` is classified by its target.
- `open-redirect` treats the request's own path as same-site only after `split('?')` or `split('#')`, trusts a `Request` parameter as the incoming request only when the type comes from Express, Next.js, Fastify, undici or the standard type libraries, and no longer treats a prefix that starts with a control character as a fixed path.
- `unchecked-json-cast` marks an unchecked request-body cast `confidence: "confirmed"` when one of its fields reaches a string method with no type check. `json-parse-unguarded` marks a parse of request data in a handler that nothing catches `confidence: "confirmed"`, and makes a parse of an environment variable contextual.
- `json-parse-unguarded` treats a signature check as covering the parse only when a verifier (`verify*`, `timingSafeEqual`, Stripe `constructEvent`, `isValid*Signature`) throws as its own statement or decides a condition; computing or logging an HMAC no longer counts.
- These rules record `confirmed` from their evidence alone, so a contextual reason that a later stage clears no longer loses the confirmation; a remaining reason still withdraws it.
- `open-redirect` no longer softens a redirect to the request's own path (`req.path + '/'`, `req.originalUrl.replace(...)`) unless fixed text comes before it or the matched route starts with a literal segment: `GET //evil.example/x` makes the path a protocol-relative URL.
