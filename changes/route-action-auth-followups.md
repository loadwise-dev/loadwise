---
section: Fixed
---

Improve `server-action-missing-auth` coverage for Remix, React Router, and SvelteKit. Resolve action aliases and re-exports, follow called helpers and their defaults in execution order, and check writes on separate paths. Recognize unfiltered Knex deletes on direct and stored builders. Limit public route exemptions to the route leaf and keep React Router middleware findings contextual.
