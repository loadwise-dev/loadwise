---
section: Changed
---

Security rule `cookie-missing-security-flags` now reads Next.js `cookies().set` and `NextResponse` `response.cookies.set`, Hono `setCookie`/`setSignedCookie`, h3 `setCookie` (also auto-imported in Nuxt server routes), Remix/React Router `createCookie` and cookie session storage, and koa-session options. Each framework is judged by its own defaults: a Next.js session cookie without `httpOnly` is now reported instead of being read with Koa's httpOnly default, SvelteKit `cookies.set` is reported only for an explicit `false`, and `NextRequest` `request.cookies.set` is no longer reported.
