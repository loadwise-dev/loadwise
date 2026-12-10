---
section: Fixed
---

The `solid-effect-writes-read-signal` rule follows a signal read through a memo that returns a new built-in `Date`, so it can report an unconditional write that retriggers the effect.
