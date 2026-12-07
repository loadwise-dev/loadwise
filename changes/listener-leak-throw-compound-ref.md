---
section: Fixed
---

Performance rule `node-event-listener-leak` now keeps the finding when a `throw` in an effect's node-destroy loop can skip the `destroy()` call, and when a compound assignment such as `ref.value &&= other`, `||=` or `??=` can swap the stored ref read by the unmount cleanup.
