---
section: Fixed
---

- A built, minified JavaScript bundle that does not parse, such as `public/js/build/app.js`, no longer makes a check incomplete. It is left out like other vendored files. A hand-written file that does not parse is still reported.
- The maintainability checker reads C# that uses the `allows ref struct` constraint.
