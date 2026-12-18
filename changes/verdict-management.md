---
section: Added
---

- `loadwise agent verdicts list`, `revoke <id>` or `revoke --rule` and `stats` make remembered review verdicts visible and reversible, and summarize saved outcomes per rule (count and false-positive rate) from local history only. Scans print "N findings hidden by earlier review verdicts" on stderr.
- Remembered verdicts and baseline entries now also record a secondary fingerprint of the enclosing declarations and the statement's normalized tokens. It is consulted only after the line fingerprint fails, so a verdict or baseline entry survives a statement being reformatted or rewrapped. Existing verdict files and baselines keep matching exactly as before.
