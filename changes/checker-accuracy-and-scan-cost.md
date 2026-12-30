---
section: Fixed
---

- The performance and reliability checks now follow more literal bracket calls, distinguish shadowed bindings and use the effective values of repeated options. This corrects missed listener leaks, queue and database calls, and several false positives in React, SvelteKit and Nuxt code.
- Accessibility checks distinguish rendered SVG titles from JSX passed to unrelated props. The stray-console check recognizes spaced and optional calls and preserves comments when suggesting logger edits.
- Suggested fixes preserve more of the original code. TypeORM updates require stronger evidence that a single row is targeted, and PostgreSQL transaction fixes discard the connection if rollback fails.
- Workspace selection, report formatting and several collection and database checks use less repeated work. The terminal view reports incomplete scans even when the checker returns no findings.
