---
section: Fixed
---

A project whose `tsconfig.json` extends the unprepared `.nuxt/tsconfig.json` or `.svelte-kit/tsconfig.json` of a fresh checkout is scanned with its own settings instead of failing, and the note on stderr names the command that restores full coverage (`nuxi prepare` or `svelte-kit sync`). The performance, reliability, security, accessibility and maintainability checkers all do this.
