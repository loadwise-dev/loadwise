---
section: Changed
---

`auth-route-without-rate-limit` now checks file-routed and AdonisJS credential routes: Next.js route handlers, pages API routes and credential-named server actions, Remix and React Router actions, SvelteKit endpoints and form actions, Nuxt server routes, and AdonisJS `router.post('/login', [Controller, 'method'])`. It accepts @upstash/ratelimit, @adonisjs/limiter, sveltekit-rate-limiter and nuxt-security as limiters, and a limiter in Next `middleware.ts`, SvelteKit `hooks.server.ts`, Nuxt server middleware or Adonis `start/kernel.ts` keeps those routes quiet. Routes owned by an auth library such as NextAuth, Clerk or better-auth are skipped.
