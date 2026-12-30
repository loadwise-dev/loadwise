---
section: Fixed
---

- Reading an evidence export now reuses one buffer for ordinary files. Oversized or malformed exports produce CLI usage errors, and opening a named pipe on Unix no longer waits for a writer.
