---
section: Fixed
---

A fresh Nuxt 4 checkout, whose root `tsconfig.json` only references the `.nuxt/tsconfig.*.json` configs that `nuxi prepare` generates, is scanned instead of failing with "Project config does not exist". References to missing configs inside a generated folder (`.nuxt`, `.svelte-kit`, `.astro`, `.nitro`, `.next`, `.output`, `.react-router`) are skipped with one note per config that names the command restoring full coverage; when none of a config's references exist, its folder's sources are checked with the standalone defaults. A missing reference outside a generated folder still fails. The performance, reliability, security and accessibility checkers do this on both the JS and native engines.
