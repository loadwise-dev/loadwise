---
section: Fixed
---

CI now retries a cancelled `CI passed` summary when GitHub confirms a hosted runner was unavailable. A cancellation without that evidence prevents an automatic retry, even when another job lost its runner.
