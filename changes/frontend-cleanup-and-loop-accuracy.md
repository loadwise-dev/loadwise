---
section: Fixed
---

- `react-missing-cleanup` recognises a cleanup that releases a timer, socket or observer kept in a ref (`timerRef.current = setInterval(...)`), assigned to an earlier variable, or wrapped in a type cast.
- `react-fetch-in-effect-no-abort` accepts the React docs' `ignore` flag when the response is awaited and the flag is read after it, and a `signal` passed through an options variable.
- `frontend-barrel-heavy-import` no longer reports a Next.js App Router page or layout without `'use client'`, since a Server Component's imports never reach the client bundle.
- `angular-missing-cleanup` and `lit-missing-cleanup` count a global listener as removed only when the removal names the same event and handler, so removing one listener no longer hides another.
- `dom-layout-thrashing` reads a `while` or `for` loop's condition and incrementor, so a loop such as `while (el.scrollWidth > el.clientWidth)` that writes styles in its body is reported.
- `next-server-fetch-waterfall` reads a page declared as `async function Page() {}` and exported with `export default Page`.
- Frontend scans parse an unchanged package barrel file once instead of once per reported import, and parse each Vue opening tag once per scan.
