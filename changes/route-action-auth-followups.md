---
section: Fixed
---

Improve `server-action-missing-auth` coverage for Remix, React Router, and SvelteKit. Resolve action aliases and re-exports, follow called helpers in execution order, and check writes on separate paths. Limit public route exemptions to the route leaf and keep React Router middleware findings contextual.
