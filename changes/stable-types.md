---
section: Fixed
---

- One very large generated file no longer takes the types away from files checked after it. Findings could be missing without a note, depending on the free memory.
- A Git command that times out or is stopped makes the check incomplete, with a note. Before, its missing answer could be read as "nothing changed" or "not a Git repository".
- Git output over a caller's size limit is refused, as documented, instead of being read whole.
