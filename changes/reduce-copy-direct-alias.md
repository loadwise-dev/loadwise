---
section: Fixed
---

Performance rule `reduce-copy-accumulator` treats a direct alias such as `const other = fn` (or `let`/`var`) as a rename, so calls made through the alias can no longer make the finding wrongly contextual.
