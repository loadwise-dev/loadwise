---
section: Added
---

`security.models` in `loadwise.config.json` declares a project's own sanitizers, validators, rate limiters, CSRF protections and authentication checks by module and export (with an optional method), so that findings they cover stop repeating. A covered finding becomes contextual with a reason that names the declaration; a declaration never adds a finding, and uses are matched through the type checker rather than by name. See the new Project security models page.

A `security.models` declaration whose module or export cannot be found is reported once on stderr, and on a full scan so is one that no code uses. `loadwise agent triage` and `loadwise agent verdicts stats` suggest a ready-to-paste entry when at least three false-positive verdicts go through the same project helper; the suggestion is never applied.
