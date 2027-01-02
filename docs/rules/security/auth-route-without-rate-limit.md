---
id: auth-route-without-rate-limit
title: auth-route-without-rate-limit
description: "A login, signup or password-reset route has no rate limiter."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A login, signup, password-reset or OTP route has no rate limiter, which allows brute force and credential stuffing. A route is contextual when a limiter package is imported in a module connected to its file by imports (the file itself, one it imports, or app setup that imports it) but not tied to the route; dismiss a gateway or proxy limit with a review comment.

It checks these routes:

- Express, Fastify, Koa and Hono `post`, `put` and `all` registrations, and NestJS `@Post`, `@Put` and `@All` handlers.
- AdonisJS `router.post('/login', [SessionController, 'store'])`, with the controller imported or loaded lazily.
- Next.js `POST` and `PUT` exports of `app/**/route.ts` and the default export of `pages/api/**` on a credential path, and server actions named like a credential step (`login`, `signIn`, `signUp`, `register`, `resetPassword`).
- Remix and React Router `action` exports in `app/routes/**` on a credential path.
- SvelteKit `POST` and `PUT` in `+server.ts` and form `actions` in `+page.server.ts` on a credential path, plus credential-named actions on any page.
- Nuxt server routes `server/api/**` and `server/routes/**` on a credential path, with no method suffix or a `.post` or `.put` one.

It accepts these limiters: express-rate-limit, rate-limiter-flexible, express-slow-down, @fastify/rate-limit, fastify-rate-limit, hono-rate-limiter, @nestjs/throttler, @upstash/ratelimit (`ratelimit.limit(id)`), @adonisjs/limiter (`.use(throttle)` on the route or its group, or `limiter.penalize` in the controller method), sveltekit-rate-limiter and nuxt-security, whose `rateLimiter` is on when it is listed in `modules`, unless `security.rateLimiter` is `false`. A project-local helper whose name says rate limit, limiter or throttle counts too. In a handler or a middleware file only a call counts: an unused import or a bare `new` limiter does not. A limiter called in a file-routed handler or wrapping it covers that handler. A limiter called in framework middleware (Next `middleware.ts` or `proxy.ts` beside the `app` or `pages` directory, SvelteKit `hooks.server.ts` beside the `routes` directory, Nuxt `server/middleware/**`, Adonis `start/kernel.ts`) cannot be tied to one route, so it silences every file-routed and Adonis route of the project.

Catch-all routes such as `[...nextauth]` and files that import an auth library or hosted identity service (NextAuth/Auth.js, better-auth, Clerk, Supabase, Firebase, Kinde, WorkOS, @sidebase/nuxt-auth) are skipped: the library owns the credential check and its limits. Lucia is not skipped, because it manages sessions and leaves the password check to your code. A limit enforced only at the edge, such as a Vercel or Cloudflare firewall rule, is not visible in code: dismiss it with a review comment. nuxt-security is seen only when `nuxt.config` is part of the scanned program.

A finding is marked `confidence: "confirmed"`, which puts it first in `loadwise agent triage`, when the route's middleware or handler verifies the submitted credentials, directly or through project functions it calls: bcrypt, bcryptjs or argon2 password checks, `crypto.scrypt` or `crypto.pbkdf2` compared with a stored hash in the same function, `crypto.timingSafeEqual` on a submitted password, secret or code (not an HMAC or hash digest), an otplib or speakeasy OTP check, or `passport.authenticate("local")`. Token verification with `jsonwebtoken` or `jose` does not confirm a route: it checks an existing session rather than a guess. A route that only renders a page or redirects is not confirmed.

These withhold the confirmation:

- The handler, its middleware, its Nest guards or a project function they call counts attempts, locks the account, checks a CAPTCHA or answers with status 429.
- The project installs such a check for every request with `app.use`, `addHook`, `consumer.apply`, `useGlobalGuards`, `APP_GUARD` or a framework middleware file.
- An nginx, Traefik, ingress or similar configuration file in the repository sets a request limit.
- The path is a registration, a password reset, the setup of a second factor or an internal route.

This rule is hidden by default except when Loadwise confirms the following behavior. The handler verifies a submitted password or one-time code, and the scanned code shows no rate limiter, CAPTCHA or failed-attempt counter for the route. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "auth-route-without-rate-limit": "off" }
}
```
