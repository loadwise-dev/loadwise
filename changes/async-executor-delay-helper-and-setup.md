---
section: Fixed
---

- `async-promise-executor` now treats an awaited project helper that only sleeps (`new Promise(resolve => setTimeout(resolve, ms))`) like a plain timer delay, and accepts a settling timeout that is armed after setup declarations that cannot throw.
